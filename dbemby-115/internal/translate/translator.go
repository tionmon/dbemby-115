package translate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"dbemby-115/internal/media"
)

const (
	DefaultTargetLang   = "zh-CN"
	DefaultOpenAIBase   = "https://api.openai.com/v1"
	DefaultOpenAIModel  = "gpt-4o-mini"
	DefaultOpenAIPrompt = "你是一名精通日语与中文的影视标题翻译专家。请将输入的日文/外文作品标题翻译为自然流畅、简明准确的中文。不要输出任何解释、引号或前缀，仅输出译文。"
	maxRAMCache         = 2000
	browserUA           = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// Config controls runtime title translation behavior (synced from RuntimeSettings).
type Config struct {
	Provider      string // "google" | "openai"
	TargetLang    string // "zh-CN" | "zh-TW" | "en"
	OpenAIBaseURL string
	OpenAIAPIKey  string
	OpenAIModel   string
	OpenAIPrompt  string
}

// Result represents one translated title.
type Result struct {
	Source     string `json:"source"`
	Translated string `json:"translated"`
	Provider   string `json:"provider"`
	TargetLang string `json:"targetLang"`
	Cached     bool   `json:"cached"`
	ElapsedMs  int64  `json:"elapsedMs"`
}

// Translator handles resilient Google Free Translate + OpenAI-compatible translation with SQLite caching.
type Translator struct {
	store *media.Store
	cli   *http.Client

	mu    sync.RWMutex
	cfg   Config
	cache map[string]string
	sf    singleflight.Group
}

// New constructs a Translator backed by SQLite + RAM cache + singleflight.
func New(store *media.Store, initial Config) *Translator {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.MaxIdleConns = 32
	tr.MaxIdleConnsPerHost = 12
	tr.IdleConnTimeout = 60 * time.Second
	tr.ResponseHeaderTimeout = 25 * time.Second
	tr.ForceAttemptHTTP2 = true
	t := &Translator{
		store: store,
		cli: &http.Client{
			Timeout:   30 * time.Second,
			Transport: tr,
		},
		cfg:   sanitizeConfig(initial),
		cache: make(map[string]string),
	}
	return t
}

func sanitizeConfig(c Config) Config {
	out := c
	switch strings.ToLower(strings.TrimSpace(out.Provider)) {
	case "openai":
		out.Provider = "openai"
	default:
		out.Provider = "google"
	}
	switch strings.TrimSpace(out.TargetLang) {
	case "zh-CN", "zh-TW", "en":
		out.TargetLang = strings.TrimSpace(out.TargetLang)
	default:
		out.TargetLang = DefaultTargetLang
	}
	out.OpenAIBaseURL = strings.TrimRight(strings.TrimSpace(out.OpenAIBaseURL), "/")
	if out.OpenAIBaseURL == "" {
		out.OpenAIBaseURL = DefaultOpenAIBase
	} else if u, err := url.Parse(out.OpenAIBaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		out.OpenAIBaseURL = DefaultOpenAIBase
	}
	out.OpenAIAPIKey = strings.TrimSpace(out.OpenAIAPIKey)
	out.OpenAIModel = strings.TrimSpace(out.OpenAIModel)
	if out.OpenAIModel == "" {
		out.OpenAIModel = DefaultOpenAIModel
	}
	out.OpenAIPrompt = strings.TrimSpace(out.OpenAIPrompt)
	return out
}

// UpdateConfig hot-reloads translation provider & credentials.
func (t *Translator) UpdateConfig(cfg Config) {
	t.mu.Lock()
	t.cfg = sanitizeConfig(cfg)
	t.mu.Unlock()
}

// Config returns a snapshot of the active translation config.
func (t *Translator) Config() Config {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.cfg
}

func makeCacheKey(provider, targetLang, text string) string {
	sum := sha256.Sum256([]byte(provider + "\x00" + targetLang + "\x00" + text))
	return hex.EncodeToString(sum[:16])
}

func (t *Translator) readCache(key string) (string, bool) {
	t.mu.RLock()
	if v, ok := t.cache[key]; ok && v != "" {
		t.mu.RUnlock()
		return v, true
	}
	t.mu.RUnlock()
	if t.store != nil {
		if v, ok := t.store.GetTranslation(key); ok && v != "" {
			t.saveRAM(key, v)
			return v, true
		}
	}
	return "", false
}

func (t *Translator) saveRAM(key, val string) {
	t.mu.Lock()
	if len(t.cache) >= maxRAMCache {
		n := 0
		for k := range t.cache {
			delete(t.cache, k)
			n++
			if n >= 300 {
				break
			}
		}
	}
	t.cache[key] = val
	t.mu.Unlock()
}

func (t *Translator) saveCache(key, provider, targetLang, source, translated string) {
	if translated == "" {
		return
	}
	t.saveRAM(key, translated)
	if t.store != nil {
		_ = t.store.SaveTranslation(key, provider, targetLang, source, translated)
	}
}

// ClearCache clears both RAM and SQLite title translation cache.
func (t *Translator) ClearCache() (int64, error) {
	t.mu.Lock()
	t.cache = make(map[string]string)
	t.mu.Unlock()
	if t.store == nil {
		return 0, nil
	}
	return t.store.ClearTranslations()
}

// Stats returns cached translation count.
func (t *Translator) Stats() map[string]any {
	var total int
	if t.store != nil {
		total = t.store.TranslationCount()
	}
	cfg := t.Config()
	return map[string]any{
		"cached":     total,
		"provider":   cfg.Provider,
		"targetLang": cfg.TargetLang,
	}
}

// Translate translates a single title with SQLite + RAM cache + singleflight deduplication.
func (t *Translator) Translate(ctx context.Context, text string, override *Config, force bool) (*Result, error) {
	started := time.Now()
	clean := strings.TrimSpace(text)
	if clean == "" {
		return nil, errors.New("待翻译文本不能为空")
	}
	cfg := t.Config()
	if override != nil {
		cfg = sanitizeConfig(*override)
	}
	key := makeCacheKey(cfg.Provider, cfg.TargetLang, clean)
	if !force && override == nil {
		if hit, ok := t.readCache(key); ok {
			return &Result{
				Source:     clean,
				Translated: hit,
				Provider:   cfg.Provider,
				TargetLang: cfg.TargetLang,
				Cached:     true,
				ElapsedMs:  time.Since(started).Milliseconds(),
			}, nil
		}
	}

	// Test/override requests bypass shared singleflight and never write into the persistent translation cache.
	if override != nil {
		callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var out string
		var err error
		if cfg.Provider == "openai" {
			out, err = t.translateOpenAISingle(callCtx, clean, cfg)
		} else {
			out, err = t.translateGoogle(callCtx, clean, cfg.TargetLang)
		}
		if err != nil {
			return nil, err
		}
		out = strings.TrimSpace(out)
		if out == "" {
			return nil, errors.New("翻译接口返回了空结果")
		}
		return &Result{
			Source:     clean,
			Translated: out,
			Provider:   cfg.Provider,
			TargetLang: cfg.TargetLang,
			Cached:     false,
			ElapsedMs:  time.Since(started).Milliseconds(),
		}, nil
	}

	sfCh := t.sf.DoChan(key, func() (any, error) {
		callCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var out string
		var err error
		if cfg.Provider == "openai" {
			out, err = t.translateOpenAISingle(callCtx, clean, cfg)
		} else {
			out, err = t.translateGoogle(callCtx, clean, cfg.TargetLang)
		}
		if err != nil {
			return "", err
		}
		out = strings.TrimSpace(out)
		if out == "" {
			return "", errors.New("翻译接口返回了空结果")
		}
		t.saveCache(key, cfg.Provider, cfg.TargetLang, clean, out)
		return out, nil
	})
	var val any
	var err error
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case sfRes := <-sfCh:
		val, err = sfRes.Val, sfRes.Err
	}
	if err != nil {
		return nil, err
	}
	return &Result{
		Source:     clean,
		Translated: val.(string),
		Provider:   cfg.Provider,
		TargetLang: cfg.TargetLang,
		Cached:     false,
		ElapsedMs:  time.Since(started).Milliseconds(),
	}, nil
}

// TranslateBatch translates up to 40 titles efficiently:
//   - Cache hits return in 0ms
//   - OpenAI provider batches up to 15 uncached titles into ONE JSON-map request
//   - Google provider translates uncached titles with 4-way concurrency
func (t *Translator) TranslateBatch(ctx context.Context, texts []string, override *Config) (map[string]string, string, error) {
	cfg := t.Config()
	if override != nil {
		cfg = sanitizeConfig(*override)
	}
	results := make(map[string]string, len(texts))
	var uncached []string
	seen := make(map[string]struct{})
	limit := len(texts)
	if limit > 40 {
		limit = 40
	}
	for _, raw := range texts[:limit] {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		key := makeCacheKey(cfg.Provider, cfg.TargetLang, clean)
		if hit, ok := t.readCache(key); ok {
			results[clean] = hit
		} else {
			uncached = append(uncached, clean)
		}
	}
	if len(uncached) == 0 {
		return results, cfg.Provider, nil
	}

	if cfg.Provider == "openai" {
		const chunkSize = 15
		var firstErr error
		for i := 0; i < len(uncached); i += chunkSize {
			end := i + chunkSize
			if end > len(uncached) {
				end = len(uncached)
			}
			chunk := uncached[i:end]
			translatedMap, err := t.translateOpenAIBatch(ctx, chunk, cfg)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			for src, dst := range translatedMap {
				dst = strings.TrimSpace(dst)
				if dst != "" {
					results[src] = dst
					t.saveCache(makeCacheKey(cfg.Provider, cfg.TargetLang, src), cfg.Provider, cfg.TargetLang, src, dst)
				}
			}
		}
		if len(results) == 0 && firstErr != nil {
			return results, cfg.Provider, firstErr
		}
		return results, cfg.Provider, nil
	}

	// Google Free Translate: 4 concurrent workers
	sem := make(chan struct{}, 4)
	var mu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup
	for _, src := range uncached {
		src := src
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			res, err := t.Translate(ctx, src, &cfg, false)
			mu.Lock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else if res != nil && res.Translated != "" {
				results[src] = res.Translated
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(results) == 0 && firstErr != nil {
		return results, cfg.Provider, firstErr
	}
	return results, cfg.Provider, nil
}

// ---------------------------------------------------------------------------
// Google Free Translate (3-endpoint resilient fallback)
// ---------------------------------------------------------------------------

func (t *Translator) translateGoogle(ctx context.Context, text, targetLang string) (string, error) {
	var errs []string
	// Give each of the 3 fallback endpoints an independent 6s budget so a stalled primary never starves backups.
	subCtx1, cancel1 := context.WithTimeout(ctx, 6*time.Second)
	out1, err1 := t.googleSingle(subCtx1, "https://translate.google.com/translate_a/single", "dict-chrome-ex", text, targetLang)
	cancel1()
	if err1 == nil && out1 != "" {
		return out1, nil
	} else if err1 != nil {
		errs = append(errs, "dict-single: "+err1.Error())
	}

	subCtx2, cancel2 := context.WithTimeout(ctx, 6*time.Second)
	out2, err2 := t.googleClients5(subCtx2, text, targetLang)
	cancel2()
	if err2 == nil && out2 != "" {
		return out2, nil
	} else if err2 != nil {
		errs = append(errs, "clients5: "+err2.Error())
	}

	subCtx3, cancel3 := context.WithTimeout(ctx, 6*time.Second)
	out3, err3 := t.googleSingle(subCtx3, "https://translate.googleapis.com/translate_a/single", "gtx", text, targetLang)
	cancel3()
	if err3 == nil && out3 != "" {
		return out3, nil
	} else if err3 != nil {
		errs = append(errs, "gtx: "+err3.Error())
	}
	return "", fmt.Errorf("Google 免费翻译失败（%s）", strings.Join(errs, "; "))
}

func (t *Translator) googleSingle(ctx context.Context, base, client, text, targetLang string) (string, error) {
	q := url.Values{}
	q.Set("client", client)
	q.Set("sl", "auto")
	q.Set("tl", targetLang)
	q.Set("dt", "t")
	q.Set("q", text)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", browserUA)
	resp, err := t.cli.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var payload []any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&payload); err != nil {
		return "", err
	}
	if len(payload) == 0 {
		return "", errors.New("empty response")
	}
	segs, ok := payload[0].([]any)
	if !ok {
		return "", errors.New("invalid segments")
	}
	var b strings.Builder
	for _, seg := range segs {
		arr, ok := seg.([]any)
		if ok && len(arr) > 0 {
			if s, ok := arr[0].(string); ok {
				b.WriteString(s)
			}
		}
	}
	return strings.TrimSpace(b.String()), nil
}

func (t *Translator) googleClients5(ctx context.Context, text, targetLang string) (string, error) {
	q := url.Values{}
	q.Set("client", "dict-chrome-ex")
	q.Set("sl", "auto")
	q.Set("tl", targetLang)
	q.Set("q", text)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://clients5.google.com/translate_a/t?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", browserUA)
	resp, err := t.cli.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return "", err
	}
	var nested [][]any
	if err := json.Unmarshal(body, &nested); err == nil && len(nested) > 0 && len(nested[0]) > 0 {
		if s, ok := nested[0][0].(string); ok {
			return strings.TrimSpace(s), nil
		}
	}
	var flat []string
	if err := json.Unmarshal(body, &flat); err == nil && len(flat) > 0 {
		return strings.TrimSpace(flat[0]), nil
	}
	return "", errors.New("unrecognized clients5 response")
}

// ---------------------------------------------------------------------------
// OpenAI-Compatible Chat Completions Provider (supports OpenAI / DeepSeek / OpenRouter / Gemini / Ollama)
// ---------------------------------------------------------------------------

var reJSONCodeFence = regexp.MustCompile("(?s)```(?:json)?\\s*(\\{.*?\\})\\s*```")

func openAIEndpoint(baseURL string) string {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if b == "" {
		b = DefaultOpenAIBase
	}
	if strings.HasSuffix(strings.ToLower(b), "/chat/completions") {
		return b
	}
	return b + "/chat/completions"
}

func targetLangName(code string) string {
	switch code {
	case "zh-TW":
		return "繁體中文"
	case "en":
		return "English"
	default:
		return "简体中文"
	}
}

func isLocalOpenAIHost(rawEndpoint string) bool {
	u, err := url.Parse(strings.TrimSpace(rawEndpoint))
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return h == "localhost" || h == "127.0.0.1" || h == "::1" || strings.HasPrefix(h, "192.168.") || strings.HasPrefix(h, "10.")
}

func (t *Translator) callOpenAIChat(ctx context.Context, cfg Config, sysPrompt, userPrompt string) (string, error) {
	endpoint := openAIEndpoint(cfg.OpenAIBaseURL)
	if cfg.OpenAIAPIKey == "" && !isLocalOpenAIHost(endpoint) {
		return "", errors.New("尚未配置 OpenAI API Key，请在 /admin → 系统与账号 中填写")
	}
	reqPayload := map[string]any{
		"model":       cfg.OpenAIModel,
		"temperature": 0.2,
		"messages": []map[string]string{
			{"role": "system", "content": sysPrompt},
			{"role": "user", "content": userPrompt},
		},
	}
	b, err := json.Marshal(reqPayload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.OpenAIAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.OpenAIAPIKey)
	}
	resp, err := t.cli.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求 OpenAI 接口失败: %w", err)
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errEnv struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(respBytes, &errEnv) == nil && errEnv.Error.Message != "" {
			return "", fmt.Errorf("OpenAI HTTP %d: %s", resp.StatusCode, errEnv.Error.Message)
		}
		return "", fmt.Errorf("OpenAI HTTP %d", resp.StatusCode)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return "", fmt.Errorf("解析 OpenAI 响应失败: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", errors.New("OpenAI 返回空的 choices")
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), nil
}

func (t *Translator) translateOpenAISingle(ctx context.Context, text string, cfg Config) (string, error) {
	sys := cfg.OpenAIPrompt
	if sys == "" {
		sys = DefaultOpenAIPrompt
	}
	sys += "\n目标语言：" + targetLangName(cfg.TargetLang)
	out, err := t.callOpenAIChat(ctx, cfg, sys, text)
	if err != nil {
		return "", err
	}
	return strings.Trim(strings.TrimSpace(out), "\"'「」"), nil
}

func (t *Translator) translateOpenAIBatch(ctx context.Context, texts []string, cfg Config) (map[string]string, error) {
	if len(texts) == 1 {
		one, err := t.translateOpenAISingle(ctx, texts[0], cfg)
		if err != nil {
			return nil, err
		}
		return map[string]string{texts[0]: one}, nil
	}
	inputMap := make(map[string]string, len(texts))
	for i, s := range texts {
		inputMap[strconv.Itoa(i)] = s
	}
	rawIn, _ := json.Marshal(inputMap)
	sys := cfg.OpenAIPrompt
	if sys == "" {
		sys = DefaultOpenAIPrompt
	}
	sys += fmt.Sprintf("\n目标语言：%s。输入是一个 JSON 对象（键为编号，值为原文），请严格返回相同键的纯 JSON 对象，值为对应译文，不要输出多余说明。", targetLangName(cfg.TargetLang))
	rawOut, err := t.callOpenAIChat(ctx, cfg, sys, string(rawIn))
	if err != nil {
		return nil, err
	}
	jsonText := rawOut
	if m := reJSONCodeFence.FindStringSubmatch(rawOut); len(m) == 2 {
		jsonText = m[1]
	} else if sIdx, eIdx := strings.IndexByte(rawOut, '{'), strings.LastIndexByte(rawOut, '}'); sIdx >= 0 && eIdx > sIdx {
		jsonText = rawOut[sIdx : eIdx+1]
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(jsonText), &parsed); err != nil {
		// Bounded 3-way concurrent fallback with 25s total budget if model didn't honor strict JSON.
		fbCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		fallback := make(map[string]string, len(texts))
		var fbMu sync.Mutex
		sem := make(chan struct{}, 3)
		var wg sync.WaitGroup
		for _, src := range texts {
			src := src
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-fbCtx.Done():
					return
				}
				if one, sErr := t.translateOpenAISingle(fbCtx, src, cfg); sErr == nil && one != "" {
					fbMu.Lock()
					fallback[src] = one
					fbMu.Unlock()
				}
			}()
		}
		wg.Wait()
		if len(fallback) == 0 {
			return nil, fmt.Errorf("解析批量翻译 JSON 失败: %w", err)
		}
		return fallback, nil
	}
	out := make(map[string]string, len(texts))
	for i, src := range texts {
		if v := strings.TrimSpace(parsed[strconv.Itoa(i)]); v != "" {
			out[src] = v
		}
	}
	return out, nil
}
