package emby

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"dbemby-115/internal/media"
	"dbemby-115/internal/mttlite"
	"dbemby-115/internal/trailer"
)

const (
	prewarmCacheTTL     = 10 * time.Minute
	maxPrewarmEntries   = 128
)

type prewarmEntry struct {
	work      *ScrapedWork
	cachedAt  time.Time
	elapsedMs int64
}

// PrewarmResult summarizes detail-page prewarm readiness.
type PrewarmResult struct {
	OK          bool           `json:"ok"`
	Code        string         `json:"code"`
	InLibrary   bool           `json:"inLibrary"`
	InEmby      bool           `json:"inEmby"`
	EmbyStatus  ItemStatusView `json:"emby"`
	TrailerURL  string         `json:"trailerUrl,omitempty"`
	Title       string         `json:"title,omitempty"`
	Source      string         `json:"source,omitempty"`
	Prepared115 bool           `json:"prepared115"`
	StrmDir     string         `json:"strmDir,omitempty"`
	ElapsedMs   int64          `json:"elapsedMs"`
}

// SyncResult summarizes an Emby library sync run.
type SyncResult struct {
	Scanned   int   `json:"scanned"`
	Matched   int   `json:"matched"`
	ElapsedMs int64 `json:"elapsedMs"`
}

// JobStatusUpdater bridges Emby pipeline milestones into push.Queue job logs & status fields.
type JobStatusUpdater func(jobID, embyStatus, embyItemID, embyURL, logLine string)

// Service coordinates Emby Server bootstrap, prewarming, concurrent MTT pre-scraping,
// atomic STRM writing, O(1) Emby incremental scanning, and SQLite Emby index sync.
type Service struct {
	cfgMgr     *ConfigManager
	store      *Store
	client     *Client
	mediaStore *media.Store
	resolver   *media.Resolver
	mtt        *mttlite.Module
	trailer    *trailer.Resolver

	defaultPlayBaseURL  string
	apiToken            string
	allowPrivateForTest bool

	sf         singleflight.Group
	prewarmMu  sync.RWMutex
	prewarmMap map[string]prewarmEntry

	stageMu    sync.Mutex
	stageChans map[string]chan struct{} // canonical code -> closed when current PreStage finishes

	imgClientMu    sync.Mutex
	imgClient      *http.Client
	imgClientProxy string
	imgClientPriv  bool

	bucketMu      sync.Mutex
	bucketInitDir string

	bgMu       sync.Mutex
	closing    bool
	ingestSem  chan struct{}
	probeSem   chan struct{}
	stopCtx    context.Context
	stopCancel context.CancelFunc
	bgWg       sync.WaitGroup
}

// ServiceOptions configures Service dependencies.
type ServiceOptions struct {
	MediaStore         *media.Store
	Resolver           *media.Resolver
	MTTLite            *mttlite.Module
	Trailer            *trailer.Resolver
	DefaultStrmDir     string
	DefaultPlayBaseURL string
	APIToken           string
}

func NewService(opts ServiceOptions) (*Service, error) {
	var metaStore MetaStore
	var writeDB, readDB *sql.DB
	if opts.MediaStore != nil {
		metaStore = opts.MediaStore
		writeDB = opts.MediaStore.DB()
		readDB = opts.MediaStore.ReadDB()
	}
	store, err := NewStore(writeDB, readDB)
	if err != nil {
		return nil, err
	}
	cfgMgr := NewConfigManager(metaStore, opts.DefaultStrmDir)
	ctx, cancel := context.WithCancel(context.Background())
	svc := &Service{
		cfgMgr:             cfgMgr,
		store:              store,
		client:             NewClient(),
		mediaStore:         opts.MediaStore,
		resolver:           opts.Resolver,
		mtt:                opts.MTTLite,
		trailer:            opts.Trailer,
		defaultPlayBaseURL: strings.TrimRight(strings.TrimSpace(opts.DefaultPlayBaseURL), "/"),
		apiToken:           strings.TrimSpace(opts.APIToken),
		prewarmMap:         make(map[string]prewarmEntry),
		stageChans:         make(map[string]chan struct{}),
		ingestSem:          make(chan struct{}, 4),
		probeSem:           make(chan struct{}, 3),
		stopCtx:            ctx,
		stopCancel:         cancel,
	}
	cfgMgr.OnChange(func(next Config) {
		svc.client.InvalidateAdminUserID("")
		svc.syncToMTTIfEnabled(next)
	})
	return svc, nil
}

// SetAllowPrivateMediaForTest enables loopback image downloads during unit tests.
func (s *Service) SetAllowPrivateMediaForTest(allow bool) {
	s.allowPrivateForTest = allow
}

func (s *Service) Config() Config               { return s.cfgMgr.Get() }
func (s *Service) ConfigManager() *ConfigManager { return s.cfgMgr }
func (s *Service) Store() *Store                { return s.store }
func (s *Service) Client() *Client              { return s.client }

// startBG spawns a lifecycle-tracked goroutine cleanly; returns false if Service is closing,
// preventing WaitGroup Add/Wait race panics during graceful shutdown.
func (s *Service) startBG(fn func()) bool {
	s.bgMu.Lock()
	if s.closing {
		s.bgMu.Unlock()
		return false
	}
	s.bgWg.Add(1)
	s.bgMu.Unlock()
	go func() {
		defer s.bgWg.Done()
		fn()
	}()
	return true
}

func (s *Service) Close() {
	s.bgMu.Lock()
	s.closing = true
	if s.stopCancel != nil {
		s.stopCancel()
	}
	s.bgMu.Unlock()
	s.bgWg.Wait()
	if s.client != nil {
		s.client.CloseIdleConnections()
	}
	s.imgClientMu.Lock()
	if s.imgClient != nil {
		s.imgClient.CloseIdleConnections()
		s.imgClient = nil
	}
	s.imgClientMu.Unlock()
}

func (s *Service) getPooledImageClient(proxyURL string) *http.Client {
	cleanProxy := strings.TrimSpace(proxyURL)
	priv := s.allowPrivateForTest
	s.imgClientMu.Lock()
	defer s.imgClientMu.Unlock()
	if s.imgClient != nil && s.imgClientProxy == cleanProxy && s.imgClientPriv == priv {
		return s.imgClient
	}
	if s.imgClient != nil {
		s.imgClient.CloseIdleConnections()
	}
	s.imgClient = mttlite.NewPublicSafeHTTPClient(cleanProxy, 15*time.Second, priv)
	s.imgClientProxy = cleanProxy
	s.imgClientPriv = priv
	return s.imgClient
}

func (s *Service) ensureBucketDirsOnce(strmLocalDir string) {
	clean := filepath.Clean(strings.TrimSpace(strmLocalDir))
	if clean == "" || clean == "." {
		return
	}
	s.bucketMu.Lock()
	if s.bucketInitDir == clean {
		s.bucketMu.Unlock()
		return
	}
	s.bucketInitDir = clean
	s.bucketMu.Unlock()
	_ = EnsureBucketDirs(clean)
}

func (s *Service) prewarmEmby302(items []media.Item) {
	if s.resolver != nil && len(items) > 0 {
		s.resolver.PrewarmForEmbyAsync(items)
	}
}

func (s *Service) prewarmEmby302After(items []media.Item, delay time.Duration) {
	if s.resolver == nil || len(items) == 0 {
		return
	}
	if delay <= 0 {
		s.resolver.PrewarmForEmbyAsync(items)
		return
	}
	cloned := append([]media.Item(nil), items...)
	s.startBG(func() {
		timer := time.NewTimer(delay)
		select {
		case <-s.stopCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		s.resolver.PrewarmForEmbyAsync(cloned)
	})
}

func (s *Service) effectivePlayBaseURL() string {
	if cfg := s.cfgMgr.Get(); cfg.PlayBaseURL != "" {
		return cfg.PlayBaseURL
	}
	return s.defaultPlayBaseURL
}

func (s *Service) resolvePlayBaseURL(cfg Config, requestBase string) string {
	if cfg.PlayBaseURL != "" {
		return cfg.PlayBaseURL
	}
	if clean := strings.TrimRight(strings.TrimSpace(requestBase), "/"); clean != "" {
		return clean
	}
	return s.defaultPlayBaseURL
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func (s *Service) effectiveMTTBaseURL() string {
	playBase := s.effectivePlayBaseURL()
	if s.mtt != nil {
		if pub := strings.TrimRight(strings.TrimSpace(s.mtt.Settings().PublicBaseURL), "/"); pub != "" {
			// When MTT still holds the default 127.0.0.1 address while a LAN PlayBaseURL is configured,
			// prefer the LAN URL so Docker Emby can fetch trailers/images over the host network.
			if !isLoopbackURL(pub) || playBase == "" || isLoopbackURL(playBase) {
				return pub
			}
		}
	}
	if playBase != "" {
		return playBase + "/mtt"
	}
	return "http://127.0.0.1:11513/mtt"
}

func (s *Service) syncToMTTIfEnabled(cfg Config) {
	if !cfg.AutoSyncMTT || s.mtt == nil || cfg.ServerURL == "" || cfg.APIKey == "" {
		return
	}
	msType := "emby"
	msURL := cfg.ServerURL
	msKey := cfg.APIKey
	patch := &mttlite.RuntimeSettingsPatch{
		MediaServerType:   &msType,
		MediaServerURL:    &msURL,
		MediaServerAPIKey: &msKey,
	}
	if playBase := s.effectivePlayBaseURL(); playBase != "" && !isLoopbackURL(playBase) {
		curPub := strings.TrimSpace(s.mtt.Settings().PublicBaseURL)
		if curPub == "" || isLoopbackURL(curPub) {
			lanMTT := strings.TrimRight(playBase, "/") + "/mtt"
			patch.PublicBaseURL = &lanMTT
		}
	}
	_, _ = s.mtt.UpdateSettingsPatch(patch)
}

// StatusFor builds the lightweight status view for a single code.
func (s *Service) StatusFor(rawCode string) ItemStatusView {
	cfg := s.cfgMgr.Get()
	rec, ok := s.store.Get(rawCode)
	if !ok {
		return ItemStatusView{}
	}
	srvID := rec.ServerID
	if srvID == "" {
		srvID = cfg.ServerID
	}
	return ItemStatusView{
		InEmby:     rec.Status == "ready",
		Status:     rec.Status,
		EmbyItemID: rec.EmbyItemID,
		ServerID:   srvID,
		EmbyURL:    BuildWebItemURL(cfg.EffectivePublicURL(), rec.EmbyItemID, srvID),
		Title:      rec.Title,
		UpdatedAt:  rec.UpdatedAt,
	}
}

// StatusBatch returns lightweight Emby status entries for up to N codes in O(N) RAM lookups.
func (s *Service) StatusBatch(codes []string) map[string]ItemStatusView {
	cfg := s.cfgMgr.Get()
	pub := cfg.EffectivePublicURL()
	hits := s.store.LookupBatchLight(codes)
	out := make(map[string]ItemStatusView, len(hits))
	for code, rec := range hits {
		srvID := rec.ServerID
		if srvID == "" {
			srvID = cfg.ServerID
		}
		out[code] = ItemStatusView{
			InEmby:     rec.Status == "ready",
			Status:     rec.Status,
			EmbyItemID: rec.EmbyItemID,
			ServerID:   srvID,
			EmbyURL:    BuildWebItemURL(pub, rec.EmbyItemID, srvID),
			Title:      rec.Title,
			UpdatedAt:  rec.UpdatedAt,
		}
	}
	return out
}

func (s *Service) getPrewarmed(code string) (*ScrapedWork, bool) {
	canon := media.CanonicalCodeKey(code)
	s.prewarmMu.RLock()
	ent, ok := s.prewarmMap[canon]
	s.prewarmMu.RUnlock()
	if !ok || time.Since(ent.cachedAt) > prewarmCacheTTL || ent.work == nil {
		return nil, false
	}
	cp := *ent.work
	return &cp, true
}

func (s *Service) setPrewarmed(code string, work *ScrapedWork, elapsedMs int64) {
	// Never cache bare fallback placeholders (e.g. from canceled/transient failed scrapes) for 10 minutes!
	if work == nil || work.Source == "" || work.Source == "fallback" {
		return
	}
	canon := media.CanonicalCodeKey(code)
	cp := *work
	now := time.Now()
	s.prewarmMu.Lock()
	s.prewarmMap[canon] = prewarmEntry{work: &cp, cachedAt: now, elapsedMs: elapsedMs}
	if len(s.prewarmMap) > maxPrewarmEntries {
		for k, v := range s.prewarmMap {
			if now.Sub(v.cachedAt) > prewarmCacheTTL {
				delete(s.prewarmMap, k)
			}
		}
		for len(s.prewarmMap) > maxPrewarmEntries {
			for k := range s.prewarmMap {
				delete(s.prewarmMap, k)
				break
			}
		}
	}
	s.prewarmMu.Unlock()
}

// Prewarm runs on JavDB detail page entry: concurrently warms MTT metadata, trailer URL,
// local parent letter directory (no empty leaf folders), and optionally pre-creates 115 target folder.
func (s *Service) Prewarm(ctx context.Context, rawCode string, hints *WorkHints, prepare115Fn func(context.Context, string) error) (*PrewarmResult, error) {
	started := time.Now()
	code := media.NormalizeCode(rawCode)
	if code == "" {
		return nil, fmt.Errorf("无效番号: %q", rawCode)
	}
	cfg := s.cfgMgr.Get()
	inLib := false
	if s.mediaStore != nil && len(s.mediaStore.LookupByCode(code)) > 0 {
		inLib = true
	}
	embySt := s.StatusFor(code)

	var (
		wg          sync.WaitGroup
		work        *ScrapedWork
		prepared115 bool
	)

	// 1. Pre-create the 37 bucket folders once so future ingests never trigger a root /strm refresh
	if cfg.StrmLocalDir != "" {
		s.ensureBucketDirsOnce(cfg.StrmLocalDir)
	}

	// 2. Warm MTT metadata + trailer URL (detached singleflight so one caller canceling never poisons others!)
	wg.Add(1)
	go func() {
		defer wg.Done()
		if cached, ok := s.getPrewarmed(code); ok {
			work = cached
			return
		}
		sfCh := s.sf.DoChan("prewarm:"+media.CanonicalCodeKey(code), func() (any, error) {
			sfCtx, sfCancel := context.WithTimeout(s.stopCtx, 12*time.Second)
			defer sfCancel()
			w := s.scrapeWorkMetadata(sfCtx, code, hints)
			if sfCtx.Err() == nil {
				s.setPrewarmed(code, w, time.Since(started).Milliseconds())
			}
			return w, nil
		})
		select {
		case res := <-sfCh:
			if w, ok := res.Val.(*ScrapedWork); ok {
				work = w
			}
		case <-ctx.Done():
		}
	}()

	// 3. Optionally pre-create 115 target folder in parallel when not yet in 115 library
	if !inLib && prepare115Fn != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
			defer cancel()
			if err := prepare115Fn(pCtx, code); err == nil {
				prepared115 = true
			}
		}()
	}

	wg.Wait()

	res := &PrewarmResult{
		OK:          true,
		Code:        code,
		InLibrary:   inLib,
		InEmby:      embySt.InEmby,
		EmbyStatus:  embySt,
		Prepared115: prepared115,
		StrmDir:     EmbyWorkDir(cfg.StrmEmbyPath, code),
		ElapsedMs:   time.Since(started).Milliseconds(),
	}
	if work != nil {
		res.TrailerURL = work.TrailerURL
		res.Title = work.Title
		res.Source = work.Source
	}
	return res, nil
}

// StartPreStageAsync launches concurrent MTT pre-scraping + NFO/artwork/trailer writing in the background
// while 115 offline runs in parallel. FinalizeAfterPush automatically synchronizes on completion.
func (s *Service) StartPreStageAsync(jobID, rawCode string, hints *WorkHints, forceRescrape bool, updateFn JobStatusUpdater) {
	code := media.NormalizeCode(rawCode)
	if code == "" {
		return
	}
	canon := media.CanonicalCodeKey(code)
	doneCh := make(chan struct{})

	s.stageMu.Lock()
	prev := s.stageChans[canon]
	s.stageChans[canon] = doneCh
	s.stageMu.Unlock()

	if !s.startBG(func() {
		defer func() {
			close(doneCh)
			s.stageMu.Lock()
			if s.stageChans[canon] == doneCh {
				delete(s.stageChans, canon)
			}
			s.stageMu.Unlock()
		}()
		if prev != nil {
			select {
			case <-prev:
			case <-s.stopCtx.Done():
				return
			}
		}
		ctx, cancel := context.WithTimeout(s.stopCtx, 45*time.Second)
		defer cancel()
		s.runPreStage(ctx, jobID, code, hints, forceRescrape, updateFn)
	}) {
		close(doneCh)
		s.stageMu.Lock()
		if s.stageChans[canon] == doneCh {
			delete(s.stageChans, canon)
		}
		s.stageMu.Unlock()
	}
}

func (s *Service) waitPreStage(ctx context.Context, code string) {
	canon := media.CanonicalCodeKey(code)
	s.stageMu.Lock()
	ch := s.stageChans[canon]
	s.stageMu.Unlock()
	if ch == nil {
		return
	}
	select {
	case <-ch:
	case <-ctx.Done():
	}
}

func (s *Service) runPreStage(ctx context.Context, jobID, code string, hints *WorkHints, forceRescrape bool, updateFn JobStatusUpdater) (*ScrapedWork, string, error) {
	started := time.Now()
	cfg := s.cfgMgr.Get()
	_, localDir, err := LocalWorkDir(cfg.StrmLocalDir, code)
	if err != nil {
		if updateFn != nil {
			updateFn(jobID, "error", "", "", "Emby 预刮削失败："+err.Error())
		}
		return nil, "", err
	}

	_ = s.store.Upsert(ItemRecord{
		Code:    code,
		StrmDir: EmbyWorkDir(cfg.StrmEmbyPath, code),
		Status:  "scraping",
	})
	if updateFn != nil {
		updateFn(jobID, "scraping", "", "", "Emby 并发预刮削中（预告片 + MTT 元数据 + 封面剧照）…")
	}

	var work *ScrapedWork
	if !forceRescrape {
		if cached, ok := s.getPrewarmed(code); ok {
			work = cached
		}
	}
	if work == nil {
		work = s.scrapeWorkMetadata(ctx, code, hints)
		s.setPrewarmed(code, work, time.Since(started).Milliseconds())
	}

	if forceRescrape {
		// Remove any stale <CODE>.nfo generated by Emby before movie.nfo was ready,
		// because Emby prioritizes <filename>.nfo over movie.nfo.
		_ = os.Remove(filepath.Join(localDir, code+".nfo"))
	}
	wroteTr, wroteImgs, assetErr := s.writeWorkAssets(ctx, cfg, work, localDir, forceRescrape)
	if assetErr != nil {
		log.Printf("EMBY PRESTAGE %s | WARN: %v", code, assetErr)
	}

	// Also enrich dbemby-115 local work_metadata cache so WebUI Gallery stays fresh
	if s.mediaStore != nil && work != nil && work.Title != "" && work.Title != code {
		_, _ = s.mediaStore.MergeWorkMetadata(media.WorkMetadataPatch{
			Source:      "dmm",
			Code:        code,
			Title:       work.OriginalTitle,
			TitleZh:     work.Title,
			CoverURL:    work.CoverURL,
			ThumbURL:    work.ThumbURL,
			ReleaseDate: work.ReleaseDate,
			Maker:       work.Maker,
			Series:      work.Series,
			Actors:      work.Actors,
			Tags:        work.Genres,
		})
	}

	_ = s.store.Upsert(ItemRecord{
		Code:          code,
		StrmDir:       EmbyWorkDir(cfg.StrmEmbyPath, code),
		TrailerURL:    work.TrailerURL,
		Title:         work.Title,
		ScrapedSource: work.Source,
		Status:        "scraped",
	})

	elapsed := time.Since(started).Milliseconds()
	trNote := "无预告"
	if wroteTr {
		trNote = "预告已写入"
	}
	msg := fmt.Sprintf("Emby 预刮削就绪（%s · %d 图 · %s · %dms）", work.Source, wroteImgs, trNote, elapsed)
	log.Printf("EMBY PRESTAGE %s | %s", code, msg)
	if updateFn != nil {
		updateFn(jobID, "scraped", "", "", msg)
	}
	return work, localDir, nil
}

// FinalizeAfterPush runs the instant 115 lands (OnFilesReady): ensures PreStage finished,
// writes atomic .strm files, fires O(1) Emby Library/Media/Updated, confirms Emby ItemId,
// and updates both SQLite emby_items and push job status.
func (s *Service) FinalizeAfterPush(ctx context.Context, jobID, rawCode string, items []media.Item, playBaseOverride string, updateFn JobStatusUpdater) {
	started := time.Now()
	code := media.NormalizeCode(rawCode)
	if code == "" || len(items) == 0 {
		return
	}
	cfg := s.cfgMgr.Get()
	if !cfg.IsReady() {
		if updateFn != nil {
			updateFn(jobID, "error", "", "", "Emby 未启用或未配置完整（请前往 /admin 配置 Emby）")
		}
		return
	}
	s.ensureBucketDirsOnce(cfg.StrmLocalDir)

	// Wait for concurrent PreStage goroutine (usually already finished while 115 was running!)
	s.waitPreStage(ctx, code)
	if ctx.Err() != nil {
		return
	}

	// If this was a slow suspended job that resumed after server restart, ensure NFO/assets exist now!
	if _, localDir, err := LocalWorkDir(cfg.StrmLocalDir, code); err == nil {
		if cfg.WriteNFO && !fileExistsNonEmpty(filepath.Join(localDir, "movie.nfo")) {
			_, _, _ = s.runPreStage(ctx, jobID, code, nil, false, updateFn)
			if ctx.Err() != nil {
				return
			}
		}
	}

	playBase := s.resolvePlayBaseURL(cfg, playBaseOverride)

	if updateFn != nil {
		updateFn(jobID, "writing_strm", "", "", "115 已落地，正在写入 Emby STRM 并触发单目录精准扫库…")
	}
	_, writtenFiles, err := WriteSTRMFiles(cfg.StrmLocalDir, code, items, playBase)
	if err != nil {
		_ = s.store.Upsert(ItemRecord{
			Code:         code,
			Status:       "error",
			ErrorMessage: err.Error(),
		})
		if updateFn != nil {
			updateFn(jobID, "error", "", "", "写入 STRM 失败："+err.Error())
		}
		return
	}
	// Warm Emby ffprobe ("Lavf/...") 302 link after a short settle delay, running concurrently with
	// Emby's ~1.15s scan so 115 move/rename + libmpv prewarm finish first and ffprobe still hits 0ms cache!
	s.prewarmEmby302After(items, 350*time.Millisecond)

	embyDir := EmbyWorkDir(cfg.StrmEmbyPath, code)
	embyPaths := make([]string, 0, len(writtenFiles)+1)
	embyPaths = append(embyPaths, embyDir)
	for _, fn := range writtenFiles {
		embyPaths = append(embyPaths, path.Join(embyDir, fn))
	}

	_ = s.store.Upsert(ItemRecord{
		Code:      code,
		StrmDir:   embyDir,
		StrmFiles: writtenFiles,
		Status:    "scanning",
	})
	if updateFn != nil {
		updateFn(jobID, "scanning", "", "", fmt.Sprintf("已写入 %d 个 STRM（%s），通知 Emby 极速扫库…", len(writtenFiles), strings.Join(writtenFiles, ", ")))
	}

	scanItem, scanErr := s.triggerScanAndLocate(ctx, cfg, code, embyDir, embyPaths)
	elapsedMs := time.Since(started).Milliseconds()

	itemID := ""
	srvID := cfg.ServerID
	title := ""
	if scanItem != nil {
		itemID = scanItem.ID
		if scanItem.ServerID != "" {
			srvID = scanItem.ServerID
		}
		title = scanItem.Name
	}
	embyURL := BuildWebItemURL(cfg.EffectivePublicURL(), itemID, srvID)

	if scanErr != nil && itemID == "" {
		// STRM + NFO are already cleanly written on disk; Emby may still ingest on next monitor tick.
		_ = s.store.Upsert(ItemRecord{
			Code:          code,
			StrmDir:       embyDir,
			StrmFiles:     writtenFiles,
			Status:        "error",
			ErrorMessage:  scanErr.Error(),
			LastElapsedMs: elapsedMs,
		})
		if updateFn != nil {
			updateFn(jobID, "error", "", "", "STRM 已写入，但通知 Emby 扫库失败："+scanErr.Error())
		}
		return
	}

	mediaInfoLabel := SummarizeMovieMediaStreams(scanItem)
	_ = s.store.Upsert(ItemRecord{
		Code:          code,
		EmbyItemID:    itemID,
		ServerID:      srvID,
		StrmDir:       embyDir,
		StrmFiles:     writtenFiles,
		Title:         title,
		MediaInfo:     mediaInfoLabel,
		Status:        "ready",
		ErrorMessage:  "",
		LastElapsedMs: elapsedMs,
	})
	doneMsg := fmt.Sprintf("Emby 入库完成（%dms · %s）", elapsedMs, strings.Join(writtenFiles, ", "))
	if itemID != "" {
		doneMsg = fmt.Sprintf("Emby 入库完成（ItemId=%s · %dms）", itemID, elapsedMs)
	}
	log.Printf("EMBY FINALIZE %s | %s", code, doneMsg)
	if updateFn != nil {
		updateFn(jobID, "ready", itemID, embyURL, doneMsg)
	}
	if cfg.ExtractMediaInfo && itemID != "" && mediaInfoLabel == "" {
		s.probeMediaInfoAsync(jobID, code, itemID, srvID, embyURL, cfg, 0, updateFn)
	}
}

// IngestFromLibraryAsync handles works ALREADY in 115: completes PreStage (concurrent MTT scrape + NFO +
// artwork + trailer) BEFORE writing .strm (<1ms) so Emby's realtime monitor never scans a bare .strm
// prior to movie.nfo/artwork landing, then triggers O(1) Emby scan & background MediaInfo probe.
func (s *Service) IngestFromLibraryAsync(jobID, rawCode string, items []media.Item, hints *WorkHints, forceRescrape bool, playBaseOverride string, updateFn JobStatusUpdater, onDone func(ok bool, errMsg string)) {
	code := media.NormalizeCode(rawCode)
	if !s.startBG(func() {
		select {
		case s.ingestSem <- struct{}{}:
			defer func() { <-s.ingestSem }()
		case <-s.stopCtx.Done():
			if onDone != nil {
				onDone(false, "服务正在关闭")
			}
			return
		}
		started := time.Now()
		ctx, cancel := context.WithTimeout(s.stopCtx, 60*time.Second)
		defer cancel()

		cfg := s.cfgMgr.Get()
		if !cfg.IsReady() {
			errMsg := "Emby 未启用或未配置完整（请前往 /admin 配置 Emby）"
			if updateFn != nil {
				updateFn(jobID, "error", "", "", errMsg)
			}
			if onDone != nil {
				onDone(false, errMsg)
			}
			return
		}

		playBase := s.resolvePlayBaseURL(cfg, playBaseOverride)
		s.ensureBucketDirsOnce(cfg.StrmLocalDir)
		// Warm 115 302 link for Emby ffprobe UA ("Lavf/...") IN PARALLEL with PreStage -> 0ms HIT on ffprobe!
		s.prewarmEmby302(items)

		// Complete PreStage (MTT scrape + movie.nfo + parallel artwork + trailer) BEFORE dropping .strm,
		// preventing Emby's inotify monitor from scanning an empty .strm and writing a blank <CODE>.nfo.
		stageWork, _, _ := s.runPreStage(ctx, jobID, code, hints, forceRescrape, updateFn)
		if ctx.Err() != nil {
			if onDone != nil {
				onDone(false, "Emby 入库已取消或超时")
			}
			return
		}
		_, writtenFiles, strmErr := WriteSTRMFiles(cfg.StrmLocalDir, code, items, playBase)

		if strmErr != nil {
			_ = s.store.Upsert(ItemRecord{Code: code, Status: "error", ErrorMessage: strmErr.Error()})
			if updateFn != nil {
				updateFn(jobID, "error", "", "", "写入 STRM 失败："+strmErr.Error())
			}
			if onDone != nil {
				onDone(false, strmErr.Error())
			}
			return
		}

		embyDir := EmbyWorkDir(cfg.StrmEmbyPath, code)
		embyPaths := make([]string, 0, len(writtenFiles)+1)
		embyPaths = append(embyPaths, embyDir)
		for _, fn := range writtenFiles {
			embyPaths = append(embyPaths, path.Join(embyDir, fn))
		}

		_ = s.store.Upsert(ItemRecord{
			Code:      code,
			StrmDir:   embyDir,
			StrmFiles: writtenFiles,
			Status:    "scanning",
		})
		if updateFn != nil {
			updateFn(jobID, "scanning", "", "", fmt.Sprintf("STRM 与预刮削已就绪（%d 个文件），触发 Emby 单目录精准扫库…", len(writtenFiles)))
		}

		scanItem, scanErr := s.triggerScanAndLocate(ctx, cfg, code, embyDir, embyPaths)
		elapsedMs := time.Since(started).Milliseconds()

		itemID := ""
		srvID := cfg.ServerID
		title := ""
		if stageWork != nil {
			title = stageWork.Title
		}
		if scanItem != nil {
			itemID = scanItem.ID
			if scanItem.ServerID != "" {
				srvID = scanItem.ServerID
			}
			if scanItem.Name != "" && !strings.EqualFold(scanItem.Name, code) {
				title = scanItem.Name
			} else if title == "" {
				title = scanItem.Name
			}
		}
		embyURL := BuildWebItemURL(cfg.EffectivePublicURL(), itemID, srvID)

		if scanErr != nil && itemID == "" {
			_ = s.store.Upsert(ItemRecord{
				Code:          code,
				StrmDir:       embyDir,
				StrmFiles:     writtenFiles,
				Title:         title,
				Status:        "error",
				ErrorMessage:  scanErr.Error(),
				LastElapsedMs: elapsedMs,
			})
			if updateFn != nil {
				updateFn(jobID, "error", "", "", "Emby 扫库通知失败："+scanErr.Error())
			}
			if onDone != nil {
				onDone(false, scanErr.Error())
			}
			return
		}

		mediaInfoLabel := SummarizeMovieMediaStreams(scanItem)
		_ = s.store.Upsert(ItemRecord{
			Code:          code,
			EmbyItemID:    itemID,
			ServerID:      srvID,
			StrmDir:       embyDir,
			StrmFiles:     writtenFiles,
			Title:         title,
			MediaInfo:     mediaInfoLabel,
			Status:        "ready",
			ErrorMessage:  "",
			LastElapsedMs: elapsedMs,
		})
		doneMsg := fmt.Sprintf("Emby 极速入库完成（ItemId=%s · %dms）", itemID, elapsedMs)
		if itemID == "" {
			doneMsg = fmt.Sprintf("Emby STRM 已写入并触发扫库（%dms）", elapsedMs)
		}
		log.Printf("EMBY LIBRARY-INGEST %s | %s", code, doneMsg)
		if updateFn != nil {
			updateFn(jobID, "ready", itemID, embyURL, doneMsg)
		}
		if onDone != nil {
			onDone(true, "")
		}
		if cfg.ExtractMediaInfo && itemID != "" {
			if mediaInfoLabel == "" {
				s.probeMediaInfoAsync(jobID, code, itemID, srvID, embyURL, cfg, 0, updateFn)
			} else if forceRescrape {
				// On Emby 4.8, forceRescrape triggers an async LibraryMonitor reload of the updated NFO/artwork
				// ~1s later which clears MediaStreams on existing .strm items. Wait 2.5s and re-probe so MediaInfo stays intact.
				s.probeMediaInfoAsync(jobID, code, itemID, srvID, embyURL, cfg, 2500*time.Millisecond, updateFn)
			}
		}
	}) {
		if onDone != nil {
			onDone(false, "服务正在关闭")
		}
	}
}

func (s *Service) invalidateCode302Cache(code string) {
	if s.resolver == nil || s.mediaStore == nil || strings.TrimSpace(code) == "" {
		return
	}
	for _, it := range s.mediaStore.LookupByCode(code) {
		if pc := strings.TrimSpace(it.PickCode); pc != "" {
			s.resolver.InvalidatePickCodeEmby(pc)
		}
	}
}

// probeMediaInfoAsync triggers Emby native PlaybackInfo in the background so video/audio codecs,
// resolution, bitrate, and duration are persisted in Emby's DB before the user ever clicks Play!
// On transient 115 CDN 403/timeout failures (e.g., right after file move/rename or concurrent MPV start),
// it waits briefly, invalidates ONLY the Emby/ffprobe ("Lavf/...") 302 link right before retry
// (leaving libmpv/PotPlayer caches intact), and retries with short backoff (1.2s, 3s) so MediaInfo self-heals.
func (s *Service) probeMediaInfoAsync(jobID, code, itemID, serverID, embyURL string, cfg Config, initialDelay time.Duration, updateFn JobStatusUpdater) {
	s.startBG(func() {
		if initialDelay > 0 {
			timer := time.NewTimer(initialDelay)
			select {
			case <-s.stopCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		select {
		case s.probeSem <- struct{}{}:
			defer func() { <-s.probeSem }()
		case <-s.stopCtx.Done():
			return
		}
		retryDelays := []time.Duration{0, 1200 * time.Millisecond, 3000 * time.Millisecond}
		var (
			sum *MediaInfoSummary
			err error
		)
		for attempt, wait := range retryDelays {
			if wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-s.stopCtx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				s.invalidateCode302Cache(code)
				log.Printf("EMBY MEDIAINFO %s (item=%s) | 已清 Emby 302 缓存，执行第 %d 次重试提取…", code, itemID, attempt)
			}
			ctx, cancel := context.WithTimeout(s.stopCtx, 25*time.Second)
			sum, err = s.client.ProbeMediaInfo(ctx, cfg.ServerURL, cfg.APIKey, itemID)
			cancel()
			if err == nil && sum != nil && sum.Label() != "" {
				break
			}
		}
		if err != nil || sum == nil {
			log.Printf("EMBY MEDIAINFO %s (item=%s) | WARN: %v", code, itemID, err)
			return
		}
		label := sum.Label()
		if label == "" {
			return
		}
		if ok, _ := s.store.UpdateMediaInfoIfExists(code, itemID, label); !ok {
			return
		}
		msg := fmt.Sprintf("Emby 媒体信息已预提取：%s（%dms，起播秒开）", label, sum.ElapsedMs)
		log.Printf("EMBY MEDIAINFO %s | %s", code, msg)
		if updateFn != nil {
			updateFn(jobID, "ready", itemID, embyURL, msg)
		}
	})
}

// ExtractMissingMediaInfo probes Emby movies lacking MediaStreams with bounded concurrency (3 workers)
// and batches any skipped-item metadata backfills into a single SQLite transaction.
func (s *Service) ExtractMissingMediaInfo(ctx context.Context, limit int) (probed int, skipped int, failed int, elapsedMs int64, err error) {
	started := time.Now()
	cfg := s.cfgMgr.Get()
	if cfg.ServerURL == "" || cfg.APIKey == "" {
		return 0, 0, 0, 0, fmt.Errorf("请先配置 Emby 地址与 API Key")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	movies, err := s.client.ListAllMovies(ctx, cfg.ServerURL, cfg.APIKey, cfg.LibraryID, 2000)
	if err != nil {
		return 0, 0, 0, time.Since(started).Milliseconds(), err
	}

	var toProbe []EmbyMovieItem
	var skipBackfills []ItemRecord
	for i := range movies {
		m := &movies[i]
		if existing := SummarizeMovieMediaStreams(m); existing != "" {
			skipped++
			if code := extractMovieCode(m); code != "" {
				if prev, ok := s.store.Get(code); !ok || prev.EmbyItemID != m.ID || prev.MediaInfo != existing {
					skipBackfills = append(skipBackfills, ItemRecord{
						Code:       code,
						EmbyItemID: m.ID,
						ServerID:   m.ServerID,
						MediaInfo:  existing,
						Status:     "ready",
					})
				}
			}
			continue
		}
		if len(toProbe) < limit {
			toProbe = append(toProbe, *m)
		}
	}
	if len(skipBackfills) > 0 {
		_ = s.store.UpsertBatch(skipBackfills)
	}
	if len(toProbe) == 0 {
		return 0, skipped, 0, time.Since(started).Milliseconds(), nil
	}

	const workers = 3
	jobsCh := make(chan EmbyMovieItem, len(toProbe))
	for _, m := range toProbe {
		jobsCh <- m
	}
	close(jobsCh)

	var (
		wg            sync.WaitGroup
		resMu         sync.Mutex
		probedRecords []ItemRecord
	)
	workerCount := workers
	if len(toProbe) < workerCount {
		workerCount = len(toProbe)
	}
	for w := 0; w < workerCount; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for m := range jobsCh {
				if ctx.Err() != nil {
					return
				}
				pCtx, pCancel := context.WithTimeout(ctx, 25*time.Second)
				sum, pErr := s.client.ProbeMediaInfo(pCtx, cfg.ServerURL, cfg.APIKey, m.ID)
				pCancel()
				if (pErr != nil || sum == nil) && ctx.Err() == nil {
					timer := time.NewTimer(1500 * time.Millisecond)
					select {
					case <-ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
					}
					if code := extractMovieCode(&m); code != "" {
						s.invalidateCode302Cache(code)
					}
					pCtx2, pCancel2 := context.WithTimeout(ctx, 25*time.Second)
					sum, pErr = s.client.ProbeMediaInfo(pCtx2, cfg.ServerURL, cfg.APIKey, m.ID)
					pCancel2()
				}
				if pErr != nil || sum == nil {
					resMu.Lock()
					failed++
					resMu.Unlock()
					continue
				}
				resMu.Lock()
				probed++
				if code := extractMovieCode(&m); code != "" {
					probedRecords = append(probedRecords, ItemRecord{
						Code:       code,
						EmbyItemID: m.ID,
						ServerID:   m.ServerID,
						MediaInfo:  sum.Label(),
						Title:      m.Name,
						Status:     "ready",
					})
				}
				resMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(probedRecords) > 0 {
		_ = s.store.UpsertBatch(probedRecords)
	}
	return probed, skipped, failed, time.Since(started).Milliseconds(), nil
}

func extractMovieCode(m *EmbyMovieItem) string {
	if m == nil {
		return ""
	}
	cleanPath := strings.ReplaceAll(m.Path, `\`, "/")
	if code := media.ExtractCode(path.Base(cleanPath)); code != "" {
		return code
	}
	if code := media.ExtractCode(path.Base(path.Dir(cleanPath))); code != "" {
		return code
	}
	return media.ExtractCode(m.Name)
}

func (s *Service) triggerScanAndLocate(ctx context.Context, cfg Config, code, embyDir string, embyPaths []string) (*EmbyMovieItem, error) {
	notifyErr := s.client.NotifyPathUpdated(ctx, cfg.ServerURL, cfg.APIKey, embyPaths)

	// Progressive backoff polling using O(1) DateCreated + Path lookup (avoids hammering Emby with SearchTerm)
	pollUntil := func(dur time.Duration) *EmbyMovieItem {
		deadline := time.Now().Add(dur)
		delays := []time.Duration{250 * time.Millisecond, 350 * time.Millisecond, 500 * time.Millisecond, 750 * time.Millisecond, 1000 * time.Millisecond}
		attempt := 0
		for time.Now().Before(deadline) {
			if ctx.Err() != nil {
				return nil
			}
			if it, err := s.client.FindMovieByCodeFast(ctx, cfg.ServerURL, cfg.APIKey, code, embyDir, embyPaths...); err == nil && it != nil {
				return it
			}
			wait := delays[len(delays)-1]
			if attempt < len(delays) {
				wait = delays[attempt]
			}
			attempt++
			if rem := time.Until(deadline); rem <= 0 {
				break
			} else if wait > rem {
				wait = rem
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
		}
		if ctx.Err() == nil {
			if it, err := s.client.FindMovieByCode(ctx, cfg.ServerURL, cfg.APIKey, code, embyDir, embyPaths...); err == nil && it != nil {
				return it
			}
		}
		return nil
	}

	if notifyErr == nil {
		if found := pollUntil(6500 * time.Millisecond); found != nil {
			return found, nil
		}
	}

	// Fallback: non-destructive Library/Refresh (handles brand-new library or default 90s MonitorDelay)
	if refErr := s.client.RefreshLibrary(ctx, cfg.ServerURL, cfg.APIKey, cfg.LibraryID); refErr != nil {
		if notifyErr != nil {
			return nil, fmt.Errorf("Media/Updated=%v; Refresh=%v", notifyErr, refErr)
		}
		return nil, refErr
	}
	if found := pollUntil(4500 * time.Millisecond); found != nil {
		return found, nil
	}
	return nil, nil
}

// SyncFromEmby pulls all Movies from Emby and populates SQLite emby_items in a single batch transaction.
func (s *Service) SyncFromEmby(ctx context.Context) (*SyncResult, error) {
	started := time.Now()
	cfg := s.cfgMgr.Get()
	if cfg.ServerURL == "" || cfg.APIKey == "" {
		return nil, fmt.Errorf("请先配置 Emby 地址与 API Key")
	}
	movies, err := s.client.ListAllMovies(ctx, cfg.ServerURL, cfg.APIKey, cfg.LibraryID, 5000)
	if err != nil {
		return nil, err
	}
	batch := make([]ItemRecord, 0, len(movies))
	presentCanons := make(map[string]struct{}, len(movies))
	for i := range movies {
		m := &movies[i]
		code := extractMovieCode(m)
		if code == "" {
			continue
		}
		if canon := media.CanonicalCodeKey(code); canon != "" {
			presentCanons[canon] = struct{}{}
		}
		srvID := m.ServerID
		if srvID == "" {
			srvID = cfg.ServerID
		}
		normPath := strings.ReplaceAll(m.Path, `\`, "/")
		var strmFiles []string
		if _, localDir, dErr := LocalWorkDir(cfg.StrmLocalDir, code); dErr == nil {
			if ents, rErr := os.ReadDir(localDir); rErr == nil {
				for _, ent := range ents {
					if ent.IsDir() {
						continue
					}
					nm := ent.Name()
					low := strings.ToLower(nm)
					if strings.HasSuffix(low, ".strm") && !strings.HasSuffix(low, "-trailer.strm") {
						strmFiles = append(strmFiles, nm)
					}
				}
			}
		}
		if len(strmFiles) == 0 && strings.HasSuffix(strings.ToLower(normPath), ".strm") {
			strmFiles = []string{path.Base(normPath)}
		}
		batch = append(batch, ItemRecord{
			Code:       code,
			EmbyItemID: m.ID,
			ServerID:   srvID,
			StrmDir:    path.Dir(normPath),
			StrmFiles:  strmFiles,
			Title:      m.Name,
			MediaInfo:  SummarizeMovieMediaStreams(m),
			Status:     "ready",
		})
	}
	if len(batch) > 0 {
		if err := s.store.UpsertBatch(batch); err != nil {
			return nil, err
		}
	}
	// When we fetched the complete library snapshot (< 5000 limit), prune stale "ready" rows deleted on Emby.
	if len(movies) < 5000 {
		_, _ = s.store.PruneMissingReady(presentCanons)
	}
	return &SyncResult{
		Scanned:   len(movies),
		Matched:   len(batch),
		ElapsedMs: time.Since(started).Milliseconds(),
	}, nil
}

// DeleteItem removes an item from the local Emby index, optionally deletes its local STRM directory,
// and notifies Emby Server so the removed work disappears from the Emby library immediately (never touching 115 cloud files).
func (s *Service) DeleteItem(ctx context.Context, rawCode string, deleteFiles bool) (removedFiles bool, notifiedEmby bool, err error) {
	code := media.NormalizeCode(rawCode)
	if code == "" {
		return false, false, fmt.Errorf("invalid code")
	}
	cfg := s.cfgMgr.Get()
	embyDir := EmbyWorkDir(cfg.StrmEmbyPath, code)
	if prev, ok := s.store.Get(code); ok && strings.TrimSpace(prev.StrmDir) != "" {
		embyDir = strings.TrimSpace(prev.StrmDir)
	}
	if deleteFiles && strings.TrimSpace(cfg.StrmLocalDir) != "" {
		if _, dir, dErr := LocalWorkDir(cfg.StrmLocalDir, code); dErr == nil && dir != "" {
			cleanRoot := filepath.Clean(cfg.StrmLocalDir)
			if strings.HasPrefix(dir, cleanRoot+string(filepath.Separator)) {
				if _, statErr := os.Stat(dir); statErr == nil {
					if rmErr := os.RemoveAll(dir); rmErr != nil {
						return false, false, rmErr
					}
					removedFiles = true
				}
			}
		}
	}
	if err := s.store.Delete(code); err != nil {
		return removedFiles, false, err
	}
	if deleteFiles && removedFiles && cfg.IsReady() && embyDir != "" {
		cleanBase := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(cfg.StrmEmbyPath), `\`, "/"), "/")
		cleanDir := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(embyDir), `\`, "/"), "/")
		// Strictly guard against ever notifying deletion on library root (/strm) or outside StrmEmbyPath!
		if cleanBase != "" && strings.HasPrefix(strings.ToLower(cleanDir), strings.ToLower(cleanBase)+"/") {
			rel := strings.TrimPrefix(cleanDir[len(cleanBase):], "/")
			if strings.Count(rel, "/") >= 1 {
				notifyCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
				defer cancel()
				if nErr := s.client.NotifyPathDeleted(notifyCtx, cfg.ServerURL, cfg.APIKey, cleanDir); nErr == nil {
					notifiedEmby = true
				} else {
					log.Printf("EMBY DELETE-NOTIFY %s | WARN: %v", code, nErr)
				}
			}
		}
	}
	return removedFiles, notifiedEmby, nil
}

// BootstrapFreshEmby executes full zero-touch Emby setup and auto-persists all settings into dbemby-115 + MTT.
func (s *Service) BootstrapFreshEmby(ctx context.Context, req BootstrapRequest) (*BootstrapResult, Config, error) {
	if strings.TrimSpace(req.MTTPublicURL) == "" {
		effMTT := s.effectiveMTTBaseURL()
		if playBase := strings.TrimRight(strings.TrimSpace(req.PlayBaseURL), "/"); playBase != "" && !isLoopbackURL(playBase) && isLoopbackURL(effMTT) {
			effMTT = playBase + "/mtt"
		}
		req.MTTPublicURL = effMTT
	}
	if strings.TrimSpace(req.WebhookURL) == "" {
		wh := strings.TrimRight(req.MTTPublicURL, "/") + "/api/v1/webhooks/mediaserver"
		if s.apiToken != "" {
			wh += "?api_key=" + s.apiToken
		}
		req.WebhookURL = wh
	}
	if strings.TrimSpace(req.StrmLocalDir) != "" {
		s.ensureBucketDirsOnce(req.StrmLocalDir)
	}
	res, err := s.client.Bootstrap(ctx, req)
	if err != nil {
		return res, s.cfgMgr.Get(), err
	}
	enabled := true
	autoMTT := true
	pubURL := strings.TrimSpace(req.PublicURL)
	if pubURL == "" {
		pubURL = strings.TrimSpace(req.ServerURL)
	}
	patch := ConfigPatch{
		Enabled:     &enabled,
		ServerURL:   &req.ServerURL,
		PublicURL:   &pubURL,
		APIKey:      &res.APIKey,
		ServerID:    &res.ServerID,
		ServerName:  &res.ServerName,
		LibraryID:   &res.LibraryID,
		LibraryName: &res.LibraryName,
		AutoSyncMTT: &autoMTT,
	}
	if strings.TrimSpace(req.StrmLocalDir) != "" {
		d := strings.TrimSpace(req.StrmLocalDir)
		patch.StrmLocalDir = &d
	}
	if strings.TrimSpace(req.StrmEmbyPath) != "" {
		p := strings.TrimSpace(req.StrmEmbyPath)
		patch.StrmEmbyPath = &p
	}
	if strings.TrimSpace(req.PlayBaseURL) != "" {
		u := strings.TrimSpace(req.PlayBaseURL)
		patch.PlayBaseURL = &u
	}
	updated, uErr := s.cfgMgr.Update(patch)
	if uErr != nil {
		return res, s.cfgMgr.Get(), uErr
	}
	return res, updated, nil
}
