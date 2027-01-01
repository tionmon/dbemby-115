package server

import (
	"net/http"
	"net/url"
	"strings"
	"sync"

	"dbemby-115/internal/translate"
)

func (s *Server) handleTranslate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text      string `json:"text"`
		Force     bool   `json:"force"`
		WithWords bool   `json:"withWords"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	clean := strings.TrimSpace(body.Text)
	if len([]rune(clean)) > 1200 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "待翻译文本过长（上限 1200 字）"})
		return
	}
	// Fast-path: single-word selection hitting built-in glossary returns accurate Chinese meaning immediately.
	if !body.WithWords && !body.Force {
		if zh, ok := translate.LookupGlossary(clean); ok {
			cfg := s.translator.Config()
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":         true,
				"source":     clean,
				"translated": zh,
				"provider":   "glossary",
				"targetLang": cfg.TargetLang,
				"cached":     true,
				"elapsedMs":  0,
			})
			return
		}
	}
	// Protect paid OpenAI API keys and force-bypass cache refreshes when API token auth is enabled.
	if (body.Force || s.translator.Config().Provider == "openai") && !s.isAuthenticated(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "Unauthorized: invalid or missing API token"})
		return
	}

	var (
		res   *translate.Result
		err   error
		words []translate.WordGloss
	)
	if body.WithWords {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			res, err = s.translator.Translate(r.Context(), clean, nil, body.Force)
		}()
		go func() {
			defer wg.Done()
			words = s.translator.ExtractWords(r.Context(), clean, nil)
		}()
		wg.Wait()
	} else {
		res, err = s.translator.Translate(r.Context(), clean, nil, body.Force)
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	out := map[string]any{
		"ok":         true,
		"source":     res.Source,
		"translated": res.Translated,
		"provider":   res.Provider,
		"targetLang": res.TargetLang,
		"cached":     res.Cached,
		"elapsedMs":  res.ElapsedMs,
	}
	if body.WithWords {
		if words == nil {
			words = []translate.WordGloss{}
		}
		out["words"] = words
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleTranslateBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Texts []string `json:"texts"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	if s.translator.Config().Provider == "openai" && !s.isAuthenticated(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "Unauthorized: invalid or missing API token"})
		return
	}
	if len(body.Texts) > 50 {
		body.Texts = body.Texts[:50]
	}
	for i, txt := range body.Texts {
		if runes := []rune(strings.TrimSpace(txt)); len(runes) > 800 {
			body.Texts[i] = string(runes[:800])
		}
	}
	items, provider, err := s.translator.TranslateBatch(r.Context(), body.Texts, nil)
	if err != nil && len(items) == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"provider": provider,
		"items":    items,
	})
}

func (s *Server) handleTranslateTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Provider      *string `json:"provider"`
		TargetLang    *string `json:"targetLang"`
		OpenAIBaseURL *string `json:"openaiBaseUrl"`
		OpenAIAPIKey  *string `json:"openaiApiKey"`
		OpenAIModel   *string `json:"openaiModel"`
		OpenAIPrompt  *string `json:"openaiPrompt"`
		Text          string  `json:"text"`
	}
	_ = readJSONBody(r, &body)

	cfg := s.translator.Config()
	savedOrigin := ""
	if su, err := url.Parse(strings.TrimSpace(cfg.OpenAIBaseURL)); err == nil && su != nil && su.Scheme != "" && su.Host != "" {
		savedOrigin = strings.ToLower(strings.TrimSpace(su.Scheme)) + "://" + strings.ToLower(strings.TrimSpace(su.Host))
	}
	if body.Provider != nil {
		cfg.Provider = strings.TrimSpace(*body.Provider)
	}
	if body.TargetLang != nil {
		cfg.TargetLang = strings.TrimSpace(*body.TargetLang)
	}
	if body.OpenAIBaseURL != nil {
		newBase := strings.TrimSpace(*body.OpenAIBaseURL)
		if newBase == "" {
			if body.OpenAIAPIKey == nil || strings.TrimSpace(*body.OpenAIAPIKey) == "" {
				cfg.OpenAIAPIKey = ""
			}
		} else {
			nu, err := url.Parse(newBase)
			sch := ""
			if nu != nil {
				sch = strings.ToLower(strings.TrimSpace(nu.Scheme))
			}
			if err != nil || (sch != "http" && sch != "https") || nu.Hostname() == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "OpenAI Base URL 必须为有效的 http:// 或 https:// URL"})
				return
			}
			newOrigin := sch + "://" + strings.ToLower(strings.TrimSpace(nu.Host))
			// Prevent secret exfiltration: changing OpenAI scheme or host without supplying a new API key drops the saved key.
			if newOrigin != savedOrigin && (body.OpenAIAPIKey == nil || strings.TrimSpace(*body.OpenAIAPIKey) == "") {
				cfg.OpenAIAPIKey = ""
			}
		}
		cfg.OpenAIBaseURL = newBase
	}
	if body.OpenAIAPIKey != nil && strings.TrimSpace(*body.OpenAIAPIKey) != "" {
		cfg.OpenAIAPIKey = strings.TrimSpace(*body.OpenAIAPIKey)
	}
	if body.OpenAIModel != nil {
		cfg.OpenAIModel = strings.TrimSpace(*body.OpenAIModel)
	}
	if body.OpenAIPrompt != nil {
		cfg.OpenAIPrompt = strings.TrimSpace(*body.OpenAIPrompt)
	}
	sample := strings.TrimSpace(body.Text)
	if sample == "" {
		sample = "新人！専属デビュー 奇跡の美少女"
	}
	res, err := s.translator.Translate(r.Context(), sample, &cfg, true)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"source":     res.Source,
		"translated": res.Translated,
		"provider":   res.Provider,
		"targetLang": res.TargetLang,
		"elapsedMs":  res.ElapsedMs,
	})
}

func (s *Server) handleTranslateCacheClear(w http.ResponseWriter, r *http.Request) {
	cleared, err := s.translator.ClearCache()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"cleared": cleared,
		"stats":   s.translator.Stats(),
	})
}

var _ = translate.DefaultTargetLang
