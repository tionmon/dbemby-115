package trailer_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"dbemby-115/internal/media"
	"dbemby-115/internal/trailer"
)

func TestTrailerResolver_3StageLearningAndPersistence(t *testing.T) {
	var gqlCalls atomic.Int32
	mockGQL := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gqlCalls.Add(1)
		var body struct {
			Query     string            `json:"query"`
			Variables map[string]string `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		data := map[string]any{}

		if strings.Contains(body.Query, "BatchContent") {
			for k, v := range body.Variables {
				idx := strings.TrimPrefix(k, "id")
				switch v {
				case "1stars00804":
					data["c"+idx] = map[string]any{
						"id":             "1stars00804",
						"makerContentId": "STARS-804",
						"contentType":    "TWO_DIMENSION",
						"sample2DMovie":  map[string]any{"highestMovieUrl": "https://cc3001.dmm.co.jp/pv/stars00804.mp4"},
					}
				case "h_999rare00123":
					data["c"+idx] = map[string]any{
						"id":             "h_999rare00123",
						"makerContentId": "RARE-123",
						"contentType":    "VR",
						"sampleVRMovie":  map[string]any{"highestMovieUrl": "https://cc3001.dmm.co.jp/pv/rare00123vr.mp4"},
					}
				case "h_999rare00456":
					data["c"+idx] = map[string]any{
						"id":             "h_999rare00456",
						"makerContentId": "RARE-456",
						"contentType":    "VR",
						"sampleVRMovie":  map[string]any{"highestMovieUrl": "https://cc3001.dmm.co.jp/pv/rare00456vr.mp4"},
					}
				default:
					data["c"+idx] = nil
				}
			}
		} else if strings.Contains(body.Query, "BatchSearch") {
			data["s0"] = map[string]any{
				"result": map[string]any{
					"contents": []map[string]any{{"id": "h_999rare00123"}},
				},
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer mockGQL.Close()

	dbPath := filepath.Join(t.TempDir(), "media.db")
	store, err := media.OpenStore(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	res := trailer.NewResolver(store, trailer.NetworkConfig{})
	res.SetGraphQLURL(mockGQL.URL)

	// 1. Built-in verified prefix (STARS -> 1stars00804) resolves in EXACTLY 1 GraphQL call!
	r1, err := res.Resolve(context.Background(), "STARS-804", "http://127.0.0.1:11513", false)
	if err != nil {
		t.Fatalf("STARS-804 resolve failed: %v", err)
	}
	if r1.ContentID != "1stars00804" || r1.CacheHit != "live" || gqlCalls.Load() != 1 {
		t.Fatalf("expected 1-call builtin hit, got %+v calls=%d", r1, gqlCalls.Load())
	}

	// 2. Immediate second call hits RAM cache (0 upstream calls!)
	r2, err := res.Resolve(context.Background(), "STARS-804", "http://127.0.0.1:11513", false)
	if err != nil || r2.CacheHit != "ram" || gqlCalls.Load() != 1 {
		t.Fatalf("expected RAM cache hit with 0 extra calls, got %+v calls=%d", r2, gqlCalls.Load())
	}

	// 3. Brand-new unknown studio (RARE-123) runs 3-stage pipeline (3 calls) and LEARNS prefix h_999!
	callsBefore := gqlCalls.Load()
	r3, err := res.Resolve(context.Background(), "RARE-123", "http://127.0.0.1:11513", false)
	if err != nil {
		t.Fatalf("RARE-123 resolve failed: %v", err)
	}
	if !r3.IsVR || r3.ContentID != "h_999rare00123" || gqlCalls.Load()-callsBefore != 3 {
		t.Fatalf("expected 3-stage VR resolution, got %+v deltaCalls=%d", r3, gqlCalls.Load()-callsBefore)
	}

	// 4. Another work from the newly learned studio (RARE-456) resolves in EXACTLY 1 call!
	callsBefore = gqlCalls.Load()
	r4, err := res.Resolve(context.Background(), "RARE-456", "http://127.0.0.1:11513", false)
	if err != nil {
		t.Fatalf("RARE-456 resolve failed: %v", err)
	}
	if r4.ContentID != "h_999rare00456" || gqlCalls.Load()-callsBefore != 1 {
		t.Fatalf("expected learned prefix to hit in 1 call, got %+v deltaCalls=%d", r4, gqlCalls.Load()-callsBefore)
	}

	// 5. Simulate server restart (fresh Resolver over same SQLite DB): DB warm URL hit = 0 upstream calls!
	res2 := trailer.NewResolver(store, trailer.NetworkConfig{ProxyVideo: true})
	res2.SetGraphQLURL(mockGQL.URL)
	callsBefore = gqlCalls.Load()
	r5, err := res2.Resolve(context.Background(), "RARE-123", "http://192.168.1.164:11513", false)
	if err != nil {
		t.Fatalf("restarted resolver DB hit failed: %v", err)
	}
	if r5.CacheHit != "db" || !r5.ProxiedVideo || !strings.HasPrefix(r5.URL, "http://192.168.1.164:11513/api/trailer/video?url=") || gqlCalls.Load() != callsBefore {
		t.Fatalf("expected persisted DB hit + proxied URL, got %+v deltaCalls=%d", r5, gqlCalls.Load()-callsBefore)
	}

	// 6. SSRF allowlist verification
	if !trailer.IsAllowedDMMVideoURL("https://tencc3001.dmm.co.jp/pv/test.mp4") {
		t.Fatal("expected valid DMM https URL to be allowed")
	}
	for _, bad := range []string{
		"http://tencc3001.dmm.co.jp/pv/test.mp4",
		"https://127.0.0.1/secret",
		"https://evil-dmm.co.jp.attacker.com/x.mp4",
		"https://user:pass@cc3001.dmm.co.jp/pv/test.mp4",
	} {
		if trailer.IsAllowedDMMVideoURL(bad) {
			t.Fatalf("expected disallowed URL %q to be blocked", bad)
		}
	}
}

func TestTrailerResolver_VRPrefixAliasMultiPrefixAndNoSampleCache(t *testing.T) {
	var gqlCalls atomic.Int32
	mockGQL := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gqlCalls.Add(1)
		if r.Header.Get("Fanza-Device") != "BROWSER" {
			t.Errorf("expected Fanza-Device: BROWSER header, got %q", r.Header.Get("Fanza-Device"))
		}
		var body struct {
			Query     string            `json:"query"`
			Variables map[string]string `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		data := map[string]any{}

		if strings.Contains(body.Query, "BatchContent") {
			for k, v := range body.Variables {
				idx := strings.TrimPrefix(k, "id")
				switch v {
				case "13dsvr01650":
					data["c"+idx] = map[string]any{
						"id":             "13dsvr01650",
						"makerContentId": "3DSVR-1650",
						"contentType":    "VR",
						"sampleMovie":    map[string]any{"hasVr": true, "has2d": false},
						"sampleVRMovie":  map[string]any{"highestMovieUrl": "https://cc3001.dmm.co.jp/pv/13dsvr01650vr.mp4"},
					}
				case "h_1248kiwvr00349":
					data["c"+idx] = map[string]any{
						"id":             "h_1248kiwvr00349",
						"makerContentId": "",
						"contentType":    "VR",
						"sampleMovie":    map[string]any{"hasVr": true, "has2d": false},
						"sampleVRMovie":  map[string]any{"highestMovieUrl": "https://cc3001.dmm.co.jp/pv/h_1248kiwvr00349vr.mp4"},
					}
				case "vrkm01694":
					data["c"+idx] = map[string]any{
						"id":             "vrkm01694",
						"makerContentId": "VRKM-1694",
						"contentType":    "VR",
						"sampleMovie":    map[string]any{"hasVr": false, "has2d": false},
						"sampleVRMovie":  nil,
						"sample2DMovie":  nil,
					}
				default:
					data["c"+idx] = nil
				}
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer mockGQL.Close()

	dbPath := filepath.Join(t.TempDir(), "media.db")
	store, err := media.OpenStore(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	res := trailer.NewResolver(store, trailer.NetworkConfig{})
	res.SetGraphQLURL(mockGQL.URL)

	// 1. DSVR-1650 matches FANZA's 13dsvr01650 with makerContentId="3DSVR-1650" in 1 GraphQL call!
	r1, err := res.Resolve(context.Background(), "DSVR-1650", "http://127.0.0.1:11513", false)
	if err != nil {
		t.Fatalf("DSVR-1650 failed: %v", err)
	}
	if !r1.IsVR || r1.ContentID != "13dsvr01650" || gqlCalls.Load() != 1 {
		t.Fatalf("expected 1-call VR hit for DSVR-1650, got %+v calls=%d", r1, gqlCalls.Load())
	}

	// 2. KIWVR-349 resolves via multi-prefix candidate h_1248kiwvr00349 even when makerContentId is empty!
	callsBefore := gqlCalls.Load()
	r2, err := res.Resolve(context.Background(), "KIWVR-349", "http://127.0.0.1:11513", false)
	if err != nil {
		t.Fatalf("KIWVR-349 failed: %v", err)
	}
	if !r2.IsVR || r2.ContentID != "h_1248kiwvr00349" || gqlCalls.Load()-callsBefore != 1 {
		t.Fatalf("expected 1-call multi-prefix hit for KIWVR-349, got %+v deltaCalls=%d", r2, gqlCalls.Load()-callsBefore)
	}

	// 3. VRKM-1694 has official sampleMovie { hasVr: false, has2d: false } -> short-circuits in 1 call!
	callsBefore = gqlCalls.Load()
	_, err = res.Resolve(context.Background(), "VRKM-1694", "http://127.0.0.1:11513", false)
	var noSample *trailer.NoSampleError
	if !errors.As(err, &noSample) || noSample.ContentID != "vrkm01694" || !noSample.IsVR || gqlCalls.Load()-callsBefore != 1 {
		t.Fatalf("expected 1-call NoSampleError for VRKM-1694, got err=%v deltaCalls=%d", err, gqlCalls.Load()-callsBefore)
	}

	// 4. Second VRKM-1694 call hits RAM negative cache (0 GraphQL calls!)
	callsBefore = gqlCalls.Load()
	_, err = res.Resolve(context.Background(), "VRKM-1694", "http://127.0.0.1:11513", false)
	if !errors.As(err, &noSample) || gqlCalls.Load() != callsBefore {
		t.Fatalf("expected 0-call RAM negative cache hit, got err=%v deltaCalls=%d", err, gqlCalls.Load()-callsBefore)
	}

	// 5. Restarted resolver hits persisted SQLite negative cache (0 GraphQL calls!) and stats separate WarmURLs vs NoSamples!
	res2 := trailer.NewResolver(store, trailer.NetworkConfig{})
	res2.SetGraphQLURL(mockGQL.URL)
	callsBefore = gqlCalls.Load()
	_, err = res2.Resolve(context.Background(), "VRKM-1694", "http://127.0.0.1:11513", false)
	if !errors.As(err, &noSample) || gqlCalls.Load() != callsBefore {
		t.Fatalf("expected 0-call DB negative cache hit after restart, got err=%v deltaCalls=%d", err, gqlCalls.Load()-callsBefore)
	}
	st := res2.Stats()
	if st["warmUrls"] != 2 || st["noSamples"] != 1 {
		t.Fatalf("expected warmUrls=2 and noSamples=1, got %+v", st)
	}
}
