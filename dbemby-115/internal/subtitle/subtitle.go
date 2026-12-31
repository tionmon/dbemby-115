package subtitle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/sync/singleflight"

	"dbemby-115/internal/media"
)

const (
	searchCacheTTL = 15 * time.Minute
	maxSubBytes    = 8 * 1024 * 1024
	browserUA      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// Item represents one downloadable external subtitle entry.
type Item struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Ext       string   `json:"ext"`
	URL       string   `json:"url"`
	Source    string   `json:"source"` // "xunlei" | "subtitlecat"
	SourceLbl string   `json:"sourceLabel"`
	Languages []string `json:"languages"`
	Extra     string   `json:"extra,omitempty"`
	Score     int      `json:"-"`
}

// SearchResult is returned by GET /api/subtitles.
type SearchResult struct {
	OK        bool   `json:"ok"`
	Code      string `json:"code"`
	Items     []Item `json:"items"`
	ElapsedMs int64  `json:"elapsedMs"`
	Cached    bool   `json:"cached"`
}

type cachedSearch struct {
	items     []Item
	expiresAt time.Time
}

// Service searches external subtitles (Xunlei Oracle + SubtitleCat) and safely fetches subtitle files.
type Service struct {
	cli   *http.Client
	mu    sync.RWMutex
	cache map[string]cachedSearch
	sf    singleflight.Group
}

// NewService constructs a dual-source subtitle service with strict SSRF redirect validation.
func NewService() *Service {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.MaxIdleConns = 32
	tr.MaxIdleConnsPerHost = 12
	tr.IdleConnTimeout = 60 * time.Second
	tr.ResponseHeaderTimeout = 12 * time.Second
	tr.ForceAttemptHTTP2 = true
	return &Service{
		cli: &http.Client{
			Timeout: 18 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				if !allowedSubtitleHost(req.URL.String()) {
					return fmt.Errorf("blocked redirect to disallowed subtitle host: %s", req.URL.Hostname())
				}
				return nil
			},
			Transport: tr,
		},
		cache: make(map[string]cachedSearch),
	}
}

var (
	reSubCatListLink = regexp.MustCompile(`href="(subs/[^"]+\.html)"[^>]*>([^<]+)</a>`)
	reSubCatSRTLink  = regexp.MustCompile(`href="(/subs/[^"]+\.srt)"`)
	reSubExt         = regexp.MustCompile(`\.([A-Za-z0-9]{2,5})(?:[?#]|$)`)
)

func allowedSubtitleHost(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "subtitlecat.com" ||
		host == "www.subtitlecat.com" ||
		strings.HasSuffix(host, ".geilijiasu.com") ||
		strings.HasSuffix(host, ".xunlei.com") ||
		strings.HasSuffix(host, ".sandai.net")
}

func normalizeExt(rawExt, name, link string) string {
	e := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(rawExt), "."))
	if e != "" {
		return e
	}
	for _, s := range []string{name, link} {
		if m := reSubExt.FindStringSubmatch(s); len(m) == 2 {
			return strings.ToLower(m[1])
		}
	}
	return "srt"
}

func langScore(langs []string, name string) int {
	joined := strings.ToLower(strings.Join(langs, " ") + " " + name)
	switch {
	case strings.Contains(joined, "简体") || strings.Contains(joined, "zh-cn") || strings.Contains(joined, "chs") || strings.Contains(joined, "简中"):
		return 100
	case strings.Contains(joined, "繁体") || strings.Contains(joined, "繁體") || strings.Contains(joined, "zh-tw") || strings.Contains(joined, "cht") || strings.Contains(joined, "繁中"):
		return 90
	case strings.Contains(joined, "中文") || strings.Contains(joined, "中字") || strings.Contains(joined, "双语"):
		return 85
	case strings.Contains(joined, "en") || strings.Contains(joined, "英文"):
		return 40
	default:
		return 20
	}
}

// Search queries Xunlei Oracle and SubtitleCat concurrently, deduplicating and prioritizing Chinese subtitles.
func (s *Service) Search(ctx context.Context, rawCode string, force bool) *SearchResult {
	started := time.Now()
	code := media.NormalizeCode(rawCode)
	if code == "" {
		code = strings.ToUpper(strings.TrimSpace(rawCode))
	}
	if code == "" {
		return &SearchResult{OK: true, Code: "", Items: []Item{}}
	}

	key := strings.ToLower(code)
	if !force {
		s.mu.RLock()
		ent, ok := s.cache[key]
		s.mu.RUnlock()
		if ok && ent.expiresAt.After(time.Now()) {
			cp := make([]Item, len(ent.items))
			copy(cp, ent.items)
			return &SearchResult{OK: true, Code: code, Items: cp, ElapsedMs: time.Since(started).Milliseconds(), Cached: true}
		}
	}

	ch := s.sf.DoChan("sub:"+key, func() (any, error) {
		var (
			wg      sync.WaitGroup
			xlItems []Item
			scItems []Item
			xlOK    bool
			scOK    bool
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			// Detach from first caller ctx to avoid singleflight cascade cancellations.
			cCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			xlItems, xlOK = s.searchXunlei(cCtx, code)
		}()
		go func() {
			defer wg.Done()
			cCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			scItems, scOK = s.searchSubtitleCat(cCtx, code)
		}()
		wg.Wait()

		seen := make(map[string]struct{})
		merged := make([]Item, 0, len(xlItems)+len(scItems))
		for _, it := range append(xlItems, scItems...) {
			u := strings.TrimSpace(it.URL)
			if u == "" {
				continue
			}
			if _, dup := seen[u]; dup {
				continue
			}
			seen[u] = struct{}{}
			it.Score = langScore(it.Languages, it.Name)
			if it.Source == "xunlei" {
				it.Score += 5 // slightly prefer native direct human-uploaded SRT/ASS
			}
			merged = append(merged, it)
		}
		sort.SliceStable(merged, func(i, j int) bool {
			if merged[i].Score != merged[j].Score {
				return merged[i].Score > merged[j].Score
			}
			return merged[i].Name < merged[j].Name
		})
		if len(merged) > 30 {
			merged = merged[:30]
		}

		// Only cache empty results when at least one upstream succeeded (avoid 15m negative cache on transient outage).
		if len(merged) > 0 || xlOK || scOK {
			s.mu.Lock()
			if len(s.cache) >= 500 {
				now := time.Now()
				for k, ent := range s.cache {
					if !ent.expiresAt.After(now) {
						delete(s.cache, k)
					}
				}
				if len(s.cache) >= 500 {
					evict := len(s.cache) - 500 + 50
					for k := range s.cache {
						delete(s.cache, k)
						evict--
						if evict <= 0 {
							break
						}
					}
				}
			}
			s.cache[key] = cachedSearch{items: merged, expiresAt: time.Now().Add(searchCacheTTL)}
			s.mu.Unlock()
		}
		return merged, nil
	})

	var items []Item
	select {
	case <-ctx.Done():
		items = []Item{}
	case res := <-ch:
		items, _ = res.Val.([]Item)
	}
	if items == nil {
		items = []Item{}
	}
	return &SearchResult{
		OK:        true,
		Code:      code,
		Items:     items,
		ElapsedMs: time.Since(started).Milliseconds(),
		Cached:    false,
	}
}

func (s *Service) searchXunlei(ctx context.Context, code string) ([]Item, bool) {
	endpoint := "https://api-shoulei-ssl.xunlei.com/oracle/subtitle?name=" + url.QueryEscape(code)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "application/json")
	resp, err := s.cli.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var payload struct {
		Code int `json:"code"`
		Data []struct {
			GCID       string   `json:"gcid"`
			URL        string   `json:"url"`
			Ext        string   `json:"ext"`
			Name       string   `json:"name"`
			SimpleName string   `json:"simple_name"`
			Languages  []string `json:"languages"`
			ExtraName  string   `json:"extra_name"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1*1024*1024)).Decode(&payload); err != nil {
		return nil, false
	}
	out := make([]Item, 0, len(payload.Data))
	for i, row := range payload.Data {
		u := strings.TrimSpace(row.URL)
		if u == "" || !allowedSubtitleHost(u) {
			continue
		}
		ext := normalizeExt(row.Ext, row.Name, u)
		if ext != "srt" && ext != "ass" && ext != "ssa" && ext != "vtt" {
			continue
		}
		name := strings.TrimSpace(row.Name)
		if name == "" {
			name = strings.TrimSpace(row.SimpleName)
		}
		if name == "" {
			name = fmt.Sprintf("%s.%s", code, ext)
		}
		langs := row.Languages
		if len(langs) == 0 {
			langs = []string{"中文"}
		}
		out = append(out, Item{
			ID:        fmt.Sprintf("xl_%d_%s", i, row.GCID),
			Name:      name,
			Ext:       ext,
			URL:       u,
			Source:    "xunlei",
			SourceLbl: "迅雷字幕",
			Languages: langs,
			Extra:     strings.TrimSpace(row.ExtraName),
		})
	}
	return out, true
}

func (s *Service) searchSubtitleCat(ctx context.Context, code string) ([]Item, bool) {
	base := "https://www.subtitlecat.com"
	searchURL := base + "/index.php?search=" + url.QueryEscape(code)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("User-Agent", browserUA)
	resp, err := s.cli.Do(req)
	if err != nil {
		return nil, false
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024))
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil, false
	}

	codeCompact := strings.ReplaceAll(strings.ToUpper(code), "-", "")
	type pageCand struct {
		href  string
		title string
	}
	var cands []pageCand
	seenHref := make(map[string]struct{})
	for _, m := range reSubCatListLink.FindAllStringSubmatch(string(bodyBytes), -1) {
		href := strings.TrimSpace(m[1])
		title := strings.TrimSpace(m[2])
		if _, dup := seenHref[href]; dup {
			continue
		}
		compactTitle := strings.ReplaceAll(strings.ReplaceAll(strings.ToUpper(title), "-", ""), " ", "")
		if !strings.Contains(compactTitle, codeCompact) {
			continue
		}
		seenHref[href] = struct{}{}
		cands = append(cands, pageCand{href: href, title: title})
		if len(cands) >= 3 {
			break
		}
	}
	if len(cands) == 0 {
		return nil, true
	}

	var mu sync.Mutex
	var out []Item
	var wg sync.WaitGroup
	for idx, c := range cands {
		idx, c := idx, c
		wg.Add(1)
		go func() {
			defer wg.Done()
			dURL := base + "/" + strings.TrimLeft(c.href, "/")
			dReq, err := http.NewRequestWithContext(ctx, http.MethodGet, dURL, nil)
			if err != nil {
				return
			}
			dReq.Header.Set("User-Agent", browserUA)
			dResp, err := s.cli.Do(dReq)
			if err != nil {
				return
			}
			dBody, err := io.ReadAll(io.LimitReader(dResp.Body, 1*1024*1024))
			dResp.Body.Close()
			if err != nil || dResp.StatusCode != http.StatusOK {
				return
			}
			links := reSubCatSRTLink.FindAllStringSubmatch(string(dBody), -1)
			var picked []Item
			for _, lm := range links {
				rel := strings.TrimSpace(lm[1])
				low := strings.ToLower(rel)
				var lang string
				switch {
				case strings.HasSuffix(low, "-zh-cn.srt"):
					lang = "简体"
				case strings.HasSuffix(low, "-zh-tw.srt"):
					lang = "繁体"
				case strings.HasSuffix(low, "-orig.srt"):
					lang = "原版"
				default:
					continue
				}
				fullURL := base + rel
				picked = append(picked, Item{
					ID:        fmt.Sprintf("sc_%d_%s", idx, lang),
					Name:      fmt.Sprintf("%s [%s].srt", c.title, lang),
					Ext:       "srt",
					URL:       fullURL,
					Source:    "subtitlecat",
					SourceLbl: "SubtitleCat",
					Languages: []string{lang},
				})
			}
			if len(picked) > 0 {
				mu.Lock()
				out = append(out, picked...)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out, true
}

// FetchContent downloads a subtitle file from an allow-listed host (SSRF-safe).
func (s *Service) FetchContent(ctx context.Context, rawURL string) ([]byte, string, error) {
	cleanURL := strings.TrimSpace(rawURL)
	if !allowedSubtitleHost(cleanURL) {
		return nil, "", errors.New("不支持的字幕来源域名")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cleanURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", browserUA)
	resp, err := s.cli.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("下载字幕失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("下载字幕返回 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSubBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 {
		return nil, "", errors.New("字幕文件内容为空")
	}
	if len(data) > maxSubBytes {
		return nil, "", errors.New("字幕文件超过 8MB 限制")
	}
	ext := normalizeExt("", "", cleanURL)
	return data, ext, nil
}

// DecodeTextPreview converts UTF-8 / UTF-16 subtitle bytes into a clean preview string (first maxLines lines).
func DecodeTextPreview(data []byte, maxLines int) string {
	if len(data) == 0 {
		return ""
	}
	var text string
	switch {
	case len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE:
		text = decodeUTF16(data[2:], true)
	case len(data) >= 2 && data[0] == 0xFE && data[1] == 0xFF:
		text = decodeUTF16(data[2:], false)
	default:
		clean := bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
		if utf8.Valid(clean) {
			text = string(clean)
		} else {
			text = string(bytes.ToValidUTF8(clean, []byte("?")))
		}
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if maxLines <= 0 {
		return text
	}
	lines := strings.Split(text, "\n")
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	return strings.Join(lines, "\n")
}

func decodeUTF16(b []byte, littleEndian bool) string {
	n := len(b) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		if littleEndian {
			u16[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
		} else {
			u16[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
		}
	}
	return string(utf16.Decode(u16))
}
