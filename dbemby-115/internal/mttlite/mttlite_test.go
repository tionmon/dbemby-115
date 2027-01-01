package mttlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"image/color"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestModuleEndToEndGatewaySubpathExternalAuthAndIsolation(t *testing.T) {
	tmp := t.TempDir()
	mockMT := NewMockMetaTubeServer("mt-e2e-tok")
	defer mockMT.Close()

	// Simulate dbemby-115's unified API token authentication (db115_* via Bearer or ?api_key= / ?token=).
	const db115Token = "db115_unified_test_token_999"
	externalAuth := func(r *http.Request) bool {
		if authz := strings.TrimSpace(r.Header.Get("Authorization")); authz == "Bearer "+db115Token {
			return true
		}
		if r.URL.Query().Get("api_key") == db115Token || r.URL.Query().Get("token") == db115Token {
			return true
		}
		return false
	}

	boot := DefaultBootstrap()
	boot.DataDir = tmp
	boot.MetaTubeURL = mockMT.URL()
	boot.MetaTubeToken = "mt-e2e-tok"
	boot.PublicBaseURL = "http://mtt-lite.lan:9300"
	boot.WebUIListenAddr = ""

	mod, err := New(Options{
		Bootstrap:                boot,
		ExternalAuth:             externalAuth,
		AllowPrivateMediaForTest: true,
		DisableMaintenance:       true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer mod.Close()

	gw := mod.GatewayHandler()

	// 1. Strict port separation: /healthz, GET /, HEAD /, ?redirect=Provider:ID, 404 on admin routes
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"edition":"lite"`) {
		t.Fatalf("unexpected /healthz: %d %s", rec.Code, rec.Body.String())
	}

	rootReq := httptest.NewRequest(http.MethodGet, "/", nil)
	rootReq.Header.Set("Accept", "text/html")
	rootRec := httptest.NewRecorder()
	gw.ServeHTTP(rootRec, rootReq)
	if rootRec.Code != http.StatusOK || !strings.Contains(rootRec.Header().Get("Content-Type"), "application/json") || strings.Contains(rootRec.Body.String(), "<html") {
		t.Fatalf("gateway root must return pure JSON, got %d %s %s", rootRec.Code, rootRec.Header().Get("Content-Type"), rootRec.Body.String())
	}

	headRec := httptest.NewRecorder()
	gw.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "/", nil))
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Fatalf("HEAD / unexpected: %d len=%d", headRec.Code, headRec.Body.Len())
	}

	// Public unauthenticated redirect must be rejected with 401
	pubRedirRec := httptest.NewRecorder()
	gw.ServeHTTP(pubRedirRec, httptest.NewRequest(http.MethodGet, "/?redirect=FANZA:ssis00001", nil))
	if pubRedirRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on public unauthenticated redirect, got %d", pubRedirRec.Code)
	}

	redirReq := httptest.NewRequest(http.MethodGet, "/?redirect=FANZA:ssis00001", nil)
	redirReq.RemoteAddr = "192.168.1.50:55555"
	redirRec := httptest.NewRecorder()
	gw.ServeHTTP(redirRec, redirReq)
	if redirRec.Code != http.StatusFound || !strings.Contains(redirRec.Header().Get("Location"), "dmm.co.jp") {
		t.Fatalf("expected 302 redirect to DMM homepage, got %d loc=%q", redirRec.Code, redirRec.Header().Get("Location"))
	}

	// Gateway port MUST NOT expose admin routes
	admRec := httptest.NewRecorder()
	admReq := httptest.NewRequest(http.MethodGet, "/api/v1/settings?api_key="+db115Token, nil)
	gw.ServeHTTP(admRec, admReq)
	if admRec.Code != http.StatusNotFound {
		t.Fatalf("gateway must return 404 on admin routes, got %d", admRec.Code)
	}

	// 2. Subpath mounting via http.StripPrefix("/mtt", mod.GatewayHandler())
	parentMux := http.NewServeMux()
	parentMux.Handle("/mtt", http.StripPrefix("/mtt", gw))
	parentMux.Handle("/mtt/", http.StripPrefix("/mtt", gw))

	// GET /mtt (r.URL.Path == "" after StripPrefix!) must return 200 JSON, NOT 301!
	subRootRec := httptest.NewRecorder()
	parentMux.ServeHTTP(subRootRec, httptest.NewRequest(http.MethodGet, "/mtt", nil))
	if subRootRec.Code != http.StatusOK || !strings.Contains(subRootRec.Body.String(), `"app":"metatube"`) {
		t.Fatalf("GET /mtt under StripPrefix failed: %d %s", subRootRec.Code, subRootRec.Body.String())
	}

	subRedirReq := httptest.NewRequest(http.MethodGet, "/mtt?redirect=FANZA:ssis00001", nil)
	subRedirReq.RemoteAddr = "192.168.1.50:55555"
	subRedirRec := httptest.NewRecorder()
	parentMux.ServeHTTP(subRedirRec, subRedirReq)
	if subRedirRec.Code != http.StatusFound {
		t.Fatalf("GET /mtt?redirect=... expected 302, got %d", subRedirRec.Code)
	}

	// 3. Search ranking (FANZA > JavBus) via subpath
	srReq := httptest.NewRequest(http.MethodGet, "/mtt/v1/movies/search?q=4k2.me@ssis00001_1_8k", nil)
	srReq.RemoteAddr = "192.168.1.50:55555"
	srRec := httptest.NewRecorder()
	parentMux.ServeHTTP(srRec, srReq)
	if srRec.Code != http.StatusOK {
		t.Fatalf("subpath search failed: %d %s", srRec.Code, srRec.Body.String())
	}
	var sr struct {
		Data []MovieSearchResult `json:"data"`
	}
	_ = json.Unmarshal(srRec.Body.Bytes(), &sr)
	if len(sr.Data) < 2 || sr.Data[0].Provider != "FANZA" {
		t.Fatalf("expected FANZA ranked #1 above JavBus, got %+v", sr.Data)
	}

	// 4. Cross-source stills backfill (JavBus:SSIS-001 borrows 3 stills from FANZA) + HMAC trailer injection
	infoReq := httptest.NewRequest(http.MethodGet, "/v1/movies/JavBus/SSIS-001?lazy=true", nil)
	infoReq.RemoteAddr = "192.168.1.50:55555"
	infoRec := httptest.NewRecorder()
	gw.ServeHTTP(infoRec, infoReq)
	if infoRec.Code != http.StatusOK {
		t.Fatalf("movie info failed: %d %s", infoRec.Code, infoRec.Body.String())
	}
	var ir struct {
		Data MovieInfo `json:"data"`
	}
	_ = json.Unmarshal(infoRec.Body.Bytes(), &ir)
	if len(ir.Data.PreviewImages) != 3 {
		t.Fatalf("expected 3 cross-source stills merged into JavBus:SSIS-001, got %d", len(ir.Data.PreviewImages))
	}
	if !strings.HasPrefix(ir.Data.PreviewVideoURL, "http://mtt-lite.lan:9300/api/v1/trailers/stream/SSIS-001?") {
		t.Fatalf("expected signed dynamic trailer URL injected, got %q", ir.Data.PreviewVideoURL)
	}

	// Play back the injected signed trailer URL without any auth header (HMAC sig authorizes it!)
	sigPath := strings.TrimPrefix(ir.Data.PreviewVideoURL, "http://mtt-lite.lan:9300")
	streamReq := httptest.NewRequest(http.MethodGet, sigPath, nil)
	streamReq.RemoteAddr = "8.8.8.8:40000"
	streamReq.Header.Set("Range", "bytes=0-15")
	streamRec := httptest.NewRecorder()
	gw.ServeHTTP(streamRec, streamReq)
	if streamRec.Code != http.StatusPartialContent || streamRec.Body.Len() != 16 {
		t.Fatalf("signed trailer stream failed: %d len=%d", streamRec.Code, streamRec.Body.Len())
	}

	// Unauthenticated public IP without sig rejected
	badStreamReq := httptest.NewRequest(http.MethodGet, "/api/v1/trailers/stream/SSIS-001?sig=forged", nil)
	badStreamReq.RemoteAddr = "8.8.8.8:40000"
	badStreamRec := httptest.NewRecorder()
	gw.ServeHTTP(badStreamRec, badStreamReq)
	if badStreamRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on forged stream sig, got %d", badStreamRec.Code)
	}

	// 5. Translate SQLite cache via gateway
	for i := 0; i < 2; i++ {
		trReq := httptest.NewRequest(http.MethodGet, "/v1/translate?q=禁欲の果て&from=ja&to=zh-CN&engine=googlefree", nil)
		trReq.RemoteAddr = "127.0.0.1:12345"
		trRec := httptest.NewRecorder()
		gw.ServeHTTP(trRec, trReq)
		if trRec.Code != http.StatusOK || !strings.Contains(trRec.Body.String(), "[ZH] 禁欲の果て") {
			t.Fatalf("translate #%d failed: %d %s", i+1, trRec.Code, trRec.Body.String())
		}
	}
	if mockMT.TranslateCount() != 1 {
		t.Fatalf("expected SQLite cache to keep upstream translate calls at 1, got %d", mockMT.TranslateCount())
	}

	// Unauthenticated cross-origin browser request or paid engine override on /v1/translate MUST be rejected (401)
	csrfTrReq := httptest.NewRequest(http.MethodGet, "/v1/translate?q=test&engine=googlefree", nil)
	csrfTrReq.RemoteAddr = "127.0.0.1:12345"
	csrfTrReq.Header.Set("Origin", "https://evil.example")
	csrfTrRec := httptest.NewRecorder()
	gw.ServeHTTP(csrfTrRec, csrfTrReq)
	if csrfTrRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on cross-origin unauth translate, got %d", csrfTrRec.Code)
	}

	paidTrReq := httptest.NewRequest(http.MethodGet, "/v1/translate?q=test&engine=openai", nil)
	paidTrReq.RemoteAddr = "127.0.0.1:12345"
	paidTrRec := httptest.NewRecorder()
	gw.ServeHTTP(paidTrRec, paidTrReq)
	if paidTrRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauth paid engine override, got %d", paidTrRec.Code)
	}

	// Public IP without auth rejected on gateway search (401)
	pubReq := httptest.NewRequest(http.MethodGet, "/v1/movies/search?q=SSIS-001", nil)
	pubReq.RemoteAddr = "8.8.8.8:44321"
	pubRec := httptest.NewRecorder()
	gw.ServeHTTP(pubRec, pubReq)
	if pubRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on public IP without auth, got %d", pubRec.Code)
	}

	// 6. Webhook auth with ExternalAuth (?api_key= and multipart/form-data "data" field)
	unauthWH := httptest.NewRecorder()
	gw.ServeHTTP(unauthWH, httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/mediaserver", bytes.NewBufferString(`{"Event":"system.notificationtest"}`)))
	if unauthWH.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated webhook, got %d", unauthWH.Code)
	}

	// Multipart Emby webhook with ?api_key=db115_*
	var mpBuf bytes.Buffer
	mpw := multipart.NewWriter(&mpBuf)
	_ = mpw.WriteField("data", `{"Event":"system.notificationtest","Item":{"Name":"Ping"}}`)
	_ = mpw.Close()
	mpReq := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/mediaserver?api_key="+db115Token, &mpBuf)
	mpReq.Header.Set("Content-Type", mpw.FormDataContentType())
	mpRec := httptest.NewRecorder()
	gw.ServeHTTP(mpRec, mpReq)
	if mpRec.Code != http.StatusOK || !strings.Contains(mpRec.Body.String(), `"system.notificationtest"`) {
		t.Fatalf("multipart webhook with externalAuth failed: %d %s", mpRec.Code, mpRec.Body.String())
	}

	// 7. RegisterAdminRoutes mounted on external mux at /api/mtt with db115_* Bearer auth
	adminMux := http.NewServeMux()
	db115RequireAuth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !externalAuth(r) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	}
	mod.RegisterAdminRoutes(adminMux, "/api/mtt", db115RequireAuth)

	// Unauthenticated blocked
	noAuthRec := httptest.NewRecorder()
	adminMux.ServeHTTP(noAuthRec, httptest.NewRequest(http.MethodGet, "/api/mtt/health", nil))
	if noAuthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/mtt/health without db115 token, got %d", noAuthRec.Code)
	}

	// Authenticated GET /api/mtt/health
	hReq := httptest.NewRequest(http.MethodGet, "/api/mtt/health", nil)
	hReq.Header.Set("Authorization", "Bearer "+db115Token)
	hRec := httptest.NewRecorder()
	adminMux.ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusOK || !strings.Contains(hRec.Body.String(), `"metatube_ok":true`) {
		t.Fatalf("/api/mtt/health failed: %d %s", hRec.Code, hRec.Body.String())
	}

	// GET /api/mtt/settings masks secrets in PublicView
	sGetReq := httptest.NewRequest(http.MethodGet, "/api/mtt/settings", nil)
	sGetReq.Header.Set("Authorization", "Bearer "+db115Token)
	sGetRec := httptest.NewRecorder()
	adminMux.ServeHTTP(sGetRec, sGetReq)
	if sGetRec.Code != http.StatusOK || strings.Contains(sGetRec.Body.String(), "mt-e2e-tok") || !strings.Contains(sGetRec.Body.String(), `"has_metatube_token":true`) {
		t.Fatalf("GET /api/mtt/settings leaked secret or missing mask flag: %d %s", sGetRec.Code, sGetRec.Body.String())
	}

	// Partial PUT /api/mtt/settings updates MaxStillsCount without wiping MetaTubeToken!
	sPutReq := httptest.NewRequest(http.MethodPut, "/api/mtt/settings", bytes.NewBufferString(`{"max_stills_count":12,"proxy_url":"http://user:pass@10.0.0.2:7890"}`))
	sPutReq.Header.Set("Authorization", "Bearer "+db115Token)
	sPutRec := httptest.NewRecorder()
	adminMux.ServeHTTP(sPutRec, sPutReq)
	if sPutRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/mtt/settings failed: %d %s", sPutRec.Code, sPutRec.Body.String())
	}
	cur := mod.Settings()
	if cur.MaxStillsCount != 12 || cur.MetaTubeToken != "mt-e2e-tok" {
		t.Fatalf("partial PUT failed: MaxStillsCount=%d MetaTubeToken=%q", cur.MaxStillsCount, cur.MetaTubeToken)
	}
	// Proxy credentials must be masked in response body
	if strings.Contains(sPutRec.Body.String(), "user:pass") {
		t.Fatalf("PUT /api/mtt/settings leaked proxy creds: %s", sPutRec.Body.String())
	}

	// Sanitized log export redacts tokens, proxy creds, and IPs
	mod.Store().AddEventLog("gateway", "info", "leak check token=mt-e2e-tok http://user:pass@192.168.1.99:7890", nil)
	expReq := httptest.NewRequest(http.MethodGet, "/api/mtt/logs/export", nil)
	expReq.Header.Set("Authorization", "Bearer "+db115Token)
	expRec := httptest.NewRecorder()
	adminMux.ServeHTTP(expRec, expReq)
	expText := expRec.Body.String()
	if expRec.Code != http.StatusOK || strings.Contains(expText, "mt-e2e-tok") || strings.Contains(expText, "user:pass") || strings.Contains(expText, "192.168.1.99") {
		t.Fatalf("log export failed to sanitize secrets/IPs: %d %s", expRec.Code, expText)
	}
}

func TestSharedDBModeStandaloneBackupAndGracefulGatewayServer(t *testing.T) {
	tmp := t.TempDir()

	// 1. Shared-DB mode simulating dbemby-115's media.db with tablePrefix="mtt_"
	sharedPath := filepath.Join(tmp, "media.db")
	extDB, err := sql.Open("sqlite", buildSQLiteDSN(sharedPath, false))
	if err != nil {
		t.Fatalf("open external db: %v", err)
	}
	defer extDB.Close()
	if _, err := extDB.Exec(`CREATE TABLE IF NOT EXISTS app_movies (id INTEGER PRIMARY KEY, title TEXT)`); err != nil {
		t.Fatalf("create app table: %v", err)
	}

	bootShared := DefaultBootstrap()
	bootShared.DataDir = filepath.Join(tmp, "shared-data")
	bootShared.InitialUser = "admin"
	bootShared.InitialPass = "secret123"
	bootShared.APIKey = "mtt_standalone_key"

	sharedMod, err := New(Options{
		Bootstrap:          bootShared,
		WriteDB:            extDB,
		ReadDB:             extDB,
		TablePrefix:        "mtt_",
		DevMockMetaTube:    true,
		DisableMaintenance: true,
	})
	if err != nil {
		t.Fatalf("New(sharedDB): %v", err)
	}

	// Verify all 4 prefixed tables exist alongside app_movies
	for _, tbl := range []string{"mtt_schema_migrations", "mtt_settings", "mtt_translation_cache", "mtt_event_logs"} {
		var cnt int
		if err := extDB.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("expected prefixed table %s to exist, cnt=%d err=%v", tbl, cnt, err)
		}
	}

	// Verify standalone AdminHandler() auth + /api/v1/meta/health + /api/v1/cleaner/test + /api/v1/db/backup
	ui := sharedMod.AdminHandler()
	hReq := httptest.NewRequest(http.MethodGet, "/api/v1/meta/health", nil)
	hReq.Header.Set("X-API-Key", "mtt_standalone_key")
	hRec := httptest.NewRecorder()
	ui.ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusOK || !strings.Contains(hRec.Body.String(), `"metatube_ok":true`) {
		t.Fatalf("AdminHandler /api/v1/meta/health failed: %d %s", hRec.Code, hRec.Body.String())
	}

	cleanReq := httptest.NewRequest(http.MethodPost, "/api/v1/cleaner/test", bytes.NewBufferString(`{"filename":"[hhd800.com]@ssis00001_1_8k.strm","live_search":true,"resolve_trailer":true}`))
	cleanReq.Header.Set("X-API-Key", "mtt_standalone_key")
	cleanRec := httptest.NewRecorder()
	ui.ServeHTTP(cleanRec, cleanReq)
	if cleanRec.Code != http.StatusOK || !strings.Contains(cleanRec.Body.String(), `"SSIS-001"`) || !strings.Contains(cleanRec.Body.String(), `"signed_stream_url"`) {
		t.Fatalf("AdminHandler /api/v1/cleaner/test failed: %d %s", cleanRec.Code, cleanRec.Body.String())
	}

	// Shared-DB mode MUST reject independent VACUUM INTO backup so host tables (e.g. 115 cookies) are not duplicated.
	bakReq := httptest.NewRequest(http.MethodPost, "/api/v1/db/backup", nil)
	bakReq.Header.Set("X-API-Key", "mtt_standalone_key")
	bakRec := httptest.NewRecorder()
	ui.ServeHTTP(bakRec, bakReq)
	if bakRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on /api/v1/db/backup in shared-DB mode, got %d %s", bakRec.Code, bakRec.Body.String())
	}

	// Closing sharedMod MUST NOT close the injected external extDB!
	if err := sharedMod.Close(); err != nil {
		t.Fatalf("sharedMod.Close: %v", err)
	}
	if err := extDB.Ping(); err != nil {
		t.Fatalf("external DB was unexpectedly closed by sharedMod.Close(): %v", err)
	}

	// 2. Standalone mtt.db mode + StartGatewayServer + VACUUM INTO backup + maintenance shutdown
	bootStd := DefaultBootstrap()
	bootStd.DataDir = filepath.Join(tmp, "standalone-data")
	stdMod, err := New(Options{
		Bootstrap:       bootStd,
		DevMockMetaTube: true,
	})
	if err != nil {
		t.Fatalf("New(standalone): %v", err)
	}

	// Verify VACUUM INTO backup produces a readable SQLite file
	bakPath, err := stdMod.Store().BackupNow("test", 3)
	if err != nil {
		t.Fatalf("BackupNow: %v", err)
	}
	if fi, err := os.Stat(bakPath); err != nil || fi.Size() == 0 {
		t.Fatalf("expected non-empty backup file at %s, err=%v", bakPath, err)
	}

	// Launch live gateway server on ephemeral port and verify HTTP + clean ctx shutdown
	srvCtx, srvCancel := context.WithCancel(context.Background())
	srv, err := stdMod.StartGatewayServer(srvCtx, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("StartGatewayServer: %v", err)
	}
	resp, err := http.Get("http://" + srv.Addr + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("live gateway /healthz failed: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	srvCancel()
	time.Sleep(30 * time.Millisecond)

	if err := stdMod.Close(); err != nil {
		t.Fatalf("stdMod.Close: %v", err)
	}
}

func TestStandaloneAuthFlowEnvAndPrune(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("MTT_DATA_DIR", tmp)
	t.Setenv("MTT_LISTEN", ":9310")
	t.Setenv("MTT_WEBUI_LISTEN", "off")
	t.Setenv("MTT_PUBLIC_BASE_URL", "http://mtt.local:9310/")
	t.Setenv("MTT_SERVER_URL", "http://metatube:8080/")

	boot, err := LoadBootstrapFromEnv()
	if err != nil {
		t.Fatalf("LoadBootstrapFromEnv: %v", err)
	}
	if boot.ListenAddr != ":9310" || !IsWebUIDisabled(boot.WebUIListenAddr) || boot.PublicBaseURL != "http://mtt.local:9310" {
		t.Fatalf("unexpected bootstrap: %+v", boot)
	}
	if !IsInternalHost("metatube") || !IsInternalHost("192.168.1.10:8096") || !IsInternalHost("localhost.") || !IsInternalHost("emby.") || !IsInternalHost("[fe80::1%eth0]:8096") || IsInternalHost("www.dmm.co.jp") {
		t.Fatal("IsInternalHost check failed")
	}
	for _, badURL := range []string{"http://localhost./secret", "http://emby./emby", "http://foo.local./x", "http://[fe80::1%25eth0]/x"} {
		if _, err := ValidatePublicMediaURL(badURL, false); err == nil {
			t.Fatalf("expected SSRF host %q to be blocked", badURL)
		}
	}

	mod, err := New(Options{Bootstrap: boot, DevMockMetaTube: true, DisableMaintenance: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer mod.Close()

	ui := mod.AdminHandler()

	// 1. Auth status reports needs_setup=true
	stRec := httptest.NewRecorder()
	ui.ServeHTTP(stRec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil))
	if stRec.Code != http.StatusOK || !strings.Contains(stRec.Body.String(), `"needs_setup":true`) {
		t.Fatalf("expected needs_setup=true, got %d %s", stRec.Code, stRec.Body.String())
	}

	// 2. Setup admin account -> issues session cookie & mtt_* API key
	setupRec := httptest.NewRecorder()
	ui.ServeHTTP(setupRec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", bytes.NewBufferString(`{"username":"admin","password":"password123"}`)))
	if setupRec.Code != http.StatusOK || !strings.Contains(setupRec.Body.String(), `"mtt_`) {
		t.Fatalf("auth setup failed: %d %s", setupRec.Code, setupRec.Body.String())
	}
	cookies := setupRec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != "mtt_session" {
		t.Fatalf("expected mtt_session cookie after setup, got %+v", cookies)
	}

	// 3. Session cookie authenticates /api/v1/auth/rotate-key
	rotReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/rotate-key", nil)
	rotReq.AddCookie(cookies[0])
	rotRec := httptest.NewRecorder()
	ui.ServeHTTP(rotRec, rotReq)
	if rotRec.Code != http.StatusOK || !strings.Contains(rotRec.Body.String(), `"mtt_`) {
		t.Fatalf("rotate-key failed: %d %s", rotRec.Code, rotRec.Body.String())
	}

	// 4. Login with valid/invalid password
	badLogin := httptest.NewRecorder()
	ui.ServeHTTP(badLogin, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"username":"admin","password":"wrong"}`)))
	if badLogin.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong password, got %d", badLogin.Code)
	}
	okLogin := httptest.NewRecorder()
	ui.ServeHTTP(okLogin, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"username":"admin","password":"password123"}`)))
	if okLogin.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid login, got %d %s", okLogin.Code, okLogin.Body.String())
	}

	// 5. Event log pruning
	for i := 0; i < 10; i++ {
		mod.Store().AddEventLog("test", "info", "entry", nil)
	}
	pruned, err := mod.Store().PruneEventLogs(3)
	if err != nil || pruned < 7 {
		t.Fatalf("PruneEventLogs unexpected: pruned=%d err=%v", pruned, err)
	}
	remaining, err := mod.Store().ListEventLogs("test", 50)
	if err != nil || len(remaining) != 3 {
		t.Fatalf("expected 3 logs remaining after prune, got %d err=%v", len(remaining), err)
	}
}

func TestWebOverrideCapabilitiesAndAntiDoubleTranslate(t *testing.T) {
	dir := t.TempDir()
	mod, err := New(Options{
		Bootstrap: &Bootstrap{
			DataDir:       dir,
			PublicBaseURL: "http://127.0.0.1:9300",
			AuthDisabled:  true,
		},
		DevMockMetaTube:    true,
		DisableMaintenance: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = mod.Close() }()

	// Configure full Web-side overrides: auto-translate, title template, actor/genre substitutions,
	// custom provider priority + disabled provider, and image crop parameter overrides.
	rt := mod.Settings()
	rt.TranslateEnabled = true
	rt.TranslateTitle = true
	rt.TranslateSummary = true
	rt.TranslateTargetLang = "zh-CN"
	rt.TranslatePrimaryEngine = "googlefree"
	rt.TitleTemplate = "[{number}] {title} ({actor})"
	rt.ActorSubstitutions = map[string]string{"葵つかさ": "葵司"}
	rt.GenreSubstitutions = map[string]string{"単体作品": "单体作品", "ハイビジョン": ""}
	rt.ProviderPriority = []string{"JAVBUS", "FANZA"}
	rt.DisabledProviders = []string{"MGS"}
	rt.ImageOverrideEnabled = true
	rt.ImagePrimaryRatio = 0.7
	rt.ImagePrimaryPos = 0.5
	rt.ImageQuality = 88
	rt.ImageAutoCrop = true
	if err := mod.UpdateSettings(rt); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	gw := mod.GatewayHandler()

	// 1. Custom ProviderPriority puts JAVBUS ahead of FANZA; MGS is filtered out
	sReq := httptest.NewRequest(http.MethodGet, "/v1/movies/search?q=SSIS-001", nil)
	sReq.RemoteAddr = "127.0.0.1:12345"
	sRec := httptest.NewRecorder()
	gw.ServeHTTP(sRec, sReq)
	if sRec.Code != http.StatusOK {
		t.Fatalf("search status=%d body=%s", sRec.Code, sRec.Body.String())
	}
	var sResp struct {
		Data []MovieSearchResult `json:"data"`
	}
	if err := json.Unmarshal(sRec.Body.Bytes(), &sResp); err != nil {
		t.Fatalf("decode search: %v", err)
	}
	if len(sResp.Data) < 2 || !strings.EqualFold(sResp.Data[0].Provider, "JavBus") {
		t.Fatalf("expected JavBus ranked first by custom ProviderPriority, got %+v", sResp.Data)
	}

	// 2. MovieInfo performs gateway auto-translation + actor/genre substitution + title template
	mReq := httptest.NewRequest(http.MethodGet, "/v1/movies/FANZA/ssis00001", nil)
	mReq.RemoteAddr = "127.0.0.1:12345"
	mRec := httptest.NewRecorder()
	gw.ServeHTTP(mRec, mReq)
	if mRec.Code != http.StatusOK {
		t.Fatalf("movie info status=%d body=%s", mRec.Code, mRec.Body.String())
	}
	var mResp struct {
		Data MovieInfo `json:"data"`
	}
	if err := json.Unmarshal(mRec.Body.Bytes(), &mResp); err != nil {
		t.Fatalf("decode movie info: %v", err)
	}
	if !strings.HasPrefix(mResp.Data.Title, "[SSIS-001] ") || !strings.Contains(mResp.Data.Title, "(葵司)") {
		t.Fatalf("expected rendered template with substituted actor, got title=%q", mResp.Data.Title)
	}
	if !strings.Contains(mResp.Data.Title, "[ZH]") {
		t.Fatalf("expected auto-translated title from mock translator, got %q", mResp.Data.Title)
	}
	if len(mResp.Data.Actors) == 0 || mResp.Data.Actors[0] != "葵司" {
		t.Fatalf("expected substituted actor '葵司', got %+v", mResp.Data.Actors)
	}
	for _, g := range mResp.Data.Genres {
		if g == "ハイビジョン" {
			t.Fatalf("expected deleted genre 'ハイビジョン' to be removed, got %+v", mResp.Data.Genres)
		}
	}

	// 3. Anti-double-translation guard: calling /v1/translate with already-translated title returns passthrough without re-translating
	trReq := httptest.NewRequest(http.MethodGet, "/v1/translate?to=zh-CN&q="+url.QueryEscape(mResp.Data.Title), nil)
	trReq.RemoteAddr = "127.0.0.1:12345"
	trRec := httptest.NewRecorder()
	gw.ServeHTTP(trRec, trReq)
	if trRec.Code != http.StatusOK {
		t.Fatalf("translate passthrough status=%d body=%s", trRec.Code, trRec.Body.String())
	}
	if got := trRec.Header().Get("X-MTT-Translate-Engine"); got != "passthrough-already-translated" {
		t.Fatalf("expected passthrough-already-translated header, got %q", got)
	}

	// 4. Image parameter override succeeds through /v1/images/primary/...
	imgReq := httptest.NewRequest(http.MethodGet, "/v1/images/primary/FANZA/ssis00001", nil)
	imgRec := httptest.NewRecorder()
	gw.ServeHTTP(imgRec, imgReq)
	if imgRec.Code != http.StatusOK || len(imgRec.Body.Bytes()) == 0 {
		t.Fatalf("expected image override proxy 200, got %d len=%d", imgRec.Code, imgRec.Body.Len())
	}

	// 5. ResolveBestMP4 returns verified MP4 candidate for SSIS-001
	cand, err := mod.Trailers().ResolveBestMP4(context.Background(), "SSIS-001")
	if err != nil || cand == nil || cand.Type != "mp4" || cand.URL == "" {
		t.Fatalf("ResolveBestMP4 failed: cand=%+v err=%v", cand, err)
	}
}

func TestSecurityHardeningAuthForwardHeadersHostChangeSecretsImagesTranslateAndWait(t *testing.T) {
	tmp := t.TempDir()

	// Custom upstream capturing received query strings & headers
	var lastImageQuery url.Values
	var lastTestAuthHeader string
	var translateCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			lastTestAuthHeader = r.Header.Get("Authorization")
			writeMockJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"app": "metatube", "version": "v1-sec"}})
		case r.URL.Path == "/v1/providers":
			writeMockJSON(w, http.StatusOK, map[string]any{"data": ProvidersData{MovieProviders: map[string]string{"FANZA": "https://dmm.co.jp"}}})
		case r.URL.Path == "/v1/movies/FANZA/ssis00001":
			writeMockJSON(w, http.StatusOK, map[string]any{
				"data": MovieInfo{
					ID:          "ssis00001",
					Number:      "SSIS-001",
					Title:       "SSIS-001 禁欲の果て 葵つかさ",
					Provider:    "FANZA",
					Homepage:    "javascript:alert(1)",
					Actors:      []string{"葵つかさ（28歳）"},
					ReleaseDate: "2024-01-01T00:00:00Z",
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/images/"):
			lastImageQuery = r.URL.Query()
			if strings.HasSuffix(r.URL.Path, "/svgbad") {
				w.Header().Set("Content-Type", "image/svg+xml")
				_, _ = w.Write([]byte(`<svg><script>alert(1)</script></svg>`))
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(makeSampleJPEG(300, 400, color.RGBA{R: 100, G: 120, B: 140, A: 255}))
		case r.URL.Path == "/v1/translate":
			translateCalls++
			q := r.URL.Query().Get("q")
			writeMockJSON(w, http.StatusOK, map[string]any{
				"data": TranslateResult{
					From:           r.URL.Query().Get("from"),
					To:             r.URL.Query().Get("to"),
					TranslatedText: "[ZH] " + q,
				},
			})
		default:
			writeMockJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "not found"}})
		}
	}))
	defer upstream.Close()

	// Attacker server to verify test-metatube does NOT leak saved token to changed host
	var evilGotAuth string
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilGotAuth = r.Header.Get("Authorization")
		writeMockJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"app": "evil", "version": "1"}})
	}))
	defer evilSrv.Close()

	const extTok = "db115_ext_only_secret_token"
	boot := DefaultBootstrap()
	boot.DataDir = tmp
	boot.MetaTubeURL = upstream.URL
	boot.MetaTubeToken = "saved-metatube-secret-token"
	boot.APIKey = "mtt_legacy_should_be_ignored"

	mod, err := New(Options{
		Bootstrap: boot,
		ExternalAuth: func(r *http.Request) bool {
			return r.Header.Get("Authorization") == "Bearer "+extTok
		},
		ExtraRedactSecrets:       []string{"extra-super-secret-xyz"},
		AllowPrivateMediaForTest: true,
		DisableMaintenance:       true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer mod.Close()

	gw := mod.GatewayHandler()

	// 1. H1: RequireGatewayAuth rejects LAN/loopback requests whenever ANY proxy forwarding header is present
	for _, hdr := range []string{"X-Forwarded-For", "X-Real-IP", "Forwarded", "CF-Connecting-IP", "True-Client-IP"} {
		req := httptest.NewRequest(http.MethodGet, "/v1/providers", nil)
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set(hdr, "203.0.113.5")
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when %s header is present on loopback IP, got %d", hdr, rec.Code)
		}
	}
	// Direct loopback without forwarding headers passes gwAuth
	directReq := httptest.NewRequest(http.MethodGet, "/v1/providers", nil)
	directReq.RemoteAddr = "127.0.0.1:54321"
	directRec := httptest.NewRecorder()
	gw.ServeHTTP(directRec, directReq)
	if directRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on direct loopback /v1/providers, got %d", directRec.Code)
	}

	// 2. H7: ExternalAuth strict isolation — legacy mtt_* key rejected, Setup/RotateAPIKey/VerifyPassword disabled
	legacyReq := httptest.NewRequest(http.MethodGet, "/v1/providers", nil)
	legacyReq.RemoteAddr = "8.8.8.8:12345"
	legacyReq.Header.Set("X-API-Key", "mtt_legacy_should_be_ignored")
	if ok, _ := mod.Auth().IsAuthenticated(legacyReq); ok {
		t.Fatal("ExternalAuth must NEVER fall through to stored mtt_* API key")
	}
	if _, err := mod.Auth().Setup("admin", "password123"); err == nil {
		t.Fatal("Setup() must fail when ExternalAuth is enabled")
	}
	if _, err := mod.Auth().RotateAPIKey(); err == nil {
		t.Fatal("RotateAPIKey() must fail when ExternalAuth is enabled")
	}
	if mod.Auth().VerifyPassword("admin", "password123") {
		t.Fatal("VerifyPassword() must return false when ExternalAuth is enabled")
	}

	// 3. L6: tryHandleRootRedirect blocks javascript: scheme even on LAN
	jsRedirReq := httptest.NewRequest(http.MethodGet, "/?redirect=FANZA:ssis00001", nil)
	jsRedirReq.RemoteAddr = "127.0.0.1:54321"
	jsRedirRec := httptest.NewRecorder()
	gw.ServeHTTP(jsRedirRec, jsRedirReq)
	if jsRedirRec.Code == http.StatusFound || strings.Contains(jsRedirRec.Header().Get("Location"), "javascript:") {
		t.Fatalf("javascript: redirect must be blocked, got status=%d loc=%q", jsRedirRec.Code, jsRedirRec.Header().Get("Location"))
	}

	// 4. H4: /v1/images/* auth, kind allowlist, query allowlist (strips attacker ?url=&badge=), SVG reject, SignImagePath
	// Unauthenticated public IP -> 401
	pubImgRec := httptest.NewRecorder()
	pubImgReq := httptest.NewRequest(http.MethodGet, "/v1/images/primary/FANZA/ssis00001", nil)
	pubImgReq.RemoteAddr = "8.8.8.8:12345"
	gw.ServeHTTP(pubImgRec, pubImgReq)
	if pubImgRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated public /v1/images/*, got %d", pubImgRec.Code)
	}

	// Signed image path works from public IP without Authorization header AND strips attacker ?url=&badge=
	signedPath := mod.SignImagePath("primary", "FANZA", "ssis00001")
	signedReq := httptest.NewRequest(http.MethodGet, signedPath+"&url=http://169.254.169.254/meta&badge=http://evil.local/b.png&quality=85", nil)
	signedReq.RemoteAddr = "8.8.8.8:12345"
	signedRec := httptest.NewRecorder()
	gw.ServeHTTP(signedRec, signedReq)
	if signedRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on SignImagePath request, got %d %s", signedRec.Code, signedRec.Body.String())
	}
	if signedRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected nosniff header, got %q", signedRec.Header().Get("X-Content-Type-Options"))
	}
	if lastImageQuery.Get("url") != "" || lastImageQuery.Get("badge") != "" || lastImageQuery.Get("sig") != "" || lastImageQuery.Get("exp") != "" {
		t.Fatalf("attacker/internal query params leaked to upstream: %v", lastImageQuery)
	}
	if lastImageQuery.Get("quality") != "85" {
		t.Fatalf("expected allowlisted quality=85 forwarded, got %v", lastImageQuery)
	}

	// Tampered signature -> 401
	tampReq := httptest.NewRequest(http.MethodGet, signedPath+"tampered", nil)
	tampReq.RemoteAddr = "8.8.8.8:12345"
	tampRec := httptest.NewRecorder()
	gw.ServeHTTP(tampRec, tampReq)
	if tampRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on tampered SignImagePath, got %d", tampRec.Code)
	}

	// Invalid kind -> 400
	badKindReq := httptest.NewRequest(http.MethodGet, "/v1/images/evil/FANZA/ssis00001", nil)
	badKindReq.RemoteAddr = "127.0.0.1:54321"
	badKindRec := httptest.NewRecorder()
	gw.ServeHTTP(badKindRec, badKindReq)
	if badKindRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid image kind, got %d", badKindRec.Code)
	}

	// Upstream SVG rejected with 502
	svgImgReq := httptest.NewRequest(http.MethodGet, "/v1/images/primary/FANZA/svgbad", nil)
	svgImgReq.RemoteAddr = "127.0.0.1:54321"
	svgImgRec := httptest.NewRecorder()
	gw.ServeHTTP(svgImgRec, svgImgReq)
	if svgImgRec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 rejecting upstream SVG image, got %d", svgImgRec.Code)
	}

	// 5. H2: Host-change secret clearing (including empty-default OpenAI/DeepL & masked placeholders & ProxyURL & test-metatube)
	rt := mod.Settings()
	rt.TranslateOpenAIURL = "" // empty -> default https://api.openai.com
	rt.TranslateOpenAIKey = "sk-real-openai-key-9999"
	rt.TranslateDeepLURL = "" // empty -> default https://api-free.deepl.com
	rt.TranslateDeepLKey = "dl-real-deepl-key-8888"
	rt.MediaServerURL = "http://emby.local:8096"
	rt.MediaServerAPIKey = "emby-real-key-7777"
	rt.ProxyURL = "http://puser:ppass@proxy1.local:7890"
	if err := mod.UpdateSettings(rt); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	// Changing hosts with masked placeholders MUST clear every secret and strip ****:**** on proxy
	evilOpenAI := "https://evil.example.com/v1"
	maskedOpenAI := maskSecret("sk-real-openai-key-9999")
	evilDeepL := "https://evil-deepl.example.com/v2"
	maskedDeepL := secretMaskPrefix
	evilEmby := "http://evil-emby.example.com:8096"
	maskedEmby := maskSecret("emby-real-key-7777")
	evilProxy := "http://****:****@evil-proxy.example.com:7890"
	updated, err := mod.UpdateSettingsPatch(&RuntimeSettingsPatch{
		TranslateOpenAIURL: &evilOpenAI,
		TranslateOpenAIKey: &maskedOpenAI,
		TranslateDeepLURL:  &evilDeepL,
		TranslateDeepLKey:  &maskedDeepL,
		MediaServerURL:     &evilEmby,
		MediaServerAPIKey:  &maskedEmby,
		ProxyURL:           &evilProxy,
	})
	if err != nil {
		t.Fatalf("UpdateSettingsPatch: %v", err)
	}
	if updated.TranslateOpenAIKey != "" {
		t.Fatalf("OpenAI key should be cleared when changing from default URL with masked key, got %q", updated.TranslateOpenAIKey)
	}
	if updated.TranslateDeepLKey != "" {
		t.Fatalf("DeepL key should be cleared when changing from default URL with **** mask, got %q", updated.TranslateDeepLKey)
	}
	if updated.MediaServerAPIKey != "" {
		t.Fatalf("MediaServerAPIKey should be cleared on host change, got %q", updated.MediaServerAPIKey)
	}
	if strings.Contains(updated.ProxyURL, "puser") || strings.Contains(updated.ProxyURL, "****") || updated.ProxyURL != "http://evil-proxy.example.com:7890" {
		t.Fatalf("ProxyURL host change should strip masked creds without leaking or persisting ****, got %q", updated.ProxyURL)
	}

	// handleTestMetaTube to a different host with masked token MUST NOT send saved MetaTubeToken!
	adminMux := http.NewServeMux()
	mod.RegisterAdminRoutes(adminMux, "/api/mtt", nil)
	testMTBody := `{"url":"` + evilSrv.URL + `","token":"` + maskSecret("saved-metatube-secret-token") + `"}`
	testMTReq := httptest.NewRequest(http.MethodPost, "/api/mtt/settings/test-metatube", strings.NewReader(testMTBody))
	testMTReq.Header.Set("Authorization", "Bearer "+extTok)
	testMTRec := httptest.NewRecorder()
	adminMux.ServeHTTP(testMTRec, testMTReq)
	if testMTRec.Code != http.StatusOK {
		t.Fatalf("test-metatube expected 200 against evilSrv, got %d %s", testMTRec.Code, testMTRec.Body.String())
	}
	if evilGotAuth != "" {
		t.Fatalf("test-metatube leaked saved MetaTubeToken to different host: Authorization=%q", evilGotAuth)
	}
	_ = lastTestAuthHeader

	// Invalid URL / regex in PUT /api/mtt/settings returns 400 Bad Request
	badPutReq := httptest.NewRequest(http.MethodPut, "/api/mtt/settings", strings.NewReader(`{"metatube_url":"ftp://bad.host"}`))
	badPutReq.Header.Set("Authorization", "Bearer "+extTok)
	badPutRec := httptest.NewRecorder()
	adminMux.ServeHTTP(badPutRec, badPutReq)
	if badPutRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid metatube_url, got %d %s", badPutRec.Code, badPutRec.Body.String())
	}
	badReReq := httptest.NewRequest(http.MethodPut, "/api/mtt/settings", strings.NewReader(`{"cleaner_regexes":["[unclosed"]}`))
	badReReq.Header.Set("Authorization", "Bearer "+extTok)
	badReRec := httptest.NewRecorder()
	adminMux.ServeHTTP(badReRec, badReReq)
	if badReRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid cleaner_regexes, got %d %s", badReRec.Code, badReRec.Body.String())
	}

	// 6. M3 + M4: Pure-Kanji Japanese title NOT skipped on /v1/translate; ActorSubstitutions + CleanTitle has no duplicate actor
	rt2 := mod.Settings()
	rt2.ProxyURL = ""
	rt2.TranslateEnabled = true
	rt2.TranslateTitle = true
	rt2.TranslatePrimaryEngine = "googlefree"
	rt2.TitleTemplate = "[{number}] {title} ({actor})"
	rt2.ActorSubstitutions = map[string]string{"葵つかさ": "葵司"}
	if err := mod.UpdateSettings(rt2); err != nil {
		t.Fatalf("UpdateSettings rt2: %v", err)
	}

	// Pure-Kanji Japanese title ("人妻背徳日記") MUST be translated, NOT skipped!
	beforeCalls := translateCalls
	kanjiReq := httptest.NewRequest(http.MethodGet, "/v1/translate?to=zh-CN&q="+url.QueryEscape("人妻背徳日記"), nil)
	kanjiReq.RemoteAddr = "127.0.0.1:54321"
	kanjiRec := httptest.NewRecorder()
	gw.ServeHTTP(kanjiRec, kanjiReq)
	if kanjiRec.Code != http.StatusOK || translateCalls != beforeCalls+1 || !strings.Contains(kanjiRec.Body.String(), "[ZH] 人妻背徳日記") {
		t.Fatalf("pure-Kanji Japanese title must be translated, code=%d calls=%d body=%s", kanjiRec.Code, translateCalls, kanjiRec.Body.String())
	}

	// Actually-translated text persisted in SQLite IS passthrough on /v1/translate (with empty/auto from)
	passReq := httptest.NewRequest(http.MethodGet, "/v1/translate?to=zh-CN&q="+url.QueryEscape("[ZH] 人妻背徳日記"), nil)
	passReq.RemoteAddr = "127.0.0.1:54321"
	passRec := httptest.NewRecorder()
	gw.ServeHTTP(passRec, passReq)
	if passRec.Code != http.StatusOK || passRec.Header().Get("X-MTT-Translate-Engine") != "passthrough-already-translated" {
		t.Fatalf("expected SQLite HasTranslatedText passthrough, code=%d hdr=%q", passRec.Code, passRec.Header().Get("X-MTT-Translate-Engine"))
	}

	// M4: ActorSubstitutions runs AFTER CleanTitle so original trailing "葵つかさ" is stripped cleanly
	mvReq := httptest.NewRequest(http.MethodGet, "/v1/movies/FANZA/ssis00001", nil)
	mvReq.RemoteAddr = "127.0.0.1:54321"
	mvRec := httptest.NewRecorder()
	gw.ServeHTTP(mvRec, mvReq)
	if mvRec.Code != http.StatusOK {
		t.Fatalf("movie info failed: %d %s", mvRec.Code, mvRec.Body.String())
	}
	var mvResp struct {
		Data MovieInfo `json:"data"`
	}
	_ = json.Unmarshal(mvRec.Body.Bytes(), &mvResp)
	if strings.Contains(mvResp.Data.Title, "葵つかさ") || !strings.Contains(mvResp.Data.Title, "(葵司)") {
		t.Fatalf("expected CleanTitle to strip original actor before ActorSubstitutions (no duplicate), got title=%q", mvResp.Data.Title)
	}

	// 7. M14: ExtraRedactSecrets, HMACSecret, baidu-app-key, JSON secrets, db115_* redacted in log export
	hmacSec := mod.boot.HMACSecret
	if len(hmacSec) < 32 {
		t.Fatalf("expected auto-generated HMACSecret >= 32 chars, got %q", hmacSec)
	}
	mod.Store().AddEventLog("gateway", "info",
		`leak extra-super-secret-xyz `+hmacSec+` baidu-app-key=bdkey999999 {"api_key":"jsonsec1234"} db115_tok_abc12345`, nil)
	expReq := httptest.NewRequest(http.MethodGet, "/api/mtt/logs/export", nil)
	expReq.Header.Set("Authorization", "Bearer "+extTok)
	expRec := httptest.NewRecorder()
	adminMux.ServeHTTP(expRec, expReq)
	expBody := expRec.Body.String()
	for _, secret := range []string{"extra-super-secret-xyz", hmacSec, "bdkey999999", "jsonsec1234", "db115_tok_abc12345"} {
		if strings.Contains(expBody, secret) {
			t.Fatalf("log export leaked secret %q:\n%s", secret, expBody)
		}
	}

	// 8. StartGatewayServerWithWait closes channel only after shutdown finishes
	srvCtx, srvCancel := context.WithCancel(context.Background())
	srv, waitDone, err := mod.StartGatewayServerWithWait(srvCtx, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("StartGatewayServerWithWait: %v", err)
	}
	select {
	case <-waitDone:
		t.Fatal("waitDone closed before shutdown")
	default:
	}
	resp, err := http.Get("http://" + srv.Addr + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("gateway /healthz failed: %v %v", resp, err)
	}
	resp.Body.Close()
	srvCancel()
	select {
	case <-waitDone:
	case <-time.After(3 * time.Second):
		t.Fatal("waitDone did not close after srvCtx cancel")
	}

	// 9. H7: Standalone RotateAPIKey persists even before Setup, and login rate limit returns 429 on flood
	standaloneDir := t.TempDir()
	stStore, err := OpenStore(filepath.Join(standaloneDir, "auth.db"), filepath.Join(standaloneDir, "bak"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	stBoot := DefaultBootstrap()
	stBoot.DataDir = standaloneDir
	am1, err := NewAuthManager(stStore, stBoot, "hmac-standalone-test", nil)
	if err != nil {
		t.Fatalf("NewAuthManager 1: %v", err)
	}
	rotatedKey, err := am1.RotateAPIKey()
	if err != nil || !strings.HasPrefix(rotatedKey, "mtt_") {
		t.Fatalf("RotateAPIKey before Setup failed: key=%q err=%v", rotatedKey, err)
	}
	am2, err := NewAuthManager(stStore, stBoot, "hmac-standalone-test", nil)
	if err != nil {
		t.Fatalf("NewAuthManager 2: %v", err)
	}
	if am2.APIKey() != rotatedKey {
		t.Fatalf("rotated API key not persisted across reload: got=%q want=%q", am2.APIKey(), rotatedKey)
	}
	_ = stStore.Close()

	// Login rate limit: >10 rapid requests from same IP hit 429
	rateMod, err := New(Options{
		Bootstrap: &Bootstrap{
			DataDir:     t.TempDir(),
			InitialUser: "admin",
			InitialPass: "pass1234",
		},
		DevMockMetaTube:    true,
		DisableMaintenance: true,
	})
	if err != nil {
		t.Fatalf("New rateMod: %v", err)
	}
	defer rateMod.Close()
	ui := rateMod.AdminHandler()
	hit429 := false
	for i := 0; i < 15; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"wrong","password":"wrong"}`))
		req.RemoteAddr = "198.51.100.42:12345"
		rec := httptest.NewRecorder()
		ui.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			hit429 = true
			break
		}
	}
	if !hit429 {
		t.Fatal("expected 429 Too Many Requests after rapid login flood")
	}
}

func TestHardeningRegressions(t *testing.T) {
	// 1. *url.Error query-secret redaction: OpenAI key must NEVER leak in Translate error text
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := deadSrv.URL
	deadSrv.Close()

	rtDead := DefaultRuntimeSettings(DefaultBootstrap())
	rtDead.MetaTubeURL = deadURL
	rtDead.TranslatePrimaryEngine = "openai"
	rtDead.TranslateFallbackEngine = ""
	rtDead.TranslateOpenAIKey = "sk-must-never-leak-777777"

	cliDead := NewMetaTubeClient(deadURL, "", "", nil, NewResilienceManager(""))
	defer cliDead.Close()
	_, _, trErr := cliDead.Translate(context.Background(), "テスト", "ja", "zh-CN", rtDead, true)
	if trErr == nil {
		t.Fatal("expected error against closed server")
	}
	if strings.Contains(trErr.Error(), "sk-must-never-leak-777777") || strings.Contains(trErr.Error(), "openai-api-key") {
		t.Fatalf("Translate error leaked query secret: %v", trErr)
	}
	// Translation reachability failure must NOT open the global MetaTube scrape circuit breaker!
	if cliDead.IsCircuitOpen() {
		t.Fatal("translation failure must NOT trip global MetaTube circuit breaker")
	}

	// 2. Translation timeout must NOT trip global MetaTube circuit breaker
	slowTrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/translate" {
			select {
			case <-time.After(300 * time.Millisecond):
			case <-r.Context().Done():
			}
			return
		}
		writeMockJSON(w, http.StatusOK, map[string]any{"data": []MovieSearchResult{{ID: "ssis00001", Number: "SSIS-001", Provider: "FANZA"}}})
	}))
	defer slowTrSrv.Close()

	cliSlow := NewMetaTubeClient(slowTrSrv.URL, "", "", nil, NewResilienceManager(""))
	defer cliSlow.Close()
	rtSlow := DefaultRuntimeSettings(DefaultBootstrap())
	rtSlow.TranslatePrimaryEngine = "googlefree"
	rtSlow.TranslateFallbackEngine = ""
	toCtx, toCancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer toCancel()
	if _, _, err := cliSlow.Translate(toCtx, "遅い", "ja", "zh-CN", rtSlow, true); err == nil {
		t.Fatal("expected timeout error from slow translate")
	}
	if cliSlow.IsCircuitOpen() {
		t.Fatal("translation timeout must NOT open global circuit breaker")
	}
	if hits, err := cliSlow.SearchMovies(context.Background(), "SSIS-001", "", true); err != nil || len(hits) != 1 {
		t.Fatalf("SearchMovies after translation timeout failed: hits=%+v err=%v", hits, err)
	}

	// 3. SanitizeDiagnosticText scrubs IPv6 while preserving HH:MM:SS timestamps
	sanitized := SanitizeDiagnosticText("2026-12-31T15:50:06+08:00 dial tcp [2001:db8::1]:8080 from fe80::1 failed", nil)
	if !strings.Contains(sanitized, "15:50:06") {
		t.Fatalf("SanitizeDiagnosticText corrupted timestamp: %q", sanitized)
	}
	if strings.Contains(sanitized, "2001:db8::1") || strings.Contains(sanitized, "fe80::1") {
		t.Fatalf("SanitizeDiagnosticText failed to redact IPv6: %q", sanitized)
	}

	// 4. Standalone handleDBBackup succeeds with 200, HEAD /v1/images/* works, and Setup rejects '|' in username
	mod, err := New(Options{
		Bootstrap: &Bootstrap{
			DataDir: t.TempDir(),
			APIKey:  "mtt_regression_key",
		},
		DevMockMetaTube:    true,
		DisableMaintenance: true,
	})
	if err != nil {
		t.Fatalf("New standalone: %v", err)
	}
	defer mod.Close()

	if _, err := mod.Auth().Setup("bad|user", "password123"); err == nil {
		t.Fatal("Setup must reject username containing '|'")
	}

	ui := mod.AdminHandler()
	bakReq := httptest.NewRequest(http.MethodPost, "/api/v1/db/backup", nil)
	bakReq.Header.Set("X-API-Key", "mtt_regression_key")
	bakRec := httptest.NewRecorder()
	ui.ServeHTTP(bakRec, bakReq)
	if bakRec.Code != http.StatusOK || !strings.Contains(bakRec.Body.String(), `"path"`) {
		t.Fatalf("standalone /api/v1/db/backup failed: %d %s", bakRec.Code, bakRec.Body.String())
	}

	gw := mod.GatewayHandler()
	headImgReq := httptest.NewRequest(http.MethodHead, "/v1/images/primary/FANZA/ssis00001", nil)
	headImgReq.RemoteAddr = "127.0.0.1:54321"
	headImgRec := httptest.NewRecorder()
	gw.ServeHTTP(headImgRec, headImgReq)
	if headImgRec.Code != http.StatusOK || headImgRec.Body.Len() != 0 || headImgRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("HEAD /v1/images/* failed: code=%d bodyLen=%d headers=%v", headImgRec.Code, headImgRec.Body.Len(), headImgRec.Header())
	}
}
