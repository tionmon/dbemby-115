package media

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"dbemby-115/internal/drive"
)

const (
	metaKeyObservedUAs = "observed_player_uas"
	metaKeyEmbyProbeUA = "emby_probe_ua"
	defaultRedirectTTL = 30 * time.Minute
	maxRedirectCache   = 500
)

type cachedRedirect struct {
	result    *drive.DownloadResult
	expiresAt time.Time
}

// Resolver resolves 115 pick_code -> UA-bound CDN URLs directly via DriveClient (zero WebDAV!).
// Features:
//   - (pickCode, User-Agent) in-memory cache honoring 115's `t=` expiry parameter
//   - singleflight deduplication so background prewarm & live PotPlayer never double-hit 115
//   - persisted multi-UA observation & sequential primary-first prewarming
type Resolver struct {
	store  *Store
	client drive.DriveClient

	mu          sync.RWMutex
	cache       map[string]cachedRedirect
	observedUAs []string
	embyProbeUA string
	sf          singleflight.Group

	stopCtx    context.Context
	stopCancel context.CancelFunc
	prewarmSem chan struct{}
}

// NewResolver creates a direct PickCode+UA 302 resolver and loads persisted observed player UAs.
func NewResolver(store *Store, client drive.DriveClient) *Resolver {
	stopCtx, stopCancel := context.WithCancel(context.Background())
	r := &Resolver{
		store:      store,
		client:     client,
		cache:      make(map[string]cachedRedirect),
		stopCtx:    stopCtx,
		stopCancel: stopCancel,
		prewarmSem: make(chan struct{}, 2),
	}
	if store != nil {
		r.embyProbeUA = strings.TrimSpace(store.GetMeta(metaKeyEmbyProbeUA, ""))
		raw := store.GetMeta(metaKeyObservedUAs, "[]")
		var saved []string
		if err := json.Unmarshal([]byte(raw), &saved); err == nil {
			for _, u := range saved {
				clean := strings.TrimSpace(u)
				if clean == "" {
					continue
				}
				if strings.HasPrefix(strings.ToLower(clean), "lavf/") {
					if r.embyProbeUA == "" {
						r.embyProbeUA = clean
					}
					continue
				}
				r.observedUAs = append(r.observedUAs, clean)
				if len(r.observedUAs) >= 3 {
					break
				}
			}
		}
	}
	return r
}

// Close cancels any in-flight background 302 prewarms cleanly on server shutdown.
func (r *Resolver) Close() {
	if r != nil && r.stopCancel != nil {
		r.stopCancel()
	}
}

func cacheKey(pickCode, ua string) string {
	return pickCode + "\x00" + ua
}

// CacheSize prunes expired entries and returns live cache count.
func (r *Resolver) CacheSize() int {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range r.cache {
		if !v.expiresAt.After(now) {
			delete(r.cache, k)
		}
	}
	return len(r.cache)
}

// ObservedPlayerUAs returns the persisted list of player User-Agents ordered by priority.
func (r *Resolver) ObservedPlayerUAs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.observedUAs))
	copy(out, r.observedUAs)
	return out
}

// PrimaryPlayerUA returns the most recent real player User-Agent.
func (r *Resolver) PrimaryPlayerUA() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.observedUAs) == 0 {
		return ""
	}
	return r.observedUAs[0]
}

// EmbyProbeUA returns the observed Emby/Jellyfin ffprobe User-Agent (e.g. "Lavf/59.27.100").
func (r *Resolver) EmbyProbeUA() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.embyProbeUA
}

// NotePlayerUA records a real player User-Agent so future prewarms hit 0ms cache.
// Emby/Jellyfin ffprobe UAs ("Lavf/...") are tracked separately so they never displace
// the user's primary desktop player (libmpv / PotPlayer) while still enabling 0ms Emby probe prewarm!
func (r *Resolver) NotePlayerUA(ua string) {
	clean := strings.TrimSpace(ua)
	if clean == "" {
		return
	}
	low := strings.ToLower(clean)
	if strings.HasPrefix(low, "lavf/") {
		// Read-lock fast-path: 99.99% of Emby probes use the same Lavf UA -> zero write-lock contention!
		r.mu.RLock()
		same := r.embyProbeUA == clean
		r.mu.RUnlock()
		if same {
			return
		}
		r.mu.Lock()
		changed := r.embyProbeUA != clean
		r.embyProbeUA = clean
		r.mu.Unlock()
		if changed && r.store != nil {
			_ = r.store.SetMeta(metaKeyEmbyProbeUA, clean)
		}
		return
	}
	looksProbe := strings.Contains(low, "python-urllib") || strings.Contains(low, "curl/") || strings.Contains(low, "healthcheck") || strings.Contains(low, "go-http-client")
	isFallback := clean == "PotPlayer"

	// Read-lock fast-path: avoid exclusive lock on hot /p/ 302 cache hits when primary UA is unchanged!
	r.mu.RLock()
	if looksProbe && len(r.observedUAs) > 0 {
		r.mu.RUnlock()
		return
	}
	if len(r.observedUAs) > 0 && r.observedUAs[0] == clean {
		r.mu.RUnlock()
		return
	}
	if isFallback {
		for _, u := range r.observedUAs {
			if u == clean {
				r.mu.RUnlock()
				return
			}
		}
	}
	r.mu.RUnlock()

	r.mu.Lock()
	if looksProbe && len(r.observedUAs) > 0 {
		r.mu.Unlock()
		return
	}
	changed := false
	idx := -1
	for i, u := range r.observedUAs {
		if u == clean {
			idx = i
			break
		}
	}
	if isFallback {
		if idx < 0 {
			r.observedUAs = append(r.observedUAs, clean)
			if len(r.observedUAs) > 3 {
				r.observedUAs = r.observedUAs[:3]
			}
			changed = true
		}
	} else if idx >= 0 {
		if idx != 0 {
			r.observedUAs = append([]string{clean}, append(r.observedUAs[:idx], r.observedUAs[idx+1:]...)...)
			changed = true
		}
	} else {
		r.observedUAs = append([]string{clean}, r.observedUAs...)
		if len(r.observedUAs) > 3 {
			r.observedUAs = r.observedUAs[:3]
		}
		changed = true
	}
	var snapshot []string
	if changed {
		snapshot = make([]string, len(r.observedUAs))
		copy(snapshot, r.observedUAs)
	}
	r.mu.Unlock()

	if snapshot != nil && r.store != nil {
		if b, err := json.Marshal(snapshot); err == nil {
			_ = r.store.SetMeta(metaKeyObservedUAs, string(b))
		}
	}
}

// InvalidatePickCode clears all cached redirects for pickCode.
func (r *Resolver) InvalidatePickCode(pickCode string) {
	prefix := strings.TrimSpace(pickCode) + "\x00"
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.cache {
		if strings.HasPrefix(k, prefix) {
			delete(r.cache, k)
		}
	}
}

// InvalidatePickCodeUA clears only the cached redirect for a specific (pickCode, ua) pair.
func (r *Resolver) InvalidatePickCodeUA(pickCode, ua string) {
	key := cacheKey(strings.TrimSpace(pickCode), strings.TrimSpace(ua))
	r.mu.Lock()
	delete(r.cache, key)
	r.mu.Unlock()
}

// InvalidatePickCodeEmby clears only Emby/ffprobe ("Lavf/..." and observed EmbyProbeUA) cached
// redirects for pickCode, strictly leaving desktop player (libmpv/PotPlayer) caches untouched.
func (r *Resolver) InvalidatePickCodeEmby(pickCode string) {
	cleanPC := strings.TrimSpace(pickCode)
	if cleanPC == "" {
		return
	}
	prefix := cleanPC + "\x00"
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.embyProbeUA != "" {
		delete(r.cache, cacheKey(cleanPC, r.embyProbeUA))
	}
	for k := range r.cache {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		ua := strings.ToLower(k[len(prefix):])
		if strings.HasPrefix(ua, "lavf/") {
			delete(r.cache, k)
		}
	}
}

// ClearCache wipes all cached 302 CDN links (e.g. on 115 logout or account switch).
func (r *Resolver) ClearCache() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache = make(map[string]cachedRedirect)
}

func computeExpiry(rawURL string) time.Time {
	now := time.Now()
	defExp := now.Add(defaultRedirectTTL)
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return defExp
	}
	if tVal := parsed.Query().Get("t"); tVal != "" {
		if ts, err := strconv.ParseInt(tVal, 10, 64); err == nil {
			exp := time.Unix(ts, 0).Add(-2 * time.Minute)
			if !exp.After(now) {
				// Short-lived (<=2m) or already expired CDN URL: never cache for 30 minutes.
				return now
			}
			if exp.Before(defExp) {
				return exp
			}
		}
	}
	return defExp
}

// Resolve fetches or returns a cached direct 115 CDN URL bound to exact effectiveUA
// (preserving empty "" UA cleanly for Windows PotPlayer's UA-less secondary requests).
func (r *Resolver) Resolve(ctx context.Context, pickCode, ua string, recordUA bool) (*drive.DownloadResult, bool, error) {
	cleanPC := strings.TrimSpace(pickCode)
	effectiveUA := strings.TrimSpace(ua)
	if recordUA && effectiveUA != "" {
		r.NotePlayerUA(effectiveUA)
	}

	key := cacheKey(cleanPC, effectiveUA)
	r.mu.RLock()
	if entry, ok := r.cache[key]; ok && entry.expiresAt.After(time.Now()) {
		r.mu.RUnlock()
		return entry.result, true, nil
	}
	r.mu.RUnlock()

	ch := r.sf.DoChan(key, func() (any, error) {
		// Re-check inside singleflight in case an earlier waiter just populated it.
		r.mu.RLock()
		if entry, ok := r.cache[key]; ok && entry.expiresAt.After(time.Now()) {
			r.mu.RUnlock()
			return entry.result, nil
		}
		r.mu.RUnlock()

		callCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		res, err := r.client.GetDownloadURL(callCtx, cleanPC, effectiveUA)
		if err != nil {
			return nil, err
		}
		exp := computeExpiry(res.URL)
		if exp.After(time.Now()) {
			r.mu.Lock()
			if len(r.cache) >= maxRedirectCache {
				now := time.Now()
				for k, v := range r.cache {
					if !v.expiresAt.After(now) {
						delete(r.cache, k)
					}
				}
				if len(r.cache) >= maxRedirectCache {
					// Evict arbitrary excess entries to stay strictly bounded in RAM.
					evict := len(r.cache) - maxRedirectCache + 50
					for k := range r.cache {
						delete(r.cache, k)
						evict--
						if evict <= 0 {
							break
						}
					}
				}
			}
			r.cache[key] = cachedRedirect{result: res, expiresAt: exp}
			r.mu.Unlock()
		}
		return res, nil
	})
	select {
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, false, res.Err
		}
		return res.Val.(*drive.DownloadResult), false, nil
	}
}

func (r *Resolver) isCachedWarm(pickCode, ua string) bool {
	key := cacheKey(pickCode, ua)
	r.mu.RLock()
	entry, ok := r.cache[key]
	r.mu.RUnlock()
	return ok && entry.expiresAt.After(time.Now().Add(time.Minute))
}

func (r *Resolver) launchPrewarm(work func(ctx context.Context)) {
	if r.stopCtx != nil && r.stopCtx.Err() != nil {
		return
	}
	select {
	case r.prewarmSem <- struct{}{}:
		go func() {
			defer func() { <-r.prewarmSem }()
			baseCtx := r.stopCtx
			if baseCtx == nil {
				baseCtx = context.Background()
			}
			work(baseCtx)
		}()
	default:
		// Best-effort prewarm saturated: drop rather than piling up goroutines or starving live /p/ playback!
	}
}

// PrewarmAsync warms ONLY the primary player UA + empty UA (used by Windows PotPlayer's 2nd connection)
// sequentially so both PotPlayer probes hit 0ms cache without wasting extra 115 API quota!
func (r *Resolver) PrewarmAsync(items []Item, explicitUA string) {
	if len(items) == 0 || !r.client.IsLoggedIn() {
		return
	}
	var targetUAs []string
	if clean := strings.TrimSpace(explicitUA); clean != "" {
		targetUAs = append(targetUAs, clean)
	} else if primary := r.PrimaryPlayerUA(); primary != "" {
		targetUAs = append(targetUAs, primary)
	}
	if len(targetUAs) == 0 {
		return
	}
	if strings.Contains(strings.ToLower(targetUAs[0]), "potplayer") {
		targetUAs = append(targetUAs, "")
	}
	firstPC := items[0].PickCode
	need := make([]string, 0, len(targetUAs))
	for _, ua := range targetUAs {
		if !r.isCachedWarm(firstPC, ua) {
			need = append(need, ua)
		}
	}
	if len(need) == 0 {
		return
	}

	r.launchPrewarm(func(baseCtx context.Context) {
		for _, ua := range need {
			if baseCtx.Err() != nil || r.isCachedWarm(firstPC, ua) {
				continue
			}
			ctx, cancel := context.WithTimeout(baseCtx, 15*time.Second)
			_, _, err := r.Resolve(ctx, firstPC, ua, false)
			cancel()
			if err != nil && baseCtx.Err() == nil {
				log.Printf("prewarm(%s, %q) ignored: %v", firstPC, ua, err)
			}
		}
	})
}

// PrewarmForEmbyAsync warms 115 302 CDN links for the observed Emby ffprobe UA ("Lavf/...")
// concurrently right when Emby ingest starts, turning ffprobe's first /p/ request into a 0ms HIT.
func (r *Resolver) PrewarmForEmbyAsync(items []Item) {
	if len(items) == 0 || !r.client.IsLoggedIn() {
		return
	}
	ua := r.EmbyProbeUA()
	if ua == "" {
		return
	}
	limit := len(items)
	if limit > 4 {
		limit = 4
	}
	pickCodes := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		if pc := strings.TrimSpace(items[i].PickCode); pc != "" && !r.isCachedWarm(pc, ua) {
			pickCodes = append(pickCodes, pc)
		}
	}
	if len(pickCodes) == 0 {
		return
	}
	r.launchPrewarm(func(baseCtx context.Context) {
		for _, pc := range pickCodes {
			if baseCtx.Err() != nil || r.isCachedWarm(pc, ua) {
				continue
			}
			ctx, cancel := context.WithTimeout(baseCtx, 12*time.Second)
			_, _, err := r.Resolve(ctx, pc, ua, false)
			cancel()
			if err != nil && baseCtx.Err() == nil {
				log.Printf("prewarm-emby(%s, %q) ignored: %v", pc, ua, err)
			}
		}
	})
}

// SyncResult describes the outcome of a full library sync from 115.
type SyncResult struct {
	OK         bool   `json:"ok"`
	Root       string `json:"root"`
	Scanned    int    `json:"scanned"`
	Imported   int    `json:"imported"`
	Pruned     int    `json:"pruned"`
	TotalItems int    `json:"totalItems"`
	TotalCodes int    `json:"totalCodes"`
	ElapsedMs  int64  `json:"elapsedMs"`
}

// SyncLibrary scans root on 115 using fast ListAllFiles + folder tree, updating SQLite & RAM index.
func SyncLibrary(ctx context.Context, store *Store, client drive.DriveClient, root string, prune bool) (*SyncResult, error) {
	started := time.Now()
	cleanRoot := strings.Trim(strings.TrimSpace(root), "/")
	if cleanRoot == "" {
		return nil, fmt.Errorf("同步根目录不能为空")
	}
	rootCID, err := client.FindFolderByPath(ctx, cleanRoot)
	if err != nil {
		return nil, fmt.Errorf("查找根目录 /%s 失败: %w", cleanRoot, err)
	}
	if rootCID == "" {
		return nil, fmt.Errorf("未找到 115 目录: /%s", cleanRoot)
	}

	// Depth 2 covers /<root>/<letter>/<code> without listing inside hundreds/thousands of movie folders!
	// Any rare deeper subfolder (depth 3+) is resolved lazily via GetFileDetail only when needed.
	tree, err := client.GetFolderTree(ctx, rootCID, 2)
	if err != nil {
		return nil, fmt.Errorf("读取目录树失败: %w", err)
	}
	dirPaths := map[string]string{rootCID: "/" + cleanRoot}
	dirNames := map[string]string{rootCID: cleanRoot[strings.LastIndex(cleanRoot, "/")+1:]}
	var walk func(n *drive.FolderNode, parentPath string)
	walk = func(n *drive.FolderNode, parentPath string) {
		if n == nil {
			return
		}
		for _, ch := range n.Children {
			if ch == nil || ch.CID == "" || ch.Name == "" {
				continue
			}
			full := parentPath + "/" + strings.Trim(ch.Name, "/")
			dirPaths[ch.CID] = full
			dirNames[ch.CID] = ch.Name
			walk(ch, full)
		}
	}
	walk(tree, "/"+cleanRoot)

	files, err := client.ListAllFiles(ctx, rootCID)
	if err != nil {
		return nil, fmt.Errorf("递归读取文件失败: %w", err)
	}

	batch := make([]Item, 0, len(files))
	validPCs := make(map[string]struct{}, len(files))
	failedParents := make(map[string]struct{})
	for _, f := range files {
		if f.IsDirectory || !IsVideoName(f.Name) || f.PickCode == "" {
			continue
		}
		folderPath, ok := dirPaths[f.ParentID]
		if !ok && f.ParentID != "" {
			if _, dead := failedParents[f.ParentID]; !dead {
				if det, dErr := client.GetFileDetail(ctx, f.ParentID); dErr == nil && det != nil && det.FileName != "" {
					if len(det.Paths) > 0 {
						folderPath = "/" + strings.Join(append(append([]string(nil), det.Paths...), det.FileName), "/")
					} else {
						folderPath = "/" + cleanRoot + "/" + det.FileName
					}
					dirPaths[f.ParentID] = folderPath
					dirNames[f.ParentID] = det.FileName
					ok = true
				} else {
					failedParents[f.ParentID] = struct{}{}
				}
			}
		}
		if !ok {
			folderPath = "/" + cleanRoot
		}
		if strings.Contains(folderPath, "/_staging/") || strings.HasSuffix(folderPath, "/_staging") {
			continue
		}
		folderName := dirNames[f.ParentID]
		code := ExtractCode(folderName)
		if code == "" {
			code = ExtractCode(f.Name)
		}
		if code == "" {
			continue
		}
		validPCs[f.PickCode] = struct{}{}
		batch = append(batch, Item{
			PickCode:   f.PickCode,
			Code:       code,
			FileID:     f.ID,
			FileName:   f.Name,
			WebDAVPath: folderPath + "/" + f.Name,
			FileSize:   f.Size,
			PartIndex:  ExtractPartIndex(f.Name),
			IsVR:       DetectIsVR(code, f.Name),
		})
	}

	saved, err := store.UpsertItems(batch)
	if err != nil {
		return nil, err
	}
	pruned := 0
	if prune {
		// Protect any items pushed concurrently after this sync began (1s buffer for unix-second granularity).
		syncCutoff := started.Unix() - 1
		if syncCutoff < 0 {
			syncCutoff = 0
		}
		pruned, err = store.PruneUnderPrefixBefore("/"+cleanRoot, validPCs, syncCutoff)
		if err != nil {
			return nil, err
		}
	}
	st := store.Stats()
	elapsed := time.Since(started).Milliseconds()
	log.Printf("Synced /%s: scanned=%d videos=%d imported=%d pruned=%d in %dms", cleanRoot, len(files), len(batch), len(saved), pruned, elapsed)
	return &SyncResult{
		OK:         true,
		Root:       "/" + cleanRoot,
		Scanned:    len(files),
		Imported:   len(saved),
		Pruned:     pruned,
		TotalItems: st.Count,
		TotalCodes: st.Codes,
		ElapsedMs:  elapsed,
	}, nil
}

func newStreamTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ResponseHeaderTimeout = 15 * time.Second
	tr.MaxIdleConns = 64
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = 60 * time.Second
	return tr
}

var (
	sharedStreamClient = &http.Client{
		Timeout:   0, // Streaming response; bound by r.Context() + dial/TLS/header timeouts
		Transport: newStreamTransport(),
	}
	streamBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, 64*1024)
			return &b
		},
	}
)

// StreamProxy forwards HTTP 200/206 byte-range content from an upstream 115 CDN URL using exact headers.
// Returns the upstream HTTP status code so callers can invalidate cached URLs on 403/410.
func StreamProxy(w http.ResponseWriter, r *http.Request, res *drive.DownloadResult, fileName string) int {
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, res.URL, nil)
	if err != nil {
		http.Error(w, "invalid upstream url", http.StatusBadGateway)
		return http.StatusBadGateway
	}
	for k, vals := range res.Headers {
		kl := strings.ToLower(k)
		if kl == "host" || kl == "content-length" || kl == "content-type" || kl == "accept-encoding" {
			continue
		}
		for _, v := range vals {
			upReq.Header.Add(k, v)
		}
	}
	if rng := r.Header.Get("Range"); rng != "" {
		upReq.Header.Set("Range", rng)
	}
	if upReq.Header.Get("User-Agent") == "" {
		if ua := strings.TrimSpace(r.Header.Get("User-Agent")); ua != "" {
			upReq.Header.Set("User-Agent", ua)
		}
	}

	upResp, err := sharedStreamClient.Do(upReq)
	if err != nil {
		http.Error(w, fmt.Sprintf("upstream stream failed: %v", err), http.StatusBadGateway)
		return http.StatusBadGateway
	}
	defer upResp.Body.Close()

	for _, hdr := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := upResp.Header.Get(hdr); v != "" {
			w.Header().Set(hdr, v)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	if w.Header().Get("Accept-Ranges") == "" {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	w.Header().Set("X-302-Mode", "cookie-proxy")
	w.Header().Set("Cache-Control", "no-store")
	if fileName != "" {
		safeName := strings.NewReplacer(`"`, "", "\r", "", "\n", "", `\`, "").Replace(fileName)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, safeName))
	}
	w.WriteHeader(upResp.StatusCode)
	if r.Method == http.MethodHead {
		return upResp.StatusCode
	}
	bp := streamBufPool.Get().(*[]byte)
	defer streamBufPool.Put(bp)
	_, _ = io.CopyBuffer(w, upResp.Body, *bp)
	return upResp.StatusCode
}
