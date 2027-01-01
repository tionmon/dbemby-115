package mttlite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RegisterAdminRoutes mounts all Lite admin REST APIs onto mux under prefix
// (for example prefix="/api/mtt" on dbemby-115's management server).
// If wrapAuth is nil, m.auth.RequireAuth is used.
func (m *Module) RegisterAdminRoutes(mux *http.ServeMux, prefix string, wrapAuth func(http.HandlerFunc) http.HandlerFunc) {
	p := normalizeRoutePrefix(prefix)
	if wrapAuth == nil {
		wrapAuth = m.auth.RequireAuth
	}

	mux.HandleFunc("GET "+p+"/health", wrapAuth(m.handleAdminHealth))
	mux.HandleFunc("GET "+p+"/settings", wrapAuth(m.handleGetSettings))
	mux.HandleFunc("PUT "+p+"/settings", wrapAuth(m.handlePutSettings))
	mux.HandleFunc("POST "+p+"/settings/test-metatube", wrapAuth(m.handleTestMetaTube))
	mux.HandleFunc("POST "+p+"/settings/test-mediaserver", wrapAuth(m.handleTestMediaServer))
	mux.HandleFunc("POST "+p+"/settings/test-translate", wrapAuth(m.handleTestTranslate))

	mux.HandleFunc("POST "+p+"/cleaner/test", wrapAuth(m.handleCleanerTest))
	mux.HandleFunc("GET "+p+"/trailers/resolve/{number}", wrapAuth(m.handleTrailerResolve))
	mux.HandleFunc("GET "+p+"/trailers/cooldowns", wrapAuth(m.handleGetCooldowns))
	mux.HandleFunc("DELETE "+p+"/trailers/cooldowns", wrapAuth(m.handleClearCooldowns))

	mux.HandleFunc("POST "+p+"/mediaserver/refresh", wrapAuth(m.handleMediaServerRefresh))
	mux.HandleFunc("POST "+p+"/mediaserver/enrich", wrapAuth(m.handleMediaServerEnrich))
	mux.HandleFunc("POST "+p+"/mediaserver/trailers/generate", wrapAuth(m.handleMediaServerGenerateTrailers))
	mux.HandleFunc("POST "+p+"/mediaserver/actors/backfill", wrapAuth(m.handleActorBackfill))

	mux.HandleFunc("GET "+p+"/cache/domains", wrapAuth(m.handleCacheDomains))
	mux.HandleFunc("DELETE "+p+"/cache/domains/{domain}", wrapAuth(m.handleClearCacheDomain))
	mux.HandleFunc("POST "+p+"/db/backup", wrapAuth(m.handleDBBackup))
	mux.HandleFunc("GET "+p+"/logs", wrapAuth(m.handleListLogs))
	mux.HandleFunc("GET "+p+"/logs/export", wrapAuth(m.handleExportSanitizedLogs))
}

// AdminHandler returns a standalone management HTTP handler exposing /healthz,
// /api/v1/auth/*, /api/v1/meta/health (mtt-lite compatibility alias), and all
// /api/v1/* Lite admin routes.
func (m *Module) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", m.gw.handleHealthz)

	mux.HandleFunc("GET /api/v1/auth/status", m.handleAuthStatus)
	mux.HandleFunc("POST /api/v1/auth/setup", m.handleAuthSetup)
	mux.HandleFunc("POST /api/v1/auth/login", m.handleAuthLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", m.handleAuthLogout)
	mux.HandleFunc("POST /api/v1/auth/rotate-key", m.auth.RequireAuth(m.handleRotateAPIKey))

	// Original mtt-lite :9301 compatibility alias
	mux.HandleFunc("GET /api/v1/meta/health", m.auth.RequireAuth(m.handleAdminHealth))

	m.RegisterAdminRoutes(mux, "/api/v1", m.auth.RequireAuth)

	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	return recoverMiddleware(mux)
}

func normalizeRoutePrefix(prefix string) string {
	p := strings.TrimSpace(prefix)
	p = strings.TrimRight(p, "/")
	if p != "" && !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

// ---------- Standalone Auth Handlers ----------

func (m *Module) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	ok, user := m.auth.IsAuthenticated(r)
	resp := map[string]any{
		"needs_setup":   m.auth.NeedsSetup(),
		"authenticated": ok,
		"username":      user,
		"auth_disabled": m.boot.AuthDisabled,
		"edition":       "lite",
		"version":       AppVersion,
		"gateway_addr":  m.boot.ListenAddr,
		"webui_addr":    m.boot.WebUIListenAddr,
	}
	if ok {
		resp["api_key"] = m.auth.APIKey()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (m *Module) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	apiKey, err := m.auth.Setup(body.Username, body.Password)
	if err != nil {
		if errors.Is(err, ErrStandaloneAuthDisabled) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	m.auth.IssueSessionCookie(w, r, body.Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": body.Username, "api_key": apiKey})
}

func (m *Module) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if m.auth.externalAuth != nil || m.auth.authDisabled {
		writeError(w, http.StatusForbidden, ErrStandaloneAuthDisabled.Error())
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	release, allowed := m.auth.acquireLoginSlot(r)
	if !allowed {
		writeError(w, http.StatusTooManyRequests, "登录尝试过于频繁，请稍后再试")
		return
	}
	defer release()

	if !m.auth.VerifyPassword(body.Username, body.Password) {
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	m.auth.IssueSessionCookie(w, r, body.Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": body.Username, "api_key": m.auth.APIKey()})
}

func (m *Module) handleAuthLogout(w http.ResponseWriter, _ *http.Request) {
	m.auth.ClearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleRotateAPIKey(w http.ResponseWriter, _ *http.Request) {
	key, err := m.auth.RotateAPIKey()
	if err != nil {
		if errors.Is(err, ErrStandaloneAuthDisabled) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_key": key})
}

// ---------- Health & Overview ----------

func (m *Module) handleAdminHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	rt := m.Settings()
	forceRefresh := r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true"

	mtOK := false
	var mtInfo any
	var provs any
	var msSummary *LibrarySummary

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if info, err := m.mt.Health(ctx); err == nil {
			mtOK = true
			mtInfo = info
			if p, pErr := m.mt.Providers(ctx); pErr == nil {
				provs = p
			}
		} else {
			mtInfo = err.Error()
		}
	}()
	go func() {
		defer wg.Done()
		msSummary = m.ms.GetLibrarySummary(ctx, forceRefresh)
	}()
	wg.Wait()

	msOK := msSummary != nil && msSummary.Connected
	var msInfo any = "未配置"
	if msSummary != nil {
		if msSummary.Connected {
			msInfo = map[string]any{
				"ServerName": msSummary.ServerName,
				"Version":    msSummary.Version,
			}
		} else if msSummary.Error != "" {
			msInfo = msSummary.Error
		}
	}

	since24h := time.Now().Add(-24 * time.Hour)
	trCache := m.store.CountTranslationCache()
	writeJSON(w, http.StatusOK, map[string]any{
		"edition":                "lite",
		"version":                AppVersion,
		"gateway_addr":           m.boot.ListenAddr,
		"webui_addr":             m.boot.WebUIListenAddr,
		"public_base_url":        rt.PublicBaseURL,
		"metatube_ok":            mtOK,
		"metatube_info":          mtInfo,
		"providers":              provs,
		"mediaserver_type":       rt.MediaServerType,
		"mediaserver_ok":         msOK,
		"mediaserver_info":       msInfo,
		"mediaserver":            msSummary,
		"translation_cache":      trCache,
		"trailer_cooldowns":      m.trailers.CooldownSnapshot(),
		"gateway_events_24h":     m.store.CountEventLogsSince("gateway", since24h),
		"mediaserver_events_24h": m.store.CountEventLogsSince("mediaserver", since24h),
		"cache_domains":          m.resilience.Stats(trCache),
	})
}

// ---------- Settings ----------

func (m *Module) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, m.Settings().PublicView())
}

func (m *Module) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var patch RuntimeSettingsPatch
	if err := decodeJSON(r, &patch); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := m.UpdateSettingsPatch(&patch)
	if err != nil {
		if errors.Is(err, ErrValidation) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated.PublicView())
}

func (m *Module) handleTestMetaTube(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL      string `json:"url"`
		Token    string `json:"token"`
		ProxyURL string `json:"proxy_url"`
	}
	_ = decodeJSON(r, &body)
	rt := m.Settings()
	targetURL := strings.TrimRight(strings.TrimSpace(body.URL), "/")
	if targetURL == "" {
		targetURL = rt.MetaTubeURL
	}
	if err := validateHTTPURL("url", targetURL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	proxyURL := rt.ProxyURL
	if strings.TrimSpace(body.ProxyURL) != "" {
		proxyURL = resolveProxyURLUpdate(&body.ProxyURL, rt.ProxyURL)
	}
	if err := validateProxyURL(proxyURL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var tok string
	proxyChanged := !sameEndpointHost(rt.ProxyURL, proxyURL, "")
	plainExternalTarget := isPlainExternalHTTPURL(targetURL)
	if !sameEndpointHost(rt.MetaTubeURL, targetURL, "") || (proxyChanged && plainExternalTarget) {
		if isMaskOrEmpty(&body.Token, rt.MetaTubeToken) {
			tok = ""
		} else {
			tok = strings.TrimSpace(body.Token)
		}
	} else {
		if isMaskOrEmpty(&body.Token, rt.MetaTubeToken) {
			tok = rt.MetaTubeToken
		} else {
			tok = strings.TrimSpace(body.Token)
		}
	}

	tmpClient := NewMetaTubeClient(targetURL, tok, proxyURL, nil, NewResilienceManager(""))
	defer tmpClient.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	info, err := tmpClient.Health(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	provs, _ := tmpClient.Providers(ctx)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "info": info, "providers": provs})
}

func (m *Module) handleTestMediaServer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Type   string `json:"media_server_type"`
		URL    string `json:"media_server_url"`
		APIKey string `json:"media_server_api_key"`
	}
	_ = decodeJSON(r, &body)

	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	// If explicit override URL or key supplied, test with a temporary view without mutating saved config.
	if strings.TrimSpace(body.URL) != "" || strings.TrimSpace(body.APIKey) != "" {
		rt := m.Settings()
		if strings.TrimSpace(body.Type) != "" {
			rt.MediaServerType = strings.TrimSpace(body.Type)
		}
		targetURL := rt.MediaServerURL
		if strings.TrimSpace(body.URL) != "" {
			targetURL = strings.TrimRight(strings.TrimSpace(body.URL), "/")
		}
		if err := validateHTTPURL("media_server_url", targetURL); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if !sameEndpointHost(rt.MediaServerURL, targetURL, "") {
			if isMaskOrEmpty(&body.APIKey, rt.MediaServerAPIKey) {
				rt.MediaServerAPIKey = ""
			} else {
				rt.MediaServerAPIKey = strings.TrimSpace(body.APIKey)
			}
		} else if !isMaskOrEmpty(&body.APIKey, rt.MediaServerAPIKey) {
			rt.MediaServerAPIKey = strings.TrimSpace(body.APIKey)
		}
		rt.MediaServerURL = targetURL

		tmpMS := NewMediaServerService(m.mt, func() *RuntimeSettings { return rt }, nil)
		defer tmpMS.Stop()
		info, err := tmpMS.TestConnection(ctx)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "info": info})
		return
	}

	info, err := m.ms.TestConnection(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "info": info})
}

func (m *Module) handleTestTranslate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text                    string  `json:"text"`
		From                    string  `json:"from"`
		To                      string  `json:"to"`
		TranslatePrimaryEngine  *string `json:"translate_primary_engine"`
		TranslateFallbackEngine *string `json:"translate_fallback_engine"`
		TranslateTimeoutSec     *int    `json:"translate_timeout_sec"`
		TranslateOpenAIURL      *string `json:"translate_openai_url"`
		TranslateOpenAIKey      *string `json:"translate_openai_key"`
		TranslateOpenAIModel    *string `json:"translate_openai_model"`
		TranslateOpenAIPrompt   *string `json:"translate_openai_prompt"`
		TranslateDeepLURL       *string `json:"translate_deepl_url"`
		TranslateDeepLKey       *string `json:"translate_deepl_key"`
		TranslateGoogleKey      *string `json:"translate_google_key"`
		TranslateBaiduAppID     *string `json:"translate_baidu_app_id"`
		TranslateBaiduAppKey    *string `json:"translate_baidu_app_key"`
	}
	_ = decodeJSON(r, &body)

	rt := m.Settings()
	patch := &RuntimeSettingsPatch{
		TranslatePrimaryEngine:  body.TranslatePrimaryEngine,
		TranslateFallbackEngine: body.TranslateFallbackEngine,
		TranslateTimeoutSec:     body.TranslateTimeoutSec,
		TranslateOpenAIURL:      body.TranslateOpenAIURL,
		TranslateOpenAIKey:      body.TranslateOpenAIKey,
		TranslateOpenAIModel:    body.TranslateOpenAIModel,
		TranslateOpenAIPrompt:   body.TranslateOpenAIPrompt,
		TranslateDeepLURL:       body.TranslateDeepLURL,
		TranslateDeepLKey:       body.TranslateDeepLKey,
		TranslateGoogleKey:      body.TranslateGoogleKey,
		TranslateBaiduAppID:     body.TranslateBaiduAppID,
		TranslateBaiduAppKey:    body.TranslateBaiduAppKey,
	}
	patch.ApplyTo(rt)
	if err := rt.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Test only the primary engine unless explicitly omitted
	if body.TranslateFallbackEngine == nil {
		rt.TranslateFallbackEngine = ""
	}

	sample := strings.TrimSpace(body.Text)
	if sample == "" {
		sample = "新人デビュー 絶頂セックス"
	}
	from := strings.TrimSpace(body.From)
	if from == "" {
		from = "ja"
	}
	to := strings.TrimSpace(body.To)
	if to == "" {
		to = rt.TranslateTargetLang
	}
	if to == "" {
		to = "zh-CN"
	}

	timeout := clampTranslateTimeout(rt.TranslateTimeoutSec)
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	// Use nil store + ephemeral resilience manager so test translation never pollutes live cache/backoffs.
	tmpClient := NewMetaTubeClient(rt.MetaTubeURL, rt.MetaTubeToken, rt.ProxyURL, nil, NewResilienceManager(""))
	defer tmpClient.Close()
	start := time.Now()
	translated, engine, err := tmpClient.Translate(ctx, sample, from, to, rt, true)
	if err != nil {
		writeError(w, http.StatusBadGateway, SanitizeDiagnosticText(err.Error(), rt, m.getExtraRedactSecrets()...))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"engine":          engine,
		"source_text":     sample,
		"translated_text": translated,
		"elapsed_ms":      time.Since(start).Milliseconds(),
	})
}

// ---------- Tools ----------

func (m *Module) handleCleanerTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Filename       string   `json:"filename"`
		Words          []string `json:"words"`
		Regexes        []string `json:"regexes"`
		LiveSearch     bool     `json:"live_search"`
		ResolveTrailer bool     `json:"resolve_trailer"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rt := m.Settings()
	words := body.Words
	if words == nil {
		words = rt.CleanerWords
	}
	regexes := body.Regexes
	if regexes == nil {
		regexes = rt.CleanerRegexes
	}
	parsed := ParsePath(body.Filename, CleanerConfig{
		Words:   words,
		Regexes: regexes,
	})
	resp := map[string]any{
		"parsed": parsed,
	}
	if body.LiveSearch && parsed.Number != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		hits, err := m.mt.SearchMovieWithFallbackFiltered(ctx, parsed, "", "", "", rt.DisabledProviders)
		if err != nil {
			resp["search_error"] = err.Error()
		} else {
			hits = FilterAndSortSearchHits(hits, rt)
			if len(hits) > 5 {
				hits = hits[:5]
			}
			resp["hits"] = hits
			if body.ResolveTrailer && len(hits) > 0 {
				if cands, tErr := m.trailers.Resolve(ctx, parsed.Number, hits[0].Provider, hits[0].ID, nil); tErr == nil && len(cands) > 0 {
					resp["trailer_candidates"] = cands
					resp["signed_stream_url"] = m.trailers.BuildDynamicSTRMURL(rt.PublicBaseURL, parsed.Number, cands[0].Provider, cands[0].ID)
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (m *Module) handleTrailerResolve(w http.ResponseWriter, r *http.Request) {
	num := strings.TrimSpace(r.PathValue("number"))
	prov := r.URL.Query().Get("provider")
	id := r.URL.Query().Get("id")
	cands, err := m.trailers.Resolve(r.Context(), num, prov, id, nil)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	rt := m.Settings()
	var signedURL string
	if len(cands) > 0 {
		signedURL = m.trailers.BuildDynamicSTRMURL(rt.PublicBaseURL, num, cands[0].Provider, cands[0].ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": cands, "signed_stream_url": signedURL})
}

func (m *Module) handleGetCooldowns(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, m.trailers.CooldownSnapshot())
}

func (m *Module) handleClearCooldowns(w http.ResponseWriter, _ *http.Request) {
	m.trailers.ClearCooldowns()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleMediaServerRefresh(w http.ResponseWriter, r *http.Request) {
	if err := m.ms.RefreshNow(r.Context(), nil); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleMediaServerEnrich(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ItemID    string `json:"item_id"`
		MaxStills int    `json:"max_stills"`
		Limit     int    `json:"limit"`
		Force     bool   `json:"force"`
	}
	_ = decodeJSON(r, &body)
	maxStills := effectiveMaxStills(body.MaxStills, m.Settings())
	if strings.TrimSpace(body.ItemID) != "" {
		uploaded, err := m.ms.EnrichItemStills(r.Context(), strings.TrimSpace(body.ItemID), maxStills, body.Force)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"item_id": body.ItemID, "stills_uploaded": uploaded})
		return
	}
	res, err := m.ms.EnrichLibraryStills(r.Context(), maxStills, body.Limit, body.Force)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (m *Module) handleMediaServerGenerateTrailers(w http.ResponseWriter, r *http.Request) {
	ran, err := m.ms.TriggerGenerateTrailersAndScan(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"triggered": ran})
}

func (m *Module) handleActorBackfill(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	res, err := m.ms.BackfillMissingActorAvatars(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---------- Cache, DB Backup & Logs ----------

func (m *Module) handleCacheDomains(w http.ResponseWriter, _ *http.Request) {
	trCache := m.store.CountTranslationCache()
	writeJSON(w, http.StatusOK, map[string]any{
		"domains":           m.resilience.Stats(trCache),
		"translation_cache": trCache,
		"trailer_cooldowns": m.trailers.CooldownSnapshot(),
	})
}

func (m *Module) handleClearCacheDomain(w http.ResponseWriter, r *http.Request) {
	dom := strings.ToLower(strings.TrimSpace(r.PathValue("domain")))
	var cleared int64
	if dom == "translations" || dom == "translation" || dom == "all" {
		if n, err := m.store.ClearTranslationCache(); err == nil {
			cleared += n
		}
	}
	if dom != "translations" && dom != "translation" {
		cleared += m.resilience.ClearDomain(dom)
	}
	if dom == "trailers" || dom == "all" {
		m.trailers.ClearCooldowns()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "domain": dom, "cleared": cleared})
}

func (m *Module) handleDBBackup(w http.ResponseWriter, r *http.Request) {
	if !m.store.OwnsDB() {
		writeError(w, http.StatusBadRequest, "共享数据库模式下不支持独立备份 mtt.db")
		return
	}
	rt := m.Settings()
	p, err := m.store.BackupNowContext(r.Context(), "manual", rt.BackupRetentionCount)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var sz int64
	if fi, err := os.Stat(p); err == nil {
		sz = fi.Size()
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": filepath.Base(p), "size_bytes": sz})
}

func (m *Module) handleListLogs(w http.ResponseWriter, r *http.Request) {
	mod := r.URL.Query().Get("module")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	logs, err := m.store.ListEventLogs(mod, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if logs == nil {
		logs = []EventLog{}
	}
	writeJSON(w, http.StatusOK, logs)
}

func (m *Module) handleExportSanitizedLogs(w http.ResponseWriter, r *http.Request) {
	mod := r.URL.Query().Get("module")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	logs, err := m.store.ListEventLogs(mod, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# mtt-lite Diagnostic Export (version=%s, exported=%s)\n", AppVersion, time.Now().Format(time.RFC3339)))
	sb.WriteString("# Secrets, API keys, tokens, passwords, IPs, and private hosts have been redacted.\n\n")
	for _, l := range logs {
		sb.WriteString(fmt.Sprintf("%s [%s] [%s] %s %s\n",
			l.CreatedAt.Format(time.RFC3339), strings.ToUpper(l.Level), l.Module, l.Message, l.MetaJSON))
	}
	dynSecrets := m.getExtraRedactSecrets()
	extraSecrets := make([]string, 0, len(dynSecrets)+2)
	extraSecrets = append(extraSecrets, m.auth.APIKey(), m.boot.HMACSecret)
	extraSecrets = append(extraSecrets, dynSecrets...)
	sanitized := SanitizeDiagnosticText(sb.String(), m.Settings(), extraSecrets...)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="mtt-lite-logs-%s.txt"`, time.Now().Format("20060102-150405")))
	_, _ = w.Write([]byte(sanitized))
}

func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("empty request body")
	}
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(dst)
}
