package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"dbemby-115/internal/media"
	"dbemby-115/internal/trailer"
)

func isDirectPlayableTrailerHost(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return host == "dmm.co.jp" || strings.HasSuffix(host, ".dmm.co.jp") ||
		host == "dmm.com" || strings.HasSuffix(host, ".dmm.com")
}

func (s *Server) handleTrailerResolve(w http.ResponseWriter, r *http.Request) {
	rawCode := strings.TrimSpace(r.URL.Query().Get("code"))
	if rawCode == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing code"})
		return
	}
	forceRefresh := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
	base := s.baseURL(r)
	started := time.Now()
	res, err := s.trailer.Resolve(r.Context(), rawCode, base, forceRefresh)
	if err != nil {
		// DMM-first fallback: if DMM failed or returned noSample, try MTT's multi-provider MP4 resolver
		// (fast-skipped in 0ms when MetaTube reachability circuit breaker is open).
		// Returns upstream https:// MP4 as rawUrl so userscript on https://javdb.com works with zero HTTPS setup.
		if s.mttlite != nil && s.mttlite.Trailers() != nil && (s.mttlite.MetaTube() == nil || !s.mttlite.MetaTube().IsCircuitOpen()) {
			norm := media.NormalizeCode(rawCode)
			if norm != "" {
				mttCtx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
				cand, mErr := s.mttlite.Trailers().ResolveBestMP4WithOptions(mttCtx, norm, forceRefresh)
				cancel()
				if mErr == nil && cand != nil && strings.TrimSpace(cand.URL) != "" {
					rawURL := strings.TrimSpace(cand.URL)
					playURL := rawURL
					proxied := false
					requiresReferer := strings.TrimSpace(cand.Referer) != "" && !isDirectPlayableTrailerHost(rawURL)
					needProxy := s.trailer.NetworkConfig().ProxyVideo ||
						!strings.HasPrefix(strings.ToLower(rawURL), "https://") ||
						requiresReferer
					if needProxy {
						playURL = s.mttlite.Trailers().BuildExpiringSTRMURL(base+"/mtt", norm, cand.Provider, cand.ID, true, 2*time.Hour)
						proxied = true
					}
					elapsed := time.Since(started).Milliseconds()
					log.Printf("TRAILER-MTT-FALLBACK %s -> %s:%s (%s, %dms)", norm, cand.Provider, cand.ID, cand.Quality, elapsed)
					writeJSON(w, http.StatusOK, map[string]any{
						"ok":           true,
						"code":         norm,
						"contentId":    cand.ID,
						"contentType":  "mtt:" + cand.Provider,
						"isVr":         media.DetectIsVR(norm, ""),
						"field":        cand.Quality,
						"rawUrl":       rawURL,
						"url":          playURL,
						"proxiedVideo": proxied,
						"needsReferer": requiresReferer,
						"cacheHit":     "mtt-fallback",
						"elapsedMs":    elapsed,
					})
					return
				}
			}
		}

		var noSample *trailer.NoSampleError
		if errors.As(err, &noSample) {
			writeJSON(w, http.StatusNotFound, map[string]any{
				"ok":        false,
				"noSample":  true,
				"code":      noSample.Code,
				"contentId": noSample.ContentID,
				"isVr":      noSample.IsVR,
				"error":     noSample.Error(),
			})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if res.CacheHit == "live" {
		log.Printf("TRAILER %s -> %s (vr=%v, %dms)", res.Code, res.ContentID, res.IsVR, res.ElapsedMs)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"code":         res.Code,
		"contentId":    res.ContentID,
		"contentType":  res.ContentType,
		"isVr":         res.IsVR,
		"field":        res.Field,
		"rawUrl":       res.RawURL,
		"url":          res.URL,
		"proxiedVideo": res.ProxiedVideo,
		"cacheHit":     res.CacheHit,
		"elapsedMs":    res.ElapsedMs,
	})
}

func (s *Server) handleTrailerBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Codes []string `json:"codes"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	limit := len(body.Codes)
	if limit > 40 {
		limit = 40
	}
	base := s.baseURL(r)
	nowSec := time.Now().Unix()
	normCodes := make([]string, 0, limit)
	for _, raw := range body.Codes[:limit] {
		if norm := media.NormalizeCode(raw); norm != "" {
			normCodes = append(normCodes, norm)
		}
	}
	found := make(map[string]any)
	if s.store != nil && len(normCodes) > 0 {
		// Single batched SQL query + zero second-pass Resolve DB hits.
		items := s.store.GetTrailerItemsBatch(normCodes)
		for norm, it := range items {
			if it.VideoURL != "" && it.VideoURL != trailer.NoSampleSentinel && it.URLExpiresAt > nowSec+30 {
				if res := s.trailer.BuildCachedResult(it, base); res != nil {
					found[norm] = res
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"found": found,
	})
}

func (s *Server) handleTrailerVideoProxy(w http.ResponseWriter, r *http.Request) {
	targetURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if targetURL == "" {
		http.Error(w, "missing url", http.StatusBadRequest)
		return
	}
	s.trailer.ProxyVideo(w, r, targetURL)
}

func (s *Server) handleTrailerTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProxyURL   *string `json:"proxyUrl"`
		ProxyToken *string `json:"proxyToken"`
	}
	_ = readJSONBody(r, &body)

	var override *trailer.NetworkConfig
	if body.ProxyURL != nil || body.ProxyToken != nil {
		cur := s.trailer.NetworkConfig()
		savedOrigin := ""
		if su, err := url.Parse(strings.TrimSpace(cur.ProxyURL)); err == nil && su != nil && su.Scheme != "" && su.Host != "" {
			savedOrigin = strings.ToLower(strings.TrimSpace(su.Scheme)) + "://" + strings.ToLower(strings.TrimSpace(su.Host))
		}
		if body.ProxyURL != nil {
			newURL := strings.TrimSpace(*body.ProxyURL)
			if newURL == "" {
				if body.ProxyToken == nil || strings.TrimSpace(*body.ProxyToken) == "" {
					cur.ProxyToken = ""
				}
			} else {
				nu, err := url.Parse(newURL)
				sch := ""
				if nu != nil {
					sch = strings.ToLower(strings.TrimSpace(nu.Scheme))
				}
				if err != nil || (sch != "http" && sch != "https" && sch != "socks5" && sch != "socks5h") || nu.Hostname() == "" {
					writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "代理地址必须为有效的 http://、https://、socks5:// 或 socks5h:// URL"})
					return
				}
				newOrigin := sch + "://" + strings.ToLower(strings.TrimSpace(nu.Host))
				if sch == "socks5" || sch == "socks5h" {
					cur.ProxyToken = ""
				} else if newOrigin != savedOrigin && (body.ProxyToken == nil || strings.TrimSpace(*body.ProxyToken) == "") {
					// Prevent secret exfiltration: changing proxy scheme or host without supplying a new token drops the saved token.
					cur.ProxyToken = ""
				}
			}
			cur.ProxyURL = newURL
		}
		if body.ProxyToken != nil && strings.TrimSpace(*body.ProxyToken) != "" {
			cur.ProxyToken = strings.TrimSpace(*body.ProxyToken)
		}
		override = &cur
	}
	res, err := s.trailer.TestConnection(r.Context(), override)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleTrailerCacheClear(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Full bool `json:"full"`
	}
	_ = readJSONBody(r, &body)
	cleared, err := s.trailer.ClearCache(body.Full)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"cleared": cleared,
		"stats":   s.trailer.Stats(),
	})
}
