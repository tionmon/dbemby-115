package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"dbemby-115/internal/config"
	"dbemby-115/internal/media"
	"dbemby-115/internal/mttlite"
	"dbemby-115/internal/server"
	"dbemby-115/internal/trailer"
)

func TestServer_IntegratedAVScanAndMTTLiteRoutes(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("MTT_DATA_DIR", filepath.Join(tmp, "mtt-data"))
	t.Setenv("MTT_DEV_MOCK_METATUBE", "true")

	dbPath := filepath.Join(tmp, "media.db")
	store, err := media.OpenStore(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	md := &mockDrive{}
	resolver := media.NewResolver(store, md)
	cfg := config.Config{
		Host:            "127.0.0.1",
		Port:            11513,
		DataDir:         tmp,
		DBPath:          dbPath,
		Root:            "nsfw/dbemby",
		APIToken:        "secret-token",
		MinSizeMB:       1024,
		SuspendAfterSec: 15,
		SuspendPollSec:  20,
	}
	srv := server.New(cfg, md, store, resolver, nil)
	defer srv.Close()

	if srv.AVScan() == nil {
		t.Fatal("expected integrated AVScan service to be initialized")
	}
	if srv.MTTLite() == nil {
		t.Fatal("expected integrated MTTLite module to be initialized")
	}

	h := srv.Handler()

	// 1. AVScan settings require auth; authorized GET succeeds.
	req := httptest.NewRequest(http.MethodGet, "/api/avscan/settings", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/avscan/settings without token, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/avscan/settings", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/avscan/settings with token, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. MTT-Lite admin APIs require auth; authorized health & cleaner test succeed against mock MetaTube.
	req = httptest.NewRequest(http.MethodGet, "/api/mtt/health", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/mtt/health without token, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/mtt/health?refresh=1", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/mtt/health, got %d: %s", rec.Code, rec.Body.String())
	}
	var healthBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &healthBody); err != nil {
		t.Fatalf("decode mtt health: %v", err)
	}
	if okVal, _ := healthBody["metatube_ok"].(bool); !okVal {
		t.Fatalf("expected metatube_ok=true with mock server, got %v", healthBody)
	}

	// 3. MTT-Lite cleaner live test via /api/mtt/cleaner/test.
	cleanPayload := `{"filename":"[hhd800.com]@SSIS-001-C.mp4","live_search":true,"resolve_trailer":true}`
	req = httptest.NewRequest(http.MethodPost, "/api/mtt/cleaner/test", strings.NewReader(cleanPayload))
	req.Header.Set("Authorization", "Bearer secret-token")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/mtt/cleaner/test, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "SSIS-001") {
		t.Fatalf("expected SSIS-001 in cleaner test response: %s", rec.Body.String())
	}

	// 4. MTT subpath gateway mount (/mtt/, /mtt/healthz, /mtt/v1/providers, /mtt/v1/movies/search, webhook unified auth).
	for _, path := range []string{"/mtt/healthz", "/mtt/"} {
		req = httptest.NewRequest(http.MethodGet, path, nil)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on %s, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}
	// /mtt/v1/providers requires gwAuth (direct LAN passes; X-Forwarded-For without token rejected with 401!)
	req = httptest.NewRequest(http.MethodGet, "/mtt/v1/providers", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("X-Forwarded-For", "8.8.8.8")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /mtt/v1/providers with X-Forwarded-For and no token, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/mtt/v1/providers", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on direct LAN /mtt/v1/providers, got %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/mtt/v1/movies/search?q=SSIS-001", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /mtt/v1/movies/search, got %d: %s", rec.Code, rec.Body.String())
	}
	var searchResp struct {
		Data []mttlite.MovieSearchResult `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &searchResp); err != nil {
		t.Fatalf("decode gateway search: %v", err)
	}
	if len(searchResp.Data) == 0 || searchResp.Data[0].Provider != "FANZA" {
		t.Fatalf("expected FANZA top hit from gateway search, got %+v", searchResp.Data)
	}

	// Webhook accepts unified dbemby-115 token via ?api_key= (and ignores unrelated X-API-Key when valid Bearer present)
	req = httptest.NewRequest(http.MethodPost, "/mtt/api/v1/webhooks/mediaserver", bytes.NewBufferString(`{"Event":"system.test"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on webhook without api_key, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/mtt/api/v1/webhooks/mediaserver?api_key=secret-token", bytes.NewBufferString(`{"Event":"system.test"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on webhook with dbemby-115 token, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Work status batch + Work preview endpoints require auth; authorized calls succeed and sign cover URLs
	req = httptest.NewRequest(http.MethodPost, "/api/work/status/batch", strings.NewReader(`{"codes":["SSIS-001"]}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/work/status/batch without token, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/work/status/batch", strings.NewReader(`{"codes":["SSIS-001","DVDMS-912"]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/work/status/batch with token, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"SSIS-001"`) {
		t.Fatalf("expected SSIS-001 in status batch: %s", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/work/preview?code=SSIS-001", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/work/preview without token, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/work/preview?code=SSIS-001", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/work/preview with token, got %d: %s", rec.Code, rec.Body.String())
	}
	var prevBody struct {
		OK   bool `json:"ok"`
		Work struct {
			Title    string   `json:"title"`
			CoverURL string   `json:"coverUrl"`
			Actors   []string `json:"actors"`
			Source   string   `json:"source"`
		} `json:"work"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prevBody); err != nil {
		t.Fatalf("decode work preview: %v", err)
	}
	if !prevBody.OK || prevBody.Work.Title == "" || !strings.HasPrefix(prevBody.Work.CoverURL, "/mtt/v1/images/primary/") || !strings.Contains(prevBody.Work.CoverURL, "sig=") {
		t.Fatalf("expected MTT signed preview metadata, got %+v", prevBody)
	}

	// Signed preview cover works even behind a reverse proxy (X-Forwarded-For) with no Authorization header!
	imgReq := httptest.NewRequest(http.MethodGet, prevBody.Work.CoverURL, nil)
	imgReq.RemoteAddr = "127.0.0.1:54321"
	imgReq.Header.Set("X-Forwarded-For", "8.8.8.8")
	imgRec := httptest.NewRecorder()
	h.ServeHTTP(imgRec, imgReq)
	if imgRec.Code != http.StatusOK || len(imgRec.Body.Bytes()) == 0 {
		t.Fatalf("expected signed cover image 200 behind reverse proxy, got %d", imgRec.Code)
	}

	// 6. GET /api/trailer falls back to MTT MP4 when DMM fails (with &mode=proxy when proxied)
	badDMM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer badDMM.Close()
	srv.Trailer().UpdateNetworkConfig(trailer.NetworkConfig{ProxyURL: badDMM.URL})
	trReq := httptest.NewRequest(http.MethodGet, "/api/trailer?code=SSIS-001", nil)
	trRec := httptest.NewRecorder()
	h.ServeHTTP(trRec, trReq)
	if trRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/trailer MTT fallback, got %d: %s", trRec.Code, trRec.Body.String())
	}
	var trBody map[string]any
	if err := json.Unmarshal(trRec.Body.Bytes(), &trBody); err != nil {
		t.Fatalf("decode trailer fallback: %v", err)
	}
	if trBody["cacheHit"] != "mtt-fallback" || trBody["rawUrl"] == "" || trBody["url"] == "" {
		t.Fatalf("expected mtt-fallback trailer payload, got %+v", trBody)
	}
	if uStr, _ := trBody["url"].(string); trBody["proxiedVideo"] == true {
		if !strings.Contains(uStr, "mode=proxy") || !strings.Contains(uStr, "exp=") {
			t.Fatalf("expected expiring signed &mode=proxy on proxied MTT fallback URL, got %q", uStr)
		}
		// Even with TrailerProxyMode=false, the expiring signed proxy URL works behind a reverse proxy!
		rtNoProxy := srv.MTTLite().Settings()
		rtNoProxy.TrailerProxyMode = false
		if err := srv.MTTLite().UpdateSettings(rtNoProxy); err != nil {
			t.Fatalf("UpdateSettings: %v", err)
		}
		idxPath := strings.Index(uStr, "/mtt/")
		if idxPath < 0 {
			t.Fatalf("expected /mtt/ path in %q", uStr)
		}
		playReq := httptest.NewRequest(http.MethodGet, uStr[idxPath:], nil)
		playReq.RemoteAddr = "127.0.0.1:54321"
		playReq.Header.Set("X-Forwarded-For", "8.8.8.8")
		playReq.Header.Set("Range", "bytes=0-15")
		playRec := httptest.NewRecorder()
		h.ServeHTTP(playRec, playReq)
		if playRec.Code != http.StatusPartialContent {
			t.Fatalf("expected 206 playing signed expiring proxy trailer with TrailerProxyMode=false, got %d %s", playRec.Code, playRec.Body.String())
		}
		if playRec.Header().Get("X-Content-Type-Options") != "nosniff" || playRec.Header().Get("Content-Security-Policy") != "sandbox" {
			t.Fatalf("expected nosniff + sandbox CSP headers on proxied trailer, got %v", playRec.Header())
		}
	}

	// 7. Admin UI serves AVScan, MTT, and Emby sections.
	req = httptest.NewRequest(http.MethodGet, "/admin", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /admin, got %d", rec.Code)
	}
	html := rec.Body.String()
	for _, needle := range []string{`id="sec-avscan"`, `id="sec-mttlite"`, `id="sec-emby"`, `data-nav="avscan"`, `data-nav="mttlite"`, `data-nav="emby"`, `MTT 增强网关`, `mttCfgTitleTpl`, `mttCfgImgOverride`, `embyBootRunBtn`, `embyCfgAutoPlay`} {
		if !strings.Contains(html, needle) {
			t.Fatalf("expected /admin HTML to contain %s", needle)
		}
	}

	// 8. Emby settings require auth; authorized GET/PUT succeeds & /health exposes embyEnabled/embyAutoPlay/embyStats
	req = httptest.NewRequest(http.MethodGet, "/api/emby/settings", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/emby/settings without token, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/emby/settings", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"strmLocalDir"`) {
		t.Fatalf("expected 200 on /api/emby/settings with token, got %d: %s", rec.Code, rec.Body.String())
	}
	putEmbyReq := httptest.NewRequest(http.MethodPut, "/api/emby/settings", bytes.NewBufferString(`{"autoPlayOnIngest":true}`))
	putEmbyReq.Header.Set("Authorization", "Bearer secret-token")
	putEmbyReq.Header.Set("Content-Type", "application/json")
	putEmbyRec := httptest.NewRecorder()
	h.ServeHTTP(putEmbyRec, putEmbyReq)
	if putEmbyRec.Code != http.StatusOK || !strings.Contains(putEmbyRec.Body.String(), `"autoPlayOnIngest":true`) {
		t.Fatalf("expected 200 + autoPlayOnIngest=true on PUT /api/emby/settings, got %d: %s", putEmbyRec.Code, putEmbyRec.Body.String())
	}
	hReq := httptest.NewRequest(http.MethodGet, "/health", nil)
	hRec := httptest.NewRecorder()
	h.ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusOK || !strings.Contains(hRec.Body.String(), `"embyEnabled"`) || !strings.Contains(hRec.Body.String(), `"embyAutoPlay":true`) {
		t.Fatalf("expected /health to include embyEnabled and embyAutoPlay=true, got %d: %s", hRec.Code, hRec.Body.String())
	}
}
