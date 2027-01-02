package mttlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
)

// ---------- MetaTube OpenAPI Types ----------

type AppInfo struct {
	App       string `json:"app"`
	Version   string `json:"version"`
	LatencyMs int64  `json:"latency_ms"`
}

type ProvidersData struct {
	ActorProviders map[string]string `json:"actor_providers"`
	MovieProviders map[string]string `json:"movie_providers"`
}

type MovieSearchResult struct {
	ID          string   `json:"id"`
	Number      string   `json:"number"`
	Title       string   `json:"title"`
	Provider    string   `json:"provider"`
	Homepage    string   `json:"homepage"`
	ThumbURL    string   `json:"thumb_url"`
	CoverURL    string   `json:"cover_url"`
	Score       float64  `json:"score"`
	Actors      []string `json:"actors"`
	ReleaseDate string   `json:"release_date"`
}

type MovieInfo struct {
	ID                 string   `json:"id"`
	Number             string   `json:"number"`
	Title              string   `json:"title"`
	Summary            string   `json:"summary"`
	Provider           string   `json:"provider"`
	Homepage           string   `json:"homepage"`
	Director           string   `json:"director"`
	Actors             []string `json:"actors"`
	ThumbURL           string   `json:"thumb_url"`
	BigThumbURL        string   `json:"big_thumb_url"`
	CoverURL           string   `json:"cover_url"`
	BigCoverURL        string   `json:"big_cover_url"`
	PreviewVideoURL    string   `json:"preview_video_url"`
	PreviewVideoHLSURL string   `json:"preview_video_hls_url"`
	PreviewImages      []string `json:"preview_images"`
	Maker              string   `json:"maker"`
	Label              string   `json:"label"`
	Series             string   `json:"series"`
	Genres             []string `json:"genres"`
	Score              float64  `json:"score"`
	Runtime            int      `json:"runtime"`
	ReleaseDate        string   `json:"release_date"`
}

type ActorSearchResult struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Provider string   `json:"provider"`
	Homepage string   `json:"homepage"`
	Aliases  []string `json:"aliases"`
	Images   []string `json:"images"`
}

type ActorInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Provider     string   `json:"provider"`
	Homepage     string   `json:"homepage"`
	Summary      string   `json:"summary"`
	Hobby        string   `json:"hobby"`
	Skill        string   `json:"skill"`
	BloodType    string   `json:"blood_type"`
	CupSize      string   `json:"cup_size"`
	Measurements string   `json:"measurements"`
	Nationality  string   `json:"nationality"`
	Height       int      `json:"height"`
	Aliases      []string `json:"aliases"`
	Images       []string `json:"images"`
	Birthday     string   `json:"birthday"`
	DebutDate    string   `json:"debut_date"`
}

type TranslateResult struct {
	From           string `json:"from"`
	To             string `json:"to"`
	TranslatedText string `json:"translated_text"`
}

type CacheDomainStats struct {
	Domain    string    `json:"domain"`
	Entries   int64     `json:"entries"`
	Bytes     int64     `json:"bytes"`
	BackoffTo time.Time `json:"backoff_to,omitempty"`
}

// ---------- Bounded Resilience & Cache Manager ----------

const (
	defaultMaxCacheEntriesPerDomain = 512
	maxDiskImageBytes               = 256 * 1024 * 1024
	maxDiskImageFiles               = 2000
	maxDiskImageAge                 = 14 * 24 * time.Hour
	maxProxyImageBytes              = 8 * 1024 * 1024
	circuitBreakerCooldown          = 60 * time.Second
)

type cacheEntry struct {
	data           []byte
	expiresAt      time.Time
	lastAccessNano atomic.Int64
}

// ResilienceManager handles bounded domain-scoped caches ("metadata", "trailers"),
// disk image caching, and 429 Retry-After backoff windows.
type ResilienceManager struct {
	mu            sync.RWMutex
	mem           map[string]map[string]*cacheEntry // domain -> key -> entry
	backoffs      map[string]time.Time              // scope -> until
	closing       bool
	maxEntries    int
	imageDiskDir  string
	maxDiskBytes  int64
	maxDiskFiles  int
	maxDiskAge    time.Duration
	diskWrites    atomic.Int64
	diskPruneBusy atomic.Bool
	pruneWg       sync.WaitGroup
}

// Close marks the manager as closing and waits for any in-flight background disk cache pruning to finish.
func (rm *ResilienceManager) Close() {
	if rm == nil {
		return
	}
	rm.mu.Lock()
	rm.closing = true
	rm.mu.Unlock()
	rm.pruneWg.Wait()
}

// Wait blocks until any in-flight background disk cache pruning finishes.
func (rm *ResilienceManager) Wait() {
	rm.Close()
}

func NewResilienceManager(cacheRoot string) *ResilienceManager {
	var imgDir string
	if strings.TrimSpace(cacheRoot) != "" {
		imgDir = filepath.Join(cacheRoot, "images")
		_ = os.MkdirAll(imgDir, 0o755)
	}
	return &ResilienceManager{
		mem: map[string]map[string]*cacheEntry{
			"metadata": {},
			"trailers": {},
		},
		backoffs:     map[string]time.Time{},
		maxEntries:   defaultMaxCacheEntriesPerDomain,
		imageDiskDir: imgDir,
		maxDiskBytes: maxDiskImageBytes,
		maxDiskFiles: maxDiskImageFiles,
		maxDiskAge:   maxDiskImageAge,
	}
}

// SetMaxEntriesPerDomain configures the upper bound of in-memory cached items per domain.
func (rm *ResilienceManager) SetMaxEntriesPerDomain(n int) {
	if n <= 0 {
		n = defaultMaxCacheEntriesPerDomain
	}
	rm.mu.Lock()
	rm.maxEntries = n
	rm.mu.Unlock()
}

func (rm *ResilienceManager) GetJSON(domain, key string, dst any) bool {
	if rm == nil {
		return false
	}
	now := time.Now()
	rm.mu.RLock()
	dom := rm.mem[domain]
	ent, ok := dom[key]
	if !ok {
		rm.mu.RUnlock()
		return false
	}
	if now.After(ent.expiresAt) {
		rm.mu.RUnlock()
		rm.mu.Lock()
		if cur, exists := rm.mem[domain][key]; exists && now.After(cur.expiresAt) {
			delete(rm.mem[domain], key)
		}
		rm.mu.Unlock()
		return false
	}
	ent.lastAccessNano.Store(now.UnixNano())
	data := ent.data
	rm.mu.RUnlock()
	return json.Unmarshal(data, dst) == nil
}

func (rm *ResilienceManager) SetJSON(domain, key string, val any, ttl time.Duration) {
	if rm == nil || ttl <= 0 {
		return
	}
	b, err := json.Marshal(val)
	if err != nil {
		return
	}
	now := time.Now()
	ent := &cacheEntry{
		data:      b,
		expiresAt: now.Add(ttl),
	}
	ent.lastAccessNano.Store(now.UnixNano())

	rm.mu.Lock()
	defer rm.mu.Unlock()

	if rm.mem[domain] == nil {
		rm.mem[domain] = map[string]*cacheEntry{}
	}
	dom := rm.mem[domain]
	dom[key] = ent

	limit := rm.maxEntries
	if limit <= 0 {
		limit = defaultMaxCacheEntriesPerDomain
	}
	if len(dom) > limit {
		// First evict expired entries.
		for k, e := range dom {
			if now.After(e.expiresAt) {
				delete(dom, k)
			}
		}
		// If still over capacity, evict the least-recently-accessed entries down to capacity.
		if len(dom) > limit {
			type kv struct {
				k string
				t int64
			}
			all := make([]kv, 0, len(dom))
			for k, e := range dom {
				all = append(all, kv{k: k, t: e.lastAccessNano.Load()})
			}
			sort.Slice(all, func(i, j int) bool { return all[i].t < all[j].t })
			toEvict := len(dom) - limit
			for i := 0; i < toEvict && i < len(all); i++ {
				delete(dom, all[i].k)
			}
		}
	}
}

// PruneExpired removes all expired in-memory cache entries, expired backoff windows,
// and enforces disk image cache retention/size/count limits.
func (rm *ResilienceManager) PruneExpired() int {
	if rm == nil {
		return 0
	}
	now := time.Now()
	removed := 0
	rm.mu.Lock()
	for _, dom := range rm.mem {
		for k, e := range dom {
			if now.After(e.expiresAt) {
				delete(dom, k)
				removed++
			}
		}
	}
	for scope, until := range rm.backoffs {
		if now.After(until) {
			delete(rm.backoffs, scope)
			removed++
		}
	}
	rm.mu.Unlock()
	removed += rm.PruneDiskImages()
	return removed
}

// PruneDiskImages enforces age, file-count, and total-byte caps on the disk image cache.
func (rm *ResilienceManager) PruneDiskImages() int {
	if rm == nil || rm.imageDiskDir == "" {
		return 0
	}
	maxBytes := rm.maxDiskBytes
	if maxBytes <= 0 {
		maxBytes = maxDiskImageBytes
	}
	maxFiles := rm.maxDiskFiles
	if maxFiles <= 0 {
		maxFiles = maxDiskImageFiles
	}
	maxAge := rm.maxDiskAge
	if maxAge <= 0 {
		maxAge = maxDiskImageAge
	}

	type diskFile struct {
		path    string
		size    int64
		modTime time.Time
	}
	now := time.Now()
	var kept []diskFile
	var totalBytes int64
	removed := 0

	_ = filepath.WalkDir(rm.imageDiskDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		fi, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}
		// Clean up orphaned temporary files older than 10 minutes.
		if strings.HasSuffix(d.Name(), ".tmp") {
			if now.Sub(fi.ModTime()) > 10*time.Minute {
				_ = os.Remove(path)
			}
			return nil
		}
		if now.Sub(fi.ModTime()) > maxAge {
			if os.Remove(path) == nil {
				removed++
			}
			return nil
		}
		kept = append(kept, diskFile{path: path, size: fi.Size(), modTime: fi.ModTime()})
		totalBytes += fi.Size()
		return nil
	})

	if len(kept) <= maxFiles && totalBytes <= maxBytes {
		return removed
	}

	sort.Slice(kept, func(i, j int) bool { return kept[i].modTime.Before(kept[j].modTime) })
	remainingCount := len(kept)
	for _, f := range kept {
		if remainingCount <= maxFiles && totalBytes <= maxBytes {
			break
		}
		if os.Remove(f.path) == nil {
			removed++
			remainingCount--
			totalBytes -= f.size
		}
	}
	return removed
}

func (rm *ResilienceManager) ImageDiskPath(key string) string {
	sum := sha256.Sum256([]byte(key))
	h := hex.EncodeToString(sum[:])
	return filepath.Join(rm.imageDiskDir, h[:2], h+".bin")
}

func (rm *ResilienceManager) GetImageDisk(key string) ([]byte, bool) {
	if rm == nil || rm.imageDiskDir == "" {
		return nil, false
	}
	p := rm.ImageDiskPath(key)
	b, err := os.ReadFile(p)
	if err != nil || len(b) == 0 {
		return nil, false
	}
	if fi, statErr := os.Stat(p); statErr == nil && time.Since(fi.ModTime()) > time.Hour {
		now := time.Now()
		_ = os.Chtimes(p, now, now)
	}
	return b, true
}

func (rm *ResilienceManager) SetImageDisk(key string, data []byte) {
	if rm == nil || rm.imageDiskDir == "" || len(data) == 0 {
		return
	}
	p := rm.ImageDiskPath(key)
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".img-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	_ = os.Chmod(tmpName, 0o644)
	if err := os.Rename(tmpName, p); err != nil {
		_ = os.Remove(tmpName)
		return
	}

	if rm.diskWrites.Add(1)%64 == 0 {
		if rm.diskPruneBusy.CompareAndSwap(false, true) {
			rm.mu.RLock()
			canSpawn := !rm.closing
			if canSpawn {
				rm.pruneWg.Add(1)
			}
			rm.mu.RUnlock()
			if canSpawn {
				go func() {
					defer rm.pruneWg.Done()
					defer rm.diskPruneBusy.Store(false)
					rm.PruneDiskImages()
				}()
			} else {
				rm.diskPruneBusy.Store(false)
			}
		}
	}
}

// CheckBackoff returns remaining wait time if scope is currently rate-limited (429).
func (rm *ResilienceManager) CheckBackoff(scope string) (time.Duration, bool) {
	if rm == nil {
		return 0, false
	}
	rm.mu.RLock()
	until, ok := rm.backoffs[scope]
	rm.mu.RUnlock()
	if !ok {
		return 0, false
	}
	rem := time.Until(until)
	if rem <= 0 {
		rm.mu.Lock()
		delete(rm.backoffs, scope)
		rm.mu.Unlock()
		return 0, false
	}
	return rem, true
}

// RecordRetryAfter parses HTTP Retry-After (seconds) and installs a backoff window.
func (rm *ResilienceManager) RecordRetryAfter(scope, retryAfterHeader string, defaultSec int) {
	if rm == nil {
		return
	}
	sec := defaultSec
	if v := strings.TrimSpace(retryAfterHeader); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 3600 {
			sec = n
		}
	}
	if sec <= 0 {
		sec = 15
	}
	until := time.Now().Add(time.Duration(sec) * time.Second)
	rm.mu.Lock()
	if prev, ok := rm.backoffs[scope]; !ok || until.After(prev) {
		rm.backoffs[scope] = until
	}
	rm.mu.Unlock()
}

func (rm *ResilienceManager) ClearDomain(domain string) int64 {
	if rm == nil {
		return 0
	}
	var count int64
	if (domain == "all" || domain == "images") && rm.imageDiskDir != "" {
		_ = filepath.WalkDir(rm.imageDiskDir, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if os.Remove(path) == nil {
					count++
				}
			}
			return nil
		})
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if domain == "all" {
		for k, m := range rm.mem {
			count += int64(len(m))
			rm.mem[k] = map[string]*cacheEntry{}
		}
		rm.backoffs = map[string]time.Time{}
		return count
	}
	if m, ok := rm.mem[domain]; ok {
		count += int64(len(m))
		rm.mem[domain] = map[string]*cacheEntry{}
	}
	delete(rm.backoffs, domain)
	return count
}

func (rm *ResilienceManager) Stats(translationEntries int64) []CacheDomainStats {
	rm.mu.RLock()
	defer rm.mu.RUnlock()

	now := time.Now()
	memStats := func(dom string) CacheDomainStats {
		st := CacheDomainStats{Domain: dom}
		for _, e := range rm.mem[dom] {
			if now.Before(e.expiresAt) {
				st.Entries++
				st.Bytes += int64(len(e.data))
			}
		}
		if u, ok := rm.backoffs[dom]; ok && u.After(now) {
			st.BackoffTo = u
		}
		return st
	}

	var imgCount, imgBytes int64
	if rm.imageDiskDir != "" {
		_ = filepath.WalkDir(rm.imageDiskDir, func(_ string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				imgCount++
				if fi, e := d.Info(); e == nil {
					imgBytes += fi.Size()
				}
			}
			return nil
		})
	}

	trSt := CacheDomainStats{Domain: "translations", Entries: translationEntries}
	if u, ok := rm.backoffs["translations"]; ok && u.After(now) {
		trSt.BackoffTo = u
	}

	return []CacheDomainStats{
		memStats("metadata"),
		{Domain: "images", Entries: imgCount, Bytes: imgBytes},
		memStats("trailers"),
		trSt,
	}
}

// ---------- MetaTube Client ----------

type apiEnvelope[T any] struct {
	Data  T `json:"data"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type MetaTubeClient struct {
	mu              sync.RWMutex
	baseURL         string
	token           string
	proxyURL        string
	httpClient      *http.Client
	translateClient *http.Client
	store           *Store
	resilience      *ResilienceManager
	sf              singleflight.Group
	stopCtx         context.Context
	stopCancel      context.CancelFunc

	circuitMu        sync.RWMutex
	circuitOpenUntil time.Time
}

func NewMetaTubeClient(baseURL, token, proxyURL string, store *Store, rm *ResilienceManager) *MetaTubeClient {
	stopCtx, stopCancel := context.WithCancel(context.Background())
	c := &MetaTubeClient{
		store:      store,
		resilience: rm,
		stopCtx:    stopCtx,
		stopCancel: stopCancel,
	}
	c.Reconfigure(baseURL, token, proxyURL)
	return c
}

// Close cancels in-flight singleflight upstream calls and closes idle connections.
func (c *MetaTubeClient) Close() {
	if c == nil {
		return
	}
	if c.stopCancel != nil {
		c.stopCancel()
	}
	c.CloseIdleConnections()
}

func (c *MetaTubeClient) Reconfigure(baseURL, token, proxyURL string) {
	nextProxy := strings.TrimSpace(proxyURL)
	var oldHTTP, oldTr *http.Client
	c.mu.Lock()
	c.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	c.token = strings.TrimSpace(token)
	if c.httpClient == nil || c.proxyURL != nextProxy {
		oldHTTP = c.httpClient
		oldTr = c.translateClient
		c.proxyURL = nextProxy
		baseTr := NewHTTPTransport(c.proxyURL)
		// Let per-request context timeouts (15s-45s) govern scrape/metadata header wait cleanly
		// instead of prematurely aborting slow multi-provider scrapes at 20s.
		baseTr.ResponseHeaderTimeout = 0
		trClone := baseTr.Clone()
		trClone.ResponseHeaderTimeout = 0
		c.httpClient = &http.Client{Transport: baseTr}
		c.translateClient = &http.Client{Transport: trClone}
	}
	c.mu.Unlock()
	c.resetCircuit()
	if oldHTTP != nil {
		oldHTTP.CloseIdleConnections()
	}
	if oldTr != nil {
		oldTr.CloseIdleConnections()
	}
}

// CloseIdleConnections releases idle HTTP keep-alive connections held by this client.
func (c *MetaTubeClient) CloseIdleConnections() {
	c.mu.RLock()
	hc := c.httpClient
	tc := c.translateClient
	c.mu.RUnlock()
	if hc != nil {
		hc.CloseIdleConnections()
	}
	if tc != nil {
		tc.CloseIdleConnections()
	}
}

// IsCircuitOpen reports whether the upstream MetaTube reachability circuit breaker
// is currently in its 60-second cooldown window after a dial/refused/timeout failure.
func (c *MetaTubeClient) IsCircuitOpen() bool {
	if c == nil {
		return false
	}
	c.circuitMu.RLock()
	until := c.circuitOpenUntil
	c.circuitMu.RUnlock()
	return !until.IsZero() && time.Now().Before(until)
}

func (c *MetaTubeClient) openCircuit() {
	c.circuitMu.Lock()
	c.circuitOpenUntil = time.Now().Add(circuitBreakerCooldown)
	c.circuitMu.Unlock()
}

func (c *MetaTubeClient) resetCircuit() {
	c.circuitMu.Lock()
	c.circuitOpenUntil = time.Time{}
	c.circuitMu.Unlock()
}

func (c *MetaTubeClient) doSingleflight(ctx context.Context, key string, fn func(context.Context) (any, error)) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	baseCtx := c.stopCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ch := c.sf.DoChan(key, func() (any, error) {
		return fn(baseCtx)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		return res.Val, res.Err
	}
}

func sanitizeClientError(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) && ue.URL != "" {
		if pu, pErr := url.Parse(ue.URL); pErr == nil && pu.RawQuery != "" {
			pu.RawQuery = ""
			return &url.Error{Op: ue.Op, URL: pu.String(), Err: ue.Err}
		}
	}
	return err
}

func isDialReachabilityError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		var opErr *net.OpError
		if errors.As(err, &opErr) && opErr.Op == "dial" {
			return true
		}
		return false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "connection refused") ||
		strings.Contains(low, "no such host") ||
		strings.Contains(low, "network is unreachable")
}

func (c *MetaTubeClient) BaseURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.baseURL
}

func (c *MetaTubeClient) Token() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.token
}

func (c *MetaTubeClient) Resilience() *ResilienceManager { return c.resilience }

func (c *MetaTubeClient) doRequest(ctx context.Context, scope, method, pathAndQuery string, timeout time.Duration) (*http.Response, context.CancelFunc, error) {
	if scope != "system" && c.IsCircuitOpen() {
		return nil, func() {}, errors.New("metatube upstream unreachable (circuit breaker open)")
	}
	if rem, limited := c.resilience.CheckBackoff(scope); limited {
		return nil, func() {}, fmt.Errorf("rate limited on %s, retry after %s", scope, rem.Round(time.Second))
	}

	c.mu.RLock()
	base := c.baseURL
	tok := c.token
	hc := c.httpClient
	if scope == "translations" && c.translateClient != nil {
		hc = c.translateClient
	}
	c.mu.RUnlock()

	if base == "" {
		return nil, func() {}, errors.New("metatube server URL is not configured")
	}

	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)

	req, err := http.NewRequestWithContext(reqCtx, method, base+pathAndQuery, nil)
	if err != nil {
		cancel()
		return nil, func() {}, err
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	req.Header.Set("Accept", "application/json, */*")

	resp, err := hc.Do(req)
	if err != nil {
		cancel()
		// Open global MetaTube reachability circuit breaker ONLY on genuine dial/refused/DNS failures
		// (never on external translation API timeouts or caller ctx cancel/deadline).
		if scope != "translations" && !errors.Is(ctx.Err(), context.Canceled) && !errors.Is(ctx.Err(), context.DeadlineExceeded) && isDialReachabilityError(err) {
			c.openCircuit()
		}
		return nil, func() {}, sanitizeClientError(err)
	}
	c.resetCircuit()
	if resp.StatusCode == http.StatusTooManyRequests {
		c.resilience.RecordRetryAfter(scope, resp.Header.Get("Retry-After"), 20)
	}
	return resp, cancel, nil
}

// Health probes GET / and reports upstream app version & round-trip latency.
func (c *MetaTubeClient) Health(ctx context.Context) (*AppInfo, error) {
	start := time.Now()
	resp, cancel, err := c.doRequest(ctx, "system", http.MethodGet, "/", 8*time.Second)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("metatube health HTTP %d", resp.StatusCode)
	}
	var env apiEnvelope[AppInfo]
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, err
	}
	env.Data.LatencyMs = time.Since(start).Milliseconds()
	return &env.Data, nil
}

// Providers fetches and caches the registered movie and actor providers.
func (c *MetaTubeClient) Providers(ctx context.Context) (*ProvidersData, error) {
	var cached ProvidersData
	if c.resilience.GetJSON("metadata", "providers", &cached) {
		return &cached, nil
	}
	v, err := c.doSingleflight(ctx, "providers", func(bgCtx context.Context) (any, error) {
		resp, cancel, err := c.doRequest(bgCtx, "metadata", http.MethodGet, "/v1/providers", 15*time.Second)
		if err != nil {
			return nil, err
		}
		defer cancel()
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("providers HTTP %d", resp.StatusCode)
		}
		var env apiEnvelope[ProvidersData]
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
			return nil, err
		}
		c.resilience.SetJSON("metadata", "providers", env.Data, 30*time.Minute)
		return &env.Data, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*ProvidersData), nil
}

// SearchMovies calls GET /v1/movies/search.
func (c *MetaTubeClient) SearchMovies(ctx context.Context, q, provider string, fallback bool) ([]MovieSearchResult, error) {
	params := url.Values{}
	params.Set("q", q)
	if strings.TrimSpace(provider) != "" {
		params.Set("provider", strings.TrimSpace(provider))
	}
	params.Set("fallback", strconv.FormatBool(fallback))
	cacheKey := "msearch:" + params.Encode()

	var cached []MovieSearchResult
	if c.resilience.GetJSON("metadata", cacheKey, &cached) {
		return cached, nil
	}

	v, err := c.doSingleflight(ctx, cacheKey, func(bgCtx context.Context) (any, error) {
		resp, cancel, err := c.doRequest(bgCtx, "metadata", http.MethodGet, "/v1/movies/search?"+params.Encode(), 40*time.Second)
		if err != nil {
			return nil, err
		}
		defer cancel()
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return []MovieSearchResult{}, nil
		}
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return nil, fmt.Errorf("search HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var env apiEnvelope[[]MovieSearchResult]
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
			return nil, err
		}
		if len(env.Data) > 0 {
			c.resilience.SetJSON("metadata", cacheKey, env.Data, 20*time.Minute)
		}
		return env.Data, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]MovieSearchResult), nil
}

// SearchMovieWithFallback handles direct URL overrides, multi-variant fallback codes,
// optional comma-separated provider filters, and strict number consistency validation.
func (c *MetaTubeClient) SearchMovieWithFallback(ctx context.Context, parsed ParseResult, manualNumber, overrideURL, providerFilter string) ([]MovieSearchResult, error) {
	return c.SearchMovieWithFallbackFiltered(ctx, parsed, manualNumber, overrideURL, providerFilter, nil)
}

// SearchMovieWithFallbackFiltered behaves like SearchMovieWithFallback but also
// filters out disabled providers before returning on a fallback variant so later
// code variants can still match enabled providers.
func (c *MetaTubeClient) SearchMovieWithFallbackFiltered(ctx context.Context, parsed ParseResult, manualNumber, overrideURL, providerFilter string, disabled []string) ([]MovieSearchResult, error) {
	allowedOrder := parseProviderFilter(providerFilter)
	singleProvider := ""
	if len(allowedOrder) == 1 {
		singleProvider = allowedOrder[0]
	}

	disabledSet := make(map[string]bool, len(disabled))
	for _, p := range disabled {
		if lp := strings.ToLower(strings.TrimSpace(p)); lp != "" {
			disabledSet[lp] = true
		}
	}

	excludeDisabled := func(in []MovieSearchResult) []MovieSearchResult {
		if len(disabledSet) == 0 {
			return in
		}
		out := make([]MovieSearchResult, 0, len(in))
		for _, r := range in {
			if !disabledSet[strings.ToLower(strings.TrimSpace(r.Provider))] {
				out = append(out, r)
			}
		}
		return out
	}

	if strings.TrimSpace(overrideURL) != "" {
		results, err := c.SearchMovies(ctx, strings.TrimSpace(overrideURL), singleProvider, true)
		if err != nil {
			return nil, err
		}
		return excludeDisabled(filterAndSortResults(results, allowedOrder)), nil
	}

	var candidates []string
	if strings.TrimSpace(manualNumber) != "" {
		candidates = BuildFallbackCodes(strings.TrimSpace(manualNumber), "")
	} else {
		candidates = parsed.FallbackCodes
		if len(candidates) == 0 && parsed.Number != "" {
			candidates = []string{parsed.Number}
		}
	}
	if len(candidates) == 0 {
		return nil, errors.New("unable to determine movie number; specify manual number or detail URL")
	}

	var lastErr error
	var editionFallback []MovieSearchResult
	for _, code := range candidates {
		results, err := c.SearchMovies(ctx, code, singleProvider, true)
		if err != nil {
			lastErr = err
			continue
		}
		filtered := excludeDisabled(filterAndSortResults(results, allowedOrder))
		var matched []MovieSearchResult
		for _, r := range filtered {
			if NumbersMatch(code, r.Number) {
				matched = append(matched, r)
			} else if len(editionFallback) == 0 && NumbersMatchEditionPrefix(code, r.Number) {
				// Tier-2 fallback for FANZA/DMM Blu-ray/DVD edition prefixes (e.g. IAN-045 -> PRIAN-045)
				// when no strict Tier-1 match exists anywhere.
				prov := strings.ToUpper(strings.TrimSpace(r.Provider))
				if prov == "FANZA" || prov == "DMM" || prov == "MGS" {
					editionFallback = append(editionFallback, r)
				}
			}
		}
		if len(matched) > 0 {
			return matched, nil
		}
	}
	if len(editionFallback) > 0 {
		return editionFallback, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("no matching movie found for candidates %v", candidates)
}

// GetMovieInfo calls GET /v1/movies/{provider}/{id}.
func (c *MetaTubeClient) GetMovieInfo(ctx context.Context, provider, id string, lazy bool) (*MovieInfo, error) {
	path := fmt.Sprintf("/v1/movies/%s/%s?lazy=%t", url.PathEscape(provider), url.PathEscape(id), lazy)
	cacheKey := "minfo:" + strings.ToLower(provider) + ":" + id
	if lazy {
		var cached MovieInfo
		if c.resilience.GetJSON("metadata", cacheKey, &cached) {
			return &cached, nil
		}
	}
	v, err := c.doSingleflight(ctx, cacheKey+":"+strconv.FormatBool(lazy), func(bgCtx context.Context) (any, error) {
		resp, cancel, err := c.doRequest(bgCtx, "metadata", http.MethodGet, path, 40*time.Second)
		if err != nil {
			return nil, err
		}
		defer cancel()
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return nil, fmt.Errorf("movie info %s:%s HTTP %d: %s", provider, id, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var env apiEnvelope[MovieInfo]
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
			return nil, err
		}
		c.resilience.SetJSON("metadata", cacheKey, env.Data, 6*time.Hour)
		return &env.Data, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*MovieInfo), nil
}

// SearchActors calls GET /v1/actors/search.
func (c *MetaTubeClient) SearchActors(ctx context.Context, name string) ([]ActorSearchResult, error) {
	params := url.Values{}
	params.Set("q", name)
	params.Set("fallback", "true")
	cacheKey := "asearch:" + name
	var cached []ActorSearchResult
	if c.resilience.GetJSON("metadata", cacheKey, &cached) {
		return cached, nil
	}
	resp, cancel, err := c.doRequest(ctx, "metadata", http.MethodGet, "/v1/actors/search?"+params.Encode(), 30*time.Second)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return []ActorSearchResult{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("actor search HTTP %d", resp.StatusCode)
	}
	var env apiEnvelope[[]ActorSearchResult]
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, err
	}
	if len(env.Data) > 0 {
		c.resilience.SetJSON("metadata", cacheKey, env.Data, 24*time.Hour)
	}
	return env.Data, nil
}

// GetActorInfo calls GET /v1/actors/{provider}/{id}.
func (c *MetaTubeClient) GetActorInfo(ctx context.Context, provider, id string, lazy bool) (*ActorInfo, error) {
	path := fmt.Sprintf("/v1/actors/%s/%s?lazy=%t", url.PathEscape(provider), url.PathEscape(id), lazy)
	resp, cancel, err := c.doRequest(ctx, "metadata", http.MethodGet, path, 30*time.Second)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("actor info HTTP %d", resp.StatusCode)
	}
	var env apiEnvelope[ActorInfo]
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, err
	}
	return &env.Data, nil
}

// Translate translates text using SQLite translation_cache + singleflight dedup +
// primary/fallback engines, stripping LLM <think>...</think> blocks.
func (c *MetaTubeClient) Translate(ctx context.Context, text, from, to string, rt *RuntimeSettings, forceRefresh bool) (string, string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", "", nil
	}
	if from == "" {
		from = "auto"
	}
	if rt == nil {
		rt = DefaultRuntimeSettings(nil)
	}
	if to == "" {
		to = rt.TranslateTargetLang
		if to == "" {
			to = "zh-CN"
		}
	}

	var engines []string
	if e := strings.TrimSpace(rt.TranslatePrimaryEngine); e != "" {
		engines = append(engines, e)
	}
	if e := strings.TrimSpace(rt.TranslateFallbackEngine); e != "" && !strings.EqualFold(e, rt.TranslatePrimaryEngine) {
		engines = append(engines, e)
	}
	if len(engines) == 0 {
		engines = []string{"googlefree"}
	}

	var lastErr error
	for _, engine := range engines {
		cacheKey := TranslationCacheKey(engine, from, to, text)
		if !forceRefresh && c.store != nil {
			if cached, ok := c.store.GetTranslationCache(cacheKey); ok {
				return cached, engine + " (cache)", nil
			}
		}

		v, err := c.doSingleflight(ctx, "tr:"+cacheKey, func(bgCtx context.Context) (any, error) {
			return c.callTranslateAPI(bgCtx, engine, text, from, to, rt)
		})
		if err != nil {
			lastErr = err
			continue
		}
		translated := stripThinkingTags(strings.TrimSpace(v.(string)))
		if translated == "" {
			lastErr = fmt.Errorf("translate engine %s returned empty result", engine)
			continue
		}
		if c.store != nil {
			_ = c.store.SetTranslationCache(cacheKey, engine, from, to, text, translated)
		}
		return translated, engine, nil
	}
	return "", "", lastErr
}

func (c *MetaTubeClient) callTranslateAPI(ctx context.Context, engine, text, from, to string, rt *RuntimeSettings) (string, error) {
	q := url.Values{}
	q.Set("q", text)
	q.Set("from", from)
	q.Set("to", to)
	q.Set("engine", engine)

	switch strings.ToLower(engine) {
	case "openai":
		if rt.TranslateOpenAIKey != "" {
			q.Set("openai-api-key", rt.TranslateOpenAIKey)
		}
		if rt.TranslateOpenAIURL != "" {
			q.Set("openai-api-url", rt.TranslateOpenAIURL)
		}
		if rt.TranslateOpenAIModel != "" {
			q.Set("openai-model", rt.TranslateOpenAIModel)
		}
		if rt.TranslateOpenAIPrompt != "" {
			q.Set("openai-prompt", rt.TranslateOpenAIPrompt)
		}
	case "deepl":
		if rt.TranslateDeepLKey != "" {
			q.Set("deepl-api-key", rt.TranslateDeepLKey)
		}
		if rt.TranslateDeepLURL != "" {
			q.Set("deepl-api-url", rt.TranslateDeepLURL)
		}
	case "google":
		if rt.TranslateGoogleKey != "" {
			q.Set("google-api-key", rt.TranslateGoogleKey)
		}
	case "baidu":
		if rt.TranslateBaiduAppID != "" {
			q.Set("baidu-app-id", rt.TranslateBaiduAppID)
		}
		if rt.TranslateBaiduAppKey != "" {
			q.Set("baidu-app-key", rt.TranslateBaiduAppKey)
		}
	}

	timeout := clampTranslateTimeout(rt.TranslateTimeoutSec)

	resp, cancel, err := c.doRequest(ctx, "translations", http.MethodGet, "/v1/translate?"+q.Encode(), timeout)
	if err != nil {
		return "", err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("translate %s HTTP %d: %s", engine, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var env apiEnvelope[TranslateResult]
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return "", err
	}
	return env.Data.TranslatedText, nil
}

type proxiedImageResult struct {
	statusCode   int
	data         []byte
	contentType  string
	cacheControl string
	width        string
	height       string
}

// ProxyHandler exposes /v1/* proxy with disk caching, singleflight dedup, 8MB cap,
// and magic-byte validation for /v1/images/* (X-MTT-Cache: HIT/MISS).
func (c *MetaTubeClient) ProxyHandler(stripPrefix string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")

		relPath := strings.TrimPrefix(r.URL.Path, stripPrefix)
		if !strings.HasPrefix(relPath, "/") {
			relPath = "/" + relPath
		}
		if !strings.HasPrefix(relPath, "/v1/") && relPath != "/" && relPath != "/healthz" {
			http.Error(w, "forbidden proxy path", http.StatusForbidden)
			return
		}
		rawQuery := r.URL.RawQuery
		if rawQuery != "" {
			q := r.URL.Query()
			q.Del("sig")
			q.Del("exp")
			rawQuery = q.Encode()
		}
		pathAndQuery := relPath
		if rawQuery != "" {
			pathAndQuery += "?" + rawQuery
		}

		isImage := strings.HasPrefix(relPath, "/v1/images/")
		if isImage && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			if cached, ok := c.resilience.GetImageDisk(pathAndQuery); ok && detectImageMagic(cached) != "" {
				w.Header().Set("Content-Type", detectImageContentType(cached))
				w.Header().Set("Content-Length", strconv.Itoa(len(cached)))
				w.Header().Set("X-MTT-Cache", "HIT")
				w.Header().Set("Cache-Control", "public, max-age=86400")
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					_, _ = w.Write(cached)
				}
				return
			}

			val, err := c.doSingleflight(r.Context(), "img:"+pathAndQuery, func(bgCtx context.Context) (any, error) {
				resp, cancel, err := c.doRequest(bgCtx, "proxy", http.MethodGet, pathAndQuery, 45*time.Second)
				if err != nil {
					return nil, err
				}
				defer cancel()
				defer resp.Body.Close()

				if resp.StatusCode != http.StatusOK {
					_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
					return &proxiedImageResult{statusCode: resp.StatusCode}, nil
				}

				data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxProxyImageBytes+1))
				if readErr != nil {
					return nil, readErr
				}
				if len(data) > maxProxyImageBytes {
					return nil, fmt.Errorf("upstream image exceeds %d byte limit", maxProxyImageBytes)
				}
				if detectImageMagic(data) == "" {
					return nil, errors.New("upstream payload is not a supported image format (JPEG/PNG/WebP/GIF)")
				}
				c.resilience.SetImageDisk(pathAndQuery, data)
				return &proxiedImageResult{
					statusCode:   http.StatusOK,
					data:         data,
					contentType:  detectImageContentType(data),
					cacheControl: resp.Header.Get("Cache-Control"),
					width:        resp.Header.Get("X-MetaTube-Image-Width"),
					height:       resp.Header.Get("X-MetaTube-Image-Height"),
				}, nil
			})
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			res := val.(*proxiedImageResult)
			if res.statusCode != http.StatusOK {
				http.Error(w, fmt.Sprintf("upstream image HTTP %d", res.statusCode), res.statusCode)
				return
			}
			w.Header().Set("Content-Type", res.contentType)
			w.Header().Set("Content-Length", strconv.Itoa(len(res.data)))
			if res.cacheControl != "" {
				w.Header().Set("Cache-Control", res.cacheControl)
			}
			if res.width != "" {
				w.Header().Set("X-MetaTube-Image-Width", res.width)
			}
			if res.height != "" {
				w.Header().Set("X-MetaTube-Image-Height", res.height)
			}
			w.Header().Set("X-MTT-Cache", "MISS")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(res.data)
			}
			return
		}

		resp, cancel, err := c.doRequest(r.Context(), "proxy", http.MethodGet, pathAndQuery, 45*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer cancel()
		defer resp.Body.Close()

		for _, h := range []string{"Content-Type", "Cache-Control", "X-MetaTube-Image-Width", "X-MetaTube-Image-Height"} {
			if v := resp.Header.Get(h); v != "" {
				w.Header().Set(h, v)
			}
		}
		w.Header().Set("X-MTT-Cache", "MISS")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 16*1024*1024))
	}
}

// FetchImageBytes fetches a validated raster image (primary/backdrop/thumb) from upstream MetaTube,
// utilizing the bounded disk image cache and rejecting non-image/SVG payloads.
func (c *MetaTubeClient) FetchImageBytes(ctx context.Context, kind, provider, id string, query url.Values) ([]byte, string, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	switch kind {
	case "primary", "backdrop", "thumb":
	default:
		return nil, "", fmt.Errorf("invalid image kind: %q", kind)
	}
	provider = strings.TrimSpace(provider)
	id = strings.TrimSpace(id)
	if provider == "" || id == "" {
		return nil, "", fmt.Errorf("provider and id are required")
	}
	pathAndQuery := fmt.Sprintf("/v1/images/%s/%s/%s", kind, url.PathEscape(provider), url.PathEscape(id))
	if len(query) > 0 {
		pathAndQuery += "?" + query.Encode()
	}
	if c.resilience != nil {
		if raw, ok := c.resilience.GetImageDisk(pathAndQuery); ok && len(raw) > 0 {
			return raw, detectImageContentType(raw), nil
		}
	}
	resp, cancel, err := c.doRequest(ctx, "images", http.MethodGet, pathAndQuery, 20*time.Second)
	if err != nil {
		return nil, "", err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("metatube image HTTP %d", resp.StatusCode)
	}
	const maxBytes = 12 * 1024 * 1024
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(raw) == 0 || len(raw) > maxBytes {
		return nil, "", fmt.Errorf("metatube image size invalid: %d", len(raw))
	}
	if _, err := InspectImage(raw, 1, 1); err != nil {
		return nil, "", err
	}
	if c.resilience != nil {
		c.resilience.SetImageDisk(pathAndQuery, raw)
	}
	return raw, detectImageContentType(raw), nil
}

func stripThinkingTags(s string) string {
	for {
		lower := strings.ToLower(s)
		start := strings.Index(lower, "<think>")
		end := strings.Index(lower, "</think>")
		if start >= 0 && end > start {
			s = strings.TrimSpace(s[:start] + s[end+len("</think>"):])
			continue
		}
		break
	}
	return strings.TrimSpace(s)
}

func parseProviderFilter(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, strings.ToLower(t))
		}
	}
	return out
}

func filterAndSortResults(results []MovieSearchResult, allowedOrder []string) []MovieSearchResult {
	if len(allowedOrder) == 0 {
		return results
	}
	rank := make(map[string]int, len(allowedOrder))
	for i, p := range allowedOrder {
		rank[p] = i
	}
	var filtered []MovieSearchResult
	for _, r := range results {
		if _, ok := rank[strings.ToLower(r.Provider)]; ok {
			filtered = append(filtered, r)
		}
	}
	for i := 1; i < len(filtered); i++ {
		for j := i; j > 0 && rank[strings.ToLower(filtered[j].Provider)] < rank[strings.ToLower(filtered[j-1].Provider)]; j-- {
			filtered[j], filtered[j-1] = filtered[j-1], filtered[j]
		}
	}
	return filtered
}

// ---------- In-Memory Mock MetaTube Server ----------

// MockMetaTubeServer implements a high-fidelity in-memory MetaTube OpenAPI 3.1.1 server
// for automated tests and DevMockMetaTube offline development.
type MockMetaTubeServer struct {
	Server            *httptest.Server
	Token             string
	mu                sync.Mutex
	TranslateCnt      int
	Fail429Once       bool
	EmitThinkTagsOnce bool
	movies            map[string]MovieInfo
	jpegBackdrop      []byte
	jpegPoster        []byte
	jpegStill         []byte
	mp4Bytes          []byte
}

func NewMockMetaTubeServer(token string) *MockMetaTubeServer {
	ms := &MockMetaTubeServer{
		Token:        token,
		movies:       map[string]MovieInfo{},
		jpegBackdrop: makeSampleJPEG(800, 538, color.RGBA{R: 40, G: 90, B: 170, A: 255}),
		jpegPoster:   makeSampleJPEG(540, 810, color.RGBA{R: 180, G: 70, B: 110, A: 255}),
		jpegStill:    makeSampleJPEG(960, 540, color.RGBA{R: 60, G: 140, B: 110, A: 255}),
		mp4Bytes:     append([]byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}, bytes.Repeat([]byte("MTT_DEMO_MP4_DATA_"), 2048)...),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", ms.handleRoot)
	mux.HandleFunc("/healthz", ms.handleHealthz)
	mux.HandleFunc("/v1/providers", ms.handleProviders)
	mux.HandleFunc("/v1/movies/search", ms.auth(ms.handleMovieSearch))
	mux.HandleFunc("/v1/movies/", ms.auth(ms.handleMovieInfo))
	mux.HandleFunc("/v1/actors/search", ms.auth(ms.handleActorSearch))
	mux.HandleFunc("/v1/actors/", ms.auth(ms.handleActorInfo))
	mux.HandleFunc("/v1/images/", ms.handleImage)
	mux.HandleFunc("/v1/translate", ms.handleTranslate)
	mux.HandleFunc("/media/still/", ms.handleStill)
	mux.HandleFunc("/media/trailer/", ms.handleTrailerFile)
	mux.HandleFunc("/media/hls/", ms.handleHLS)

	ms.Server = httptest.NewServer(mux)
	ms.seedDefaultMovies()
	return ms
}

func (ms *MockMetaTubeServer) Close() {
	if ms.Server != nil {
		ms.Server.Close()
	}
}

func (ms *MockMetaTubeServer) URL() string { return ms.Server.URL }

func (ms *MockMetaTubeServer) TranslateCount() int {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return ms.TranslateCnt
}

func (ms *MockMetaTubeServer) SetFail429Once(v bool) {
	ms.mu.Lock()
	ms.Fail429Once = v
	ms.mu.Unlock()
}

func (ms *MockMetaTubeServer) SetEmitThinkTagsOnce(v bool) {
	ms.mu.Lock()
	ms.EmitThinkTagsOnce = v
	ms.mu.Unlock()
}

func (ms *MockMetaTubeServer) seedDefaultMovies() {
	base := ms.Server.URL
	ms.movies["FANZA:ssis00001"] = MovieInfo{
		ID:              "ssis00001",
		Number:          "SSIS-001",
		Title:           "SSIS-001 「禁欲の果て」・3日間の記録 葵つかさ",
		Summary:         "<p>彼女不在の3日間を描く話題作。</p>",
		Provider:        "FANZA",
		Homepage:        "https://www.dmm.co.jp/digital/videoa/-/detail/=/cid=ssis00001/",
		Director:        "----",
		Actors:          []string{"葵つかさ（28歳）", "乙白さやか"},
		ThumbURL:        base + "/media/still/cover-ssis001.jpg",
		CoverURL:        base + "/media/still/cover-ssis001.jpg",
		BigCoverURL:     base + "/media/still/big-ssis001.jpg",
		PreviewVideoURL: base + "/media/trailer/ssis00001_hhb.mp4",
		PreviewImages: []string{
			base + "/media/still/ssis001-1.jpg",
			base + "/media/still/ssis001-2.jpg",
			base + "/media/still/ssis001-3.jpg",
		},
		Maker:       "S1 NO.1 STYLE",
		Label:       "S1 NO.1 STYLE",
		Series:      "禁欲シリーズ",
		Genres:      []string{"ハイビジョン", "単体作品", "ドラマ"},
		Score:       4.6,
		Runtime:     120,
		ReleaseDate: "2021-02-19T00:00:00Z",
	}
	ms.movies["MGS:200gana-2348"] = MovieInfo{
		ID:                 "200gana-2348",
		Number:             "200GANA-2348",
		Title:              "ナンパTV×PRESTIGE 200GANA-2348",
		Summary:            "素人ナンパシリーズの人気回。",
		Provider:           "MGS",
		Homepage:           "https://www.mgstage.com/product/product_detail/200GANA-2348/",
		Director:           "名無しの監督",
		Actors:             []string{"さやか"},
		CoverURL:           base + "/media/still/cover-gana2348.jpg",
		PreviewVideoHLSURL: base + "/media/hls/gana2348/master.m3u8",
		PreviewImages: []string{
			base + "/media/still/gana-1.jpg",
			base + "/media/still/gana-2.jpg",
		},
		Maker:       "ナンパTV",
		Series:      "GANA",
		Genres:      []string{"素人", "ドキュメンタリー"},
		Score:       4.3,
		Runtime:     65,
		ReleaseDate: "2020-09-12T00:00:00Z",
	}
	// Secondary provider for cross-source still backfill test: JavBus has 0 stills, FANZA has 3.
	ms.movies["JavBus:SSIS-001"] = MovieInfo{
		ID:          "SSIS-001",
		Number:      "SSIS-001",
		Title:       "SSIS-001 3日間",
		Provider:    "JavBus",
		Homepage:    "https://www.javbus.com/SSIS-001",
		Actors:      []string{"葵つかさ"},
		CoverURL:    base + "/media/still/cover-ssis001.jpg",
		Maker:       "S1 NO.1 STYLE",
		ReleaseDate: "2021-02-19T00:00:00Z",
	}
	ms.movies["FC2:1234567"] = MovieInfo{
		ID:          "1234567",
		Number:      "FC2-PPV-1234567",
		Title:       "FC2-PPV-1234567 限定特典映像",
		Summary:     "FC2 特典テスト",
		Provider:    "FC2",
		Homepage:    "https://adult.contents.fc2.com/article/1234567/",
		Actors:      []string{"素人A"},
		CoverURL:    base + "/media/still/cover-fc2.jpg",
		Maker:       "FC2",
		ReleaseDate: "2024-01-15T00:00:00Z",
	}
}

func (ms *MockMetaTubeServer) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ms.Token != "" {
			if r.Header.Get("Authorization") != "Bearer "+ms.Token {
				writeMockJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{"code": 401, "message": "Unauthorized"}})
				return
			}
		}
		next(w, r)
	}
}

func (ms *MockMetaTubeServer) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	writeMockJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"app": "metatube", "version": "v1.4.1-mock"}})
}

func (ms *MockMetaTubeServer) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeMockJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"status": "ok"}})
}

func (ms *MockMetaTubeServer) handleProviders(w http.ResponseWriter, _ *http.Request) {
	writeMockJSON(w, http.StatusOK, map[string]any{
		"data": ProvidersData{
			ActorProviders: map[string]string{"Gfriends": "https://github.com/gfriends/gfriends"},
			MovieProviders: map[string]string{
				"FANZA":  "https://www.dmm.co.jp",
				"MGS":    "https://www.mgstage.com",
				"JavBus": "https://www.javbus.com",
			},
		},
	})
}

func (ms *MockMetaTubeServer) handleMovieSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("q")))
	provFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("provider")))
	var out []MovieSearchResult
	for _, m := range ms.movies {
		if provFilter != "" && strings.ToLower(m.Provider) != provFilter {
			continue
		}
		if strings.Contains(strings.ToUpper(m.Number), q) ||
			strings.Contains(strings.ToUpper(m.Homepage), q) ||
			strings.ReplaceAll(strings.ToUpper(m.Number), "-", "") == strings.ReplaceAll(q, "-", "") ||
			(strings.HasPrefix(q, "GANA-") && strings.HasSuffix(strings.ToUpper(m.Number), q)) {
			out = append(out, MovieSearchResult{
				ID: m.ID, Number: m.Number, Title: m.Title, Provider: m.Provider,
				Homepage: m.Homepage, ThumbURL: m.ThumbURL, CoverURL: m.CoverURL,
				Score: m.Score, Actors: m.Actors, ReleaseDate: m.ReleaseDate,
			})
		}
	}
	if len(out) == 0 {
		writeMockJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "not found"}})
		return
	}
	writeMockJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (ms *MockMetaTubeServer) handleMovieInfo(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/v1/movies/")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	for k, m := range ms.movies {
		if strings.EqualFold(k, parts[0]+":"+parts[1]) {
			writeMockJSON(w, http.StatusOK, map[string]any{"data": m})
			return
		}
	}
	writeMockJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "movie not found"}})
}

func (ms *MockMetaTubeServer) handleActorSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	writeMockJSON(w, http.StatusOK, map[string]any{
		"data": []ActorSearchResult{
			{
				ID:       "actor-" + q,
				Name:     q,
				Provider: "Gfriends",
				Images:   []string{ms.Server.URL + "/media/still/actor-" + q + ".jpg"},
			},
		},
	})
}

func (ms *MockMetaTubeServer) handleActorInfo(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/v1/actors/")
	parts := strings.SplitN(trimmed, "/", 2)
	name := "Unknown"
	if len(parts) == 2 {
		name = strings.TrimPrefix(parts[1], "actor-")
	}
	writeMockJSON(w, http.StatusOK, map[string]any{
		"data": ActorInfo{
			ID:       parts[len(parts)-1],
			Name:     name,
			Provider: "Gfriends",
			Images:   []string{ms.Server.URL + "/media/still/actor-" + name + ".jpg"},
		},
	})
}

func (ms *MockMetaTubeServer) handleImage(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/v1/images/")
	parts := strings.Split(trimmed, "/")
	if len(parts) < 3 {
		http.NotFound(w, r)
		return
	}
	kind := parts[0]
	var data []byte
	var iw, ih int
	switch kind {
	case "primary":
		pos, _ := strconv.ParseFloat(r.URL.Query().Get("pos"), 64)
		shade := uint8(150)
		if pos >= 0 && pos <= 1 {
			shade = uint8(50 + pos*180)
		}
		data = makeSampleJPEG(540, 810, color.RGBA{R: shade, G: 80, B: 140, A: 255})
		iw, ih = 540, 810
	case "thumb":
		data = ms.jpegStill
		iw, ih = 960, 540
	default:
		data = ms.jpegBackdrop
		iw, ih = 800, 538
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-MetaTube-Image-Width", strconv.Itoa(iw))
	w.Header().Set("X-MetaTube-Image-Height", strconv.Itoa(ih))
	_, _ = w.Write(data)
}

func (ms *MockMetaTubeServer) handleTranslate(w http.ResponseWriter, r *http.Request) {
	ms.mu.Lock()
	ms.TranslateCnt++
	fail429 := ms.Fail429Once
	if ms.Fail429Once {
		ms.Fail429Once = false
	}
	emitThink := ms.EmitThinkTagsOnce
	if ms.EmitThinkTagsOnce {
		ms.EmitThinkTagsOnce = false
	}
	ms.mu.Unlock()

	if fail429 {
		w.Header().Set("Retry-After", "2")
		writeMockJSON(w, http.StatusTooManyRequests, map[string]any{"error": map[string]any{"code": 429, "message": "rate limited"}})
		return
	}
	q := r.URL.Query().Get("q")
	to := r.URL.Query().Get("to")
	from := r.URL.Query().Get("from")
	out := "[ZH] " + q
	if emitThink {
		out = "<think>internal reasoning</think>\n" + out
	}
	writeMockJSON(w, http.StatusOK, map[string]any{
		"data": TranslateResult{
			From:           from,
			To:             to,
			TranslatedText: out,
		},
	})
}

func (ms *MockMetaTubeServer) handleStill(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/jpeg")
	var sum int
	for i := 0; i < len(r.URL.Path); i++ {
		sum = sum*31 + int(r.URL.Path[i])
	}
	if sum < 0 {
		sum = -sum
	}
	img := makeSampleJPEG(960, 540, color.RGBA{
		R: uint8(30 + (sum*47)%200),
		G: uint8(40 + (sum*73)%190),
		B: uint8(50 + (sum*113)%180),
		A: 255,
	})
	_, _ = w.Write(img)
}

func (ms *MockMetaTubeServer) handleTrailerFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, "trailer.mp4", time.Time{}, bytes.NewReader(ms.mp4Bytes))
}

func (ms *MockMetaTubeServer) handleHLS(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, ".m3u8") {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		playlist := "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:6\n#EXTINF:6.0,\nseg0.ts\n#EXTINF:6.0,\nseg1.ts\n#EXT-X-ENDLIST\n"
		_, _ = w.Write([]byte(playlist))
		return
	}
	w.Header().Set("Content-Type", "video/mp2t")
	_, _ = w.Write(bytes.Repeat([]byte{0x47, 0x40, 0x00, 0x10}, 1024))
}

func writeMockJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func makeSampleJPEG(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y += 4 {
		for x := 0; x < w; x += 4 {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85})
	return buf.Bytes()
}
