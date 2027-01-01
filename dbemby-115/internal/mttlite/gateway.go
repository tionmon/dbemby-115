package mttlite

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// providerPriority ranks providers with native HD covers, multi-stills, and trailers higher.
var providerPriority = map[string]int{
	"FANZA":     1,
	"MGS":       2,
	"FC2":       3,
	"SOD":       4,
	"PRESTIGE":  5,
	"JAV321":    6,
	"JAVBUS":    7,
	"JAVDB":     8,
	"DUGA":      9,
	"CARIBBEAN": 10,
	"1PONDO":    11,
	"HEYZO":     12,
}

type gatewayHandler struct {
	mod *Module
	mux *http.ServeMux

	trSeenMu sync.RWMutex
	trSeen   map[string]time.Time // bounded set of outputs recently translated by handleMovieInfo (prevents double-translation)
}

func newGatewayHandler(mod *Module) *gatewayHandler {
	g := &gatewayHandler{
		mod:    mod,
		mux:    http.NewServeMux(),
		trSeen: make(map[string]time.Time),
	}
	g.registerRoutes()
	return g
}

func (g *gatewayHandler) rememberTranslated(text string) {
	k := strings.TrimSpace(text)
	if k == "" {
		return
	}
	now := time.Now()
	g.trSeenMu.Lock()
	defer g.trSeenMu.Unlock()
	if len(g.trSeen) >= 1024 {
		for oldK, exp := range g.trSeen {
			if now.After(exp) {
				delete(g.trSeen, oldK)
			}
		}
		if len(g.trSeen) >= 1024 {
			g.trSeen = make(map[string]time.Time)
		}
	}
	g.trSeen[k] = now.Add(30 * time.Minute)
}

func (g *gatewayHandler) wasRecentlyTranslated(text string) bool {
	k := strings.TrimSpace(text)
	if k == "" {
		return false
	}
	g.trSeenMu.RLock()
	exp, ok := g.trSeen[k]
	g.trSeenMu.RUnlock()
	return ok && time.Now().Before(exp)
}

func (g *gatewayHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Normalize empty path (produced by http.StripPrefix("/mtt", ...) on "/mtt")
	// to "/" so ServeMux does not emit a broken 301 redirect to root "/".
	if r.URL.Path == "" {
		r2 := r.Clone(r.Context())
		u2 := *r.URL
		u2.Path = "/"
		r2.URL = &u2
		r = r2
	}
	g.mux.ServeHTTP(w, r)
}

func (g *gatewayHandler) registerRoutes() {
	mux := g.mux
	gwAuth := g.mod.auth.RequireGatewayAuth

	mux.HandleFunc("GET /healthz", g.handleHealthz)

	// Trailers (Stream accepts Auth OR HMAC sig; Segment strictly requires HMAC sig)
	mux.HandleFunc("GET /api/v1/trailers/stream/{number}", g.handleTrailerStream)
	mux.HandleFunc("HEAD /api/v1/trailers/stream/{number}", g.handleTrailerStream)
	mux.HandleFunc("GET /api/v1/trailers/segment", g.handleTrailerSegment)

	// Emby/Jellyfin incoming webhook (strict auth only)
	mux.HandleFunc("POST /api/v1/webhooks/mediaserver", g.mod.auth.RequireAuth(g.handleMediaServerWebhook))

	// MetaTube-compatible gateway endpoints (both /v1/* and /gateway/v1/*)
	mux.HandleFunc("GET /v1/providers", gwAuth(g.handleProviders))
	mux.HandleFunc("GET /v1/movies/search", gwAuth(g.handleMovieSearch))
	mux.HandleFunc("GET /v1/movies/{provider}/{id}", gwAuth(g.handleMovieInfo))
	mux.HandleFunc("GET /v1/actors/search", gwAuth(g.handleActorSearch))
	mux.HandleFunc("GET /v1/actors/{provider}/{id}", gwAuth(g.handleActorInfo))
	mux.HandleFunc("GET /v1/images/{kind}/{provider}/{id}", g.handleImage)
	mux.HandleFunc("GET /v1/translate", gwAuth(g.handleTranslate))

	mux.HandleFunc("GET /gateway", g.handleGatewayRoot)
	mux.HandleFunc("GET /gateway/", g.handleGatewayRoot)
	mux.HandleFunc("GET /gateway/v1/providers", gwAuth(g.handleProviders))
	mux.HandleFunc("GET /gateway/v1/movies/search", gwAuth(g.handleMovieSearch))
	mux.HandleFunc("GET /gateway/v1/movies/{provider}/{id}", gwAuth(g.handleMovieInfo))
	mux.HandleFunc("GET /gateway/v1/actors/search", gwAuth(g.handleActorSearch))
	mux.HandleFunc("GET /gateway/v1/actors/{provider}/{id}", gwAuth(g.handleActorInfo))
	mux.HandleFunc("GET /gateway/v1/images/{kind}/{provider}/{id}", g.handleImage)
	mux.HandleFunc("GET /gateway/v1/translate", gwAuth(g.handleTranslate))

	// Strict port isolation: root serves redirect or JSON status ONLY;
	// any unknown or admin path returns 404 JSON.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if g.tryHandleRootRedirect(w, r) {
			return
		}
		if r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			g.handleGatewayRoot(w, r)
			return
		}
		writeError(w, http.StatusNotFound, "not found (mtt-lite gateway does not serve admin routes)")
	})
}

func (g *gatewayHandler) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"app":     "mtt",
		"edition": "lite",
		"version": AppVersion,
	})
}

func (g *gatewayHandler) handleGatewayRoot(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"data": map[string]any{
			"app":     "metatube",
			"edition": "lite",
			"version": fmt.Sprintf("mtt-lite-%s", AppVersion),
		},
	})
}

func (g *gatewayHandler) tryHandleRootRedirect(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/" || r.Method != http.MethodGet {
		return false
	}
	redir := strings.TrimSpace(r.URL.Query().Get("redirect"))
	if redir == "" {
		return false
	}
	if ok, _ := g.mod.auth.IsAuthenticated(r); !ok && !isPrivateLANRequest(r) {
		writeGatewayError(w, http.StatusUnauthorized, "Unauthorized")
		return true
	}
	parts := strings.SplitN(redir, ":", 2)
	if len(parts) != 2 {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if info, err := g.mod.mt.GetMovieInfo(ctx, parts[0], parts[1], true); err == nil && info.Homepage != "" {
		if u, uErr := url.Parse(strings.TrimSpace(info.Homepage)); uErr == nil &&
			(strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")) &&
			strings.TrimSpace(u.Hostname()) != "" {
			http.Redirect(w, r, u.String(), http.StatusFound)
			return true
		}
	}
	return false
}

func (g *gatewayHandler) handleProviders(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	provs, err := g.mod.mt.Providers(ctx)
	if err != nil {
		writeGatewayError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": provs})
}

func (g *gatewayHandler) handleMovieSearch(w http.ResponseWriter, r *http.Request) {
	rawQ := strings.TrimSpace(r.URL.Query().Get("q"))
	provider := strings.TrimSpace(r.URL.Query().Get("provider"))
	fallback := r.URL.Query().Get("fallback") != "false"
	if rawQ == "" {
		writeGatewayError(w, http.StatusBadRequest, "q parameter is required")
		return
	}

	rt := g.mod.Settings()
	parsed := ParsePath(rawQ+".mp4", CleanerConfig{
		Words:   rt.CleanerWords,
		Regexes: rt.CleanerRegexes,
	})

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	var results []MovieSearchResult
	var err error

	var disabled []string
	if provider == "" {
		disabled = rt.DisabledProviders
	}
	if parsed.Number != "" {
		results, err = g.mod.mt.SearchMovieWithFallbackFiltered(ctx, parsed, "", "", provider, disabled)
		if err != nil || len(results) == 0 {
			cleanQ := parsed.CleanedName
			if cleanQ == "" {
				cleanQ = rawQ
			}
			results, err = g.mod.mt.SearchMovies(ctx, cleanQ, provider, fallback)
		}
	} else {
		cleanQ := parsed.CleanedName
		if cleanQ == "" {
			cleanQ = rawQ
		}
		results, err = g.mod.mt.SearchMovies(ctx, cleanQ, provider, fallback)
	}

	if err != nil || len(results) == 0 {
		msg := "not found"
		if err != nil {
			msg = err.Error()
		}
		writeGatewayError(w, http.StatusNotFound, msg)
		return
	}

	if provider == "" {
		results = FilterAndSortSearchHits(results, rt)
	}
	if len(results) == 0 {
		writeGatewayError(w, http.StatusNotFound, "all matching providers disabled")
		return
	}

	g.mod.store.AddEventLog("gateway", "info",
		fmt.Sprintf("search q=%q -> parsed=%q hits=%d top=%s:%s",
			rawQ, parsed.Number, len(results), results[0].Provider, results[0].ID),
		nil)

	writeJSON(w, http.StatusOK, map[string]any{"data": results})
}

func (g *gatewayHandler) handleMovieInfo(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimSpace(r.PathValue("provider"))
	id := strings.TrimSpace(r.PathValue("id"))
	lazy := r.URL.Query().Get("lazy") != "false"
	if provider == "" || id == "" {
		writeGatewayError(w, http.StatusBadRequest, "provider and id are required")
		return
	}

	rt := g.mod.Settings()
	infoTimeout := 45 * time.Second
	if rt.TranslateEnabled {
		if need := clampTranslateTimeout(rt.TranslateTimeoutSec) + 5*time.Second; need > infoTimeout {
			infoTimeout = need
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), infoTimeout)
	defer cancel()

	rawInfo, err := g.mod.mt.GetMovieInfo(ctx, provider, id, lazy)
	if err != nil {
		writeGatewayError(w, http.StatusNotFound, err.Error())
		return
	}

	info := *rawInfo
	info.Actors = append([]string{}, rawInfo.Actors...)
	info.Genres = append([]string{}, rawInfo.Genres...)
	info.PreviewImages = append([]string{}, rawInfo.PreviewImages...)

	canonicalNum := strings.ToUpper(strings.TrimSpace(info.Number))

	// 1. Metadata sanitization + Actor & Genre substitution tables
	// Run CleanTitle against raw cleaned actors BEFORE ActorSubstitutions so
	// trailing original actor names are stripped cleanly without duplicates.
	rawActors := CleanActors(info.Actors)
	info.Director = CleanDirector(info.Director)
	info.Title = CleanTitle(info.Title, canonicalNum, rawActors)
	info.Actors = applySubstitutions(rawActors, rt.ActorSubstitutions)
	info.Summary = CleanSummary(info.Summary)
	if len(rt.GenreSubstitutions) > 0 {
		info.Genres = applySubstitutions(info.Genres, rt.GenreSubstitutions)
	}

	// 2. Clean placeholder cover URLs & prefer HD cover
	if IsPlaceholderImageURL(info.BigCoverURL) {
		info.BigCoverURL = ""
	}
	if IsPlaceholderImageURL(info.CoverURL) {
		info.CoverURL = info.BigCoverURL
	}
	if info.BigCoverURL == "" && info.CoverURL != "" {
		info.BigCoverURL = info.CoverURL
	}
	var validStills []string
	for _, u := range info.PreviewImages {
		if !IsPlaceholderImageURL(u) {
			validStills = append(validStills, u)
		}
	}
	info.PreviewImages = validStills

	// 3, 4 & 5. Parallel cross-source HD stills backfill + dynamic HMAC trailer injection + Gateway auto-translation
	var wg sync.WaitGroup
	var extraStills []string
	var signedTrailer string
	var translatedTitle, translatedSummary string

	if canonicalNum != "" {
		needStills := len(info.PreviewImages) == 0
		if needStills {
			wg.Add(1)
			go func() {
				defer wg.Done()
				parsed := ParsePath(canonicalNum+".mp4", CleanerConfig{
					Words:   rt.CleanerWords,
					Regexes: rt.CleanerRegexes,
				})
				hits, hErr := g.mod.mt.SearchMovieWithFallbackFiltered(ctx, parsed, canonicalNum, "", "", rt.DisabledProviders)
				if hErr != nil {
					return
				}
				hits = FilterAndSortSearchHits(hits, rt)
				for _, hit := range hits {
					if strings.EqualFold(hit.Provider, info.Provider) && hit.ID == info.ID {
						continue
					}
					if alt, aErr := g.mod.mt.GetMovieInfo(ctx, hit.Provider, hit.ID, true); aErr == nil && len(alt.PreviewImages) > 0 {
						for _, u := range alt.PreviewImages {
							if !IsPlaceholderImageURL(u) {
								extraStills = append(extraStills, u)
							}
						}
						if len(extraStills) > 0 {
							return
						}
					}
				}
			}()
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			if cands, tErr := g.mod.trailers.Resolve(ctx, canonicalNum, info.Provider, info.ID, nil); tErr == nil && len(cands) > 0 {
				best := cands[0]
				signedTrailer = g.mod.trailers.BuildDynamicSTRMURL(rt.PublicBaseURL, canonicalNum, best.Provider, best.ID)
			}
		}()
	}

	if rt.TranslateEnabled {
		toLang := rt.TranslateTargetLang
		if toLang == "" {
			toLang = "zh-CN"
		}
		if rt.TranslateTitle && strings.TrimSpace(info.Title) != "" {
			origTitle := info.Title
			wg.Add(1)
			go func() {
				defer wg.Done()
				if tr, _, tErr := g.mod.mt.Translate(ctx, origTitle, "auto", toLang, rt, false); tErr == nil && strings.TrimSpace(tr) != "" {
					translatedTitle = strings.TrimSpace(tr)
				}
			}()
		}
		if rt.TranslateSummary && strings.TrimSpace(info.Summary) != "" {
			origSummary := info.Summary
			wg.Add(1)
			go func() {
				defer wg.Done()
				if tr, _, tErr := g.mod.mt.Translate(ctx, origSummary, "auto", toLang, rt, false); tErr == nil && strings.TrimSpace(tr) != "" {
					translatedSummary = strings.TrimSpace(tr)
				}
			}()
		}
	}

	wg.Wait()

	if len(extraStills) > 0 {
		info.PreviewImages = append(info.PreviewImages, extraStills...)
	}
	if signedTrailer != "" {
		info.PreviewVideoURL = signedTrailer
		info.PreviewVideoHLSURL = ""
	}
	if translatedTitle != "" {
		info.Title = translatedTitle
		g.rememberTranslated(translatedTitle)
	}
	if translatedSummary != "" {
		info.Summary = translatedSummary
		g.rememberTranslated(translatedSummary)
	}

	// 6. Optional Web-side Title Template rendering (runs after translation so {title} is translated)
	if strings.TrimSpace(rt.TitleTemplate) != "" {
		rendered := RenderTitleTemplate(rt.TitleTemplate, &info)
		if rendered != "" {
			info.Title = rendered
			if translatedTitle != "" {
				g.rememberTranslated(rendered)
			}
		}
	}

	g.mod.store.AddEventLog("gateway", "info",
		fmt.Sprintf("movie %s:%s (%s) enriched: stills=%d trailer=%v",
			info.Provider, info.ID, canonicalNum, len(info.PreviewImages), info.PreviewVideoURL != ""),
		nil)

	writeJSON(w, http.StatusOK, map[string]any{"data": info})
}

func (g *gatewayHandler) handleActorSearch(w http.ResponseWriter, r *http.Request) {
	q := cleanInvisibleText(r.URL.Query().Get("q"))
	if q == "" {
		writeGatewayError(w, http.StatusBadRequest, "q is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	hits, err := g.mod.mt.SearchActors(ctx, q)
	if err != nil || len(hits) == 0 {
		writeGatewayError(w, http.StatusNotFound, "actor not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": hits})
}

func (g *gatewayHandler) handleActorInfo(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimSpace(r.PathValue("provider"))
	id := strings.TrimSpace(r.PathValue("id"))
	lazy := r.URL.Query().Get("lazy") != "false"
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	info, err := g.mod.mt.GetActorInfo(ctx, provider, id, lazy)
	if err != nil {
		writeGatewayError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": info})
}

func (g *gatewayHandler) handleImage(w http.ResponseWriter, r *http.Request) {
	kind := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
	provider := strings.TrimSpace(r.PathValue("provider"))
	id := strings.TrimSpace(r.PathValue("id"))

	srcQ := r.URL.Query()
	signedOK := g.mod.verifyImageSig(kind, provider, id, srcQ.Get("exp"), srcQ.Get("sig"))
	authed, _ := g.mod.auth.IsAuthenticated(r)
	lanOK := isPrivateLANRequest(r)
	if !signedOK && !authed && !lanOK {
		writeGatewayError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	switch kind {
	case "primary", "backdrop", "thumb":
	default:
		writeGatewayError(w, http.StatusBadRequest, "invalid image kind")
		return
	}
	if provider == "" || id == "" {
		writeGatewayError(w, http.StatusBadRequest, "provider and id are required")
		return
	}

	// Validate and normalize allowlisted image transform params so arbitrary
	// strings or extreme floats cannot bust/flood the disk image cache.
	q := url.Values{}
	if v := strings.TrimSpace(srcQ.Get("ratio")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && (f == -1 || (f >= 0.1 && f <= 4.0)) {
			if f == -1 {
				q.Set("ratio", "-1")
			} else {
				q.Set("ratio", strconv.FormatFloat(float64(int(f*100+0.5))/100.0, 'f', -1, 64))
			}
		}
	}
	if v := strings.TrimSpace(srcQ.Get("pos")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f <= 1 {
			q.Set("pos", strconv.FormatFloat(float64(int(f*100+0.5))/100.0, 'f', -1, 64))
		}
	}
	if v := strings.ToLower(strings.TrimSpace(srcQ.Get("auto"))); v == "true" || v == "false" || v == "1" || v == "0" {
		if v == "1" {
			v = "true"
		} else if v == "0" {
			v = "false"
		}
		q.Set("auto", v)
	}
	if v := strings.TrimSpace(srcQ.Get("quality")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 10 && n <= 100 {
			q.Set("quality", strconv.Itoa(n))
		}
	}
	if v := strings.ToLower(strings.TrimSpace(srcQ.Get("fallback"))); v == "true" || v == "false" || v == "1" || v == "0" {
		if v == "1" {
			v = "true"
		} else if v == "0" {
			v = "false"
		}
		q.Set("fallback", v)
	}

	rt := g.mod.Settings()
	if rt.ImageOverrideEnabled {
		if kind == "primary" {
			if rt.ImagePrimaryRatio > 0 {
				q.Set("ratio", strconv.FormatFloat(rt.ImagePrimaryRatio, 'f', -1, 64))
			} else {
				q.Set("ratio", "-1")
			}
			if rt.ImagePrimaryPos >= 0 {
				q.Set("pos", strconv.FormatFloat(rt.ImagePrimaryPos, 'f', -1, 64))
			} else {
				q.Del("pos")
			}
			if rt.ImageAutoCrop {
				q.Set("auto", "true")
			} else {
				q.Set("auto", "false")
			}
			if b := strings.TrimSpace(rt.ImageBadgeURL); b != "" {
				q.Set("badge", b)
			} else {
				q.Del("badge")
			}
		}
		if rt.ImageQuality >= 50 && rt.ImageQuality <= 100 {
			q.Set("quality", strconv.Itoa(rt.ImageQuality))
		}
	}

	clone := r.Clone(r.Context())
	clone.URL = &url.URL{
		Path:     fmt.Sprintf("/v1/images/%s/%s/%s", url.PathEscape(kind), url.PathEscape(provider), url.PathEscape(id)),
		RawQuery: q.Encode(),
	}
	g.mod.mt.ProxyHandler("")(w, clone)
}

func (g *gatewayHandler) handleTranslate(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	rawFrom := strings.TrimSpace(r.URL.Query().Get("from"))
	from := rawFrom
	to := strings.TrimSpace(r.URL.Query().Get("to"))
	reqEngine := strings.TrimSpace(r.URL.Query().Get("engine"))

	if strings.TrimSpace(q) == "" {
		writeGatewayError(w, http.StatusBadRequest, "q is required")
		return
	}
	// Require explicit auth on cross-origin browser requests or explicit paid ?engine= overrides
	// to prevent drive-by browser CSRF or unauthenticated paid API quota burn while keeping LAN
	// Emby MetaTube plugin calls (?engine=googlefree) seamless.
	authed, _ := g.mod.auth.IsAuthenticated(r)
	if !authed {
		isPaidReqEngine := false
		switch strings.ToLower(reqEngine) {
		case "openai", "deepl", "google", "baidu":
			isPaidReqEngine = true
		}
		if strings.TrimSpace(r.Header.Get("Origin")) != "" ||
			strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") ||
			isPaidReqEngine {
			writeGatewayError(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
	}
	isAutoFrom := rawFrom == "" || strings.EqualFold(rawFrom, "auto")
	if from == "" {
		from = "auto"
	}
	rt := g.mod.Settings()
	if to == "" {
		to = rt.TranslateTargetLang
		if to == "" {
			to = "zh-CN"
		}
	}

	// Anti-double-translation guard: only skip re-translation when text was actually
	// translated by MTT (in recent memory or persisted in SQLite translation_cache)
	// and caller did not explicitly specify a source language.
	if rt.TranslateEnabled {
		if isAutoFrom && (g.wasRecentlyTranslated(q) || g.mod.store.HasTranslatedText(to, q)) {
			w.Header().Set("X-MTT-Translate-Engine", "passthrough-already-translated")
			writeJSON(w, http.StatusOK, map[string]any{
				"data": map[string]any{
					"from":            from,
					"to":              to,
					"translated_text": q,
				},
			})
			return
		}
	} else if reqEngine != "" {
		rt.TranslatePrimaryEngine = reqEngine
	}

	ctx, cancel := context.WithTimeout(r.Context(), clampTranslateTimeout(rt.TranslateTimeoutSec))
	defer cancel()

	translated, usedEngine, err := g.mod.mt.Translate(ctx, q, from, to, rt, false)
	if err != nil {
		writeGatewayError(w, http.StatusBadGateway, SanitizeDiagnosticText(err.Error(), rt, g.mod.extraRedactSecrets...))
		return
	}
	w.Header().Set("X-MTT-Translate-Engine", usedEngine)
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"from":            from,
			"to":              to,
			"translated_text": translated,
		},
	})
}

func (g *gatewayHandler) handleTrailerStream(w http.ResponseWriter, r *http.Request) {
	num := strings.TrimSpace(r.PathValue("number"))
	prov := strings.TrimSpace(r.URL.Query().Get("provider"))
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	mode := strings.TrimSpace(r.URL.Query().Get("mode"))
	expStr := strings.TrimSpace(r.URL.Query().Get("exp"))
	sig := strings.TrimSpace(r.URL.Query().Get("sig"))

	authed, _ := g.mod.auth.IsAuthenticated(r)
	sigOK, signedProxy := g.mod.trailers.VerifyStreamRequest(num, prov, id, mode, expStr, sig)
	if !authed && !sigOK {
		http.Error(w, "invalid trailer signature", http.StatusForbidden)
		return
	}
	g.mod.trailers.serveStreamWithAuth(w, r, num, g.mod.Settings().PublicBaseURL, authed || signedProxy)
}

func (g *gatewayHandler) handleTrailerSegment(w http.ResponseWriter, r *http.Request) {
	g.mod.trailers.ServeSegment(w, r, g.mod.Settings().PublicBaseURL)
}

func (g *gatewayHandler) handleMediaServerWebhook(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	var raw []byte
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(4 << 20); err == nil {
			if dataStr := r.FormValue("data"); dataStr != "" {
				raw = []byte(dataStr)
			}
		}
	}
	if len(raw) == 0 {
		raw, _ = io.ReadAll(io.LimitReader(r.Body, 2*1024*1024))
	}
	ev, name := g.mod.ms.HandleWebhook(raw)
	g.mod.store.AddEventLog("mediaserver", "info", fmt.Sprintf("webhook received: event=%s item=%s", ev, name), nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "event": ev, "item": name})
}

// SortSearchHits ranks exact search hits by default metadata/media richness (FANZA > MGS > FC2 > ...).
func SortSearchHits(results []MovieSearchResult) {
	sort.SliceStable(results, func(i, j int) bool {
		pi := providerRank(results[i].Provider)
		pj := providerRank(results[j].Provider)
		if pi != pj {
			return pi < pj
		}
		return results[i].Score > results[j].Score
	})
}

// FilterAndSortSearchHits removes providers listed in rt.DisabledProviders and
// sorts remaining hits by rt.ProviderPriority (falling back to default ranking).
func FilterAndSortSearchHits(results []MovieSearchResult, rt *RuntimeSettings) []MovieSearchResult {
	if len(results) == 0 {
		return results
	}
	disabled := make(map[string]bool)
	var rankMap map[string]int
	if rt != nil {
		for _, p := range rt.DisabledProviders {
			if u := strings.ToUpper(strings.TrimSpace(p)); u != "" {
				disabled[u] = true
			}
		}
		if len(rt.ProviderPriority) > 0 {
			rankMap = make(map[string]int, len(rt.ProviderPriority))
			for i, p := range rt.ProviderPriority {
				if u := strings.ToUpper(strings.TrimSpace(p)); u != "" {
					if _, exists := rankMap[u]; !exists {
						rankMap[u] = i + 1
					}
				}
			}
		}
	}

	filtered := make([]MovieSearchResult, 0, len(results))
	for _, r := range results {
		if disabled[strings.ToUpper(strings.TrimSpace(r.Provider))] {
			continue
		}
		filtered = append(filtered, r)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		var pi, pj int
		if rankMap != nil {
			pi = rankMap[strings.ToUpper(strings.TrimSpace(filtered[i].Provider))]
			if pi == 0 {
				pi = 999
			}
			pj = rankMap[strings.ToUpper(strings.TrimSpace(filtered[j].Provider))]
			if pj == 0 {
				pj = 999
			}
		} else {
			pi = providerRank(filtered[i].Provider)
			pj = providerRank(filtered[j].Provider)
		}
		if pi != pj {
			return pi < pj
		}
		return filtered[i].Score > filtered[j].Score
	})
	return filtered
}

func applySubstitutions(list []string, subs map[string]string) []string {
	if len(list) == 0 {
		return list
	}
	if len(subs) == 0 {
		return list
	}
	seen := make(map[string]bool, len(list))
	out := make([]string, 0, len(list))
	for _, item := range list {
		v := strings.TrimSpace(item)
		if v == "" {
			continue
		}
		if rep, ok := subs[v]; ok {
			v = strings.TrimSpace(rep)
			if v == "" {
				continue
			}
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// RenderTitleTemplate formats a movie title using placeholders:
// {number}, {title}, {actor}, {actors}, {date}, {year}, {maker}, {series}.
func RenderTitleTemplate(tpl string, info *MovieInfo) string {
	tpl = strings.TrimSpace(tpl)
	if tpl == "" || info == nil {
		return ""
	}
	actor := ""
	if len(info.Actors) > 0 {
		actor = strings.TrimSpace(info.Actors[0])
	}
	actorsLimit := len(info.Actors)
	if actorsLimit > 3 {
		actorsLimit = 3
	}
	actors := strings.TrimSpace(strings.Join(info.Actors[:actorsLimit], " "))
	date := strings.TrimSpace(info.ReleaseDate)
	if len(date) >= 10 && strings.Contains(date, "T") {
		date = date[:10]
	}
	year := ""
	if len(date) >= 4 {
		year = date[:4]
	}
	repl := strings.NewReplacer(
		"{number}", strings.TrimSpace(info.Number),
		"{title}", strings.TrimSpace(info.Title),
		"{actor}", actor,
		"{actors}", actors,
		"{date}", date,
		"{year}", year,
		"{maker}", strings.TrimSpace(info.Maker),
		"{series}", strings.TrimSpace(info.Series),
	)
	out := strings.Join(strings.Fields(repl.Replace(tpl)), " ")
	return strings.TrimSpace(out)
}

func providerRank(provider string) int {
	if r, ok := providerPriority[strings.ToUpper(strings.TrimSpace(provider))]; ok {
		return r
	}
	return 99
}

func recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				writeError(w, http.StatusInternalServerError, fmt.Sprintf("internal error: %v", rec))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func writeGatewayError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	})
}
