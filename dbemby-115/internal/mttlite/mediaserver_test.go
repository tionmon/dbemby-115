package mttlite

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMediaServerEnrichSummaryTrailersAndWebhook(t *testing.T) {
	tmp := t.TempDir()
	store, err := OpenStore(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	mockMT := NewMockMetaTubeServer("mt-ms-tok")
	defer mockMT.Close()

	// Add a duplicate still URL to FANZA:ssis00001 to verify SHA-256 deduplication during EnrichItemStills.
	mockMT.mu.Lock()
	m := mockMT.movies["FANZA:ssis00001"]
	m.PreviewImages = append(m.PreviewImages, m.PreviewImages[0]) // duplicate of still #1
	mockMT.movies["FANZA:ssis00001"] = m
	mockMT.mu.Unlock()

	var (
		embyMu          sync.Mutex
		uploadedPaths   []string
		uploadedB64Lens []int
		avatarUploads   int
		taskStarted     int
		refreshCalls    int
		summaryQueries  int
		taskState       = "Idle"
	)

	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "emby-secret-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/System/Info":
			writeJSON(w, http.StatusOK, ServerInfo{ServerName: "TestEmby", Version: "4.8.10", ID: "srv-1"})

		case r.Method == http.MethodGet && r.URL.Path == "/Items":
			ids := r.URL.Query().Get("Ids")
			if ids == "movie-1" {
				writeJSON(w, http.StatusOK, map[string]any{
					"Items": []embyMovieItem{
						{
							ID:                "movie-1",
							Name:              "SSIS-001",
							Path:              "/media/SSIS-001.strm",
							ProviderIds:       map[string]string{"MetaTube": "FANZA:ssis00001", "TrailerUrl": "http://mtt:9300/api/v1/trailers/stream/SSIS-001?sig=x"},
							BackdropImageTags: []string{"cover-tag-0"},
							LocalTrailerCount: 0,
						},
					},
				})
				return
			}
			embyMu.Lock()
			summaryQueries++
			embyMu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{
				"TotalRecordCount": 2,
				"Items": []embyMovieItem{
					{
						ID:                "movie-1",
						Name:              "SSIS-001",
						ProviderIds:       map[string]string{"MetaTube": "FANZA:ssis00001"},
						BackdropImageTags: []string{"tag0"},
						LocalTrailerCount: 0,
					},
					{
						ID:                "movie-2",
						Name:              "200GANA-2348",
						ProviderIds:       map[string]string{"MetaTube": "MGS:200gana-2348"},
						BackdropImageTags: []string{"tag0", "tag1", "tag2"},
						LocalTrailerCount: 1,
					},
				},
			})

		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/Images/Backdrop/"):
			raw, _ := io.ReadAll(r.Body)
			decoded, err := base64.StdEncoding.DecodeString(string(raw))
			if err != nil || len(decoded) < 100 {
				http.Error(w, "invalid base64 image", http.StatusBadRequest)
				return
			}
			embyMu.Lock()
			uploadedPaths = append(uploadedPaths, r.URL.Path)
			uploadedB64Lens = append(uploadedB64Lens, len(decoded))
			embyMu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && r.URL.Path == "/Persons":
			writeJSON(w, http.StatusOK, map[string]any{
				"Items": []map[string]any{
					{"Id": "p1", "Name": "葵つかさ\u200B", "ImageTags": map[string]string{}},
					{"Id": "p2", "Name": "AlreadyHas", "ImageTags": map[string]string{"Primary": "abc"}},
				},
			})

		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/Images/Primary"):
			embyMu.Lock()
			avatarUploads++
			embyMu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && r.URL.Path == "/ScheduledTasks":
			embyMu.Lock()
			st := taskState
			embyMu.Unlock()
			writeJSON(w, http.StatusOK, []map[string]any{
				{"Id": "gen-trailers-id", "Name": "Generate Trailers", "State": st},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/ScheduledTasks/Running/gen-trailers-id":
			embyMu.Lock()
			taskStarted++
			taskState = "Running"
			embyMu.Unlock()
			go func() {
				time.Sleep(30 * time.Millisecond)
				embyMu.Lock()
				taskState = "Idle"
				embyMu.Unlock()
			}()
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && r.URL.Path == "/ScheduledTasks/gen-trailers-id":
			embyMu.Lock()
			st := taskState
			embyMu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{"State": st})

		case r.Method == http.MethodPost && r.URL.Path == "/Library/Refresh":
			embyMu.Lock()
			refreshCalls++
			embyMu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		default:
			http.NotFound(w, r)
		}
	}))
	defer embySrv.Close()

	rt := DefaultRuntimeSettings(DefaultBootstrap())
	rt.MetaTubeURL = mockMT.URL()
	rt.MetaTubeToken = "mt-ms-tok"
	rt.MediaServerType = "emby"
	rt.MediaServerURL = embySrv.URL
	rt.MediaServerAPIKey = "emby-secret-key"
	rt.MediaServerDebounceSec = 1
	rt.MaxStillsCount = 8

	rm := NewResilienceManager(filepath.Join(tmp, "cache"))
	mt := NewMetaTubeClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)
	ms := NewMediaServerService(mt, func() *RuntimeSettings { return rt.Clone() }, nil)
	ms.SetAllowPrivateMediaForTest(true)
	ms.webhookInspectDelay = 20 * time.Millisecond
	ms.taskPollInterval = 20 * time.Millisecond
	defer ms.Stop()

	ctx := context.Background()

	// 1. TestConnection
	info, err := ms.TestConnection(ctx)
	if err != nil || info.ServerName != "TestEmby" {
		t.Fatalf("TestConnection failed: info=%+v err=%v", info, err)
	}

	// 2. GetLibrarySummary (with 30s TTL cache)
	sum1 := ms.GetLibrarySummary(ctx, false)
	if !sum1.Connected || sum1.TotalMovies != 2 || sum1.WithStillsCount != 1 || sum1.WithTrailerCount != 1 || sum1.WithMetaTubeCount != 2 {
		t.Fatalf("unexpected LibrarySummary: %+v", sum1)
	}
	_ = ms.GetLibrarySummary(ctx, false)
	embyMu.Lock()
	qCount := summaryQueries
	embyMu.Unlock()
	if qCount != 1 {
		t.Fatalf("expected 30s TTL cache to serve 2nd summary query, got %d upstream queries", qCount)
	}

	// 3. EnrichItemStills (uploads Base64 stills to Backdrop/1..3, deduplicating the 4th duplicate still via SHA-256!)
	uploaded, err := ms.EnrichItemStills(ctx, "movie-1", 0, false)
	if err != nil {
		t.Fatalf("EnrichItemStills failed: %v", err)
	}
	if uploaded != 3 {
		t.Fatalf("expected 3 unique stills uploaded (4th was SHA-256 dup), got %d", uploaded)
	}
	embyMu.Lock()
	gotPaths := append([]string{}, uploadedPaths...)
	embyMu.Unlock()
	wantPaths := []string{
		"/Items/movie-1/Images/Backdrop/1",
		"/Items/movie-1/Images/Backdrop/2",
		"/Items/movie-1/Images/Backdrop/3",
	}
	if strings.Join(gotPaths, ",") != strings.Join(wantPaths, ",") {
		t.Fatalf("unexpected backdrop upload paths: got=%v want=%v", gotPaths, wantPaths)
	}

	// 4. BackfillMissingActorAvatars
	actorRes, err := ms.BackfillMissingActorAvatars(ctx, 10)
	if err != nil || actorRes.Checked != 2 || actorRes.Updated != 1 || actorRes.Skipped != 1 {
		t.Fatalf("BackfillMissingActorAvatars unexpected: res=%+v err=%v", actorRes, err)
	}
	embyMu.Lock()
	gotAv := avatarUploads
	embyMu.Unlock()
	if gotAv != 1 {
		t.Fatalf("expected 1 avatar uploaded, got %d", gotAv)
	}

	// 5. TriggerGenerateTrailersAndScan
	ran, err := ms.TriggerGenerateTrailersAndScan(ctx)
	if err != nil || !ran {
		t.Fatalf("TriggerGenerateTrailersAndScan failed: ran=%v err=%v", ran, err)
	}
	embyMu.Lock()
	started, refreshed := taskStarted, refreshCalls
	embyMu.Unlock()
	if started != 1 || refreshed != 1 {
		t.Fatalf("expected taskStarted=1 refreshCalls=1, got %d / %d", started, refreshed)
	}

	// 6. HandleWebhook: non-Movie item ignored (loop prevention) + 5m dedup on Movie
	ev, name := ms.HandleWebhook([]byte(`{"Event":"library.new","Item":{"Id":"tr-1","Name":"SSIS-001 Trailer","Type":"Trailer"}}`))
	if ev != "library.new" || name != "SSIS-001 Trailer" {
		t.Fatalf("unexpected non-movie webhook parse: ev=%q name=%q", ev, name)
	}
	// Reset upload tracker to observe Movie webhook
	embyMu.Lock()
	uploadedPaths = nil
	embyMu.Unlock()

	ev, name = ms.HandleWebhook([]byte(`{"Event":"library.new","Item":{"Id":"movie-1","Name":"SSIS-001","Type":"Movie"}}`))
	if ev != "library.new" || name != "SSIS-001" {
		t.Fatalf("unexpected movie webhook parse: ev=%q name=%q", ev, name)
	}
	// Second identical webhook within 5m must be deduplicated
	ms.HandleWebhook([]byte(`{"Event":"library.new","Item":{"Id":"movie-1","Name":"SSIS-001","Type":"Movie"}}`))

	// Wait briefly for webhook background inspection to run
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		embyMu.Lock()
		n := len(uploadedPaths)
		embyMu.Unlock()
		if n >= 3 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	embyMu.Lock()
	gotWebhookUploads := len(uploadedPaths)
	embyMu.Unlock()
	if gotWebhookUploads != 3 {
		t.Fatalf("expected webhook to enrich movie-1 once (3 uploads, 2nd deduped), got %d", gotWebhookUploads)
	}
}

func TestMediaServerPaginationPastFirstPageAndSSRFProtection(t *testing.T) {
	tmp := t.TempDir()
	store, err := OpenStore(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	mockMT := NewMockMetaTubeServer("mt-page-tok")
	defer mockMT.Close()

	// Build 105 movies: first 100 already have 2 backdrops (skipped), last 5 on page 2 need stills!
	allMovies := make([]embyMovieItem, 105)
	for i := 0; i < 105; i++ {
		tags := []string{"cover0", "still1"}
		if i >= 100 {
			tags = []string{"cover0"}
		}
		allMovies[i] = embyMovieItem{
			ID:                fmt.Sprintf("mov-%d", i),
			Name:              fmt.Sprintf("SSIS-001 #%d", i),
			Path:              "/media/SSIS-001.strm",
			ProviderIds:       map[string]string{"metatube": "FANZA:ssis00001"}, // lowercase key tests case-insensitive lookup
			BackdropImageTags: tags,
		}
	}

	// Build 105 persons: first 100 already have Primary avatars, last 5 on page 2 need avatars!
	type personRow struct {
		ID        string            `json:"Id"`
		Name      string            `json:"Name"`
		ImageTags map[string]string `json:"ImageTags"`
	}
	allPersons := make([]personRow, 105)
	for i := 0; i < 105; i++ {
		tags := map[string]string{"Primary": "has-avatar"}
		if i >= 100 {
			tags = map[string]string{}
		}
		allPersons[i] = personRow{
			ID:        fmt.Sprintf("per-%d", i),
			Name:      fmt.Sprintf("女優%d", i),
			ImageTags: tags,
		}
	}

	var (
		mu             sync.Mutex
		movieStartIdxs []int
		actorStartIdxs []int
		stillUploads   int
		avatarUploads  int
	)
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/Items":
			start, _ := strconv.Atoi(r.URL.Query().Get("StartIndex"))
			lim, _ := strconv.Atoi(r.URL.Query().Get("Limit"))
			if lim <= 0 {
				lim = 100
			}
			mu.Lock()
			movieStartIdxs = append(movieStartIdxs, start)
			mu.Unlock()
			end := start + lim
			if start > len(allMovies) {
				start = len(allMovies)
			}
			if end > len(allMovies) {
				end = len(allMovies)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"Items":            allMovies[start:end],
				"TotalRecordCount": len(allMovies),
			})
		case r.Method == http.MethodGet && r.URL.Path == "/Persons":
			start, _ := strconv.Atoi(r.URL.Query().Get("StartIndex"))
			lim, _ := strconv.Atoi(r.URL.Query().Get("Limit"))
			if lim <= 0 {
				lim = 100
			}
			mu.Lock()
			actorStartIdxs = append(actorStartIdxs, start)
			mu.Unlock()
			end := start + lim
			if start > len(allPersons) {
				start = len(allPersons)
			}
			if end > len(allPersons) {
				end = len(allPersons)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"Items":            allPersons[start:end],
				"TotalRecordCount": len(allPersons),
			})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/Images/Backdrop/"):
			mu.Lock()
			stillUploads++
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/Images/Primary"):
			mu.Lock()
			avatarUploads++
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer embySrv.Close()

	rt := DefaultRuntimeSettings(DefaultBootstrap())
	rt.MetaTubeURL = mockMT.URL()
	rt.MetaTubeToken = "mt-page-tok"
	rt.MediaServerType = "emby"
	rt.MediaServerURL = embySrv.URL
	rt.MediaServerAPIKey = "emby-key"

	rm := NewResilienceManager(filepath.Join(tmp, "cache"))
	mt := NewMetaTubeClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)

	// 1. Default allowPrivateForTest=false blocks private 127.0.0.1 external still/avatar fetches
	strictMS := NewMediaServerService(mt, func() *RuntimeSettings { return rt.Clone() }, nil)
	defer strictMS.Stop()
	strictActorRes, err := strictMS.BackfillMissingActorAvatars(context.Background(), 20)
	if err != nil {
		t.Fatalf("strict BackfillMissingActorAvatars error: %v", err)
	}
	if strictActorRes.Updated != 0 || len(strictActorRes.Failures) != 5 {
		t.Fatalf("expected strict SSRF check to block 5 loopback avatar downloads, got %+v", strictActorRes)
	}

	// 2. With allowPrivateForTest=true, pagination crosses page 1 (StartIndex=0) into page 2 (StartIndex=100)
	ms := NewMediaServerService(mt, func() *RuntimeSettings { return rt.Clone() }, nil)
	ms.SetAllowPrivateMediaForTest(true)
	defer ms.Stop()

	mu.Lock()
	movieStartIdxs = nil
	actorStartIdxs = nil
	stillUploads = 0
	avatarUploads = 0
	mu.Unlock()

	enrichRes, err := ms.EnrichLibraryStills(context.Background(), 3, 20, false)
	if err != nil {
		t.Fatalf("EnrichLibraryStills: %v", err)
	}
	if enrichRes.Checked != 105 || enrichRes.Skipped != 100 || enrichRes.Enriched != 5 || enrichRes.StillsUploaded != 15 {
		t.Fatalf("unexpected EnrichLibraryStills paginated result: %+v", enrichRes)
	}

	actorRes, err := ms.BackfillMissingActorAvatars(context.Background(), 20)
	if err != nil {
		t.Fatalf("BackfillMissingActorAvatars: %v", err)
	}
	if actorRes.Checked != 105 || actorRes.Skipped != 100 || actorRes.Updated != 5 {
		t.Fatalf("unexpected BackfillMissingActorAvatars paginated result: %+v", actorRes)
	}

	mu.Lock()
	gotMovieStarts := append([]int{}, movieStartIdxs...)
	gotActorStarts := append([]int{}, actorStartIdxs...)
	mu.Unlock()
	if len(gotMovieStarts) < 2 || gotMovieStarts[0] != 0 || gotMovieStarts[1] != 100 {
		t.Fatalf("expected movie pagination StartIndex [0, 100], got %v", gotMovieStarts)
	}
	if len(gotActorStarts) < 2 || gotActorStarts[0] != 0 || gotActorStarts[1] != 100 {
		t.Fatalf("expected actor pagination StartIndex [0, 100], got %v", gotActorStarts)
	}
}
