package mttlite

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTrailerMP4RangeHLSRewriteProbeAndCooldown(t *testing.T) {
	tmp := t.TempDir()
	store, err := OpenStore(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	mock := NewMockMetaTubeServer("tok-trailer")
	defer mock.Close()

	rt := DefaultRuntimeSettings(DefaultBootstrap())
	rt.MetaTubeURL = mock.URL()
	rt.MetaTubeToken = "tok-trailer"
	rt.TrailerProxyMode = true

	rm := NewResilienceManager(filepath.Join(tmp, "cache"))
	client := NewMetaTubeClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)
	svc := NewTrailerService(client, "test-hmac-secret-1234", rt)
	svc.SetAllowPrivateMediaForTest(true)

	// 1. HMAC Sign / Verify helpers (Stream & Segment)
	streamSig := svc.SignStream("SSIS-001", "FANZA", "ssis00001")
	if !svc.VerifyStream("ssis-001", "FANZA", "ssis00001", streamSig) {
		t.Fatal("VerifyStream failed for valid signature")
	}
	if svc.VerifyStream("SSIS-001", "FANZA", "ssis00001", "forged-sig") {
		t.Fatal("VerifyStream should reject forged signature")
	}
	segSig := svc.SignSegment("https://example.com/a.ts", "https://www.dmm.co.jp/")
	if !svc.VerifySegment("https://example.com/a.ts", "https://www.dmm.co.jp/", segSig) {
		t.Fatal("VerifySegment failed for valid signature")
	}
	if svc.VerifySegment("https://example.com/a.ts", "https://evil.test/", segSig) {
		t.Fatal("VerifySegment should reject mismatched referer")
	}

	// 2. Dynamic STRM URL generation
	strmURL := svc.BuildDynamicSTRMURL("http://mtt:9300", "SSIS-001", "FANZA", "ssis00001")
	if !strings.Contains(strmURL, "/api/v1/trailers/stream/SSIS-001?") || !strings.Contains(strmURL, "sig=") {
		t.Fatalf("unexpected dynamic STRM URL: %s", strmURL)
	}

	// 3. MP4 Range passthrough (206 Partial Content) + HEAD support
	req := httptest.NewRequest(http.MethodGet, "/api/v1/trailers/stream/SSIS-001?provider=FANZA&id=ssis00001", nil)
	req.Header.Set("Range", "bytes=0-15")
	rec := httptest.NewRecorder()
	svc.ServeStream(rec, req, "SSIS-001", "http://mtt:9300")
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 16 {
		t.Fatalf("expected 16 ranged bytes, got %d", rec.Body.Len())
	}
	if rec.Header().Get("X-MTT-Trailer-Source") != "FANZA" {
		t.Fatalf("expected X-MTT-Trailer-Source=FANZA, got %q", rec.Header().Get("X-MTT-Trailer-Source"))
	}

	// Verified winner cached on 2nd Range seek
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/trailers/stream/SSIS-001?provider=FANZA&id=ssis00001", nil)
	req2.Header.Set("Range", "bytes=16-31")
	rec2 := httptest.NewRecorder()
	svc.ServeStream(rec2, req2, "SSIS-001", "http://mtt:9300")
	if rec2.Code != http.StatusPartialContent || rec2.Body.Len() != 16 {
		t.Fatalf("expected cached winner 206 (16B), got %d (%dB)", rec2.Code, rec2.Body.Len())
	}

	// 4. HLS .m3u8 manifest rewriting + signed segment fetch + 403 forgery + no-cache check
	hlsReq := httptest.NewRequest(http.MethodGet, "/api/v1/trailers/stream/200GANA-2348?provider=MGS&id=200gana-2348", nil)
	hlsRec := httptest.NewRecorder()
	svc.ServeStream(hlsRec, hlsReq, "200GANA-2348", "http://mtt:9300")
	if hlsRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for HLS playlist, got %d (%s)", hlsRec.Code, hlsRec.Body.String())
	}
	body := hlsRec.Body.String()
	if !strings.Contains(body, "http://mtt:9300/api/v1/trailers/segment?") || !strings.Contains(body, "sig=") {
		t.Fatalf("HLS playlist not rewritten with signed segment proxy URLs:\n%s", body)
	}
	if hlsRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store for HLS, got %q", hlsRec.Header().Get("Cache-Control"))
	}

	// HLS must NEVER be cached persistently
	var cachedHLS []TrailerCandidate
	if client.Resilience().GetJSON("trailers", "tr:200GANA-2348:mgs:200gana-2348", &cachedHLS) {
		t.Fatal("HLS stream should NEVER be cached persistently")
	}

	// Fetch first rewritten segment
	var segURL string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "http://mtt:9300/api/v1/trailers/segment?") {
			segURL = strings.TrimSpace(line)
			break
		}
	}
	if segURL == "" {
		t.Fatal("no rewritten segment URL found")
	}
	parsedSeg, _ := url.Parse(segURL)
	segRec := httptest.NewRecorder()
	svc.ServeSegment(segRec, httptest.NewRequest(http.MethodGet, parsedSeg.RequestURI(), nil), "http://mtt:9300")
	if segRec.Code != http.StatusOK || segRec.Body.Len() < 1024 {
		t.Fatalf("signed HLS segment proxy failed: status=%d len=%d", segRec.Code, segRec.Body.Len())
	}

	// Forged signature MUST return 403 Forbidden
	badSegRec := httptest.NewRecorder()
	svc.ServeSegment(badSegRec, httptest.NewRequest(http.MethodGet, "/api/v1/trailers/segment?u=http://example.com/a.ts&sig=bad", nil), "http://mtt:9300")
	if badSegRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for forged segment signature, got %d", badSegRec.Code)
	}

	// 5. Parallel Range: bytes=0-0 probe picks highest live rung when top rung 404s
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hhb.mp4":
			http.NotFound(w, r)
		case "/hmb.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte{0x00})
		case "/sm.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte{0x00})
		}
	}))
	defer probeSrv.Close()

	best, ok := svc.probeBestCandidate(context.Background(), []TrailerCandidate{
		{Provider: "FANZA", URL: probeSrv.URL + "/hhb.mp4", Type: "mp4", Quality: "hhb", Rank: 1},
		{Provider: "FANZA", URL: probeSrv.URL + "/hmb.mp4", Type: "mp4", Quality: "hmb", Rank: 2},
		{Provider: "FANZA", URL: probeSrv.URL + "/sm.mp4", Type: "mp4", Quality: "sm", Rank: 3},
	})
	if !ok || best.Quality != "hmb" {
		t.Fatalf("expected parallel probe to select hmb when hhb 404s, got ok=%v cand=%+v", ok, best)
	}

	// 6. Cooldown mechanism
	svc.MarkCooldown("FANZA")
	if !svc.IsCoolingDown("fanza") {
		t.Fatal("expected FANZA to be in cooldown")
	}
	if snap := svc.CooldownSnapshot(); len(snap) != 1 {
		t.Fatalf("expected 1 active cooldown, got %+v", snap)
	}
	svc.ClearCooldowns()
	if svc.IsCoolingDown("FANZA") {
		t.Fatal("expected cooldown cleared")
	}

	// 7. Dead r18.com -> live cc3001.dmm.co.jp rescue & FANZA /pv/ hhb upgrade (preserving query strings)
	rescued := svc.expandDMM(TrailerCandidate{
		Provider: "JAV321",
		ID:       "ipx00177",
		URL:      "http://awspv3001.r18.com/litevideo/freepv/i/ipx/ipx00177/ipx00177_dmb_w.mp4?token=abc&exp=999",
	})
	if len(rescued) < 4 || rescued[0].URL != "https://cc3001.dmm.co.jp/litevideo/freepv/i/ipx/ipx00177/ipx00177_hhb_w.mp4?token=abc&exp=999" {
		t.Fatalf("unexpected r18.com rescue candidates: %+v", rescued)
	}
	upgraded := svc.expandDMM(TrailerCandidate{
		Provider: "FANZA",
		ID:       "sone00400",
		URL:      "https://tencc3001.dmm.co.jp/pv/TOK123/sone00400mhb.mp4?sig=xyz",
	})
	if len(upgraded) < 3 ||
		upgraded[0].URL != "https://tencc3001.dmm.co.jp/pv/TOK123/sone00400hhb.mp4?sig=xyz" ||
		upgraded[1].URL != "https://tencc3001.dmm.co.jp/pv/TOK123/sone00400hmb.mp4?sig=xyz" {
		t.Fatalf("unexpected FANZA /pv/ 1080p upgrade candidates: %+v", upgraded)
	}
}

func TestTrailerSSRFRejectionClientCancelAndResolveBestMP4Options(t *testing.T) {
	tmp := t.TempDir()
	store, err := OpenStore(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	mock := NewMockMetaTubeServer("tok-ssrf")
	defer mock.Close()

	rt := DefaultRuntimeSettings(DefaultBootstrap())
	rt.MetaTubeURL = mock.URL()
	rt.MetaTubeToken = "tok-ssrf"
	rt.TrailerProxyMode = true

	rm := NewResilienceManager(filepath.Join(tmp, "cache"))
	client := NewMetaTubeClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)

	// 1. Default allowPrivateForTest == false blocks SSRF in HLS manifest rewrite & ServeSegment & probing
	strictSvc := NewTrailerService(client, "ssrf-secret-1234", rt)

	baseURL, _ := url.Parse("https://cdn.example.com/hls/master.m3u8")
	for _, badManifest := range []string{
		"#EXTM3U\n#EXTINF:6.0,\nhttp://127.0.0.1/secret.ts\n",
		"#EXTM3U\n#EXTINF:6.0,\nhttp://169.254.169.254/latest/meta-data/\n",
		"#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"http://10.0.0.1/key.bin\"\nhttps://cdn.example.com/seg0.ts\n",
		"#EXTM3U\n#EXTINF:6.0,\nfile:///etc/passwd\n",
		"#EXTM3U\n#EXTINF:6.0,\nhttp://user:pass@cdn.example.com/seg0.ts\n",
	} {
		rewritten, err := strictSvc.rewriteHLSManifest(badManifest, baseURL, "https://www.dmm.co.jp/", "http://mtt:9300")
		if err == nil || strings.Contains(rewritten, "/api/v1/trailers/segment") {
			t.Fatalf("expected SSRF HLS manifest to be rejected, got err=%v rewritten=%q", err, rewritten)
		}
	}

	// Even with a valid HMAC signature & future exp, ServeSegment must re-validate and reject private IPs
	futureExp := time.Now().Add(time.Hour).Unix()
	privTarget := "http://127.0.0.1:8080/internal"
	privSig := strictSvc.SignSegmentWithExp(privTarget, "", futureExp)
	q := url.Values{}
	q.Set("u", privTarget)
	q.Set("exp", "9999999999") // wrong exp -> invalid sig
	q.Set("sig", privSig)
	recBadExp := httptest.NewRecorder()
	strictSvc.ServeSegment(recBadExp, httptest.NewRequest(http.MethodGet, "/api/v1/trailers/segment?"+q.Encode(), nil), "http://mtt:9300")
	if recBadExp.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on mismatched exp, got %d", recBadExp.Code)
	}

	expiredExp := time.Now().Add(-time.Minute).Unix()
	expiredSig := strictSvc.SignSegmentWithExp("https://cdn.example.com/a.ts", "", expiredExp)
	if strictSvc.VerifySegmentWithExp("https://cdn.example.com/a.ts", "", strconv.FormatInt(expiredExp, 10), expiredSig) {
		t.Fatal("VerifySegmentWithExp should reject expired timestamp")
	}

	// Build query cleanly via rewriteHLSManifest with allowPrivate=true, then serve on strictSvc (allowPrivate=false)!
	permSvc := NewTrailerService(client, "ssrf-secret-1234", rt)
	permSvc.SetAllowPrivateMediaForTest(true)
	localManifest := "#EXTM3U\n#EXTINF:6.0,\n" + mock.URL() + "/media/hls/gana2348/seg0.ts\n"
	permOut, err := permSvc.rewriteHLSManifest(localManifest, baseURL, "", "http://mtt:9300")
	if err != nil {
		t.Fatalf("expected allowPrivate=true to rewrite local URL, got %v", err)
	}
	var signedLocalSeg string
	for _, ln := range strings.Split(permOut, "\n") {
		if strings.HasPrefix(ln, "http://mtt:9300/api/v1/trailers/segment?") {
			signedLocalSeg = strings.TrimSpace(ln)
			break
		}
	}
	if signedLocalSeg == "" || !strings.Contains(signedLocalSeg, "exp=") {
		t.Fatalf("expected signed segment URL with exp=, got %q", permOut)
	}
	parsedLocalSeg, _ := url.Parse(signedLocalSeg)
	// Serve on strictSvc (allowPrivate=false) -> MUST be blocked with 403!
	recBlocked := httptest.NewRecorder()
	strictSvc.ServeSegment(recBlocked, httptest.NewRequest(http.MethodGet, parsedLocalSeg.RequestURI(), nil), "http://mtt:9300")
	if recBlocked.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when strict ServeSegment blocks private IP, got %d", recBlocked.Code)
	}

	// ServeSegment Range header forwarding (when allowed in test)
	rangeSegReq := httptest.NewRequest(http.MethodGet, parsedLocalSeg.RequestURI(), nil)
	rangeSegReq.Header.Set("Range", "bytes=0-15")
	rangeSegRec := httptest.NewRecorder()
	permSvc.ServeSegment(rangeSegRec, rangeSegReq, "http://mtt:9300")
	if rangeSegRec.Code != http.StatusOK && rangeSegRec.Code != http.StatusPartialContent {
		t.Fatalf("ServeSegment failed: %d", rangeSegRec.Code)
	}

	// 2. ServeStream client cancel (context.Canceled) must NOT trigger provider cooldown!
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer slowSrv.Close()

	mock.mu.Lock()
	mock.movies["FANZA:slow00001"] = MovieInfo{
		ID:              "slow00001",
		Number:          "SLOW-001",
		Provider:        "FANZA",
		PreviewVideoURL: slowSrv.URL + "/slow.mp4",
	}
	mock.mu.Unlock()

	cancelCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()
	cancelReq := httptest.NewRequest(http.MethodGet, "/api/v1/trailers/stream/SLOW-001?provider=FANZA&id=slow00001", nil).WithContext(cancelCtx)
	cancelRec := httptest.NewRecorder()
	permSvc.ServeStream(cancelRec, cancelReq, "SLOW-001", "http://mtt:9300")
	if permSvc.IsCoolingDown("FANZA") {
		t.Fatal("client context.Canceled must NOT trigger provider cooldown on FANZA")
	}

	// 3. ResolveBestMP4WithOptions: dead candidate fails probe, is NOT cached as winner, sets negative cache,
	//    and forceRefresh bypasses negative cache once upstream recovers!
	var serveDead = true
	flakySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveDead {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte{0x00})
	}))
	defer flakySrv.Close()

	mock.mu.Lock()
	mock.movies["FANZA:dead00001"] = MovieInfo{
		ID:              "dead00001",
		Number:          "DEAD-001",
		Provider:        "FANZA",
		PreviewVideoURL: flakySrv.URL + "/dead.mp4",
	}
	mock.mu.Unlock()

	if cand, err := permSvc.ResolveBestMP4WithOptions(context.Background(), "DEAD-001", false); err == nil || cand != nil {
		t.Fatalf("expected dead MP4 candidate to fail probe and not be returned, got cand=%+v err=%v", cand, err)
	}
	if _, ok := permSvc.getWinner("winmp4:DEAD-001"); ok {
		t.Fatal("dead MP4 URL must NOT be cached in winner map")
	}

	// Now upstream recovers, but negative cache (15m) still blocks non-force call; forceRefresh=true succeeds!
	serveDead = false
	if cand, err := permSvc.ResolveBestMP4WithOptions(context.Background(), "DEAD-001", false); err == nil || cand != nil {
		t.Fatalf("expected negative cache hit on non-force call, got cand=%+v err=%v", cand, err)
	}
	cand, err := permSvc.ResolveBestMP4WithOptions(context.Background(), "DEAD-001", true)
	if err != nil || cand == nil || cand.Provider != "FANZA" {
		t.Fatalf("expected forceRefresh=true to resolve recovered MP4, got cand=%+v err=%v", cand, err)
	}
	// Winner populated in BOTH winmp4: and win: keys!
	if _, ok := permSvc.getWinner("win:DEAD-001:fanza:dead00001"); !ok {
		t.Fatal("expected ResolveBestMP4WithOptions to also populate ServeStream winner key")
	}
}

func TestTrailerXSSModeProxyAndExpiringSignature(t *testing.T) {
	tmp := t.TempDir()
	store, err := OpenStore(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	mock := NewMockMetaTubeServer("tok-xss")
	defer mock.Close()

	htmlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><script>alert(1)</script></html>"))
	}))
	defer htmlSrv.Close()

	mock.mu.Lock()
	mock.movies["FANZA:xss00001"] = MovieInfo{
		ID:              "xss00001",
		Number:          "XSS-001",
		Provider:        "FANZA",
		PreviewVideoURL: htmlSrv.URL + "/evil.mp4",
	}
	mock.mu.Unlock()

	rt := DefaultRuntimeSettings(DefaultBootstrap())
	rt.MetaTubeURL = mock.URL()
	rt.MetaTubeToken = "tok-xss"
	rt.TrailerProxyMode = true

	rm := NewResilienceManager(filepath.Join(tmp, "cache"))
	client := NewMetaTubeClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)
	defer client.Close()
	svc := NewTrailerService(client, "test-secret-xyz", rt)
	svc.SetAllowPrivateMediaForTest(true)
	defer svc.CloseIdleConnections()

	// 1. Valid MP4 stream sets nosniff + CSP: sandbox
	okRec := httptest.NewRecorder()
	okReq := httptest.NewRequest(http.MethodGet, "/api/v1/trailers/stream/SSIS-001?provider=FANZA&id=ssis00001", nil)
	okReq.Header.Set("Range", "bytes=0-15")
	svc.ServeStream(okRec, okReq, "SSIS-001", "http://mtt:9300")
	if okRec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206, got %d", okRec.Code)
	}
	if okRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header: %q", okRec.Header().Get("X-Content-Type-Options"))
	}
	if okRec.Header().Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("missing CSP sandbox header: %q", okRec.Header().Get("Content-Security-Policy"))
	}

	// 2. Upstream text/html payload MUST be rejected with 502 (never proxied as HTML)
	xssRec := httptest.NewRecorder()
	xssReq := httptest.NewRequest(http.MethodGet, "/api/v1/trailers/stream/XSS-001?provider=FANZA&id=xss00001", nil)
	svc.ServeStream(xssRec, xssReq, "XSS-001", "http://mtt:9300")
	if xssRec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 rejecting text/html stream, got %d ct=%q body=%q", xssRec.Code, xssRec.Header().Get("Content-Type"), xssRec.Body.String())
	}

	// 3. When TrailerProxyMode is false, unsigned ?mode=proxy MUST return 403 Forbidden
	rtNoProxy := rt.Clone()
	rtNoProxy.TrailerProxyMode = false
	svc.ApplySettings(rtNoProxy)

	forbidRec := httptest.NewRecorder()
	forbidReq := httptest.NewRequest(http.MethodGet, "/api/v1/trailers/stream/SSIS-001?provider=FANZA&id=ssis00001&mode=proxy", nil)
	svc.ServeStream(forbidRec, forbidReq, "SSIS-001", "http://mtt:9300")
	if forbidRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized ?mode=proxy when TrailerProxyMode=false, got %d", forbidRec.Code)
	}

	// 4. Expiring signed proxy URL authorizes mode=proxy cleanly, rejects tampered mode & expired exp
	signedURL := svc.BuildExpiringSTRMURL("http://mtt:9300", "SSIS-001", "FANZA", "ssis00001", true, time.Hour)
	u, err := url.Parse(signedURL)
	if err != nil {
		t.Fatalf("parse signedURL: %v", err)
	}
	q := u.Query()
	valid, signedProxy := svc.VerifyStreamRequest("SSIS-001", q.Get("provider"), q.Get("id"), q.Get("mode"), q.Get("exp"), q.Get("sig"))
	if !valid || !signedProxy {
		t.Fatalf("expected valid=true signedProxy=true for expiring proxy URL, got valid=%v signedProxy=%v", valid, signedProxy)
	}
	if v2, _ := svc.VerifyStreamRequest("SSIS-001", q.Get("provider"), q.Get("id"), "redirect", q.Get("exp"), q.Get("sig")); v2 {
		t.Fatal("tampered mode must fail VerifyStreamRequest")
	}
	expPast := strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10)
	sigPast := svc.SignStreamWithOptions("SSIS-001", "FANZA", "ssis00001", "proxy", time.Now().Add(-time.Minute).Unix())
	if v3, _ := svc.VerifyStreamRequest("SSIS-001", "FANZA", "ssis00001", "proxy", expPast, sigPast); v3 {
		t.Fatal("expired stream URL must fail VerifyStreamRequest")
	}

	// 5. Empty HMAC secret fails closed
	emptySvc := NewTrailerService(client, "", rt)
	defer emptySvc.CloseIdleConnections()
	if emptySvc.Sign("abc") != "" || emptySvc.Verify("abc", "") || emptySvc.VerifyStream("SSIS-001", "", "", "") {
		t.Fatal("empty HMAC secret must fail closed")
	}
}
