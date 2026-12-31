package avscan

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memoryMetaStore struct {
	mu   sync.RWMutex
	data map[string]string
}

func newMemoryMetaStore() *memoryMetaStore {
	return &memoryMetaStore{data: make(map[string]string)}
}

func (m *memoryMetaStore) GetMeta(key, def string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if v, ok := m.data[key]; ok {
		return v
	}
	return def
}

func (m *memoryMetaStore) SetMeta(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = value
	return nil
}

type mockLibraryLookup struct {
	items map[string][]LibraryItem
}

func (m *mockLibraryLookup) LookupBatch(normCodes []string) map[string][]LibraryItem {
	out := make(map[string][]LibraryItem)
	for _, code := range normCodes {
		if list, ok := m.items[code]; ok {
			out[code] = list
		}
	}
	return out
}

type mockMetadataLookup struct {
	summaries map[string]WorkSummary
}

func (m *mockMetadataLookup) GetSummary(normCode string) (WorkSummary, bool) {
	s, ok := m.summaries[normCode]
	return s, ok
}

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }
func boolPtr(b bool) *bool    { return &b }

func TestSearchFullFlowAndEnrichment(t *testing.T) {
	var (
		gotOrigin      string
		gotReferer     string
		gotPartMime    string
		gotFilename    string
		gotFileLen     int
		gotFieldExists bool
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		gotOrigin = r.Header.Get("Origin")
		gotReferer = r.Header.Get("Referer")

		mr, err := r.MultipartReader()
		if err != nil {
			t.Errorf("MultipartReader error: %v", err)
			http.Error(w, "bad multipart", http.StatusBadRequest)
			return
		}
		for {
			part, pErr := mr.NextPart()
			if errors.Is(pErr, io.EOF) {
				break
			}
			if pErr != nil {
				t.Errorf("NextPart error: %v", pErr)
				return
			}
			if part.FormName() == "file" {
				gotFieldExists = true
				gotFilename = part.FileName()
				gotPartMime = part.Header.Get("Content-Type")
				data, _ := io.ReadAll(part)
				gotFileLen = len(data)
			}
			_ = part.Close()
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"results": [
				{
					"video_code": "dvdms912",
					"best_similarity": 92.76,
					"frames": [
						{"image_name": "DVDMS-912_01-26-09.jpg", "similarity": 92.76, "thumb": "/thumb/OFHiaViBYXK6PUMO/DVDMS-912/DVDMS-912_01-26-09.webp"},
						{"image_name": "DVDMS-912_cover_full.jpg", "similarity": 80.5, "thumb": "/thumb/FjCVpxJdlP1uwv4B/DVDMS-912/DVDMS-912_cover_full.webp"},
						{"image_name": "DVDMS-912_00-10-00.jpg", "similarity": 65.0, "thumb": ""},
						{"image_name": "DVDMS-912_00-20-00.jpg", "similarity": 60.0, "thumb": "/thumb/AbCdEfGh12345678/DVDMS-912/DVDMS-912_00-20-00.webp"}
					]
				},
				{
					"video_code": "ABP-984",
					"best_similarity": 74.2,
					"frames": [
						{"image_name": "ABP-984_00-33-11.jpg", "similarity": 74.2, "thumb": "/thumb/12345678ABCDEFGH/ABP-984/ABP-984_00-33-11.webp"}
					]
				},
				{
					"video_code": "SSIS-001",
					"best_similarity": 61.0,
					"frames": []
				}
			],
			"community": {"post_id": 42, "status": "solved"}
		}`))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	cfg.MaxVideos = 2
	cfg.MaxFramesPerVideo = 3

	svc, err := NewService(ServiceOptions{
		Config: cfg,
		LibraryLookup: &mockLibraryLookup{
			items: map[string][]LibraryItem{
				"DVDMS-912": {
					{PickCode: "pc123", FileName: "DVDMS-912.mp4", Size: 4294967296, Path: "/nsfw/DVDMS-912.mp4"},
				},
			},
		},
		MetadataLookup: &mockMetadataLookup{
			summaries: map[string]WorkSummary{
				"DVDMS-912": {
					Title:       "Original Title",
					TitleZh:     "中文标题",
					CoverURL:    "https://img.example/cover.jpg",
					ReleaseDate: "2024-01-15",
					Actors:      []string{"Actor A"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	pngBytes := makeTestPNG(t, 1280, 720, color.NRGBA{40, 120, 200, 255})
	resp, err := svc.Search(context.Background(), pngBytes, "shot.png", SearchOptions{
		ThumbProxyBase: "/api/avscan/thumb",
	})
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}

	if gotOrigin != srv.URL || gotReferer != srv.URL+"/" {
		t.Fatalf("headers Origin=%q Referer=%q, want %q / %q", gotOrigin, gotReferer, srv.URL, srv.URL+"/")
	}
	if !gotFieldExists || gotFilename != "shot.jpg" || gotPartMime != "image/jpeg" || gotFileLen < 100 {
		t.Fatalf("multipart mismatch: field=%v file=%q mime=%q len=%d", gotFieldExists, gotFilename, gotPartMime, gotFileLen)
	}
	if !resp.Compressed || resp.Width != 1024 || resp.Height != 576 || resp.Cached {
		t.Fatalf("unexpected image metadata: %+v", resp)
	}
	if len(resp.Results) != 2 {
		t.Fatalf("MaxVideos truncation failed: got %d, want 2", len(resp.Results))
	}

	first := resp.Results[0]
	if first.VideoCode != "dvdms912" || first.NormalizedCode != "DVDMS-912" || first.Tier != "high" {
		t.Fatalf("unexpected first work: %+v", first)
	}
	if !first.InLibrary || len(first.LibraryItems) != 1 || first.LibraryItems[0].PickCode != "pc123" {
		t.Fatalf("library enrichment failed: %+v", first)
	}
	if first.Work == nil || first.Work.TitleZh != "中文标题" || len(first.Work.Actors) != 1 {
		t.Fatalf("metadata enrichment failed: %+v", first.Work)
	}
	if len(first.Frames) != 3 {
		t.Fatalf("MaxFramesPerVideo truncation failed: got %d, want 3", len(first.Frames))
	}

	f0 := first.Frames[0]
	if f0.Timestamp != "01:26:09" || f0.IsCover || f0.Tier != "high" {
		t.Fatalf("frame 0 mismatch: %+v", f0)
	}
	wantThumbURL := srv.URL + "/thumb/OFHiaViBYXK6PUMO/DVDMS-912/DVDMS-912_01-26-09.webp"
	if f0.ThumbURL != wantThumbURL || !strings.HasPrefix(f0.ProxyThumbURL, "/api/avscan/thumb?path=") {
		t.Fatalf("frame 0 thumb URLs mismatch: thumb=%q proxy=%q", f0.ThumbURL, f0.ProxyThumbURL)
	}

	f1 := first.Frames[1]
	if f1.Timestamp != "封面" || !f1.IsCover || f1.Tier != "medium" {
		t.Fatalf("frame 1 cover mismatch: %+v", f1)
	}

	// Frame 2 has empty thumb from upstream -> MUST NOT synthesize tokenless URL!
	f2 := first.Frames[2]
	if f2.Tier != "low" || f2.ThumbPath != "" || f2.ThumbURL != "" || f2.ProxyThumbURL != "" {
		t.Fatalf("frame 2 unexpectedly synthesized thumb URL: %+v", f2)
	}

	if !strings.Contains(string(resp.Community), `"post_id": 42`) && !strings.Contains(string(resp.Community), `"post_id":42`) {
		t.Fatalf("community JSON missing: %s", string(resp.Community))
	}
}

func TestSearchCacheForceAndSingleflight(t *testing.T) {
	var hits atomic.Int32
	var delay atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d := time.Duration(delay.Load()); d > 0 {
			time.Sleep(d)
		}
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"video_code":"ABP-984","best_similarity":91.5,"frames":[]}]}`))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	svc, err := NewService(ServiceOptions{Config: cfg})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	img := makeTestPNG(t, 200, 200, color.NRGBA{10, 200, 30, 255})

	// 1. Cache MISS
	r1, err := svc.Search(context.Background(), img, "a.png", SearchOptions{})
	if err != nil || r1.Cached || hits.Load() != 1 {
		t.Fatalf("first search: err=%v cached=%v hits=%d", err, r1.Cached, hits.Load())
	}

	// 2. Cache HIT
	r2, err := svc.Search(context.Background(), img, "a.png", SearchOptions{})
	if err != nil || !r2.Cached || hits.Load() != 1 || r2.ImageSHA256 != r1.ImageSHA256 {
		t.Fatalf("second search should hit cache: err=%v cached=%v hits=%d", err, r2.Cached, hits.Load())
	}

	// 3. Force=true bypasses cache
	r3, err := svc.Search(context.Background(), img, "a.png", SearchOptions{Force: true})
	if err != nil || r3.Cached || hits.Load() != 2 {
		t.Fatalf("force search should bypass cache: err=%v cached=%v hits=%d", err, r3.Cached, hits.Load())
	}

	// 4. Concurrent singleflight dedup + detached context (cancelling 1 caller does not abort others)
	svc.ClearCache()
	hits.Store(0)
	delay.Store(int64(120 * time.Millisecond))

	const workers = 8
	var wg sync.WaitGroup
	var okCount atomic.Int32
	var cancelCount atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ctx := context.Background()
			var cancel context.CancelFunc
			if idx == 0 {
				ctx, cancel = context.WithTimeout(ctx, 15*time.Millisecond)
				defer cancel()
			}
			res, sErr := svc.Search(ctx, img, "a.png", SearchOptions{})
			if idx == 0 {
				if errors.Is(sErr, context.DeadlineExceeded) || errors.Is(sErr, context.Canceled) {
					cancelCount.Add(1)
				}
				return
			}
			if sErr != nil {
				t.Errorf("worker %d unexpected err: %v", idx, sErr)
				return
			}
			if len(res.Results) == 1 && res.Results[0].VideoCode == "ABP-984" {
				okCount.Add(1)
			}
		}(i)
	}
	wg.Wait()

	if hits.Load() != 1 {
		t.Fatalf("singleflight expected 1 upstream hit, got %d", hits.Load())
	}
	if cancelCount.Load() != 1 {
		t.Fatalf("expected cancelled caller to observe deadline exceeded, got %d", cancelCount.Load())
	}
	if okCount.Load() != workers-1 {
		t.Fatalf("expected %d remaining workers to succeed despite cancelled sibling, got %d", workers-1, okCount.Load())
	}
}

func TestSearchRateLimit429AndUpstreamErrors(t *testing.T) {
	var mode atomic.Int32 // 0=429, 1=200, 2=503
	var hits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch mode.Load() {
		case 0:
			w.Header().Set("Retry-After", "15")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"detail":"rate limit exceeded"}`))
		case 1:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"video_code":"MIDV-100","best_similarity":88.0,"frames":[]}]}`))
		case 2:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"detail":"inference worker busy"}`))
		}
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	svc, err := NewService(ServiceOptions{Config: cfg})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	img := makeTestPNG(t, 128, 128, color.NRGBA{200, 50, 50, 255})

	// 1. Upstream 429 triggers RateLimitError and records cooldown
	_, err = svc.Search(context.Background(), img, "x.png", SearchOptions{})
	var rlErr *RateLimitError
	if !errors.As(err, &rlErr) || rlErr.StatusCode != 429 || rlErr.Detail != "rate limit exceeded" || rlErr.RetryAfter != 15*time.Second {
		t.Fatalf("expected RateLimitError(429, 15s, rate limit exceeded), got %#v (%v)", rlErr, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}

	// 2. Second call during cooldown returns RateLimitError locally without hitting upstream
	_, err = svc.Search(context.Background(), img, "x.png", SearchOptions{})
	rlErr = nil
	if !errors.As(err, &rlErr) || rlErr.StatusCode != 429 || rlErr.RetryAfter <= 0 {
		t.Fatalf("expected local cooldown RateLimitError, got %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("cooldown should not hit upstream, got hits=%d", hits.Load())
	}

	// 3. ClearCache resets cooldown; next call succeeds
	mode.Store(1)
	svc.ClearCache()
	res, err := svc.Search(context.Background(), img, "x.png", SearchOptions{})
	if err != nil || len(res.Results) != 1 || res.Results[0].VideoCode != "MIDV-100" {
		t.Fatalf("expected success after ClearCache, got res=%+v err=%v", res, err)
	}

	// 4. Non-2xx detail propagation
	mode.Store(2)
	svc.ClearCache()
	_, err = svc.Search(context.Background(), img, "x.png", SearchOptions{})
	var upErr *UpstreamError
	if !errors.As(err, &upErr) || upErr.StatusCode != 503 || upErr.Detail != "inference worker busy" {
		t.Fatalf("expected UpstreamError(503, inference worker busy), got %#v (%v)", upErr, err)
	}
}

func TestThumbProxyAndValidation(t *testing.T) {
	webpPayload := makeWebPVP8(320, 180)
	var thumbHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		thumbHits.Add(1)
		if r.URL.Path == "/thumb/OFHiaViBYXK6PUMO/DVDMS-912/DVDMS-912_01-26-09.webp" {
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write(webpPayload)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	svc, err := NewService(ServiceOptions{Config: cfg})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	h := svc.Handler(nil)

	validPath := "/thumb/OFHiaViBYXK6PUMO/DVDMS-912/DVDMS-912_01-26-09.webp"
	// First fetch hits upstream
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/avscan/thumb?path="+validPath, nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid thumb status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "image/webp" || rec.Header().Get("Cache-Control") != "public, max-age=86400" {
		t.Fatalf("unexpected thumb headers: ct=%q cc=%q", rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"))
	}
	if !bytes.Equal(rec.Body.Bytes(), webpPayload) {
		t.Fatal("thumb payload mismatch")
	}

	// Second fetch hits in-memory cache
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/avscan/thumb?path="+validPath, nil))
	if rec2.Code != http.StatusOK || thumbHits.Load() != 1 {
		t.Fatalf("expected cached thumb hit: code=%d hits=%d", rec2.Code, thumbHits.Load())
	}

	// Reject tokenless, traversal, and absolute URLs with HTTP 400 (no upstream hit)
	badPaths := []string{
		"/thumb/DVDMS-912/DVDMS-912_01-26-09.webp",
		"/thumb/OFHiaViBYXK6PUMO/../etc/passwd.webp",
		"https://evil.example/thumb/OFHiaViBYXK6PUMO/DVDMS-912/a.webp",
		"/thumb/OFHiaViBYXK6PUMO/DVDMS-912/a.webp?extra=1",
	}
	for _, bp := range badPaths {
		rBad := httptest.NewRecorder()
		h.ServeHTTP(rBad, httptest.NewRequest(http.MethodGet, "/api/avscan/thumb?path="+bp, nil))
		if rBad.Code != http.StatusBadRequest {
			t.Fatalf("bad thumb path %q returned %d, want 400", bp, rBad.Code)
		}
	}
	if thumbHits.Load() != 1 {
		t.Fatalf("rejected thumb paths must not contact upstream, got hits=%d", thumbHits.Load())
	}
}

func TestSearchByURLSSRFBlocking(t *testing.T) {
	pngBytes := makeTestPNG(t, 128, 128, color.NRGBA{80, 160, 240, 255})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/img.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case "/search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"video_code":"IPX-534","best_similarity":94.1,"frames":[]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	svc, err := NewService(ServiceOptions{Config: cfg})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	blockedURLs := []string{
		"http://127.0.0.1/secret.png",
		"http://localhost/secret.png",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]/secret.png",
		"http://10.0.0.1/internal.png",
		"http://172.16.0.5/internal.png",
		"http://192.168.1.1/router.png",
		"http://0.0.0.0/zero.png",
		"http://100.64.0.1/cgnat.png",
		"file:///etc/passwd",
		"ftp://example.com/a.png",
		"http://user:pass@example.com/a.png",
	}
	for _, u := range blockedURLs {
		_, sErr := svc.SearchByURL(context.Background(), u, SearchOptions{})
		if sErr == nil || !errors.Is(sErr, ErrSSRFBlocked) {
			t.Fatalf("SearchByURL(%q) = %v, want ErrSSRFBlocked", u, sErr)
		}
	}

	// Enable test-only hook to verify full SearchByURL flow against httptest.Server
	svc.allowPrivateURLsForTest = true
	resp, err := svc.SearchByURL(context.Background(), srv.URL+"/img.png", SearchOptions{})
	if err != nil {
		t.Fatalf("SearchByURL with test hook failed: %v", err)
	}
	if len(resp.Results) != 1 || resp.Results[0].VideoCode != "IPX-534" {
		t.Fatalf("unexpected SearchByURL results: %+v", resp.Results)
	}

	// Verify SSRF CheckRedirect blocks private redirect targets and >5 hops
	svc.allowPrivateURLsForTest = false
	ssrfClient, ssrfTr := svc.buildSSRFClient(cfg)
	defer ssrfTr.CloseIdleConnections()

	redirReq, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1/internal.png", nil)
	if err := ssrfClient.CheckRedirect(redirReq, []*http.Request{redirReq}); err == nil || !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected redirect to 127.0.0.1 blocked with ErrSSRFBlocked, got %v", err)
	}
	pubReq, _ := http.NewRequest(http.MethodGet, "https://example.com/a.png", nil)
	tooMany := make([]*http.Request, maxURLRedirects)
	if err := ssrfClient.CheckRedirect(pubReq, tooMany); err == nil || !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected >5 redirects blocked with ErrSSRFBlocked, got %v", err)
	}
}

func TestStatsEndpointsCachingAndErrors(t *testing.T) {
	var dailyHits, indexedHits, hotHits atomic.Int32
	var failAll atomic.Bool
	var failHot atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failAll.Load() {
			http.Error(w, `{"detail":"maintenance"}`, http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/stats/daily":
			dailyHits.Add(1)
			_, _ = w.Write([]byte(`{"date":"2026-12-31","count":14537}`))
		case "/stats/indexed":
			indexedHits.Add(1)
			_, _ = w.Write([]byte(`{"title_count":396673,"frame_count":899571517}`))
		case "/stats/hot":
			hotHits.Add(1)
			if failHot.Load() {
				http.Error(w, `{"detail":"hot unavailable"}`, http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte(`[{"code":"ABP-984","count":41},{"code":"DVDMS-912","count":29}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	svc, err := NewService(ServiceOptions{Config: cfg})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// 1. First call populates all 3 caches
	st1, err := svc.GetStats(context.Background(), 10)
	if err != nil {
		t.Fatalf("GetStats error: %v", err)
	}
	if st1.Daily == nil || st1.Daily.Count != 14537 || st1.Indexed == nil || st1.Indexed.TitleCount != 396673 || len(st1.Hot) != 2 {
		t.Fatalf("unexpected stats: %+v", st1)
	}

	// 2. Second call uses cache (zero extra hits)
	st2, err := svc.GetStats(context.Background(), 10)
	if err != nil || dailyHits.Load() != 1 || indexedHits.Load() != 1 || hotHits.Load() != 1 {
		t.Fatalf("expected stats cached: err=%v hits=(%d,%d,%d)", err, dailyHits.Load(), indexedHits.Load(), hotHits.Load())
	}
	if st2.Indexed.FrameCount != 899571517 {
		t.Fatalf("cached indexed mismatch: %+v", st2.Indexed)
	}

	// 3. Partial error surfaces in Errors without failing whole response
	svc.ClearCache()
	failHot.Store(true)
	st3, err := svc.GetStats(context.Background(), 10)
	if err != nil {
		t.Fatalf("partial stats error should still return available data, got err=%v", err)
	}
	if st3.Daily == nil || st3.Indexed == nil || len(st3.Errors) != 1 {
		t.Fatalf("expected partial stats + 1 error, got %+v", st3)
	}

	// 4. Total failure returns error
	svc.ClearCache()
	failAll.Store(true)
	if _, err := svc.GetStats(context.Background(), 10); err == nil {
		t.Fatal("expected error when all stats endpoints fail")
	}
}

func TestSQLiteHistoryAndPrune(t *testing.T) {
	runSuite := func(t *testing.T, dbPath string) {
		wdb, rdb, err := OpenSQLite(dbPath)
		if err != nil {
			t.Fatalf("OpenSQLite(%q): %v", dbPath, err)
		}
		defer func() {
			if rdb != nil && rdb != wdb {
				_ = rdb.Close()
			}
			_ = wdb.Close()
		}()

		cfg := DefaultConfig()
		cfg.HistoryLimit = 3
		svc, err := NewService(ServiceOptions{
			Config:  cfg,
			WriteDB: wdb,
			ReadDB:  rdb,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		defer svc.Close()

		codes := []string{"AAA-001", "BBB-002", "CCC-003", "DDD-004", "EEE-005"}
		var lastID int64
		for i, code := range codes {
			id, sErr := svc.SaveHistory(HistoryRecord{
				ImageSHA256: "sha-" + code,
				Filename:    strings.ToLower(code) + ".jpg",
				Results: []WorkResult{
					{VideoCode: code, NormalizedCode: code, BestSimilarity: 80 + float64(i)},
				},
				CreatedAt: int64(1000 + i*10),
			})
			if sErr != nil {
				t.Fatalf("SaveHistory(%s): %v", code, sErr)
			}
			lastID = id
		}

		// Pruned to HistoryLimit = 3 -> newest 3 remain (EEE-005, DDD-004, CCC-003)
		p1, err := svc.ListHistory("", 1, 2)
		if err != nil {
			t.Fatalf("ListHistory: %v", err)
		}
		if p1.Total != 3 || len(p1.Items) != 2 || p1.Items[0].TopCode != "EEE-005" || p1.Items[1].TopCode != "DDD-004" {
			t.Fatalf("unexpected page 1: %+v", p1)
		}

		p2, err := svc.ListHistory("", 2, 2)
		if err != nil || len(p2.Items) != 1 || p2.Items[0].TopCode != "CCC-003" {
			t.Fatalf("unexpected page 2: %+v err=%v", p2, err)
		}

		// Search query filter
		filtered, err := svc.ListHistory("ddd-004", 1, 10)
		if err != nil || filtered.Total != 1 || filtered.Items[0].TopCode != "DDD-004" {
			t.Fatalf("filtered history mismatch: %+v err=%v", filtered, err)
		}

		// Delete single row
		deleted, err := svc.DeleteHistory(lastID)
		if err != nil || !deleted {
			t.Fatalf("DeleteHistory(%d) = (%v, %v), want (true, nil)", lastID, deleted, err)
		}
		deletedAgain, err := svc.DeleteHistory(lastID)
		if err != nil || deletedAgain {
			t.Fatalf("DeleteHistory twice = (%v, %v), want (false, nil)", deletedAgain, err)
		}

		// Clear remaining rows
		cleared, err := svc.ClearHistory()
		if err != nil || cleared != 2 {
			t.Fatalf("ClearHistory() = (%d, %v), want (2, nil)", cleared, err)
		}
		empty, err := svc.ListHistory("", 1, 10)
		if err != nil || empty.Total != 0 || len(empty.Items) != 0 {
			t.Fatalf("expected empty history after clear: %+v err=%v", empty, err)
		}
	}

	t.Run("memory sqlite", func(t *testing.T) {
		runSuite(t, ":memory:")
	})
	t.Run("file WAL dual-pool sqlite", func(t *testing.T) {
		runSuite(t, filepath.Join(t.TempDir(), "sub", "avscan.db"))
	})
}

func TestSettingsMetaPersistenceAndProxyRedaction(t *testing.T) {
	meta := newMemoryMetaStore()
	svc, err := NewService(ServiceOptions{
		Config:    DefaultConfig(),
		MetaStore: meta,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// 1. Set proxy with credentials + out-of-range values to verify clamping and redaction
	updated, err := svc.UpdateConfig(ConfigPatch{
		ProxyURL:    strPtr("http://alice:supersecret@proxy1.example.com:8080"),
		TimeoutSec:  intPtr(2),    // clamps to 5
		MaxSide:     intPtr(9999), // clamps to 4096
		JPEGQuality: intPtr(10),   // clamps to 50
	})
	if err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if updated.TimeoutSec != 5 || updated.MaxSide != 4096 || updated.JPEGQuality != 50 {
		t.Fatalf("clamping failed: %+v", updated)
	}

	pub := svc.PublicConfig()
	if !pub.ProxyAuthSet {
		t.Fatal("expected ProxyAuthSet == true")
	}
	if strings.Contains(pub.ProxyURLMasked, "supersecret") {
		t.Fatalf("password leaked in PublicView: %q", pub.ProxyURLMasked)
	}
	if pub.ProxyURLMasked != "http://alice:***@proxy1.example.com:8080" {
		t.Fatalf("ProxyURLMasked = %q, want %q", pub.ProxyURLMasked, "http://alice:***@proxy1.example.com:8080")
	}

	// 2. Reload in a brand-new Service instance from MetaStore
	svc2, err := NewService(ServiceOptions{
		Config:    DefaultConfig(),
		MetaStore: meta,
	})
	if err != nil {
		t.Fatalf("NewService reload: %v", err)
	}
	defer svc2.Close()
	if svc2.GetConfig().ProxyURL != "http://alice:supersecret@proxy1.example.com:8080" || svc2.GetConfig().TimeoutSec != 5 {
		t.Fatalf("reloaded config mismatch: %+v", svc2.GetConfig())
	}

	// 3. Echoing masked proxy URL on SAME host preserves existing secret
	sameHost, err := svc.UpdateConfig(ConfigPatch{
		ProxyURL:   strPtr("http://alice:***@proxy1.example.com:8080"),
		TimeoutSec: intPtr(45),
	})
	if err != nil {
		t.Fatalf("same-host update failed: %v", err)
	}
	if sameHost.ProxyURL != "http://alice:supersecret@proxy1.example.com:8080" || sameHost.TimeoutSec != 45 {
		t.Fatalf("same-host masked update lost credentials: %+v", sameHost)
	}

	// 4. Changing proxy host WITHOUT new credentials MUST clear old credentials
	diffHost, err := svc.UpdateConfig(ConfigPatch{
		ProxyURL: strPtr("http://alice:***@proxy2.evil.example:8080"),
	})
	if err != nil {
		t.Fatalf("host-change update failed: %v", err)
	}
	if diffHost.ProxyURL != "http://proxy2.evil.example:8080" || diffHost.PublicView().ProxyAuthSet {
		t.Fatalf("host-change failed to clear credentials: %+v", diffHost)
	}

	// 5. SOCKS5 proxy with new credentials accepted and masked
	socksCfg, err := svc.UpdateConfig(ConfigPatch{
		ProxyURL: strPtr("socks5://bob:newpass@proxy3.example.com:1080"),
	})
	if err != nil {
		t.Fatalf("socks5 update failed: %v", err)
	}
	if !socksCfg.PublicView().ProxyAuthSet || socksCfg.PublicView().ProxyURLMasked != "socks5://bob:***@proxy3.example.com:1080" {
		t.Fatalf("socks5 public view mismatch: %+v", socksCfg.PublicView())
	}

	// 6. ClearProxyURL clears proxy completely
	clearedCfg, err := svc.UpdateConfig(ConfigPatch{ClearProxyURL: true})
	if err != nil || clearedCfg.ProxyURL != "" || clearedCfg.PublicView().ProxyAuthSet {
		t.Fatalf("ClearProxyURL failed: %+v err=%v", clearedCfg, err)
	}

	// 7. Invalid proxy scheme rejected
	if _, err := svc.UpdateConfig(ConfigPatch{ProxyURL: strPtr("ftp://proxy.example.com:21")}); err == nil {
		t.Fatal("expected ftp:// proxyUrl to be rejected")
	}
}

func TestHTTPHandlers(t *testing.T) {
	var rateLimitMode atomic.Bool
	webpPayload := makeWebPVP8(200, 120)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			if rateLimitMode.Load() {
				w.Header().Set("Retry-After", "12")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"detail":"too fast"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"results": [{
					"video_code": "DVDMS-912",
					"best_similarity": 93.5,
					"frames": [{
						"image_name": "DVDMS-912_01-26-09.jpg",
						"similarity": 93.5,
						"thumb": "/thumb/OFHiaViBYXK6PUMO/DVDMS-912/DVDMS-912_01-26-09.webp"
					}]
				}]
			}`))
		case "/thumb/OFHiaViBYXK6PUMO/DVDMS-912/DVDMS-912_01-26-09.webp":
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write(webpPayload)
		case "/stats/daily":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"date":"2026-12-31","count":100}`))
		case "/stats/indexed":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"title_count":396673,"frame_count":899571517}`))
		case "/stats/hot":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"code":"DVDMS-912","count":15}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	wdb, rdb, err := OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer wdb.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	meta := newMemoryMetaStore()
	svc, err := NewService(ServiceOptions{
		Config:    cfg,
		MetaStore: meta,
		WriteDB:   wdb,
		ReadDB:    rdb,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	const apiToken = "test-secret-token"
	requireAuth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			tok := r.Header.Get("X-API-Token")
			if tok == "" {
				if authz := r.Header.Get("Authorization"); strings.HasPrefix(authz, "Bearer ") {
					tok = strings.TrimPrefix(authz, "Bearer ")
				}
			}
			if tok != apiToken {
				writeJSONError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			next(w, r)
		}
	}
	handler := svc.Handler(requireAuth)

	// 1. Auth enforcement: protected endpoints (including /stats and unsigned /thumb) reject missing token with 401
	validThumbPath := "/thumb/OFHiaViBYXK6PUMO/DVDMS-912/DVDMS-912_01-26-09.webp"
	protectedReqs := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/avscan/search"},
		{http.MethodGet, "/api/avscan/stats?limit=5"},
		{http.MethodGet, "/api/avscan/thumb?path=" + url.QueryEscape(validThumbPath)},
		{http.MethodGet, "/api/avscan/history"},
		{http.MethodDelete, "/api/avscan/history"},
		{http.MethodGet, "/api/avscan/settings"},
		{http.MethodPut, "/api/avscan/settings"},
		{http.MethodPost, "/api/avscan/test"},
		{http.MethodDelete, "/api/avscan/cache"},
	}
	for _, pr := range protectedReqs {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(pr.method, pr.path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without token = %d, want 401", pr.method, pr.path, rec.Code)
		}
	}

	// 2. Authenticated /api/avscan/stats succeeds with token
	reqStats := httptest.NewRequest(http.MethodGet, "/api/avscan/stats?limit=5", nil)
	reqStats.Header.Set("X-API-Token", apiToken)
	recStats := httptest.NewRecorder()
	handler.ServeHTTP(recStats, reqStats)
	if recStats.Code != http.StatusOK || !strings.Contains(recStats.Body.String(), `"title_count":396673`) {
		t.Fatalf("GET /api/avscan/stats with token failed: %d %s", recStats.Code, recStats.Body.String())
	}

	// 2b. /api/avscan/thumb allows valid HMAC sig without auth, Bearer/token auth without sig, and rejects forged/expired sig with 403
	exp, sig := svc.SignThumbPath(validThumbPath, time.Hour)
	signedThumbURL := fmt.Sprintf("/api/avscan/thumb?path=%s&exp=%d&sig=%s", url.QueryEscape(validThumbPath), exp, sig)
	recThumb := httptest.NewRecorder()
	handler.ServeHTTP(recThumb, httptest.NewRequest(http.MethodGet, signedThumbURL, nil))
	if recThumb.Code != http.StatusOK || !bytes.Equal(recThumb.Body.Bytes(), webpPayload) {
		t.Fatalf("GET signed /api/avscan/thumb failed: %d %s", recThumb.Code, recThumb.Body.String())
	}

	// Direct authenticated API caller with Bearer auth without sig succeeds
	authThumbReq := httptest.NewRequest(http.MethodGet, "/api/avscan/thumb?path="+url.QueryEscape(validThumbPath), nil)
	authThumbReq.Header.Set("Authorization", "Bearer "+apiToken)
	recAuthThumb := httptest.NewRecorder()
	handler.ServeHTTP(recAuthThumb, authThumbReq)
	if recAuthThumb.Code != http.StatusOK || !bytes.Equal(recAuthThumb.Body.Bytes(), webpPayload) {
		t.Fatalf("GET authenticated /api/avscan/thumb failed: %d %s", recAuthThumb.Code, recAuthThumb.Body.String())
	}

	// Forged sig rejected with 403
	forgedURL := fmt.Sprintf("/api/avscan/thumb?path=%s&exp=%d&sig=%s", url.QueryEscape(validThumbPath), exp, strings.Repeat("a", 64))
	recForged := httptest.NewRecorder()
	handler.ServeHTTP(recForged, httptest.NewRequest(http.MethodGet, forgedURL, nil))
	if recForged.Code != http.StatusForbidden {
		t.Fatalf("forged thumb sig returned %d, want 403", recForged.Code)
	}

	// Expired sig rejected with 403
	pastExp, pastSig := svc.SignThumbPath(validThumbPath, -10*time.Second)
	expiredURL := fmt.Sprintf("/api/avscan/thumb?path=%s&exp=%d&sig=%s", url.QueryEscape(validThumbPath), pastExp, pastSig)
	recExpired := httptest.NewRecorder()
	handler.ServeHTTP(recExpired, httptest.NewRequest(http.MethodGet, expiredURL, nil))
	if recExpired.Code != http.StatusForbidden {
		t.Fatalf("expired thumb sig returned %d, want 403", recExpired.Code)
	}

	// 3. Authenticated streaming multipart upload to POST /api/avscan/search (fields AFTER file)
	pngBytes := makeTestPNG(t, 256, 256, color.NRGBA{90, 180, 70, 255})
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, err := mw.CreateFormFile("file", "capture.png")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write(pngBytes)
	_ = mw.WriteField("compress", "1")
	_ = mw.WriteField("maxVideos", "1")
	_ = mw.WriteField("maxFrames", "1")
	_ = mw.Close()

	mpReq := httptest.NewRequest(http.MethodPost, "/api/avscan/search", &mpBuf)
	mpReq.Header.Set("Content-Type", mw.FormDataContentType())
	mpReq.Header.Set("X-API-Token", apiToken)
	mpRec := httptest.NewRecorder()
	handler.ServeHTTP(mpRec, mpReq)
	if mpRec.Code != http.StatusOK {
		t.Fatalf("multipart search failed: %d %s", mpRec.Code, mpRec.Body.String())
	}
	if mpRec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(mpRec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("unexpected headers: %v", mpRec.Header())
	}
	var mpEnv struct {
		OK bool `json:"ok"`
		SearchResponse
	}
	if err := json.Unmarshal(mpRec.Body.Bytes(), &mpEnv); err != nil {
		t.Fatalf("unmarshal multipart response: %v", err)
	}
	if !mpEnv.OK || len(mpEnv.Results) != 1 || mpEnv.Results[0].VideoCode != "DVDMS-912" {
		t.Fatalf("unexpected multipart search response: %+v", mpEnv)
	}
	proxyURL := mpEnv.Results[0].Frames[0].ProxyThumbURL
	if !strings.HasPrefix(proxyURL, "/api/avscan/thumb?path=") || !strings.Contains(proxyURL, "&exp=") || !strings.Contains(proxyURL, "&sig=") {
		t.Fatalf("expected signed proxyThumbUrl, got %q", proxyURL)
	}
	// Signed proxyThumbUrl from search response works directly without auth header (like <img>)
	recSignedFromResp := httptest.NewRecorder()
	handler.ServeHTTP(recSignedFromResp, httptest.NewRequest(http.MethodGet, proxyURL, nil))
	if recSignedFromResp.Code != http.StatusOK || !bytes.Equal(recSignedFromResp.Body.Bytes(), webpPayload) {
		t.Fatalf("fetching search response proxyThumbUrl failed: %d", recSignedFromResp.Code)
	}

	// 4. Authenticated base64 JSON upload with data:image/png;base64, prefix
	pngBytes2 := makeTestPNG(t, 180, 180, color.NRGBA{220, 60, 180, 255})
	b64Body, _ := json.Marshal(map[string]any{
		"imageBase64": "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes2),
		"filename":    "from-b64.png",
		"compress":    true,
	})
	b64Req := httptest.NewRequest(http.MethodPost, "/api/avscan/search", bytes.NewReader(b64Body))
	b64Req.Header.Set("Content-Type", "application/json")
	b64Req.Header.Set("X-API-Token", apiToken)
	b64Rec := httptest.NewRecorder()
	handler.ServeHTTP(b64Rec, b64Req)
	if b64Rec.Code != http.StatusOK || !strings.Contains(b64Rec.Body.String(), `"ok":true`) {
		t.Fatalf("base64 search failed: %d %s", b64Rec.Code, b64Rec.Body.String())
	}

	// 5. SSRF URL via JSON search returns 400
	ssrfReq := httptest.NewRequest(http.MethodPost, "/api/avscan/search", strings.NewReader(`{"imageUrl":"http://169.254.169.254/latest/meta-data/"}`))
	ssrfReq.Header.Set("Content-Type", "application/json")
	ssrfReq.Header.Set("X-API-Token", apiToken)
	ssrfRec := httptest.NewRecorder()
	handler.ServeHTTP(ssrfRec, ssrfReq)
	if ssrfRec.Code != http.StatusBadRequest {
		t.Fatalf("SSRF search status = %d, want 400 (%s)", ssrfRec.Code, ssrfRec.Body.String())
	}

	// 6. History GET + DELETE single + DELETE all
	histReq := httptest.NewRequest(http.MethodGet, "/api/avscan/history?page=1&pageSize=10", nil)
	histReq.Header.Set("X-API-Token", apiToken)
	histRec := httptest.NewRecorder()
	handler.ServeHTTP(histRec, histReq)
	if histRec.Code != http.StatusOK {
		t.Fatalf("GET history failed: %d %s", histRec.Code, histRec.Body.String())
	}
	var histResp struct {
		OK    bool            `json:"ok"`
		Total int             `json:"total"`
		Items []HistoryRecord `json:"items"`
	}
	if err := json.Unmarshal(histRec.Body.Bytes(), &histResp); err != nil || !histResp.OK || histResp.Total != 2 {
		t.Fatalf("unexpected history response: %+v err=%v", histResp, err)
	}
	histProxy := histResp.Items[0].Results[0].Frames[0].ProxyThumbURL
	if !strings.HasPrefix(histProxy, "/api/avscan/thumb?path=") || !strings.Contains(histProxy, "&exp=") || !strings.Contains(histProxy, "&sig=") {
		t.Fatalf("expected hydrated signed proxyThumbUrl in history, got %q", histProxy)
	}
	recHistThumb := httptest.NewRecorder()
	handler.ServeHTTP(recHistThumb, httptest.NewRequest(http.MethodGet, histProxy, nil))
	if recHistThumb.Code != http.StatusOK || !bytes.Equal(recHistThumb.Body.Bytes(), webpPayload) {
		t.Fatalf("fetching hydrated history proxyThumbUrl failed: %d", recHistThumb.Code)
	}

	delOneReq := httptest.NewRequest(http.MethodDelete, "/api/avscan/history?id=1", nil)
	delOneReq.Header.Set("X-API-Token", apiToken)
	delOneRec := httptest.NewRecorder()
	handler.ServeHTTP(delOneRec, delOneReq)
	if delOneRec.Code != http.StatusOK || !strings.Contains(delOneRec.Body.String(), `"deleted":true`) {
		t.Fatalf("DELETE single history failed: %d %s", delOneRec.Code, delOneRec.Body.String())
	}

	delAllReq := httptest.NewRequest(http.MethodDelete, "/api/avscan/history", nil)
	delAllReq.Header.Set("X-API-Token", apiToken)
	delAllRec := httptest.NewRecorder()
	handler.ServeHTTP(delAllRec, delAllReq)
	if delAllRec.Code != http.StatusOK || !strings.Contains(delAllRec.Body.String(), `"cleared":1`) {
		t.Fatalf("DELETE all history failed: %d %s", delAllRec.Code, delAllRec.Body.String())
	}

	// 7. Settings PUT + GET with proxy masking
	putBody := `{"proxyUrl":"http://admin:topsecret@proxy.example.com:8080","timeoutSec":25}`
	putReq := httptest.NewRequest(http.MethodPut, "/api/avscan/settings", strings.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.Header.Set("X-API-Token", apiToken)
	putRec := httptest.NewRecorder()
	handler.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK || strings.Contains(putRec.Body.String(), "topsecret") || !strings.Contains(putRec.Body.String(), `"proxyAuthSet":true`) {
		t.Fatalf("PUT settings failed: %d %s", putRec.Code, putRec.Body.String())
	}

	getSetReq := httptest.NewRequest(http.MethodGet, "/api/avscan/settings", nil)
	getSetReq.Header.Set("X-API-Token", apiToken)
	getSetRec := httptest.NewRecorder()
	handler.ServeHTTP(getSetRec, getSetReq)
	if getSetRec.Code != http.StatusOK || strings.Contains(getSetRec.Body.String(), "topsecret") || !strings.Contains(getSetRec.Body.String(), `"timeoutSec":25`) {
		t.Fatalf("GET settings failed: %d %s", getSetRec.Code, getSetRec.Body.String())
	}

	// Clear proxy so /test connects directly to localhost httptest server (which also bypasses proxy via IsInternalHost).
	testReq := httptest.NewRequest(http.MethodPost, "/api/avscan/test", strings.NewReader(`{}`))
	testReq.Header.Set("Content-Type", "application/json")
	testReq.Header.Set("X-API-Token", apiToken)
	testRec := httptest.NewRecorder()
	handler.ServeHTTP(testRec, testReq)
	if testRec.Code != http.StatusOK || !strings.Contains(testRec.Body.String(), `"title_count":396673`) {
		t.Fatalf("POST /api/avscan/test failed: %d %s", testRec.Code, testRec.Body.String())
	}

	// 8. Upstream 429 mapped to HTTP 429 with Retry-After header + DELETE /api/avscan/cache resets cooldown
	rateLimitMode.Store(true)
	pngBytes3 := makeTestPNG(t, 120, 120, color.NRGBA{10, 10, 200, 255})
	rlBody, _ := json.Marshal(map[string]any{
		"imageBase64": base64.StdEncoding.EncodeToString(pngBytes3),
		"filename":    "rl.png",
	})
	rlReq := httptest.NewRequest(http.MethodPost, "/api/avscan/search", bytes.NewReader(rlBody))
	rlReq.Header.Set("Content-Type", "application/json")
	rlReq.Header.Set("X-API-Token", apiToken)
	rlRec := httptest.NewRecorder()
	handler.ServeHTTP(rlRec, rlReq)
	if rlRec.Code != http.StatusTooManyRequests || rlRec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got %d header=%q body=%s", rlRec.Code, rlRec.Header().Get("Retry-After"), rlRec.Body.String())
	}

	clearReq := httptest.NewRequest(http.MethodDelete, "/api/avscan/cache", nil)
	clearReq.Header.Set("X-API-Token", apiToken)
	clearRec := httptest.NewRecorder()
	handler.ServeHTTP(clearRec, clearReq)
	if clearRec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/avscan/cache failed: %d %s", clearRec.Code, clearRec.Body.String())
	}

	rateLimitMode.Store(false)
	okReq := httptest.NewRequest(http.MethodPost, "/api/avscan/search", bytes.NewReader(rlBody))
	okReq.Header.Set("Content-Type", "application/json")
	okReq.Header.Set("X-API-Token", apiToken)
	okRec := httptest.NewRecorder()
	handler.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("search after cache clear failed: %d %s", okRec.Code, okRec.Body.String())
	}
}

func TestThumbHMACPersistenceAndHistoryHydration(t *testing.T) {
	meta := newMemoryMetaStore()
	wdb, rdb, err := OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer wdb.Close()

	svc1, err := NewService(ServiceOptions{
		Config:    DefaultConfig(),
		MetaStore: meta,
		WriteDB:   wdb,
		ReadDB:    rdb,
	})
	if err != nil {
		t.Fatalf("NewService svc1: %v", err)
	}
	defer svc1.Close()

	if saved := meta.GetMeta(MetaKeyThumbSecret, ""); len(saved) < 64 {
		t.Fatalf("expected thumb secret persisted in MetaStore under %q, got len=%d", MetaKeyThumbSecret, len(saved))
	}

	thumbPath := "/thumb/OFHiaViBYXK6PUMO/DVDMS-912/DVDMS-912_01-26-09.webp"
	exp, sig := svc1.SignThumbPath(thumbPath, time.Hour)
	if !svc1.VerifyThumbSig(thumbPath, exp, sig) {
		t.Fatal("svc1 failed to verify its own signature")
	}

	// Reload with same MetaStore -> existing valid signatures remain valid across restarts
	svc2, err := NewService(ServiceOptions{
		Config:    DefaultConfig(),
		MetaStore: meta,
		WriteDB:   wdb,
		ReadDB:    rdb,
	})
	if err != nil {
		t.Fatalf("NewService svc2: %v", err)
	}
	defer svc2.Close()
	if !svc2.VerifyThumbSig(thumbPath, exp, sig) {
		t.Fatal("svc2 with same MetaStore failed to verify svc1 signature")
	}

	// Different service without MetaStore has distinct random secret -> rejects svc1 signature
	svc3, err := NewService(ServiceOptions{Config: DefaultConfig()})
	if err != nil {
		t.Fatalf("NewService svc3: %v", err)
	}
	defer svc3.Close()
	if svc3.VerifyThumbSig(thumbPath, exp, sig) {
		t.Fatal("svc3 with independent secret unexpectedly accepted svc1 signature")
	}

	// Framing & edge checks: wrong path, wrong exp, expired exp, empty values
	if svc1.VerifyThumbSig(thumbPath+"x", exp, sig) {
		t.Fatal("VerifyThumbSig accepted mismatched path")
	}
	if svc1.VerifyThumbSig(thumbPath, exp+1, sig) {
		t.Fatal("VerifyThumbSig accepted tampered exp")
	}
	pastExp, pastSig := svc1.SignThumbPath(thumbPath, -5*time.Second)
	if svc1.VerifyThumbSig(thumbPath, pastExp, pastSig) {
		t.Fatal("VerifyThumbSig accepted expired signature")
	}
	if svc1.VerifyThumbSig("", exp, sig) || svc1.VerifyThumbSig(thumbPath, 0, sig) || svc1.VerifyThumbSig(thumbPath, exp, "not-hex") {
		t.Fatal("VerifyThumbSig accepted invalid inputs")
	}

	// Save history with stale/empty ProxyThumbURL -> ListHistory hydrates fresh 24h signed URL
	_, err = svc1.SaveHistory(HistoryRecord{
		ImageSHA256: "sha-hydrate",
		Filename:    "old.jpg",
		Results: []WorkResult{{
			VideoCode:      "DVDMS-912",
			NormalizedCode: "DVDMS-912",
			BestSimilarity: 90,
			Frames: []FrameMatch{{
				ImageName:     "DVDMS-912_01-26-09.jpg",
				ThumbPath:     thumbPath,
				ProxyThumbURL: "/api/avscan/thumb?path=stale&exp=1&sig=old",
			}},
		}},
	})
	if err != nil {
		t.Fatalf("SaveHistory: %v", err)
	}
	paged, err := svc2.ListHistory("", 1, 10)
	if err != nil || len(paged.Items) != 1 || len(paged.Items[0].Results[0].Frames) != 1 {
		t.Fatalf("ListHistory unexpected: %+v err=%v", paged, err)
	}
	hydrated := paged.Items[0].Results[0].Frames[0].ProxyThumbURL
	parsedURL, err := url.Parse(hydrated)
	if err != nil {
		t.Fatalf("parse hydrated url %q: %v", hydrated, err)
	}
	q := parsedURL.Query()
	gotExp, err := strconv.ParseInt(q.Get("exp"), 10, 64)
	if err != nil || gotExp <= time.Now().Unix()+23*3600 {
		t.Fatalf("expected ~24h exp in hydrated ProxyThumbURL, got %q", hydrated)
	}
	if !svc2.VerifyThumbSig(q.Get("path"), gotExp, q.Get("sig")) {
		t.Fatalf("hydrated ProxyThumbURL signature invalid: %q", hydrated)
	}
}

func TestThumbSVGAndNonRasterRejection(t *testing.T) {
	pngPayload := makeTestPNG(t, 32, 32, color.NRGBA{50, 120, 210, 255})
	webpPayload := makeWebPVP8(120, 80)

	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 0: // SVG XSS payload with image/svg+xml
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`))
		case 1: // HTML payload with text/html
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><script>alert(1)</script></html>`))
		case 2: // Spoofed image/webp header with SVG payload
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		case 3: // Real PNG bytes mislabeled as image/webp -> served as verified image/png
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write(pngPayload)
		case 4: // Real WebP bytes
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write(webpPayload)
		}
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	svc, err := NewService(ServiceOptions{Config: cfg})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	h := svc.Handler(nil)
	thumbPath := "/thumb/OFHiaViBYXK6PUMO/DVDMS-912/DVDMS-912_01-26-09.webp"

	// 0: SVG rejected, never served as image/svg+xml
	mode.Store(0)
	rec0 := httptest.NewRecorder()
	h.ServeHTTP(rec0, httptest.NewRequest(http.MethodGet, "/api/avscan/thumb?path="+thumbPath, nil))
	if rec0.Code != http.StatusBadGateway || strings.Contains(strings.ToLower(rec0.Header().Get("Content-Type")), "svg") {
		t.Fatalf("SVG thumb was not rejected: code=%d ct=%q body=%s", rec0.Code, rec0.Header().Get("Content-Type"), rec0.Body.String())
	}

	// 1: HTML rejected
	mode.Store(1)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/api/avscan/thumb?path="+thumbPath, nil))
	if rec1.Code != http.StatusBadGateway || strings.Contains(strings.ToLower(rec1.Header().Get("Content-Type")), "html") {
		t.Fatalf("HTML thumb was not rejected: code=%d ct=%q", rec1.Code, rec1.Header().Get("Content-Type"))
	}

	// 2: Spoofed image/webp header with SVG body rejected by magic-byte verification
	mode.Store(2)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/avscan/thumb?path="+thumbPath, nil))
	if rec2.Code != http.StatusBadGateway {
		t.Fatalf("spoofed SVG thumb was not rejected: code=%d ct=%q", rec2.Code, rec2.Header().Get("Content-Type"))
	}

	// 3: Real PNG bytes served with magic-derived Content-Type "image/png" (not raw upstream image/webp)
	mode.Store(3)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/api/avscan/thumb?path="+thumbPath, nil))
	if rec3.Code != http.StatusOK || rec3.Header().Get("Content-Type") != "image/png" || !bytes.Equal(rec3.Body.Bytes(), pngPayload) {
		t.Fatalf("expected verified image/png, got code=%d ct=%q", rec3.Code, rec3.Header().Get("Content-Type"))
	}

	// 4: After clearing cache, valid WebP served as image/webp
	svc.ClearCache()
	mode.Store(4)
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, httptest.NewRequest(http.MethodGet, "/api/avscan/thumb?path="+thumbPath, nil))
	if rec4.Code != http.StatusOK || rec4.Header().Get("Content-Type") != "image/webp" {
		t.Fatalf("expected image/webp, got code=%d ct=%q", rec4.Code, rec4.Header().Get("Content-Type"))
	}
}

func TestThumbCacheByteBudgetEviction(t *testing.T) {
	makePaddedWebP := func(size int) []byte {
		base := makeWebPVP8(100, 100)
		if size <= len(base) {
			return base
		}
		out := make([]byte, size)
		copy(out, base)
		return out
	}

	const chunkSize = 900 * 1024 // 900 KiB (< 1 MiB single-thumb cap)
	const oversized = 1200 * 1024 // 1.2 MiB (> 1 MiB single-thumb cap, < 2 MiB maxThumbBytes)
	chunkPayload := makePaddedWebP(chunkSize)
	oversizedPayload := makePaddedWebP(oversized)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/webp")
		if strings.Contains(r.URL.Path, "OVERSIZED") {
			_, _ = w.Write(oversizedPayload)
			return
		}
		_, _ = w.Write(chunkPayload)
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	svc, err := NewService(ServiceOptions{Config: cfg})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// Fetch 12 distinct 900 KiB thumbs (~10.8 MiB > 8 MiB budget)
	for i := 0; i < 12; i++ {
		p := fmt.Sprintf("/thumb/TOKEN12345678/VID-%03d/frame_%02d.webp", i, i)
		data, ct, err := svc.FetchThumb(context.Background(), p)
		if err != nil || ct != "image/webp" || len(data) != chunkSize {
			t.Fatalf("FetchThumb #%d failed: err=%v ct=%q len=%d", i, err, ct, len(data))
		}
		svc.cacheMu.Lock()
		curBytes := svc.thumbCacheBytes
		curItems := len(svc.thumbCache)
		svc.cacheMu.Unlock()
		if curBytes > maxThumbCacheBytes {
			t.Fatalf("thumbCacheBytes=%d exceeded budget %d at item %d", curBytes, maxThumbCacheBytes, i)
		}
		if curItems > maxThumbCacheItems {
			t.Fatalf("thumbCache items=%d exceeded max %d", curItems, maxThumbCacheItems)
		}
	}

	svc.cacheMu.Lock()
	finalBytes := svc.thumbCacheBytes
	finalItems := len(svc.thumbCache)
	svc.cacheMu.Unlock()
	if finalBytes > maxThumbCacheBytes || finalItems > 9 {
		t.Fatalf("expected byte-budget eviction, got items=%d bytes=%d", finalItems, finalBytes)
	}

	// Single thumb > 1 MiB is served but NOT cached
	overPath := "/thumb/TOKEN12345678/OVERSIZED/big.webp"
	hitsBefore := hits.Load()
	if data, _, err := svc.FetchThumb(context.Background(), overPath); err != nil || len(data) != oversized {
		t.Fatalf("oversized FetchThumb #1 failed: err=%v len=%d", err, len(data))
	}
	if data, _, err := svc.FetchThumb(context.Background(), overPath); err != nil || len(data) != oversized {
		t.Fatalf("oversized FetchThumb #2 failed: err=%v len=%d", err, len(data))
	}
	if hits.Load()-hitsBefore != 2 {
		t.Fatalf("expected >1MiB thumb not to be cached (want 2 upstream hits, got %d)", hits.Load()-hitsBefore)
	}
}

func TestSearchCacheHitDuringCooldown(t *testing.T) {
	var rateLimit atomic.Bool
	var hits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if rateLimit.Load() {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"detail":"slow down"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"video_code":"SSIS-999","best_similarity":95.0,"frames":[]}]}`))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	svc, err := NewService(ServiceOptions{Config: cfg})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	imgCached := makeTestPNG(t, 128, 128, color.NRGBA{30, 140, 200, 255})
	imgUncached := makeTestPNG(t, 128, 128, color.NRGBA{200, 40, 90, 255})
	imgUncached2 := makeTestPNG(t, 128, 128, color.NRGBA{90, 200, 40, 255})

	// 1. Populate cache for imgCached
	r1, err := svc.Search(context.Background(), imgCached, "cached.png", SearchOptions{})
	if err != nil || r1.Cached || hits.Load() != 1 {
		t.Fatalf("initial search failed: err=%v cached=%v hits=%d", err, r1.Cached, hits.Load())
	}

	// 2. Trigger 429 cooldown with imgUncached
	rateLimit.Store(true)
	_, err = svc.Search(context.Background(), imgUncached, "rl.png", SearchOptions{})
	var rlErr *RateLimitError
	if !errors.As(err, &rlErr) {
		t.Fatalf("expected RateLimitError, got %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits = %d, want 2", hits.Load())
	}

	// 3. Cached image MUST still return instantly during active 429 cooldown
	r2, err := svc.Search(context.Background(), imgCached, "cached.png", SearchOptions{})
	if err != nil || !r2.Cached || len(r2.Results) != 1 || r2.Results[0].VideoCode != "SSIS-999" {
		t.Fatalf("expected cache hit during cooldown, got res=%+v err=%v", r2, err)
	}
	if hits.Load() != 2 {
		t.Fatalf("cache hit during cooldown should not hit upstream, hits=%d", hits.Load())
	}

	// 4. Uncached image still blocked locally by cooldown without hitting upstream
	_, err = svc.Search(context.Background(), imgUncached2, "miss.png", SearchOptions{})
	rlErr = nil
	if !errors.As(err, &rlErr) || hits.Load() != 2 {
		t.Fatalf("expected local cooldown error for uncached image, err=%v hits=%d", err, hits.Load())
	}
}

func TestUpdateConfigBaseURLChangeClearsCache(t *testing.T) {
	webp1 := makeWebPVP8(100, 100)
	webp2 := makeWebPVP8(200, 200)

	makeServer := func(code string, count int, thumb []byte) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/search":
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"results":[{"video_code":%q,"best_similarity":91.0,"frames":[]}]}`, code)
			case r.URL.Path == "/stats/indexed":
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"title_count":%d,"frame_count":1000}`, count)
			case strings.HasPrefix(r.URL.Path, "/thumb/"):
				w.Header().Set("Content-Type", "image/webp")
				_, _ = w.Write(thumb)
			default:
				http.NotFound(w, r)
			}
		}))
	}

	srv1 := makeServer("OLD-001", 111, webp1)
	defer srv1.Close()
	srv2 := makeServer("NEW-002", 222, webp2)
	defer srv2.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv1.URL
	svc, err := NewService(ServiceOptions{Config: cfg})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	img := makeTestPNG(t, 120, 120, color.NRGBA{70, 130, 190, 255})
	thumbPath := "/thumb/OFHiaViBYXK6PUMO/DVDMS-912/frame.webp"

	// Populate search, stats, and thumb caches against srv1
	r1, err := svc.Search(context.Background(), img, "a.png", SearchOptions{})
	if err != nil || r1.Results[0].VideoCode != "OLD-001" {
		t.Fatalf("srv1 search failed: %+v err=%v", r1, err)
	}
	st1, err := svc.GetIndexedStats(context.Background())
	if err != nil || st1.TitleCount != 111 {
		t.Fatalf("srv1 stats failed: %+v err=%v", st1, err)
	}
	th1, _, err := svc.FetchThumb(context.Background(), thumbPath)
	if err != nil || !bytes.Equal(th1, webp1) {
		t.Fatalf("srv1 thumb failed: err=%v", err)
	}

	// Updating BaseURL MUST clear all caches so srv2 data is returned immediately
	if _, err := svc.UpdateConfig(ConfigPatch{BaseURL: strPtr(srv2.URL)}); err != nil {
		t.Fatalf("UpdateConfig BaseURL: %v", err)
	}

	r2, err := svc.Search(context.Background(), img, "a.png", SearchOptions{})
	if err != nil || r2.Cached || r2.Results[0].VideoCode != "NEW-002" {
		t.Fatalf("expected fresh srv2 search after BaseURL change, got res=%+v err=%v", r2, err)
	}
	st2, err := svc.GetIndexedStats(context.Background())
	if err != nil || st2.TitleCount != 222 {
		t.Fatalf("expected fresh srv2 stats after BaseURL change, got %+v err=%v", st2, err)
	}
	th2, _, err := svc.FetchThumb(context.Background(), thumbPath)
	if err != nil || !bytes.Equal(th2, webp2) {
		t.Fatalf("expected fresh srv2 thumb after BaseURL change, err=%v", err)
	}
}

func TestIsPrivateOrReservedIPv6TransitionRanges(t *testing.T) {
	blocked := []string{
		"64:ff9b::1",
		"64:ff9b::127.0.0.1",
		"64:ff9b:1::1",
		"2002::1",
		"2002:7f00:0001::1",
		"2001::1",
		"::127.0.0.1",
		"::1",
		"fec0::1",
		"::ffff:127.0.0.1",
		"::ffff:100.64.0.1",
		"100.64.0.1",
		"192.0.0.1",
		"198.18.0.1",
		"198.19.255.254",
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("net.ParseIP(%q) returned nil", raw)
		}
		if !isPrivateOrReservedIP(ip) {
			t.Fatalf("isPrivateOrReservedIP(%q) = false, want true", raw)
		}
		if !IsInternalHost(raw) {
			t.Fatalf("IsInternalHost(%q) = false, want true", raw)
		}
	}

	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"93.184.216.34",
		"2606:4700:4700::1111",
		"2001:4860:4860::8888",
	}
	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("net.ParseIP(%q) returned nil", raw)
		}
		if isPrivateOrReservedIP(ip) {
			t.Fatalf("isPrivateOrReservedIP(%q) = true, want false (public IP)", raw)
		}
		if IsInternalHost(raw) {
			t.Fatalf("IsInternalHost(%q) = true, want false (public IP)", raw)
		}
	}

	// Verify SearchByURL blocks IPv6 transition URLs directly
	svc, err := NewService(ServiceOptions{Config: DefaultConfig()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	for _, u := range []string{
		"http://[64:ff9b::1]/a.png",
		"http://[64:ff9b:1::1]/a.png",
		"http://[2002::1]/a.png",
		"http://[2001::1]/a.png",
		"http://[fec0::1]/a.png",
	} {
		if _, err := svc.SearchByURL(context.Background(), u, SearchOptions{}); !errors.Is(err, ErrSSRFBlocked) {
			t.Fatalf("SearchByURL(%q) = %v, want ErrSSRFBlocked", u, err)
		}
	}
}

func TestBuildHTTPClientCheckRedirectBlocksPrivateHosts(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BaseURL = "https://avscan.cc"

	client, tr, err := buildHTTPClient(cfg, "")
	if err != nil {
		t.Fatalf("buildHTTPClient: %v", err)
	}
	defer tr.CloseIdleConnections()
	if client.CheckRedirect == nil {
		t.Fatal("expected CheckRedirect to be configured")
	}

	for _, bad := range []string{
		"http://127.0.0.1/secret",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.5/internal",
		"http://localhost:11513/admin",
		"file:///etc/passwd",
	} {
		u, _ := url.Parse(bad)
		err := client.CheckRedirect(&http.Request{URL: u}, []*http.Request{{}})
		if !errors.Is(err, ErrSSRFBlocked) {
			t.Fatalf("CheckRedirect(%q) = %v, want ErrSSRFBlocked", bad, err)
		}
	}

	okURL, _ := url.Parse("https://cdn.avscan.cc/thumb/ok.webp")
	if err := client.CheckRedirect(&http.Request{URL: okURL}, []*http.Request{{}}); err != nil {
		t.Fatalf("CheckRedirect(public) unexpected error: %v", err)
	}
}
