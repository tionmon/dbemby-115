package emby

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dbemby-115/internal/media"
	"dbemby-115/internal/mttlite"
)

func TestEmbyBootstrapPrewarmAndConcurrentIngestEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	strmDir := filepath.Join(tmp, "strm")

	// 1. Open real SQLite media.Store + MTTLite with DevMockMetaTube
	mediaStore, err := media.OpenStore(filepath.Join(tmp, "media.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer mediaStore.Close()

	mttBoot := mttlite.DefaultBootstrap()
	mttBoot.DataDir = filepath.Join(tmp, "mtt")
	mttBoot.PublicBaseURL = "http://192.168.1.164:11513/mtt"
	mttMod, err := mttlite.New(mttlite.Options{
		Bootstrap:                mttBoot,
		DevMockMetaTube:          true,
		AllowPrivateMediaForTest: true,
		DisableMaintenance:       true,
	})
	if err != nil {
		t.Fatalf("mttlite.New: %v", err)
	}
	defer mttMod.Close()

	// 2. High-fidelity mock Emby 4.8 server supporting Startup Wizard, Auth/Keys,
	//    System/Configuration, MetaTube GenericUI (/UI/View + /UI/Command),
	//    Webhooks (/Notifications/Services/Configured), VirtualFolders, and Media/Updated.
	var (
		mu              sync.Mutex
		wizardDone      bool
		adminUser       string
		adminPass       string
		userToken       = "emby-user-tok-123"
		apiKey          string
		monitorDelay    = 90
		mtSavedServer   string
		whSavedURL      string
		whSavedEvents   []string
		createdLibs     []VirtualFolderInfo
		mediaUpdated    []string
		moviesInEmby    []EmbyMovieItem
		probedIDs       []string
	)

	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/emby")
		tok := r.Header.Get("X-Emby-Token")
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodGet && p == "/System/Info/Public":
			_ = json.NewEncoder(w).Encode(ServerInfo{ServerName: "MockEmby", Version: "4.8.11.0", ID: "srv-test-01"})

		case r.Method == http.MethodGet && p == "/Startup/Configuration":
			mu.Lock()
			done := wizardDone
			mu.Unlock()
			if done {
				http.Error(w, "already initialized", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"UICulture":"en-us"}`))

		case r.Method == http.MethodPost && p == "/Startup/Configuration":
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && p == "/Startup/User":
			_, _ = w.Write([]byte(`{"Name":"root"}`))

		case r.Method == http.MethodPost && p == "/Startup/User":
			var b struct {
				Name     string `json:"Name"`
				Password string `json:"Password"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			adminUser = b.Name
			adminPass = b.Password
			mu.Unlock()
			w.WriteHeader(http.StatusOK)

		case r.Method == http.MethodPost && p == "/Startup/Complete":
			mu.Lock()
			wizardDone = true
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodPost && p == "/Users/AuthenticateByName":
			var b struct {
				Username string `json:"Username"`
				Pw       string `json:"Pw"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			ok := b.Username == adminUser && b.Pw == adminPass
			mu.Unlock()
			if !ok {
				http.Error(w, "invalid credentials", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"AccessToken": userToken,
				"User":        map[string]any{"Id": "user-1"},
			})

		case r.Method == http.MethodPost && p == "/Auth/Keys":
			if tok != userToken {
				http.Error(w, "unauth", http.StatusUnauthorized)
				return
			}
			mu.Lock()
			apiKey = "emby-persistent-key-abcdef123456"
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && p == "/Auth/Keys":
			mu.Lock()
			k := apiKey
			mu.Unlock()
			items := []map[string]any{}
			if k != "" {
				items = append(items, map[string]any{"AppName": "dbemby-115", "AccessToken": k, "IsActive": true})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Items": items})

		case r.Method == http.MethodGet && p == "/System/Info":
			mu.Lock()
			k := apiKey
			mu.Unlock()
			if tok != k {
				http.Error(w, "unauth", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(ServerInfo{ServerName: "MockEmby", Version: "4.8.11.0", ID: "srv-test-01"})

		case r.Method == http.MethodGet && p == "/System/Configuration":
			mu.Lock()
			md := monitorDelay
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"LibraryMonitorDelaySeconds": md})

		case r.Method == http.MethodPost && p == "/System/Configuration":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			if v, ok := b["LibraryMonitorDelaySeconds"].(float64); ok {
				mu.Lock()
				monitorDelay = int(v)
				mu.Unlock()
			}
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && p == "/Plugins":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "01cc53ec-c415-4108-bbd4-a684a9801a32", "Name": "MetaTube", "Version": "2025.410"},
				{"Id": "85a7b1d4-fbda-4e85-a0a2-ac303c9946a4", "Name": "Webhooks", "Version": "1.0.35"},
			})

		case r.Method == http.MethodGet && p == "/web/ConfigurationPages":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Name": "Settings", "DisplayName": "MetaTube", "Href": "genericui?PageId=01cc53%3ASettings"},
			})

		case r.Method == http.MethodGet && p == "/UI/View":
			if tok != userToken {
				http.Error(w, "user token required", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"PageId": "01cc53:Settings",
				"EditObjectContainer": map[string]any{
					"Object": map[string]any{"Server": "", "EnableTrailers": false},
				},
			})

		case r.Method == http.MethodPost && p == "/UI/Command":
			if tok != userToken {
				http.Error(w, "user token required", http.StatusBadRequest)
				return
			}
			var b struct {
				Data string `json:"Data"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			var obj map[string]any
			_ = json.Unmarshal([]byte(b.Data), &obj)
			mu.Lock()
			mtSavedServer, _ = obj["Server"].(string)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})

		case r.Method == http.MethodGet && p == "/Notifications/Services/Configured":
			_ = json.NewEncoder(w).Encode([]any{})

		case r.Method == http.MethodGet && p == "/Notifications/Services/Defaults":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"NotifierKey": "webhooknotifications",
				"Enabled":     true,
				"EventIds":    []string{},
				"Options":     map[string]any{},
			})

		case r.Method == http.MethodPost && p == "/Notifications/Services/Configured":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			if opts, ok := b["Options"].(map[string]any); ok {
				whSavedURL, _ = opts["Url"].(string)
			}
			if evs, ok := b["EventIds"].([]any); ok {
				whSavedEvents = nil
				for _, e := range evs {
					if s, ok := e.(string); ok {
						whSavedEvents = append(whSavedEvents, s)
					}
				}
			}
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && p == "/Library/VirtualFolders":
			mu.Lock()
			cp := append([]VirtualFolderInfo(nil), createdLibs...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(cp)

		case r.Method == http.MethodPost && p == "/Library/VirtualFolders":
			mu.Lock()
			createdLibs = append(createdLibs, VirtualFolderInfo{
				Name:           r.URL.Query().Get("Name"),
				ItemID:         "lib-3",
				CollectionType: "movies",
				Locations:      []string{"/strm"},
				LibraryOptions: map[string]any{},
			})
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodPost && p == "/Library/VirtualFolders/LibraryOptions":
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodPost && p == "/Library/Media/Updated":
			var b struct {
				Updates []struct {
					Path string `json:"Path"`
				} `json:"Updates"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			for _, u := range b.Updates {
				mediaUpdated = append(mediaUpdated, u.Path)
				if strings.HasSuffix(u.Path, ".strm") {
					dir := u.Path[:strings.LastIndex(u.Path, "/")]
					exists := false
					for _, m := range moviesInEmby {
						if strings.HasPrefix(m.Path, dir+"/") {
							exists = true
							break
						}
					}
					if !exists {
						id := "item-99"
						if !strings.Contains(u.Path, "SSIS-001") {
							id = "item-101"
						}
						moviesInEmby = append(moviesInEmby, EmbyMovieItem{
							ID:                id,
							ServerID:          "srv-test-01",
							Name:              "純粋な日本語タイトル",
							SortName:          "SSIS-001",
							Path:              u.Path,
							LocalTrailerCount: 1,
						})
					}
				}
			}
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && p == "/Items":
			mu.Lock()
			cp := append([]EmbyMovieItem(nil), moviesInEmby...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"Items": cp, "TotalRecordCount": len(cp)})

		case r.Method == http.MethodGet && p == "/Users":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "user-1", "Name": "dbemby", "Policy": map[string]any{"IsAdministrator": true}},
			})

		case r.Method == http.MethodPost && strings.HasPrefix(p, "/Items/") && strings.HasSuffix(p, "/PlaybackInfo"):
			itemID := strings.TrimSuffix(strings.TrimPrefix(p, "/Items/"), "/PlaybackInfo")
			mu.Lock()
			probedIDs = append(probedIDs, itemID)
			for i := range moviesInEmby {
				if moviesInEmby[i].ID == itemID {
					moviesInEmby[i].RunTimeTicks = 72200960000
					moviesInEmby[i].MediaStreams = []EmbyMediaStream{
						{Type: "Video", Codec: "h264", Width: 1920, Height: 1080},
						{Type: "Audio", Codec: "aac"},
					}
				}
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MediaSources": []map[string]any{
					{
						"Container":    "mp4",
						"Bitrate":      3957894,
						"Size":         3834000000,
						"RunTimeTicks": 72200960000,
						"MediaStreams": []EmbyMediaStream{
							{Type: "Video", Codec: "h264", Width: 1920, Height: 1080},
							{Type: "Audio", Codec: "aac"},
						},
					},
				},
			})

		case r.Method == http.MethodGet && strings.HasPrefix(p, "/Videos/") && strings.HasSuffix(p, "/AdditionalParts"):
			itemID := strings.TrimSuffix(strings.TrimPrefix(p, "/Videos/"), "/AdditionalParts")
			if itemID == "item-99" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Items": []map[string]any{{"Id": "item-99-cd2"}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Items": []any{}})

		default:
			http.NotFound(w, r)
		}
	}))
	defer embySrv.Close()

	svc, err := NewService(ServiceOptions{
		MediaStore:         mediaStore,
		MTTLite:            mttMod,
		DefaultStrmDir:     strmDir,
		DefaultPlayBaseURL: "http://192.168.1.164:11513",
		APIToken:           "db115_test_token",
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetAllowPrivateMediaForTest(true)
	defer svc.Close()

	// 3. Zero-touch Bootstrap test
	ctx := context.Background()
	bootRes, updatedCfg, err := svc.BootstrapFreshEmby(ctx, BootstrapRequest{
		ServerURL:     embySrv.URL,
		AdminUsername: "dbemby",
		AdminPassword: "StrongPassword123!",
		LibraryName:   "JAV",
		StrmLocalDir:  strmDir,
		StrmEmbyPath:  "/strm",
		PlayBaseURL:   "http://192.168.1.164:11513",
	})
	if err != nil {
		t.Fatalf("BootstrapFreshEmby failed: %v (res=%+v)", err, bootRes)
	}
	if !bootRes.OK || !bootRes.MetaTubeConfigured || !bootRes.WebhookConfigured || bootRes.LibraryID != "lib-3" {
		t.Fatalf("unexpected BootstrapResult: %+v", bootRes)
	}
	if !updatedCfg.IsReady() || updatedCfg.APIKey != "emby-persistent-key-abcdef123456" {
		t.Fatalf("updated Emby config not ready: %+v", updatedCfg.PublicView())
	}
	mu.Lock()
	if monitorDelay != 1 || mtSavedServer != "http://192.168.1.164:11513/mtt" || !strings.Contains(whSavedURL, "api_key=db115_test_token") || len(whSavedEvents) != 1 || whSavedEvents[0] != "library.new" {
		mu.Unlock()
		t.Fatalf("bootstrap side effects mismatch: delay=%d mt=%q wh=%q events=%v", monitorDelay, mtSavedServer, whSavedURL, whSavedEvents)
	}
	mu.Unlock()

	// Verify auto-sync pushed Emby URL & API Key to mttlite
	mtRT := mttMod.Settings()
	if mtRT.MediaServerType != "emby" || mtRT.MediaServerURL != embySrv.URL || mtRT.MediaServerAPIKey != "emby-persistent-key-abcdef123456" {
		t.Fatalf("expected auto-sync to mttlite settings, got type=%q url=%q", mtRT.MediaServerType, mtRT.MediaServerURL)
	}

	// 4. Detail-page Prewarm test
	prepCalled := false
	pwRes, err := svc.Prewarm(ctx, "SSIS-001", nil, func(_ context.Context, code string) error {
		prepCalled = code == "SSIS-001"
		return nil
	})
	if err != nil || !pwRes.OK || !prepCalled || pwRes.Title == "" || pwRes.TrailerURL == "" {
		t.Fatalf("Prewarm unexpected: res=%+v prep=%v err=%v", pwRes, prepCalled, err)
	}

	// 5. Concurrent Library Ingest (multi-part 2P -> cd1/cd2 + movie.nfo + poster + fanart + backdrops + trailer + O(1) scan!)
	items := []media.Item{
		{PickCode: "pc001", Code: "SSIS-001", FileName: "SSIS-001-cd1.mp4", PartIndex: 1},
		{PickCode: "pc002", Code: "SSIS-001", FileName: "SSIS-001-cd2.mp4", PartIndex: 2},
	}
	doneCh := make(chan bool, 1)
	var lastStatus, lastItemID string
	svc.IngestFromLibraryAsync("emby_test_1", "SSIS-001", items, nil, false, "http://192.168.1.164:11513", func(_ string, st, itemID, _, _ string) {
		if st != "" {
			lastStatus = st
		}
		if itemID != "" {
			lastItemID = itemID
		}
	}, func(ok bool, errMsg string) {
		if !ok {
			t.Errorf("IngestFromLibraryAsync failed: %s", errMsg)
		}
		doneCh <- ok
	})
	select {
	case ok := <-doneCh:
		if !ok {
			t.Fatal("ingest returned !ok")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for IngestFromLibraryAsync")
	}
	if lastStatus != "ready" || lastItemID != "item-99" {
		t.Fatalf("expected status=ready itemId=item-99, got %q / %q", lastStatus, lastItemID)
	}

	// Verify generated files on disk
	workDir := filepath.Join(strmDir, "S", "SSIS-001")
	for _, rel := range []string{
		"SSIS-001-cd1.strm",
		"SSIS-001-cd2.strm",
		"movie.nfo",
		"poster.jpg",
		"fanart.jpg",
		"thumb.jpg",
		"backdrop1.jpg",
		filepath.Join("trailers", "trailer.strm"),
	} {
		raw, err := os.ReadFile(filepath.Join(workDir, rel))
		if err != nil || len(raw) == 0 {
			t.Fatalf("expected non-empty generated file %s, err=%v", rel, err)
		}
	}
	cd1Bytes, _ := os.ReadFile(filepath.Join(workDir, "SSIS-001-cd1.strm"))
	if strings.TrimSpace(string(cd1Bytes)) != "http://192.168.1.164:11513/p/pc001/SSIS-001-cd1.mp4" {
		t.Fatalf("unexpected cd1.strm content: %q", string(cd1Bytes))
	}
	nfoBytes, _ := os.ReadFile(filepath.Join(workDir, "movie.nfo"))
	var parsedNFO nfoMovie
	if err := xml.Unmarshal(nfoBytes, &parsedNFO); err != nil {
		t.Fatalf("invalid movie.nfo XML: %v\n%s", err, string(nfoBytes))
	}
	if parsedNFO.MetaTubeID != "FANZA:ssis00001" {
		t.Fatalf("expected MetaTubeID FANZA:ssis00001 in movie.nfo, got %q", parsedNFO.MetaTubeID)
	}

	// Verify O(1) StatusBatch reflects ready Emby item with clickable Web URL
	batch := svc.StatusBatch([]string{"SSIS-001", "NONEXIST-999"})
	st := batch["SSIS-001"]
	if !st.InEmby || st.EmbyItemID != "item-99" || !strings.Contains(st.EmbyURL, "item?id=item-99&serverId=srv-test-01") {
		t.Fatalf("unexpected Emby StatusBatch entry: %+v", st)
	}
	if _, exists := batch["NONEXIST-999"]; exists {
		t.Fatal("unexpected entry for non-existent code")
	}

	// Wait briefly for background ProbeMediaInfo to persist MediaStreams for both cd1 & cd2
	deadline := time.Now().Add(4 * time.Second)
	var rec ItemRecord
	for time.Now().Before(deadline) {
		rec, _ = svc.Store().Get("SSIS-001")
		if rec.MediaInfo != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if rec.MediaInfo != "1080p H264/AAC · 2:00:20" {
		t.Fatalf("expected auto-probed MediaInfo '1080p H264/AAC · 2:00:20', got %q", rec.MediaInfo)
	}
	mu.Lock()
	gotProbed := append([]string(nil), probedIDs...)
	mu.Unlock()
	if len(gotProbed) < 2 || gotProbed[0] != "item-99" || gotProbed[1] != "item-99-cd2" {
		t.Fatalf("expected PlaybackInfo probed for both primary and AdditionalPart, got %v", gotProbed)
	}

	// Verify ExtractMissingMediaInfo skips already-probed items and probes missing ones cleanly
	mu.Lock()
	moviesInEmby = append(moviesInEmby, EmbyMovieItem{
		ID:       "item-100",
		ServerID: "srv-test-01",
		Name:     "ABP-001 Missing MediaInfo",
		Path:     "/strm/A/ABP-001/ABP-001.strm",
	})
	mu.Unlock()
	probedCnt, skippedCnt, failedCnt, _, err := svc.ExtractMissingMediaInfo(ctx, 10)
	if err != nil || probedCnt != 1 || skippedCnt != 1 || failedCnt != 0 {
		t.Fatalf("ExtractMissingMediaInfo mismatch: probed=%d skipped=%d failed=%d err=%v", probedCnt, skippedCnt, failedCnt, err)
	}
	abpRec, ok := svc.Store().Get("ABP-001")
	if !ok || abpRec.MediaInfo != "1080p H264/AAC · 2:00:20" {
		t.Fatalf("expected ABP-001 MediaInfo saved in store, got ok=%v rec=%+v", ok, abpRec)
	}

	// 6. Parallel Push PreStage + FinalizeAfterPush test
	svc.StartPreStageAsync("job_par_1", "200GANA-2348", nil, false, nil)
	svc.FinalizeAfterPush(ctx, "job_par_1", "200GANA-2348", []media.Item{
		{PickCode: "pcgana1", Code: "200GANA-2348", FileName: "200GANA-2348.mp4"},
	}, "http://192.168.1.164:11513", nil)
	singleStrm, err := os.ReadFile(filepath.Join(strmDir, "2", "200GANA-2348", "200GANA-2348.strm"))
	if err != nil || strings.TrimSpace(string(singleStrm)) != "http://192.168.1.164:11513/p/pcgana1/200GANA-2348.mp4" {
		t.Fatalf("FinalizeAfterPush failed to write single .strm: content=%q err=%v", string(singleStrm), err)
	}
}

func TestFastProviderAndBucketPrecreation(t *testing.T) {
	cases := []struct {
		code     string
		disabled []string
		want     string
	}{
		{"JUR-939", nil, "FANZA"},
		{"JUR-939", []string{"FANZA"}, ""},
		{"200GANA-2348", nil, "MGS"},
		{"SIRO-5123", nil, "MGS"},
		{"FC2-PPV-1234567", nil, "FC2"},
		{"010125-001", nil, ""},
		{"HEYZO-1234", nil, ""},
	}
	for _, tc := range cases {
		if got := fastProviderForCode(tc.code, tc.disabled); got != tc.want {
			t.Fatalf("fastProviderForCode(%q, %v) = %q, want %q", tc.code, tc.disabled, got, tc.want)
		}
	}
	dir := filepath.Join(t.TempDir(), "strm")
	if err := EnsureBucketDirs(dir); err != nil {
		t.Fatalf("EnsureBucketDirs: %v", err)
	}
	for _, b := range []string{"0", "9", "A", "Z", "_"} {
		st, err := os.Stat(filepath.Join(dir, b))
		if err != nil || !st.IsDir() {
			t.Fatalf("expected bucket dir %s to exist, err=%v", b, err)
		}
	}
}

func TestNormalizePosterForEmbyAndStoreStrmFilesPreservation(t *testing.T) {
	// 1. Classic JAV DVD full jacket (800x538) -> right-aligned 2:3 crop (359x538)
	makeRectJPEG := func(w, h int, rightRed bool) []byte {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if rightRed && x >= w/2 {
					img.Set(x, y, color.RGBA{R: 220, G: 30, B: 30, A: 255})
				} else {
					img.Set(x, y, color.RGBA{R: 30, G: 60, B: 200, A: 255})
				}
			}
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	dvdRaw := makeRectJPEG(800, 538, true)
	dvdOut := normalizePosterForEmby(dvdRaw)
	w, h := imageDimensions(dvdOut)
	if w != 359 || h != 538 {
		t.Fatalf("expected right-cropped 359x538 poster from 800x538 jacket, got %dx%d", w, h)
	}
	// Verify it cropped the RIGHT side (red), not the left side (blue)!
	decoded, _, err := image.Decode(bytes.NewReader(dvdOut))
	if err != nil {
		t.Fatal(err)
	}
	r, _, b, _ := decoded.At(w/2, h/2).RGBA()
	if r <= b {
		t.Fatalf("expected right-half red front cover, got R=%d B=%d", r, b)
	}

	// 2. Square 300x300 cover -> center-cropped 200x300 (exact 2:3)
	sqOut := normalizePosterForEmby(makeRectJPEG(300, 300, false))
	sw, sh := imageDimensions(sqOut)
	if sw != 200 || sh != 300 {
		t.Fatalf("expected center-cropped 200x300 poster from 300x300 square, got %dx%d", sw, sh)
	}

	// 3. Already portrait 400x600 -> untouched raw bytes
	portRaw := makeRectJPEG(400, 600, false)
	portOut := normalizePosterForEmby(portRaw)
	if !bytes.Equal(portRaw, portOut) {
		t.Fatal("expected already-2:3 portrait bytes to pass through untouched")
	}

	// 4. Store.Upsert with StrmFiles=nil must NEVER overwrite existing strm_files_json with 'null'
	dbPath := filepath.Join(t.TempDir(), "emby_store.db")
	ms, err := media.OpenStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()
	st, err := NewStore(ms.DB(), ms.ReadDB())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Upsert(ItemRecord{
		Code:       "JUR-941",
		EmbyItemID: "162",
		StrmDir:    "/strm/J/JUR-941",
		StrmFiles:  []string{"JUR-941.strm"},
		Status:     "ready",
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate probeMediaInfoAsync upserting MediaInfo with StrmFiles: nil
	if err := st.Upsert(ItemRecord{
		Code:       "JUR-941",
		EmbyItemID: "162",
		MediaInfo:  "1080p H264/AAC · 1:58:35",
		Status:     "ready",
	}); err != nil {
		t.Fatal(err)
	}
	// Reload fresh Store from SQLite to confirm DB row wasn't clobbered to 'null'!
	st2, err := NewStore(ms.DB(), ms.ReadDB())
	if err != nil {
		t.Fatal(err)
	}
	got, ok := st2.Get("JUR-941")
	if !ok || len(got.StrmFiles) != 1 || got.StrmFiles[0] != "JUR-941.strm" || got.MediaInfo != "1080p H264/AAC · 1:58:35" {
		t.Fatalf("expected StrmFiles preserved across nil-slice upsert & reload, got ok=%v rec=%+v", ok, got)
	}

	// 5. UpdateMediaInfoIfExists must NOT resurrect a deleted item!
	if err := st2.Delete("JUR-941"); err != nil {
		t.Fatal(err)
	}
	updated, err := st2.UpdateMediaInfoIfExists("JUR-941", "162", "4K HEVC/AAC")
	if err != nil || updated {
		t.Fatalf("expected UpdateMediaInfoIfExists=false after delete, got updated=%v err=%v", updated, err)
	}
	if _, still := st2.Get("JUR-941"); still {
		t.Fatal("deleted Emby record must never be resurrected by late MediaInfo probe")
	}

	// 6. WriteSTRMFiles must not collide when PartIndex=0 and PartIndex=1 coexist
	colDir := filepath.Join(t.TempDir(), "strm")
	_, names, err := WriteSTRMFiles(colDir, "JUVR-234", []media.Item{
		{PickCode: "pc0", Code: "JUVR-234", FileName: "JUVR-234.mp4", PartIndex: 0},
		{PickCode: "pc1", Code: "JUVR-234", FileName: "JUVR-234-CD1.mp4", PartIndex: 1},
		{PickCode: "pc2", Code: "JUVR-234", FileName: "JUVR-234-CD2.mp4", PartIndex: 2},
	}, "http://127.0.0.1:11513")
	if err != nil || len(names) != 3 || names[0] == names[1] || names[1] == names[2] {
		t.Fatalf("expected 3 unique .strm names without collision, got names=%v err=%v", names, err)
	}

	// 7. inferImageReferer supplies correct Referer for JavDB/JavBus/DMM when omitted
	if got := inferImageReferer("https://c0.jdbstatic.com/covers/zn/ZNvZ76.jpg", ""); got != "https://javdb.com/" {
		t.Fatalf("expected javdb referer for jdbstatic, got %q", got)
	}
	if got := inferImageReferer("https://pics.dmm.co.jp/mono/movie/adult/n_1544prian045/n_1544prian045pl.jpg", ""); got != "https://www.dmm.co.jp/" {
		t.Fatalf("expected dmm referer for pics.dmm.co.jp, got %q", got)
	}
}
