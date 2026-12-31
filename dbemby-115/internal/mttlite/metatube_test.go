package mttlite

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMetaTubeClientSearchTranslateProxyAnd429Backoff(t *testing.T) {
	ms := NewMockMetaTubeServer("secret-tok")
	defer ms.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "mtt.db"), filepath.Join(dir, "bak"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	rm := NewResilienceManager(filepath.Join(dir, "cache"))
	cli := NewMetaTubeClient(ms.URL(), "secret-tok", "", store, rm)

	ctx := context.Background()

	// 1. Health check
	info, err := cli.Health(ctx)
	if err != nil || info.App != "metatube" {
		t.Fatalf("Health failed: %+v err=%v", info, err)
	}

	// 2. Maker-prefix fallback search
	parsed := ParsePath("/dl/200GANA-2348.mp4", DefaultCleanerConfig())
	hits, err := cli.SearchMovieWithFallback(ctx, parsed, "", "", "")
	if err != nil || len(hits) == 0 || hits[0].Provider != "MGS" {
		t.Fatalf("SearchMovieWithFallback failed: hits=%+v err=%v", hits, err)
	}

	// 3. Translation SQLite cache dedup + <think> tag stripping
	rt := DefaultRuntimeSettings(DefaultBootstrap())
	rt.TranslatePrimaryEngine = "googlefree"
	ms.SetEmitThinkTagsOnce(true)
	tr1, _, err := cli.Translate(ctx, "テスト作品", "ja", "zh-CN", rt, false)
	if err != nil || tr1 != "[ZH] テスト作品" {
		t.Fatalf("Translate 1 failed (think tags stripped?): %q err=%v", tr1, err)
	}
	tr2, eng2, err := cli.Translate(ctx, "テスト作品", "ja", "zh-CN", rt, false)
	if err != nil || tr2 != tr1 || ms.TranslateCount() != 1 || !strings.Contains(eng2, "cache") {
		t.Fatalf("Translate cache miss: tr2=%q eng=%q upstreamCalls=%d", tr2, eng2, ms.TranslateCount())
	}

	// 4. Image disk proxy cache MISS -> HIT
	h := cli.ProxyHandler("/proxy/metatube")
	req1 := httptest.NewRequest(http.MethodGet, "/proxy/metatube/v1/images/primary/FANZA/ssis00001?pos=0.5&sig=abc", nil)
	rec1 := httptest.NewRecorder()
	h(rec1, req1)
	if rec1.Code != http.StatusOK || rec1.Header().Get("X-MTT-Cache") != "MISS" {
		t.Fatalf("proxy 1 failed: code=%d cache=%s", rec1.Code, rec1.Header().Get("X-MTT-Cache"))
	}
	req2 := httptest.NewRequest(http.MethodGet, "/proxy/metatube/v1/images/primary/FANZA/ssis00001?pos=0.5&sig=abc", nil)
	rec2 := httptest.NewRecorder()
	h(rec2, req2)
	if rec2.Code != http.StatusOK || rec2.Header().Get("X-MTT-Cache") != "HIT" {
		t.Fatalf("proxy 2 should hit disk cache: code=%d cache=%s", rec2.Code, rec2.Header().Get("X-MTT-Cache"))
	}

	// 5. 429 Retry-After backoff prevents immediate upstream hammering
	ms.SetFail429Once(true)
	_, _, err = cli.Translate(ctx, "429テスト", "ja", "zh-CN", rt, true)
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("expected 429 error, got %v", err)
	}
	callsAfter429 := ms.TranslateCount()
	_, _, err = cli.Translate(ctx, "429テスト2", "ja", "zh-CN", rt, true)
	if err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("expected immediate backoff error without upstream hit, got %v", err)
	}
	if ms.TranslateCount() != callsAfter429 {
		t.Fatalf("expected backoff to block upstream call, calls went %d -> %d", callsAfter429, ms.TranslateCount())
	}

	// 6. Bounded cache eviction & PruneExpired
	rm.SetMaxEntriesPerDomain(3)
	rm.ClearDomain("metadata")
	rm.SetJSON("metadata", "k1", "v1", 10*time.Millisecond)
	time.Sleep(15 * time.Millisecond)
	for _, k := range []string{"k2", "k3", "k4", "k5"} {
		rm.SetJSON("metadata", k, k, time.Hour)
		time.Sleep(2 * time.Millisecond)
	}
	var dummy string
	if rm.GetJSON("metadata", "k1", &dummy) || rm.GetJSON("metadata", "k2", &dummy) {
		t.Fatal("expected expired k1 and oldest k2 to be evicted under maxEntries=3")
	}
	if !rm.GetJSON("metadata", "k5", &dummy) {
		t.Fatal("expected newest k5 to remain cached")
	}
	rm.SetJSON("trailers", "short", "x", 5*time.Millisecond)
	time.Sleep(10 * time.Millisecond)
	if pruned := rm.PruneExpired(); pruned < 1 {
		t.Fatalf("expected PruneExpired to remove expired trailer entry, got %d", pruned)
	}
}

func TestMetaTubeCircuitBreakerDisabledFallbackAndSVGReject(t *testing.T) {
	dir := t.TempDir()
	rm := NewResilienceManager(filepath.Join(dir, "cache"))

	// 1. Reachability circuit breaker opens on dial/refused failure and recovers via Health or Reconfigure
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := closedSrv.URL
	closedSrv.Close()

	cli := NewMetaTubeClient(deadURL, "tok", "", nil, rm)
	defer cli.CloseIdleConnections()

	if cli.IsCircuitOpen() {
		t.Fatal("circuit should initially be closed")
	}

	// Caller cancel must NOT open circuit
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = cli.SearchMovies(cancelledCtx, "SSIS-001", "", true)
	if cli.IsCircuitOpen() {
		t.Fatal("caller context.Canceled must NOT trip circuit breaker")
	}

	// Connection refused opens circuit for 60s
	if _, err := cli.SearchMovies(context.Background(), "SSIS-001", "", true); err == nil {
		t.Fatal("expected error against closed server")
	}
	if !cli.IsCircuitOpen() {
		t.Fatal("expected circuit breaker to open after dial/connection-refused failure")
	}

	// Fast-fail while circuit is open
	if _, err := cli.SearchMovies(context.Background(), "SSIS-002", "", true); err == nil || !strings.Contains(err.Error(), "circuit breaker open") {
		t.Fatalf("expected fast-fail circuit breaker error, got %v", err)
	}

	// Reconfigure resets circuit immediately
	liveMock := NewMockMetaTubeServer("live-tok")
	defer liveMock.Close()
	cli.Reconfigure(liveMock.URL(), "live-tok", "")
	if cli.IsCircuitOpen() {
		t.Fatal("expected Reconfigure to reset circuit breaker")
	}

	// Force open again and verify Health probe (scope "system") bypasses open state and resets on HTTP response
	cli.openCircuit()
	if !cli.IsCircuitOpen() {
		t.Fatal("expected circuit open")
	}
	if info, err := cli.Health(context.Background()); err != nil || info == nil {
		t.Fatalf("expected Health probe to recover open circuit, got info=%+v err=%v", info, err)
	}
	if cli.IsCircuitOpen() {
		t.Fatal("expected Health HTTP response to reset circuit breaker")
	}

	// 2. SearchMovieWithFallbackFiltered skips disabled provider on variant 1 and matches enabled provider on variant 2
	var variantHits []string
	varSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := strings.ToUpper(r.URL.Query().Get("q"))
		variantHits = append(variantHits, q)
		switch q {
		case "200GANA-2348":
			writeMockJSON(w, http.StatusOK, map[string]any{
				"data": []MovieSearchResult{
					{ID: "mgs-1", Number: "200GANA-2348", Provider: "MGS"},
				},
			})
		case "GANA-2348":
			writeMockJSON(w, http.StatusOK, map[string]any{
				"data": []MovieSearchResult{
					{ID: "fanza-1", Number: "GANA-2348", Provider: "FANZA"},
				},
			})
		default:
			writeMockJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "not found"}})
		}
	}))
	defer varSrv.Close()

	varCli := NewMetaTubeClient(varSrv.URL, "", "", nil, NewResilienceManager(""))
	defer varCli.CloseIdleConnections()
	parsed := ParsePath("/dl/200GANA-2348.mp4", DefaultCleanerConfig())
	hits, err := varCli.SearchMovieWithFallbackFiltered(context.Background(), parsed, "", "", "", []string{"MGS"})
	if err != nil || len(hits) != 1 || hits[0].Provider != "FANZA" {
		t.Fatalf("expected fallback to FANZA when MGS is disabled on variant 1, got hits=%+v err=%v queries=%v", hits, err, variantHits)
	}

	// 3. ProxyHandler rejects SVG/HTML and never writes them to disk; sets X-Content-Type-Options: nosniff
	svgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	}))
	defer svgSrv.Close()

	svgRM := NewResilienceManager(filepath.Join(dir, "svg-cache"))
	svgCli := NewMetaTubeClient(svgSrv.URL, "", "", nil, svgRM)
	defer svgCli.CloseIdleConnections()

	svgRec := httptest.NewRecorder()
	svgCli.ProxyHandler("")(svgRec, httptest.NewRequest(http.MethodGet, "/v1/images/primary/FANZA/xss01", nil))
	if svgRec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 rejecting SVG image payload, got %d body=%q", svgRec.Code, svgRec.Body.String())
	}
	if svgRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff, got %q", svgRec.Header().Get("X-Content-Type-Options"))
	}
	if _, ok := svgRM.GetImageDisk("/v1/images/primary/FANZA/xss01"); ok {
		t.Fatal("SVG payload must NEVER be cached on disk")
	}

	// 4. ResilienceManager GetJSON updates LRU lastAccess so hot entry survives eviction
	lruRM := NewResilienceManager("")
	lruRM.SetMaxEntriesPerDomain(2)
	lruRM.SetJSON("metadata", "hot", "v1", time.Hour)
	time.Sleep(5 * time.Millisecond)
	lruRM.SetJSON("metadata", "cold", "v2", time.Hour)
	time.Sleep(5 * time.Millisecond)
	var out string
	if !lruRM.GetJSON("metadata", "hot", &out) {
		t.Fatal("expected hot hit")
	}
	time.Sleep(5 * time.Millisecond)
	lruRM.SetJSON("metadata", "newest", "v3", time.Hour)
	if !lruRM.GetJSON("metadata", "hot", &out) {
		t.Fatal("expected recently accessed 'hot' entry to survive LRU eviction over 'cold'")
	}
	if lruRM.GetJSON("metadata", "cold", &out) {
		t.Fatal("expected least-recently-used 'cold' entry to be evicted")
	}
}
