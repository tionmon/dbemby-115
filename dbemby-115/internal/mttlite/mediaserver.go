package mttlite

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type ServerInfo struct {
	ServerName string `json:"ServerName"`
	Version    string `json:"Version"`
	ID         string `json:"Id"`
}

type ActorSyncResult struct {
	Checked  int      `json:"checked"`
	Updated  int      `json:"updated"`
	Skipped  int      `json:"skipped"`
	Failures []string `json:"failures,omitempty"`
}

type EnrichResult struct {
	Checked        int      `json:"checked"`
	Enriched       int      `json:"enriched"`
	StillsUploaded int      `json:"stills_uploaded"`
	Skipped        int      `json:"skipped"`
	Failures       []string `json:"failures,omitempty"`
}

type LibrarySummary struct {
	Connected         bool   `json:"connected"`
	ServerName        string `json:"server_name,omitempty"`
	Version           string `json:"version,omitempty"`
	TotalMovies       int    `json:"total_movies"`
	WithStillsCount   int    `json:"with_stills_count"`
	WithTrailerCount  int    `json:"with_trailer_count"`
	WithMetaTubeCount int    `json:"with_metatube_count"`
	Error             string `json:"error,omitempty"`
}

type embyMovieItem struct {
	ID                string            `json:"Id"`
	Name              string            `json:"Name"`
	Path              string            `json:"Path"`
	ProviderIds       map[string]string `json:"ProviderIds"`
	BackdropImageTags []string          `json:"BackdropImageTags"`
	LocalTrailerCount int               `json:"LocalTrailerCount"`
}

type webhookJob struct {
	itemID  string
	readyAt time.Time
}

const (
	maxRecentWebhookItems = 2048
	webhookQueueCapacity  = 256
	maxStillImageBytes    = 12 * 1024 * 1024
	maxAvatarImageBytes   = 8 * 1024 * 1024
)

// MediaServerService integrates with Emby/Jellyfin for library inspection,
// actor avatar backfill, HD backdrop still enrichment, Generate Trailers automation,
// and debounced loop-safe webhook handling.
type MediaServerService struct {
	mt          *MetaTubeClient
	getSettings func() *RuntimeSettings
	onLog       func(level, msg string)

	mu                sync.Mutex
	trailerTimer      *time.Timer
	trailerTimerGen   uint64
	actorSyncTimer    *time.Timer
	actorSyncTimerGen uint64
	actorSyncRunning  bool
	recentItems       map[string]time.Time
	trailerMu         sync.Mutex
	enrichSem         chan struct{}
	webhookCh         chan webhookJob
	webhookStarted    bool
	stopped           bool
	stopCtx           context.Context
	stopCancel        context.CancelFunc
	bgWg              sync.WaitGroup

	// Overridable timings (defaults: 3s webhook inspect delay, 2s task poll interval).
	webhookInspectDelay time.Duration
	taskPollInterval    time.Duration

	// Reusable pooled HTTP clients.
	hcMu                sync.Mutex
	embyHC              *http.Client
	imgHC               *http.Client
	imgHCProxy          string
	allowPrivateForTest bool
	imgHCAllowPrivate   bool

	// Cached Emby library summary (30s TTL).
	summaryMu    sync.Mutex
	summaryCache *LibrarySummary
	summaryAt    time.Time
}

func NewMediaServerService(mt *MetaTubeClient, getSettings func() *RuntimeSettings, onLog func(level, msg string)) *MediaServerService {
	ctx, cancel := context.WithCancel(context.Background())
	return &MediaServerService{
		mt:                  mt,
		getSettings:         getSettings,
		onLog:               onLog,
		recentItems:         make(map[string]time.Time),
		enrichSem:           make(chan struct{}, 3),
		webhookCh:           make(chan webhookJob, webhookQueueCapacity),
		stopCtx:             ctx,
		stopCancel:          cancel,
		webhookInspectDelay: 3 * time.Second,
		taskPollInterval:    2 * time.Second,
	}
}

// SetAllowPrivateMediaForTest controls whether external still/avatar downloads may
// contact loopback/private hosts (for unit tests and DevMockMetaTube only).
func (s *MediaServerService) SetAllowPrivateMediaForTest(allow bool) {
	var oldImg *http.Client
	s.hcMu.Lock()
	s.allowPrivateForTest = allow
	if s.imgHC != nil && s.imgHCAllowPrivate != allow {
		oldImg = s.imgHC
		s.imgHC = nil
	}
	s.hcMu.Unlock()
	if oldImg != nil {
		oldImg.CloseIdleConnections()
	}
}

func (s *MediaServerService) getEmbyClient() *http.Client {
	s.hcMu.Lock()
	defer s.hcMu.Unlock()
	if s.embyHC == nil {
		s.embyHC = NewHTTPClient("", 25*time.Second)
	}
	return s.embyHC
}

func (s *MediaServerService) getImageClient(proxyURL string) *http.Client {
	var oldHC *http.Client
	s.hcMu.Lock()
	if s.imgHC == nil || s.imgHCProxy != proxyURL || s.imgHCAllowPrivate != s.allowPrivateForTest {
		oldHC = s.imgHC
		s.imgHC = NewPublicSafeHTTPClient(proxyURL, 20*time.Second, s.allowPrivateForTest)
		s.imgHCProxy = proxyURL
		s.imgHCAllowPrivate = s.allowPrivateForTest
	}
	hc := s.imgHC
	s.hcMu.Unlock()
	if oldHC != nil {
		oldHC.CloseIdleConnections()
	}
	return hc
}

func (s *MediaServerService) invalidateSummaryCache() {
	s.summaryMu.Lock()
	s.summaryCache = nil
	s.summaryMu.Unlock()
}

func effectiveMaxStills(requested int, rt *RuntimeSettings) int {
	n := requested
	if n <= 0 && rt != nil {
		n = rt.MaxStillsCount
	}
	if n <= 0 {
		n = 8
	}
	if n > 15 {
		n = 15
	}
	return n
}

// Stop gracefully cancels pending webhook/trailer pipelines and waits for background
// goroutines to exit cleanly.
func (s *MediaServerService) Stop() {
	s.mu.Lock()
	if !s.stopped {
		s.stopped = true
		s.trailerTimerGen++
		if s.trailerTimer != nil {
			s.trailerTimer.Stop()
			s.trailerTimer = nil
		}
		s.actorSyncTimerGen++
		if s.actorSyncTimer != nil {
			s.actorSyncTimer.Stop()
			s.actorSyncTimer = nil
		}
		s.stopCancel()
	}
	s.mu.Unlock()
	s.bgWg.Wait()

	s.hcMu.Lock()
	embyHC := s.embyHC
	imgHC := s.imgHC
	s.hcMu.Unlock()
	if embyHC != nil {
		embyHC.CloseIdleConnections()
	}
	if imgHC != nil {
		imgHC.CloseIdleConnections()
	}
}

// TestConnection verifies Emby/Jellyfin reachability and API key via GET /System/Info.
func (s *MediaServerService) TestConnection(ctx context.Context) (*ServerInfo, error) {
	rt := s.getSettings()
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return nil, err
	}
	hc := s.getEmbyClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/System/Info", nil)
	if err != nil {
		return nil, err
	}
	setEmbyAuthHeader(req, key)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("media server HTTP %d", resp.StatusCode)
	}
	var info ServerInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, err
	}
	return &info, nil
}

// GetLibrarySummary queries Emby/Jellyfin for real movie coverage counts with a 30s TTL cache.
func (s *MediaServerService) GetLibrarySummary(ctx context.Context, forceRefresh bool) *LibrarySummary {
	rt := s.getSettings()
	if rt.MediaServerType == "" || strings.EqualFold(rt.MediaServerType, "none") || strings.TrimSpace(rt.MediaServerURL) == "" {
		return &LibrarySummary{Connected: false, Error: "未配置媒体服务器"}
	}

	if !forceRefresh {
		s.summaryMu.Lock()
		if s.summaryCache != nil && time.Since(s.summaryAt) < 30*time.Second {
			cp := *s.summaryCache
			s.summaryMu.Unlock()
			return &cp
		}
		s.summaryMu.Unlock()
	}

	base, key, err := requireServerConfig(rt)
	if err != nil {
		return &LibrarySummary{Connected: false, Error: err.Error()}
	}
	hc := s.getEmbyClient()

	info, err := s.TestConnection(ctx)
	if err != nil {
		return &LibrarySummary{Connected: false, Error: err.Error()}
	}

	u := fmt.Sprintf("%s/Items?Recursive=true&IncludeItemTypes=Movie&Fields=ProviderIds,BackdropImageTags,LocalTrailerCount&Limit=2000", base)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return &LibrarySummary{Connected: true, ServerName: info.ServerName, Version: info.Version, Error: err.Error()}
	}
	setEmbyAuthHeader(req, key)
	resp, err := hc.Do(req)
	if err != nil {
		return &LibrarySummary{Connected: true, ServerName: info.ServerName, Version: info.Version, Error: err.Error()}
	}
	defer resp.Body.Close()

	sum := &LibrarySummary{
		Connected:  true,
		ServerName: info.ServerName,
		Version:    info.Version,
	}
	if resp.StatusCode == http.StatusOK {
		var payload struct {
			Items            []embyMovieItem `json:"Items"`
			TotalRecordCount int             `json:"TotalRecordCount"`
		}
		if json.NewDecoder(resp.Body).Decode(&payload) == nil {
			sum.TotalMovies = payload.TotalRecordCount
			if sum.TotalMovies == 0 {
				sum.TotalMovies = len(payload.Items)
			}
			for _, it := range payload.Items {
				if len(it.BackdropImageTags) > 1 {
					sum.WithStillsCount++
				}
				if it.LocalTrailerCount > 0 {
					sum.WithTrailerCount++
				}
				if getProviderID(it.ProviderIds, "MetaTube") != "" {
					sum.WithMetaTubeCount++
				}
			}
		}
	}

	s.summaryMu.Lock()
	cp := *sum
	s.summaryCache = &cp
	s.summaryAt = time.Now()
	s.summaryMu.Unlock()
	return sum
}

// RefreshNow triggers an immediate Emby targeted update (when paths supplied) or universal library refresh.
func (s *MediaServerService) RefreshNow(ctx context.Context, paths []string) error {
	rt := s.getSettings()
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return err
	}
	hc := s.getEmbyClient()

	if strings.EqualFold(rt.MediaServerType, "emby") && len(paths) > 0 {
		type updateItem struct {
			Path       string `json:"Path"`
			UpdateType string `json:"UpdateType"`
		}
		payload := struct {
			Updates []updateItem `json:"Updates"`
		}{}
		seen := make(map[string]bool)
		addPath := func(p string) {
			p = strings.TrimSpace(p)
			if p == "" || seen[p] {
				return
			}
			seen[p] = true
			payload.Updates = append(payload.Updates, updateItem{Path: p, UpdateType: "Created"})
		}
		for _, p := range paths {
			addPath(filepath.Dir(p))
			addPath(p)
		}
		b, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/Library/Media/Updated", bytes.NewReader(b))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			setEmbyAuthHeader(req, key)
			resp, doErr := hc.Do(req)
			if doErr == nil {
				resp.Body.Close()
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					return nil
				}
			}
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/Library/Refresh", nil)
	if err != nil {
		return err
	}
	setEmbyAuthHeader(req, key)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("library refresh HTTP %d", resp.StatusCode)
	}
	return nil
}

// BackfillMissingActorAvatars paginates through Emby/Jellyfin Person entries in batches of 100,
// cleans invisible/zero-width characters, resolves avatars via MetaTube, validates image magic
// bytes & dimensions, and uploads them until limit actors are processed or all pages finish.
func (s *MediaServerService) BackfillMissingActorAvatars(ctx context.Context, limit int) (*ActorSyncResult, error) {
	rt := s.getSettings()
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	hc := s.getEmbyClient()
	imgHC := s.getImageClient(rt.ProxyURL)
	res := &ActorSyncResult{}

	const pageSize = 100
	const maxScan = 5000
	seenIDs := make(map[string]bool)
	processed := 0
	startIndex := 0

	for processed < limit && res.Checked < maxScan {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		u := fmt.Sprintf("%s/Persons?Fields=PrimaryImageAspectRatio&StartIndex=%d&Limit=%d&Recursive=true", base, startIndex, pageSize)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return res, err
		}
		setEmbyAuthHeader(req, key)
		resp, err := hc.Do(req)
		if err != nil {
			return res, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return res, fmt.Errorf("list persons HTTP %d", resp.StatusCode)
		}

		var list struct {
			Items []struct {
				ID        string            `json:"Id"`
				Name      string            `json:"Name"`
				ImageTags map[string]string `json:"ImageTags"`
			} `json:"Items"`
			TotalRecordCount int `json:"TotalRecordCount"`
		}
		decErr := json.NewDecoder(resp.Body).Decode(&list)
		resp.Body.Close()
		if decErr != nil {
			return res, decErr
		}
		if len(list.Items) == 0 {
			break
		}

		newInPage := 0
		for _, person := range list.Items {
			if processed >= limit || res.Checked >= maxScan {
				break
			}
			if person.ID != "" {
				if seenIDs[person.ID] {
					continue
				}
				seenIDs[person.ID] = true
			}
			newInPage++
			res.Checked++

			if person.ImageTags != nil && person.ImageTags["Primary"] != "" {
				res.Skipped++
				continue
			}
			cleanName := cleanInvisibleText(person.Name)
			if cleanName == "" {
				res.Skipped++
				continue
			}
			hits, err := s.mt.SearchActors(ctx, cleanName)
			if err != nil || len(hits) == 0 {
				res.Skipped++
				continue
			}
			imgURL := ""
			for _, h := range hits {
				if len(h.Images) > 0 && strings.TrimSpace(h.Images[0]) != "" {
					imgURL = strings.TrimSpace(h.Images[0])
					break
				}
			}
			if imgURL == "" {
				res.Skipped++
				continue
			}

			processed++
			imgReq, err := http.NewRequestWithContext(ctx, http.MethodGet, imgURL, nil)
			if err != nil {
				res.Failures = append(res.Failures, cleanName+": invalid image URL")
				continue
			}
			imgReq.Header.Set("User-Agent", "Mozilla/5.0")
			imgResp, err := imgHC.Do(imgReq)
			if err != nil || imgResp.StatusCode != http.StatusOK {
				if imgResp != nil {
					imgResp.Body.Close()
				}
				res.Failures = append(res.Failures, cleanName+": download failed")
				continue
			}
			rawImg, readErr := io.ReadAll(io.LimitReader(imgResp.Body, maxAvatarImageBytes+1))
			imgResp.Body.Close()
			if readErr != nil || len(rawImg) == 0 || len(rawImg) > maxAvatarImageBytes {
				res.Failures = append(res.Failures, cleanName+": read failed or image too large")
				continue
			}
			if _, err := InspectImage(rawImg, 64, 64); err != nil {
				res.Failures = append(res.Failures, cleanName+": "+err.Error())
				continue
			}
			ct := detectImageContentType(rawImg)

			b64 := base64.StdEncoding.EncodeToString(rawImg)
			upURL := fmt.Sprintf("%s/Items/%s/Images/Primary", base, url.PathEscape(person.ID))
			upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, upURL, strings.NewReader(b64))
			if err != nil {
				res.Failures = append(res.Failures, cleanName+": invalid upload URL")
				continue
			}
			upReq.Header.Set("Content-Type", ct)
			setEmbyAuthHeader(upReq, key)
			upResp, err := hc.Do(upReq)
			if err != nil || upResp.StatusCode >= 400 {
				if upResp != nil {
					upResp.Body.Close()
				}
				res.Failures = append(res.Failures, cleanName+": upload failed")
				continue
			}
			upResp.Body.Close()
			res.Updated++
		}

		startIndex += len(list.Items)
		if newInPage == 0 {
			break
		}
		if list.TotalRecordCount > 0 {
			if startIndex >= list.TotalRecordCount {
				break
			}
		} else if len(list.Items) < pageSize {
			break
		}
	}
	return res, nil
}

func (s *MediaServerService) fetchEmbyItem(ctx context.Context, itemID string) (*embyMovieItem, error) {
	rt := s.getSettings()
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return nil, err
	}
	hc := s.getEmbyClient()
	u := fmt.Sprintf("%s/Items?Ids=%s&Fields=ProviderIds,BackdropImageTags,Path,LocalTrailerCount", base, url.QueryEscape(itemID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	setEmbyAuthHeader(req, key)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch emby item HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Items []embyMovieItem `json:"Items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || len(payload.Items) == 0 {
		return nil, errors.New("emby item not found")
	}
	return &payload.Items[0], nil
}

// EnrichItemStills fetches HD preview_images via MetaTube (with cross-source fallback)
// and uploads Base64 images directly to Emby/Jellyfin as Backdrop/1..N (preserving Backdrop 0).
func (s *MediaServerService) EnrichItemStills(ctx context.Context, itemID string, maxStills int, force bool) (int, error) {
	rt := s.getSettings()
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return 0, err
	}
	maxStills = effectiveMaxStills(maxStills, rt)
	it, err := s.fetchEmbyItem(ctx, itemID)
	if err != nil {
		return 0, err
	}
	return s.uploadStillsForEmbyItem(ctx, s.getEmbyClient(), base, key, *it, maxStills, force)
}

// EnrichLibraryStills paginates through Movies in Emby/Jellyfin (batches of 100)
// that have <= 1 Backdrop and injects HD stills until limit movies are processed or all pages finish.
func (s *MediaServerService) EnrichLibraryStills(ctx context.Context, maxStills, limit int, force bool) (*EnrichResult, error) {
	rt := s.getSettings()
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return nil, err
	}
	maxStills = effectiveMaxStills(maxStills, rt)
	if limit <= 0 || limit > 300 {
		limit = 50
	}

	hc := s.getEmbyClient()
	res := &EnrichResult{}

	const pageSize = 100
	const maxScan = 5000
	seenIDs := make(map[string]bool)
	processed := 0
	startIndex := 0

	for processed < limit && res.Checked < maxScan {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		u := fmt.Sprintf("%s/Items?Recursive=true&IncludeItemTypes=Movie&Fields=ProviderIds,BackdropImageTags,Path&StartIndex=%d&Limit=%d", base, startIndex, pageSize)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return res, err
		}
		setEmbyAuthHeader(req, key)
		resp, err := hc.Do(req)
		if err != nil {
			return res, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return res, fmt.Errorf("list emby movies HTTP %d", resp.StatusCode)
		}
		var payload struct {
			Items            []embyMovieItem `json:"Items"`
			TotalRecordCount int             `json:"TotalRecordCount"`
		}
		decErr := json.NewDecoder(resp.Body).Decode(&payload)
		resp.Body.Close()
		if decErr != nil {
			return res, decErr
		}
		if len(payload.Items) == 0 {
			break
		}

		newInPage := 0
		for _, it := range payload.Items {
			if processed >= limit || res.Checked >= maxScan {
				break
			}
			if it.ID != "" {
				if seenIDs[it.ID] {
					continue
				}
				seenIDs[it.ID] = true
			}
			newInPage++
			res.Checked++
			if !force && len(it.BackdropImageTags) > 1 {
				res.Skipped++
				continue
			}
			processed++
			n, err := s.uploadStillsForEmbyItem(ctx, hc, base, key, it, maxStills, force)
			if err != nil {
				res.Failures = append(res.Failures, fmt.Sprintf("%s: %v", it.Name, err))
				continue
			}
			if n == 0 {
				res.Skipped++
				continue
			}
			res.Enriched++
			res.StillsUploaded += n
		}

		startIndex += len(payload.Items)
		if newInPage == 0 {
			break
		}
		if payload.TotalRecordCount > 0 {
			if startIndex >= payload.TotalRecordCount {
				break
			}
		} else if len(payload.Items) < pageSize {
			break
		}
	}
	return res, nil
}

func (s *MediaServerService) uploadStillsForEmbyItem(
	ctx context.Context,
	embyHC *http.Client,
	base, key string,
	it embyMovieItem,
	maxStills int,
	force bool,
) (int, error) {
	if !force && len(it.BackdropImageTags) > 1 {
		return 0, nil
	}
	select {
	case s.enrichSem <- struct{}{}:
		defer func() { <-s.enrichSem }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	rt := s.getSettings()
	maxStills = effectiveMaxStills(maxStills, rt)

	var provider, providerID string
	if mtID := getProviderID(it.ProviderIds, "MetaTube"); mtID != "" {
		if parts := strings.SplitN(mtID, ":", 2); len(parts) == 2 {
			provider, providerID = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		}
	}

	var info *MovieInfo
	if provider != "" && providerID != "" {
		if got, err := s.mt.GetMovieInfo(ctx, provider, providerID, true); err == nil {
			info = got
		}
	}

	var stillURLs []string
	var referer string
	if info != nil && len(info.PreviewImages) > 0 {
		stillURLs = info.PreviewImages
		referer = info.Homepage
	} else {
		candidateName := it.Path
		if candidateName == "" {
			candidateName = it.Name + ".mp4"
		}
		parsed := ParsePath(candidateName, CleanerConfig{Words: rt.CleanerWords, Regexes: rt.CleanerRegexes})
		if parsed.Number != "" {
			if hits, err := s.mt.SearchMovieWithFallbackFiltered(ctx, parsed, "", "", "", rt.DisabledProviders); err == nil {
				hits = FilterAndSortSearchHits(hits, rt)
				for _, h := range hits {
					alt, aErr := s.mt.GetMovieInfo(ctx, h.Provider, h.ID, true)
					if aErr == nil && len(alt.PreviewImages) > 0 {
						stillURLs = alt.PreviewImages
						referer = alt.Homepage
						break
					}
				}
			}
		}
	}
	if len(stillURLs) == 0 {
		return 0, nil
	}

	imgHC := s.getImageClient(rt.ProxyURL)

	var candidates []string
	maxFetch := maxStills + 4
	for _, rawURL := range stillURLs {
		if len(candidates) >= maxFetch {
			break
		}
		if !IsPlaceholderImageURL(rawURL) {
			candidates = append(candidates, rawURL)
		}
	}
	if len(candidates) == 0 {
		return 0, nil
	}

	type fetchedStill struct {
		data []byte
		ct   string
		sha  string
	}
	seenSHA := make(map[string]bool)
	uploaded := 0
	nextIdx := 1
	if len(it.BackdropImageTags) == 0 {
		nextIdx = 0
	}

	// Process stills in small batches of 2 and release each image buffer immediately
	// after upload so memory stays bounded even when upstream stills are multi-MB.
	const batchSize = 2
	for start := 0; start < len(candidates) && uploaded < maxStills; start += batchSize {
		if ctx.Err() != nil {
			break
		}
		end := start + batchSize
		if end > len(candidates) {
			end = len(candidates)
		}
		batch := candidates[start:end]
		fetched := make([]*fetchedStill, len(batch))
		var wg sync.WaitGroup
		for idx, rawURL := range batch {
			wg.Add(1)
			go func(i int, u string) {
				defer wg.Done()
				imgReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
				if err != nil {
					return
				}
				imgReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)")
				if referer != "" {
					imgReq.Header.Set("Referer", referer)
				}
				imgResp, err := imgHC.Do(imgReq)
				if err != nil || imgResp.StatusCode != http.StatusOK {
					if imgResp != nil {
						imgResp.Body.Close()
					}
					return
				}
				rawImg, readErr := io.ReadAll(io.LimitReader(imgResp.Body, maxStillImageBytes+1))
				imgResp.Body.Close()
				if readErr != nil || len(rawImg) == 0 || len(rawImg) > maxStillImageBytes {
					return
				}

				meta, err := InspectImage(rawImg, 320, 180)
				if err != nil {
					return
				}
				ct := detectImageContentType(rawImg)
				fetched[i] = &fetchedStill{data: rawImg, ct: ct, sha: meta.SHA256}
			}(idx, rawURL)
		}
		wg.Wait()

		for i, f := range fetched {
			fetched[i] = nil
			if uploaded >= maxStills || f == nil || seenSHA[f.sha] {
				continue
			}
			seenSHA[f.sha] = true

			b64 := base64.StdEncoding.EncodeToString(f.data)
			f.data = nil
			upURL := fmt.Sprintf("%s/Items/%s/Images/Backdrop/%d", base, url.PathEscape(it.ID), nextIdx)
			upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, upURL, strings.NewReader(b64))
			if err != nil {
				continue
			}
			upReq.Header.Set("Content-Type", f.ct)
			setEmbyAuthHeader(upReq, key)
			upResp, err := embyHC.Do(upReq)
			if err != nil || upResp.StatusCode >= 400 {
				if upResp != nil {
					upResp.Body.Close()
				}
				continue
			}
			upResp.Body.Close()
			uploaded++
			nextIdx++
		}
	}
	if uploaded > 0 {
		s.invalidateSummaryCache()
		if s.onLog != nil {
			s.onLog("info", fmt.Sprintf("emby enriched %s (%s): uploaded %d HD backdrop stills", it.Name, it.ID, uploaded))
		}
	}
	return uploaded, nil
}

// TriggerGenerateTrailersAndScan finds Emby's MetaTube "Generate Trailers" scheduled task,
// runs it, waits for completion, and triggers an Emby library refresh.
func (s *MediaServerService) TriggerGenerateTrailersAndScan(ctx context.Context) (bool, error) {
	s.trailerMu.Lock()
	defer s.trailerMu.Unlock()

	rt := s.getSettings()
	if !strings.EqualFold(rt.MediaServerType, "emby") {
		return false, nil
	}
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return false, err
	}
	hc := s.getEmbyClient()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/ScheduledTasks", nil)
	if err != nil {
		return false, err
	}
	setEmbyAuthHeader(req, key)
	resp, err := hc.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("list scheduled tasks HTTP %d", resp.StatusCode)
	}
	var tasks []struct {
		ID    string `json:"Id"`
		Name  string `json:"Name"`
		State string `json:"State"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tasks); err != nil {
		return false, err
	}

	var taskID, taskState string
	for _, t := range tasks {
		if strings.EqualFold(strings.TrimSpace(t.Name), "Generate Trailers") {
			taskID = t.ID
			taskState = t.State
			break
		}
	}
	if taskID == "" {
		return false, nil
	}

	if strings.EqualFold(taskState, "Idle") {
		runReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/ScheduledTasks/Running/"+url.PathEscape(taskID), nil)
		if err != nil {
			return false, err
		}
		setEmbyAuthHeader(runReq, key)
		runResp, err := hc.Do(runReq)
		if err != nil {
			return false, err
		}
		runResp.Body.Close()
		if runResp.StatusCode >= 400 {
			return false, fmt.Errorf("run Generate Trailers HTTP %d", runResp.StatusCode)
		}
	}

	pollInterval := s.taskPollInterval
	if pollInterval <= 0 {
		pollInterval = 2 * time.Second
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(pollInterval):
		}
		chkReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/ScheduledTasks/"+url.PathEscape(taskID), nil)
		if err != nil {
			return false, err
		}
		setEmbyAuthHeader(chkReq, key)
		chkResp, err := hc.Do(chkReq)
		if err != nil {
			continue
		}
		var st struct {
			State string `json:"State"`
		}
		_ = json.NewDecoder(chkResp.Body).Decode(&st)
		chkResp.Body.Close()
		if strings.EqualFold(st.State, "Idle") {
			break
		}
	}

	if err := s.RefreshNow(ctx, nil); err != nil {
		return true, fmt.Errorf("Generate Trailers ok, but library refresh failed: %w", err)
	}
	s.invalidateSummaryCache()
	if s.onLog != nil {
		s.onLog("info", "emby auto-pipeline completed: Generate Trailers + Library Refresh triggered")
	}
	return true, nil
}

func (s *MediaServerService) scheduleTrailerPipeline() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	debounce := 15 * time.Second
	if rt := s.getSettings(); rt != nil && rt.MediaServerDebounceSec > 0 {
		debounce = time.Duration(rt.MediaServerDebounceSec) * time.Second
	}
	s.trailerTimerGen++
	gen := s.trailerTimerGen
	if s.trailerTimer != nil {
		s.trailerTimer.Stop()
	}
	s.trailerTimer = time.AfterFunc(debounce, func() {
		s.mu.Lock()
		if s.stopped || s.trailerTimerGen != gen {
			s.mu.Unlock()
			return
		}
		s.trailerTimer = nil
		s.bgWg.Add(1)
		s.mu.Unlock()
		defer s.bgWg.Done()
		defer func() {
			if r := recover(); r != nil && s.onLog != nil {
				s.onLog("error", fmt.Sprintf("emby trailer pipeline panic recovered: %v", r))
			}
		}()

		ctx, cancel := context.WithTimeout(s.stopCtx, 60*time.Second)
		defer cancel()
		if _, err := s.TriggerGenerateTrailersAndScan(ctx); err != nil && s.onLog != nil {
			s.onLog("warn", fmt.Sprintf("emby auto Generate Trailers pipeline failed: %v", err))
		}
	})
}

func (s *MediaServerService) scheduleActorSync() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	debounce := 5 * time.Second
	if rt := s.getSettings(); rt != nil && rt.MediaServerDebounceSec > 0 {
		debounce = time.Duration(rt.MediaServerDebounceSec) * time.Second
	}
	s.actorSyncTimerGen++
	gen := s.actorSyncTimerGen
	if s.actorSyncTimer != nil {
		s.actorSyncTimer.Stop()
	}
	s.actorSyncTimer = time.AfterFunc(debounce, func() {
		s.mu.Lock()
		if s.stopped || s.actorSyncTimerGen != gen {
			s.mu.Unlock()
			return
		}
		s.actorSyncTimer = nil
		if s.actorSyncRunning {
			s.mu.Unlock()
			return
		}
		s.actorSyncRunning = true
		s.bgWg.Add(1)
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			s.actorSyncRunning = false
			s.mu.Unlock()
			s.bgWg.Done()
		}()
		defer func() {
			if r := recover(); r != nil && s.onLog != nil {
				s.onLog("error", fmt.Sprintf("emby actor sync panic recovered: %v", r))
			}
		}()

		ctx, cancel := context.WithTimeout(s.stopCtx, 60*time.Second)
		defer cancel()
		_, _ = s.BackfillMissingActorAvatars(ctx, 25)
	})
}

func (s *MediaServerService) markItemRecent(itemID string) bool {
	if itemID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, ts := range s.recentItems {
		if now.Sub(ts) > 5*time.Minute {
			delete(s.recentItems, k)
		}
	}
	if prev, ok := s.recentItems[itemID]; ok && now.Sub(prev) < 5*time.Minute {
		return true
	}
	if len(s.recentItems) >= maxRecentWebhookItems {
		var oldestKey string
		var oldestTS time.Time
		for k, ts := range s.recentItems {
			if oldestKey == "" || ts.Before(oldestTS) {
				oldestKey = k
				oldestTS = ts
			}
		}
		if oldestKey != "" {
			delete(s.recentItems, oldestKey)
		}
	}
	s.recentItems[itemID] = now
	return false
}

func (s *MediaServerService) enqueueWebhookItem(itemID string) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	if !s.webhookStarted {
		s.webhookStarted = true
		const webhookWorkers = 3
		for i := 0; i < webhookWorkers; i++ {
			s.bgWg.Add(1)
			go s.webhookWorker()
		}
	}
	delay := s.webhookInspectDelay
	s.mu.Unlock()

	job := webhookJob{itemID: itemID}
	if delay > 0 {
		job.readyAt = time.Now().Add(delay)
	}
	select {
	case s.webhookCh <- job:
	default:
		if s.onLog != nil {
			s.onLog("warn", fmt.Sprintf("emby webhook queue full (cap=%d), dropping item %s", cap(s.webhookCh), itemID))
		}
	}
}

func (s *MediaServerService) webhookWorker() {
	defer s.bgWg.Done()
	for {
		select {
		case <-s.stopCtx.Done():
			return
		case job := <-s.webhookCh:
			s.processWebhookJob(job)
		}
	}
}

func (s *MediaServerService) processWebhookJob(job webhookJob) {
	defer func() {
		if r := recover(); r != nil && s.onLog != nil {
			s.onLog("error", fmt.Sprintf("emby webhook worker panic recovered: %v", r))
		}
	}()

	if !job.readyAt.IsZero() {
		if wait := time.Until(job.readyAt); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-s.stopCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}

	ctx, cancel := context.WithTimeout(s.stopCtx, 50*time.Second)
	defer cancel()
	rt := s.getSettings()
	maxStills := effectiveMaxStills(0, rt)
	it, err := s.fetchEmbyItem(ctx, job.itemID)
	if err != nil {
		if s.stopCtx.Err() != nil {
			return
		}
		_, _ = s.EnrichItemStills(ctx, job.itemID, maxStills, false)
		s.scheduleTrailerPipeline()
		return
	}
	if len(it.BackdropImageTags) <= 1 {
		if base, key, cErr := requireServerConfig(rt); cErr == nil {
			_, _ = s.uploadStillsForEmbyItem(ctx, s.getEmbyClient(), base, key, *it, maxStills, false)
		}
	}
	if it.LocalTrailerCount == 0 && getProviderID(it.ProviderIds, "TrailerUrl") != "" {
		s.scheduleTrailerPipeline()
	}
}

// HandleWebhook processes Emby/Jellyfin incoming Webhook notifications (e.g. library.new).
// Guards against non-Movie items (like generated Trailer entries) and deduplicates for 5 minutes
// to prevent feedback loops.
func (s *MediaServerService) HandleWebhook(body []byte) (event string, itemName string) {
	var raw map[string]any
	if json.Unmarshal(body, &raw) != nil {
		return "", ""
	}
	if ev, ok := raw["Event"].(string); ok {
		event = ev
	} else if ev, ok := raw["NotificationType"].(string); ok {
		event = ev
	}
	var itemID, itemType string
	if item, ok := raw["Item"].(map[string]any); ok {
		if n, ok := item["Name"].(string); ok {
			itemName = n
		}
		if id, ok := item["Id"].(string); ok {
			itemID = id
		}
		if tp, ok := item["Type"].(string); ok {
			itemType = tp
		}
	} else if n, ok := raw["Name"].(string); ok {
		itemName = n
	}

	evLower := strings.ToLower(event)
	isNewItem := strings.Contains(evLower, "library.new") || strings.Contains(evLower, "itemadded")
	if isNewItem {
		if itemType != "" && !strings.EqualFold(itemType, "Movie") {
			return event, itemName
		}
		if itemID != "" && s.markItemRecent(itemID) {
			return event, itemName
		}

		s.mu.Lock()
		stopped := s.stopped
		s.mu.Unlock()
		if stopped {
			return event, itemName
		}

		if itemID != "" {
			s.enqueueWebhookItem(itemID)
		} else {
			s.scheduleTrailerPipeline()
		}

		if s.getSettings().MediaServerAutoActorSync {
			s.scheduleActorSync()
		}
	}
	return event, itemName
}

func getProviderID(ids map[string]string, key string) string {
	for k, v := range ids {
		if strings.EqualFold(k, key) {
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		}
	}
	return ""
}

func requireServerConfig(rt *RuntimeSettings) (string, string, error) {
	if rt == nil {
		return "", "", errors.New("media_server_url and media_server_api_key are required")
	}
	base := strings.TrimRight(strings.TrimSpace(rt.MediaServerURL), "/")
	key := strings.TrimSpace(rt.MediaServerAPIKey)
	if base == "" || key == "" {
		return "", "", errors.New("media_server_url and media_server_api_key are required")
	}
	return base, key, nil
}

func setEmbyAuthHeader(req *http.Request, apiKey string) {
	req.Header.Set("X-Emby-Token", apiKey)
	req.Header.Set("X-MediaBrowser-Token", apiKey)
}
