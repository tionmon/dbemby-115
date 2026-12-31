package avscan

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
	"golang.org/x/sync/singleflight"
)

const (
	maxSearchBodyBytes     = 4 * 1024 * 1024
	maxThumbBytes          = 2 * 1024 * 1024
	maxStatsBodyBytes      = 1 * 1024 * 1024
	maxSearchCacheItems    = 128
	maxThumbCacheItems     = 64
	maxThumbCacheBytes     = 8 * 1024 * 1024
	maxSingleCacheThumbLen = 1 * 1024 * 1024
	maxPrepConcurrency     = 2
	defaultThumbSigTTL     = 24 * time.Hour
	thumbCacheTTL          = 10 * time.Minute
	dailyStatsTTL          = 60 * time.Second
	indexedStatsTTL        = 60 * time.Second
	hotStatsTTL            = 5 * time.Minute
	defaultCooldownDur     = 30 * time.Second
	maxCooldownDur         = 5 * time.Minute
	maxURLRedirects        = 5
	browserUserAgent       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var blockedIPPrefixes = []netip.Prefix{
	// IPv4 reserved / non-public ranges
	netip.MustParsePrefix("0.0.0.0/8"),       // "This" network (RFC 1122)
	netip.MustParsePrefix("100.64.0.0/10"),   // Carrier-grade NAT (RFC 6598)
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments (RFC 6890)
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1 (RFC 5737)
	netip.MustParsePrefix("198.18.0.0/15"),   // Benchmarking (RFC 2544)
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2 (RFC 5737)
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3 (RFC 5737)
	netip.MustParsePrefix("240.0.0.0/4"),     // Reserved & broadcast (RFC 1112)
	// IPv6 transition / reserved / deprecated ranges
	netip.MustParsePrefix("::/96"),          // Deprecated IPv4-compatible IPv6 (RFC 4291)
	netip.MustParsePrefix("64:ff9b::/96"),   // NAT64 well-known prefix (RFC 6052)
	netip.MustParsePrefix("64:ff9b:1::/48"), // NAT64 local-use prefix (RFC 8215)
	netip.MustParsePrefix("100::/64"),       // Discard-Only (RFC 6666)
	netip.MustParsePrefix("2001::/32"),      // Teredo tunneling (RFC 4380)
	netip.MustParsePrefix("2001:db8::/32"),  // Documentation (RFC 3849)
	netip.MustParsePrefix("2002::/16"),      // 6to4 (RFC 3056)
	netip.MustParsePrefix("fec0::/10"),      // Deprecated site-local (RFC 3879)
}

// ServiceOptions configures NewService. All integration interfaces and DB handles are optional.
type ServiceOptions struct {
	Config         Config
	MetaStore      MetaStore
	WriteDB        *sql.DB
	ReadDB         *sql.DB
	CodeNormalizer CodeNormalizer
	LibraryLookup  LibraryLookup
	MetadataLookup MetadataLookup
}

type upstreamSearchResp struct {
	Results   []upstreamWorkResult `json:"results"`
	Community json.RawMessage      `json:"community,omitempty"`
}

type upstreamWorkResult struct {
	VideoCode      string               `json:"video_code"`
	BestSimilarity float64              `json:"best_similarity"`
	Frames         []upstreamFrameMatch `json:"frames"`
}

type upstreamFrameMatch struct {
	ImageName  string  `json:"image_name"`
	Similarity float64 `json:"similarity"`
	Thumb      string  `json:"thumb"`
}

type cachedSearchEntry struct {
	upstream      upstreamSearchResp
	imageSHA256   string
	filename      string
	compressed    bool
	originalBytes int
	uploadedBytes int
	width         int
	height        int
	createdAt     time.Time
	expiresAt     time.Time
}

type cachedThumbEntry struct {
	data        []byte
	contentType string
	createdAt   time.Time
	expiresAt   time.Time
}

type cachedDailyEntry struct {
	val       DailyStats
	expiresAt time.Time
}

type cachedIndexedEntry struct {
	val       IndexedStats
	expiresAt time.Time
}

type cachedHotEntry struct {
	val       []HotCode
	expiresAt time.Time
}

// Service manages avscan HTTP requests, image preprocessing, TTL caching, singleflight dedup,
// SSRF-safe URL fetching, proxy hot-reloading, stats caching, and SQLite search history.
type Service struct {
	metaStore   MetaStore
	history     *HistoryStore
	normalizer  CodeNormalizer
	library     LibraryLookup
	metadata    MetadataLookup
	thumbSecret []byte
	prepSem     chan struct{}

	baseCtx    context.Context
	baseCancel context.CancelFunc

	mu             sync.RWMutex
	cfg            Config
	httpClient     *http.Client
	httpTransport  *http.Transport
	cooldownUntil  time.Time
	cooldownDetail string

	cacheMu         sync.Mutex
	searchCache     map[string]cachedSearchEntry
	thumbCache      map[string]cachedThumbEntry
	thumbCacheBytes int64
	dailyCache      *cachedDailyEntry
	indexedCache    *cachedIndexedEntry
	hotCache        map[int]cachedHotEntry

	searchGroup singleflight.Group
	thumbGroup  singleflight.Group
	statsGroup  singleflight.Group

	// Test-only hook allowing SearchByURL to fetch from httptest.Server loopback URLs.
	allowPrivateURLsForTest bool
}

// NewService constructs an avscan Service, initializes SQLite history schema if WriteDB is set,
// loads persisted settings from MetaStore if present, and builds the outbound HTTP transport.
func NewService(opts ServiceOptions) (*Service, error) {
	cfg := normalizeInitConfig(opts.Config)
	if opts.MetaStore != nil {
		cfg = LoadConfigFromMeta(opts.MetaStore, cfg)
	}

	if opts.WriteDB != nil {
		if err := InitSchema(opts.WriteDB); err != nil {
			return nil, err
		}
	}

	client, tr, err := buildHTTPClient(cfg, "")
	if err != nil {
		return nil, err
	}

	thumbSecret, err := loadOrCreateThumbSecret(opts.MetaStore)
	if err != nil {
		tr.CloseIdleConnections()
		return nil, err
	}

	norm := opts.CodeNormalizer
	if norm == nil {
		norm = DefaultNormalizeCode
	}

	baseCtx, baseCancel := context.WithCancel(context.Background())

	return &Service{
		metaStore:     opts.MetaStore,
		history:       NewHistoryStore(opts.WriteDB, opts.ReadDB),
		normalizer:    norm,
		library:       opts.LibraryLookup,
		metadata:      opts.MetadataLookup,
		thumbSecret:   thumbSecret,
		prepSem:       make(chan struct{}, maxPrepConcurrency),
		baseCtx:       baseCtx,
		baseCancel:    baseCancel,
		cfg:           cfg,
		httpClient:    client,
		httpTransport: tr,
		searchCache:   make(map[string]cachedSearchEntry),
		thumbCache:    make(map[string]cachedThumbEntry),
		hotCache:      make(map[int]cachedHotEntry),
	}, nil
}

func loadOrCreateThumbSecret(store MetaStore) ([]byte, error) {
	if store != nil {
		raw := strings.TrimSpace(store.GetMeta(MetaKeyThumbSecret, ""))
		if raw != "" {
			if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) >= 32 {
				return decoded, nil
			}
		}
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("avscan generate thumb secret: %w", err)
	}
	if store != nil {
		_ = store.SetMeta(MetaKeyThumbSecret, hex.EncodeToString(secret))
	}
	return secret, nil
}

func (s *Service) computeThumbHMAC(thumbPath string, exp int64) []byte {
	mac := hmac.New(sha256.New, s.thumbSecret)
	mac.Write([]byte("avthumb\x00"))
	mac.Write([]byte(thumbPath))
	mac.Write([]byte{'\x00'})
	mac.Write([]byte(strconv.FormatInt(exp, 10)))
	return mac.Sum(nil)
}

// SignThumbPath produces a Unix expiration timestamp and hex-encoded HMAC-SHA256 signature
// bound to thumbPath and exp using unambiguous NUL-delimited framing.
func (s *Service) SignThumbPath(thumbPath string, ttl time.Duration) (exp int64, sig string) {
	if ttl == 0 {
		ttl = defaultThumbSigTTL
	}
	exp = time.Now().Add(ttl).Unix()
	if len(s.thumbSecret) == 0 {
		return exp, ""
	}
	sig = hex.EncodeToString(s.computeThumbHMAC(thumbPath, exp))
	return exp, sig
}

// VerifyThumbSig verifies an HMAC-SHA256 thumbnail signature in constant time and rejects expired exp values.
func (s *Service) VerifyThumbSig(thumbPath string, exp int64, sig string) bool {
	if len(s.thumbSecret) == 0 || thumbPath == "" || exp <= 0 || sig == "" {
		return false
	}
	if time.Now().Unix() > exp {
		return false
	}
	got, err := hex.DecodeString(strings.TrimSpace(sig))
	if err != nil || len(got) != sha256.Size {
		return false
	}
	expected := s.computeThumbHMAC(thumbPath, exp)
	return hmac.Equal(got, expected)
}

// Close cancels background in-flight contexts and releases idle HTTP connections.
func (s *Service) Close() {
	if s.baseCancel != nil {
		s.baseCancel()
	}
	s.mu.Lock()
	tr := s.httpTransport
	s.mu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

// GetConfig returns a snapshot of the active configuration.
func (s *Service) GetConfig() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// PublicConfig returns a secret-redacted configuration view for UI/API responses.
func (s *Service) PublicConfig() ConfigPublicView {
	return s.GetConfig().PublicView()
}

// UpdateConfig validates and applies a partial ConfigPatch, hot-reloads the HTTP client,
// enforces proxy host-change credential clearing, and persists to MetaStore.
func (s *Service) UpdateConfig(patch ConfigPatch) (Config, error) {
	s.mu.Lock()
	prev := s.cfg
	next := prev

	if patch.BaseURL != nil {
		rawBase := strings.TrimRight(strings.TrimSpace(*patch.BaseURL), "/")
		if err := ValidateBaseURL(rawBase); err != nil {
			s.mu.Unlock()
			return Config{}, err
		}
		if rawBase == "" {
			next.BaseURL = DefaultBaseURL
		} else {
			next.BaseURL = rawBase
		}
	}

	if patch.ClearProxyURL {
		next.ProxyURL = ""
	} else if patch.ProxyURL != nil {
		resolved, err := resolveProxyURLUpdate(prev.ProxyURL, *patch.ProxyURL)
		if err != nil {
			s.mu.Unlock()
			return Config{}, err
		}
		next.ProxyURL = resolved
	}

	if patch.TimeoutSec != nil {
		next.TimeoutSec = *patch.TimeoutSec
	}
	if patch.Compress != nil {
		next.Compress = *patch.Compress
	}
	if patch.MaxSide != nil {
		next.MaxSide = *patch.MaxSide
	}
	if patch.JPEGQuality != nil {
		next.JPEGQuality = *patch.JPEGQuality
	}
	if patch.MaxUploadBytes != nil {
		next.MaxUploadBytes = *patch.MaxUploadBytes
	}
	if patch.MaxVideos != nil {
		next.MaxVideos = *patch.MaxVideos
	}
	if patch.MaxFramesPerVideo != nil {
		next.MaxFramesPerVideo = *patch.MaxFramesPerVideo
	}
	if patch.CacheTTLSec != nil {
		next.CacheTTLSec = *patch.CacheTTLSec
	}
	if patch.HistoryLimit != nil {
		next.HistoryLimit = *patch.HistoryLimit
	}

	next = SanitizeConfig(next)

	newClient, newTr, err := buildHTTPClient(next, "")
	if err != nil {
		s.mu.Unlock()
		return Config{}, err
	}

	if s.metaStore != nil {
		if err := SaveConfigToMeta(s.metaStore, next); err != nil {
			newTr.CloseIdleConnections()
			s.mu.Unlock()
			return Config{}, err
		}
	}

	oldTr := s.httpTransport
	baseURLChanged := next.BaseURL != prev.BaseURL
	s.cfg = next
	s.httpClient = newClient
	s.httpTransport = newTr
	if baseURLChanged {
		s.cooldownUntil = time.Time{}
		s.cooldownDetail = ""
	}
	s.mu.Unlock()

	if baseURLChanged {
		s.ClearCache()
	}
	if oldTr != nil {
		oldTr.CloseIdleConnections()
	}
	return next, nil
}

// ClearCache clears all in-memory search/thumbnail/stats caches and resets any active 429 cooldown.
func (s *Service) ClearCache() {
	s.mu.Lock()
	s.cooldownUntil = time.Time{}
	s.cooldownDetail = ""
	s.mu.Unlock()

	s.cacheMu.Lock()
	s.searchCache = make(map[string]cachedSearchEntry)
	s.thumbCache = make(map[string]cachedThumbEntry)
	s.thumbCacheBytes = 0
	s.dailyCache = nil
	s.indexedCache = nil
	s.hotCache = make(map[int]cachedHotEntry)
	s.cacheMu.Unlock()
}

// Search performs image recognition against POST {BaseURL}/search with SHA-256 TTL caching,
// cooldown checks, singleflight dedup, bounded image preprocessing, enrichment, and optional history logging.
func (s *Service) Search(ctx context.Context, rawImage []byte, filename string, opts SearchOptions) (SearchResponse, error) {
	started := time.Now()
	if len(rawImage) == 0 {
		return SearchResponse{}, &ValidationError{Cause: ErrInvalidInput, Message: "empty image data"}
	}

	cfg := s.GetConfig()
	if int64(len(rawImage)) > cfg.MaxUploadBytes {
		return SearchResponse{}, &ValidationError{
			Cause:   ErrInvalidInput,
			Message: fmt.Sprintf("image size %d exceeds max upload limit %d bytes", len(rawImage), cfg.MaxUploadBytes),
		}
	}
	if _, _, ok := DetectImageFormat(rawImage); !ok {
		return SearchResponse{}, &ValidationError{
			Cause:   ErrInvalidInput,
			Message: "unsupported image format (expected JPEG, PNG, WEBP, or GIF)",
		}
	}

	sum := sha256.Sum256(rawImage)
	shaHex := hex.EncodeToString(sum[:])

	// Check searchCache BEFORE cooldown and image decoding so cached images return
	// instantaneously even during a 429 cooldown and with zero decode RAM overhead.
	if !opts.Force && cfg.CacheTTLSec > 0 {
		if entry, ok := s.getSearchCache(shaHex); ok {
			resp := s.buildSearchResponse(cfg, entry, opts, true, time.Since(started))
			s.maybeSaveHistory(cfg, resp, opts, true)
			return resp, nil
		}
	}

	if rlErr := s.checkCooldown(); rlErr != nil {
		return SearchResponse{}, rlErr
	}

	compress := cfg.Compress
	if opts.Compress != nil {
		compress = *opts.Compress
	}

	runUpstream := func(parentCtx context.Context) (cachedSearchEntry, error) {
		if rlErr := s.checkCooldown(); rlErr != nil {
			return cachedSearchEntry{}, rlErr
		}
		timeout := time.Duration(cfg.TimeoutSec) * time.Second
		workCtx, cancel := context.WithTimeout(parentCtx, timeout)
		defer cancel()

		prepared, err := s.prepareImageBounded(workCtx, rawImage, filename, PrepareOptions{
			Compress:       compress,
			MaxSide:        cfg.MaxSide,
			JPEGQuality:    cfg.JPEGQuality,
			MaxUploadBytes: cfg.MaxUploadBytes,
		})
		if err != nil {
			return cachedSearchEntry{}, err
		}

		upResp, upErr := s.uploadSearch(workCtx, cfg, prepared)
		if upErr != nil {
			return cachedSearchEntry{}, upErr
		}
		now := time.Now()
		entry := cachedSearchEntry{
			upstream:      upResp,
			imageSHA256:   shaHex,
			filename:      prepared.Filename,
			compressed:    prepared.Compressed,
			originalBytes: prepared.OriginalBytes,
			uploadedBytes: prepared.UploadedBytes,
			width:         prepared.Width,
			height:        prepared.Height,
			createdAt:     now,
			expiresAt:     now.Add(time.Duration(cfg.CacheTTLSec) * time.Second),
		}
		if cfg.CacheTTLSec > 0 {
			s.putSearchCache(shaHex, entry)
		}
		return entry, nil
	}

	var entry cachedSearchEntry
	if opts.Force {
		// Force search is exclusive to this caller: bind directly to caller ctx (and baseCtx shutdown)
		// so cancelling immediately frees the decode semaphore and aborts the upload.
		forceCtx, forceCancel := context.WithCancel(ctx)
		stopWatch := context.AfterFunc(s.baseCtx, forceCancel)
		e, eErr := runUpstream(forceCtx)
		stopWatch()
		forceCancel()
		if eErr != nil {
			return SearchResponse{}, eErr
		}
		entry = e
	} else {
		ch := s.searchGroup.DoChan(shaHex, func() (any, error) {
			return runUpstream(s.baseCtx)
		})
		select {
		case <-ctx.Done():
			return SearchResponse{}, ctx.Err()
		case res := <-ch:
			if res.Err != nil {
				return SearchResponse{}, res.Err
			}
			entry = res.Val.(cachedSearchEntry)
		}
	}

	resp := s.buildSearchResponse(cfg, entry, opts, false, time.Since(started))
	s.maybeSaveHistory(cfg, resp, opts, false)
	return resp, nil
}

// SearchByURL fetches an image from a public HTTP/HTTPS URL with strict SSRF protection
// (blocking loopback/private/link-local/multicast/unspecified IPs across DNS and redirects)
// and delegates to Search.
func (s *Service) SearchByURL(ctx context.Context, imageURL string, opts SearchOptions) (SearchResponse, error) {
	rawURL := strings.TrimSpace(imageURL)
	if rawURL == "" {
		return SearchResponse{}, &ValidationError{Cause: ErrInvalidInput, Message: "empty imageUrl"}
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return SearchResponse{}, &ValidationError{Cause: ErrInvalidInput, Message: "invalid imageUrl"}
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return SearchResponse{}, &ValidationError{Cause: ErrSSRFBlocked, Message: "imageUrl must use http:// or https://"}
	}
	if strings.TrimSpace(u.Host) == "" || strings.TrimSpace(u.Hostname()) == "" {
		return SearchResponse{}, &ValidationError{Cause: ErrInvalidInput, Message: "imageUrl must include a host"}
	}
	if u.User != nil {
		return SearchResponse{}, &ValidationError{Cause: ErrSSRFBlocked, Message: "credentials are not allowed in imageUrl"}
	}
	if !s.allowPrivateURLsForTest && IsInternalHost(u.Hostname()) {
		return SearchResponse{}, &ValidationError{Cause: ErrSSRFBlocked, Message: "imageUrl host is not a public address"}
	}

	cfg := s.GetConfig()
	fetchClient, fetchTr := s.buildSSRFClient(cfg)
	defer fetchTr.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return SearchResponse{}, &ValidationError{Cause: ErrInvalidInput, Message: "invalid imageUrl request"}
	}
	req.Header.Set("User-Agent", browserUserAgent)
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/*,*/*;q=0.8")

	resp, err := fetchClient.Do(req)
	if err != nil {
		var valErr *ValidationError
		if errors.As(err, &valErr) {
			return SearchResponse{}, valErr
		}
		if errors.Is(err, ErrSSRFBlocked) {
			return SearchResponse{}, &ValidationError{Cause: ErrSSRFBlocked, Message: err.Error()}
		}
		return SearchResponse{}, fmt.Errorf("fetch imageUrl: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return SearchResponse{}, &UpstreamError{
			StatusCode: resp.StatusCode,
			Detail:     fmt.Sprintf("remote image fetch returned HTTP %d", resp.StatusCode),
		}
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, cfg.MaxUploadBytes+1))
	if err != nil {
		return SearchResponse{}, fmt.Errorf("read imageUrl body: %w", err)
	}
	if int64(len(data)) > cfg.MaxUploadBytes {
		return SearchResponse{}, &ValidationError{
			Cause:   ErrInvalidInput,
			Message: fmt.Sprintf("remote image exceeds max upload limit %d bytes", cfg.MaxUploadBytes),
		}
	}

	filename := path.Base(u.Path)
	if filename == "" || filename == "/" || filename == "." {
		filename = "remote.img"
	}
	return s.Search(ctx, data, filename, opts)
}

// FetchThumb validates a tokenized /thumb/{token}/...webp path and fetches it with bounded in-memory caching.
func (s *Service) FetchThumb(ctx context.Context, thumbPath string) ([]byte, string, error) {
	cleanPath, err := ValidateThumbPath(thumbPath)
	if err != nil {
		return nil, "", err
	}

	if cached, ok := s.getThumbCache(cleanPath); ok {
		return append([]byte(nil), cached.data...), cached.contentType, nil
	}

	cfg := s.GetConfig()
	sfKey := cfg.BaseURL + cleanPath

	ch := s.thumbGroup.DoChan(sfKey, func() (any, error) {
		timeout := time.Duration(cfg.TimeoutSec) * time.Second
		workCtx, cancel := context.WithTimeout(s.baseCtx, timeout)
		defer cancel()

		target := strings.TrimRight(cfg.BaseURL, "/") + cleanPath
		req, err := http.NewRequestWithContext(workCtx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", browserUserAgent)
		req.Header.Set("Accept", "image/webp,image/*;q=0.8")

		resp, err := s.getHTTPClient().Do(req)
		if err != nil {
			return nil, fmt.Errorf("fetch thumb: %w", err)
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(io.LimitReader(resp.Body, maxThumbBytes+1))
		if err != nil {
			return nil, fmt.Errorf("read thumb: %w", err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, &UpstreamError{
				StatusCode: resp.StatusCode,
				Detail:     extractUpstreamDetail(body, resp.Status),
			}
		}
		if len(body) > maxThumbBytes {
			return nil, &UpstreamError{
				StatusCode: http.StatusBadGateway,
				Detail:     "thumbnail exceeds maximum allowed size",
			}
		}

		rawCT := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
		if semi := strings.IndexByte(rawCT, ';'); semi >= 0 {
			rawCT = strings.TrimSpace(rawCT[:semi])
		}
		if !isAllowedThumbContentType(rawCT) {
			return nil, &UpstreamError{
				StatusCode: http.StatusBadGateway,
				Detail:     fmt.Sprintf("rejected non-raster thumbnail content-type: %q", rawCT),
			}
		}

		_, detectedMIME, ok := DetectImageFormat(body)
		if !ok || !isAllowedThumbContentType(detectedMIME) {
			return nil, &UpstreamError{
				StatusCode: http.StatusBadGateway,
				Detail:     "thumbnail payload failed raster image magic-byte validation",
			}
		}

		now := time.Now()
		entry := cachedThumbEntry{
			data:        body,
			contentType: detectedMIME,
			createdAt:   now,
			expiresAt:   now.Add(thumbCacheTTL),
		}
		s.putThumbCache(cleanPath, entry)
		return entry, nil
	})

	select {
	case <-ctx.Done():
		return nil, "", ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, "", res.Err
		}
		entry := res.Val.(cachedThumbEntry)
		return append([]byte(nil), entry.data...), entry.contentType, nil
	}
}

// GetDailyStats fetches GET {BaseURL}/stats/daily (cached 60s + singleflight).
func (s *Service) GetDailyStats(ctx context.Context) (DailyStats, error) {
	now := time.Now()
	s.cacheMu.Lock()
	if s.dailyCache != nil && now.Before(s.dailyCache.expiresAt) {
		val := s.dailyCache.val
		s.cacheMu.Unlock()
		return val, nil
	}
	s.cacheMu.Unlock()

	cfg := s.GetConfig()
	ch := s.statsGroup.DoChan("daily:"+cfg.BaseURL, func() (any, error) {
		timeout := time.Duration(cfg.TimeoutSec) * time.Second
		workCtx, cancel := context.WithTimeout(s.baseCtx, timeout)
		defer cancel()

		var out DailyStats
		if err := s.fetchStatsJSON(workCtx, s.getHTTPClient(), cfg.BaseURL+"/stats/daily", &out); err != nil {
			return nil, err
		}
		s.cacheMu.Lock()
		s.dailyCache = &cachedDailyEntry{val: out, expiresAt: time.Now().Add(dailyStatsTTL)}
		s.cacheMu.Unlock()
		return out, nil
	})

	select {
	case <-ctx.Done():
		return DailyStats{}, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return DailyStats{}, res.Err
		}
		return res.Val.(DailyStats), nil
	}
}

// GetIndexedStats fetches GET {BaseURL}/stats/indexed (cached 60s + singleflight).
func (s *Service) GetIndexedStats(ctx context.Context) (IndexedStats, error) {
	now := time.Now()
	s.cacheMu.Lock()
	if s.indexedCache != nil && now.Before(s.indexedCache.expiresAt) {
		val := s.indexedCache.val
		s.cacheMu.Unlock()
		return val, nil
	}
	s.cacheMu.Unlock()

	cfg := s.GetConfig()
	ch := s.statsGroup.DoChan("indexed:"+cfg.BaseURL, func() (any, error) {
		timeout := time.Duration(cfg.TimeoutSec) * time.Second
		workCtx, cancel := context.WithTimeout(s.baseCtx, timeout)
		defer cancel()

		var out IndexedStats
		if err := s.fetchStatsJSON(workCtx, s.getHTTPClient(), cfg.BaseURL+"/stats/indexed", &out); err != nil {
			return nil, err
		}
		s.cacheMu.Lock()
		s.indexedCache = &cachedIndexedEntry{val: out, expiresAt: time.Now().Add(indexedStatsTTL)}
		s.cacheMu.Unlock()
		return out, nil
	})

	select {
	case <-ctx.Done():
		return IndexedStats{}, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return IndexedStats{}, res.Err
		}
		return res.Val.(IndexedStats), nil
	}
}

// GetHotStats fetches GET {BaseURL}/stats/hot?limit={limit} (cached 5m per limit + singleflight).
func (s *Service) GetHotStats(ctx context.Context, limit int) ([]HotCode, error) {
	if limit <= 0 {
		limit = 10
	} else if limit > 50 {
		limit = 50
	}

	now := time.Now()
	s.cacheMu.Lock()
	if c, ok := s.hotCache[limit]; ok && now.Before(c.expiresAt) {
		cp := append([]HotCode(nil), c.val...)
		s.cacheMu.Unlock()
		return cp, nil
	}
	s.cacheMu.Unlock()

	cfg := s.GetConfig()
	key := fmt.Sprintf("hot:%s:%d", cfg.BaseURL, limit)
	ch := s.statsGroup.DoChan(key, func() (any, error) {
		timeout := time.Duration(cfg.TimeoutSec) * time.Second
		workCtx, cancel := context.WithTimeout(s.baseCtx, timeout)
		defer cancel()

		var out []HotCode
		target := fmt.Sprintf("%s/stats/hot?limit=%d", cfg.BaseURL, limit)
		if err := s.fetchStatsJSON(workCtx, s.getHTTPClient(), target, &out); err != nil {
			return nil, err
		}
		if out == nil {
			out = []HotCode{}
		}
		s.cacheMu.Lock()
		s.hotCache[limit] = cachedHotEntry{val: append([]HotCode(nil), out...), expiresAt: time.Now().Add(hotStatsTTL)}
		s.cacheMu.Unlock()
		return out, nil
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return append([]HotCode(nil), res.Val.([]HotCode)...), nil
	}
}

// GetStats concurrently fetches daily, indexed, and hot stats.
// Returns an error only if all three sub-requests fail; partial errors are surfaced in CombinedStats.Errors.
func (s *Service) GetStats(ctx context.Context, limit int) (CombinedStats, error) {
	var (
		wg         sync.WaitGroup
		mu         sync.Mutex
		out        CombinedStats
		dailyErr   error
		indexedErr error
		hotErr     error
	)

	wg.Add(3)
	go func() {
		defer wg.Done()
		d, err := s.GetDailyStats(ctx)
		mu.Lock()
		if err != nil {
			dailyErr = err
			out.Errors = append(out.Errors, "daily: "+err.Error())
		} else {
			out.Daily = &d
		}
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		idx, err := s.GetIndexedStats(ctx)
		mu.Lock()
		if err != nil {
			indexedErr = err
			out.Errors = append(out.Errors, "indexed: "+err.Error())
		} else {
			out.Indexed = &idx
		}
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		hot, err := s.GetHotStats(ctx, limit)
		mu.Lock()
		if err != nil {
			hotErr = err
			out.Errors = append(out.Errors, "hot: "+err.Error())
		} else {
			out.Hot = hot
		}
		mu.Unlock()
	}()
	wg.Wait()

	if dailyErr != nil && indexedErr != nil && hotErr != nil {
		return out, errors.Join(dailyErr, indexedErr, hotErr)
	}
	return out, nil
}

// TestConnection probes {BaseURL}/stats/indexed using either the active transport or a temporary
// proxy override, returning latency and indexed totals.
func (s *Service) TestConnection(ctx context.Context, proxyOverride string) (TestConnectionResult, error) {
	cfg := s.GetConfig()
	client := s.getHTTPClient()
	var tempTr *http.Transport

	if strings.TrimSpace(proxyOverride) != "" {
		resolvedProxy, err := resolveProxyURLUpdate(cfg.ProxyURL, proxyOverride)
		if err != nil {
			return TestConnectionResult{OK: false, BaseURL: cfg.BaseURL, Error: err.Error()}, err
		}
		c, tr, err := buildHTTPClient(cfg, resolvedProxy)
		if err != nil {
			return TestConnectionResult{OK: false, BaseURL: cfg.BaseURL, Error: err.Error()}, err
		}
		client = c
		tempTr = tr
		defer tempTr.CloseIdleConnections()
	}

	started := time.Now()
	var indexed IndexedStats
	err := s.fetchStatsJSON(ctx, client, cfg.BaseURL+"/stats/indexed", &indexed)
	elapsed := time.Since(started).Milliseconds()
	if err != nil {
		return TestConnectionResult{
			OK:        false,
			BaseURL:   cfg.BaseURL,
			ElapsedMs: elapsed,
			Error:     err.Error(),
		}, err
	}
	return TestConnectionResult{
		OK:        true,
		BaseURL:   cfg.BaseURL,
		ElapsedMs: elapsed,
		Indexed:   &indexed,
	}, nil
}

// SaveHistory persists a search record to SQLite avscan_history (no-op if no WriteDB is configured).
func (s *Service) SaveHistory(rec HistoryRecord) (int64, error) {
	if s.history == nil {
		return 0, nil
	}
	return s.history.SaveHistory(rec, s.GetConfig().HistoryLimit)
}

// ListHistory queries paginated search history from SQLite and hydrates fresh signed ProxyThumbURLs.
func (s *Service) ListHistory(q string, page, pageSize int) (PagedHistory, error) {
	if s.history == nil {
		if page < 1 {
			page = 1
		}
		if pageSize < 1 {
			pageSize = 20
		} else if pageSize > 100 {
			pageSize = 100
		}
		return PagedHistory{Items: []HistoryRecord{}, Total: 0, Page: page, PageSize: pageSize}, nil
	}
	paged, err := s.history.ListHistoryPaged(q, page, pageSize)
	if err != nil {
		return paged, err
	}
	for i := range paged.Items {
		for j := range paged.Items[i].Results {
			for k := range paged.Items[i].Results[j].Frames {
				f := &paged.Items[i].Results[j].Frames[k]
				thumbPath := strings.TrimSpace(f.ThumbPath)
				if thumbPath == "" {
					continue
				}
				if cleanPath, vErr := ValidateThumbPath(thumbPath); vErr == nil {
					f.ProxyThumbURL = s.buildSignedProxyThumbURL(defaultThumbProxyRoute, cleanPath)
				} else {
					f.ProxyThumbURL = ""
				}
			}
		}
	}
	return paged, nil
}

// DeleteHistory deletes a single history row by ID.
func (s *Service) DeleteHistory(id int64) (bool, error) {
	if s.history == nil {
		return false, nil
	}
	return s.history.DeleteHistory(id)
}

// ClearHistory clears all rows from avscan_history.
func (s *Service) ClearHistory() (int64, error) {
	if s.history == nil {
		return 0, nil
	}
	return s.history.ClearHistory()
}

func (s *Service) getHTTPClient() *http.Client {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.httpClient
}

func (s *Service) checkCooldown() *RateLimitError {
	s.mu.RLock()
	until := s.cooldownUntil
	detail := s.cooldownDetail
	s.mu.RUnlock()
	if until.IsZero() {
		return nil
	}
	rem := time.Until(until)
	if rem <= 0 {
		return nil
	}
	return &RateLimitError{
		StatusCode: http.StatusTooManyRequests,
		RetryAfter: rem,
		Detail:     detail,
	}
}

func (s *Service) recordCooldown(dur time.Duration, detail string) {
	if dur <= 0 {
		dur = defaultCooldownDur
	}
	if dur > maxCooldownDur {
		dur = maxCooldownDur
	}
	s.mu.Lock()
	s.cooldownUntil = time.Now().Add(dur)
	s.cooldownDetail = detail
	s.mu.Unlock()
}

func (s *Service) uploadSearch(ctx context.Context, cfg Config, prepared PreparedImage) (upstreamSearchResp, error) {
	var bodyBuf bytes.Buffer
	mw := multipart.NewWriter(&bodyBuf)

	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, escapeMIMEParam(prepared.Filename)))
	h.Set("Content-Type", prepared.ContentType)
	part, err := mw.CreatePart(h)
	if err != nil {
		return upstreamSearchResp{}, fmt.Errorf("create multipart part: %w", err)
	}
	if _, err := part.Write(prepared.Data); err != nil {
		return upstreamSearchResp{}, fmt.Errorf("write multipart body: %w", err)
	}
	if err := mw.Close(); err != nil {
		return upstreamSearchResp{}, fmt.Errorf("close multipart writer: %w", err)
	}

	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	origin := baseOriginOf(baseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/search", &bodyBuf)
	if err != nil {
		return upstreamSearchResp{}, fmt.Errorf("build search request: %w", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", origin+"/")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", browserUserAgent)

	resp, err := s.getHTTPClient().Do(req)
	if err != nil {
		return upstreamSearchResp{}, fmt.Errorf("avscan search request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxSearchBodyBytes))
	if err != nil {
		return upstreamSearchResp{}, fmt.Errorf("avscan read response: %w", err)
	}

	if resp.StatusCode == http.StatusTooManyRequests {
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
		detail := extractUpstreamDetail(respBody, "Too Many Requests")
		s.recordCooldown(retryAfter, detail)
		return upstreamSearchResp{}, &RateLimitError{
			StatusCode: http.StatusTooManyRequests,
			RetryAfter: retryAfter,
			Detail:     detail,
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := extractUpstreamDetail(respBody, resp.Status)
		return upstreamSearchResp{}, &UpstreamError{
			StatusCode: resp.StatusCode,
			Detail:     detail,
		}
	}

	var parsed upstreamSearchResp
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return upstreamSearchResp{}, &UpstreamError{
			StatusCode: resp.StatusCode,
			Detail:     fmt.Sprintf("invalid JSON response: %v", err),
		}
	}
	return parsed, nil
}

func (s *Service) buildSearchResponse(cfg Config, entry cachedSearchEntry, opts SearchOptions, cached bool, elapsed time.Duration) SearchResponse {
	maxVideos := cfg.MaxVideos
	if opts.MaxVideos > 0 {
		maxVideos = opts.MaxVideos
	} else if opts.MaxVideos < 0 {
		maxVideos = 0
	}

	maxFrames := cfg.MaxFramesPerVideo
	if opts.MaxFramesPerVideo > 0 {
		maxFrames = opts.MaxFramesPerVideo
	} else if opts.MaxFramesPerVideo < 0 {
		maxFrames = 0
	}

	rawResults := entry.upstream.Results
	if maxVideos > 0 && len(rawResults) > maxVideos {
		rawResults = rawResults[:maxVideos]
	}

	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	results := make([]WorkResult, 0, len(rawResults))
	normCodes := make([]string, 0, len(rawResults))
	seenNorm := make(map[string]struct{}, len(rawResults))

	for _, rw := range rawResults {
		norm := s.normalizer(rw.VideoCode)
		if norm == "" {
			norm = DefaultNormalizeCode(rw.VideoCode)
		}
		if norm != "" {
			if _, seen := seenNorm[norm]; !seen {
				seenNorm[norm] = struct{}{}
				normCodes = append(normCodes, norm)
			}
		}

		rawFrames := rw.Frames
		if maxFrames > 0 && len(rawFrames) > maxFrames {
			rawFrames = rawFrames[:maxFrames]
		}
		frames := make([]FrameMatch, 0, len(rawFrames))
		for _, rf := range rawFrames {
			ts, isCover := ParseTimestamp(rf.ImageName)
			thumbPath := strings.TrimSpace(rf.Thumb)
			thumbURL := ""
			proxyThumbURL := ""
			// Strictly construct ThumbURL only from upstream frame.Thumb (never synthesize tokenless URLs).
			if thumbPath != "" && strings.HasPrefix(thumbPath, "/") {
				thumbURL = baseURL + thumbPath
				if opts.ThumbProxyBase != "" {
					if cleanPath, vErr := ValidateThumbPath(thumbPath); vErr == nil {
						proxyThumbURL = s.buildSignedProxyThumbURL(opts.ThumbProxyBase, cleanPath)
					}
				}
			}
			frames = append(frames, FrameMatch{
				ImageName:     rf.ImageName,
				Similarity:    rf.Similarity,
				Tier:          TierOf(rf.Similarity),
				Timestamp:     ts,
				IsCover:       isCover,
				ThumbPath:     thumbPath,
				ThumbURL:      thumbURL,
				ProxyThumbURL: proxyThumbURL,
			})
		}

		results = append(results, WorkResult{
			VideoCode:      rw.VideoCode,
			NormalizedCode: norm,
			BestSimilarity: rw.BestSimilarity,
			Tier:           TierOf(rw.BestSimilarity),
			Frames:         frames,
		})
	}

	if s.library != nil && len(normCodes) > 0 {
		libMap := s.library.LookupBatch(normCodes)
		for i := range results {
			items := libMap[results[i].NormalizedCode]
			if len(items) > 0 {
				results[i].InLibrary = true
				results[i].LibraryItems = append([]LibraryItem(nil), items...)
			}
		}
	}

	if s.metadata != nil {
		for i := range results {
			if results[i].NormalizedCode == "" {
				continue
			}
			if summary, ok := s.metadata.GetSummary(results[i].NormalizedCode); ok {
				cp := summary
				if summary.Actors != nil {
					cp.Actors = append([]string(nil), summary.Actors...)
				}
				results[i].Work = &cp
			}
		}
	}

	var communityCopy json.RawMessage
	if len(entry.upstream.Community) > 0 {
		communityCopy = append(json.RawMessage(nil), entry.upstream.Community...)
	}

	return SearchResponse{
		Results:       results,
		Community:     communityCopy,
		ImageSHA256:   entry.imageSHA256,
		Filename:      entry.filename,
		Compressed:    entry.compressed,
		OriginalBytes: entry.originalBytes,
		UploadedBytes: entry.uploadedBytes,
		Width:         entry.width,
		Height:        entry.height,
		Cached:        cached,
		ElapsedMs:     elapsed.Milliseconds(),
	}
}

func (s *Service) maybeSaveHistory(cfg Config, resp SearchResponse, opts SearchOptions, cached bool) {
	if s.history == nil {
		return
	}
	shouldSave := !cached
	if opts.SaveHistory != nil {
		shouldSave = *opts.SaveHistory
	}
	if !shouldSave {
		return
	}
	rec := HistoryRecord{
		ImageSHA256: resp.ImageSHA256,
		Filename:    resp.Filename,
		ResultCount: len(resp.Results),
		Results:     resp.Results,
		CreatedAt:   time.Now().UnixMilli(),
	}
	if len(resp.Results) > 0 {
		if resp.Results[0].NormalizedCode != "" {
			rec.TopCode = resp.Results[0].NormalizedCode
		} else {
			rec.TopCode = resp.Results[0].VideoCode
		}
		rec.BestSimilarity = resp.Results[0].BestSimilarity
	}
	_, _ = s.history.SaveHistory(rec, cfg.HistoryLimit)
}

func (s *Service) fetchStatsJSON(ctx context.Context, client *http.Client, targetURL string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", browserUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch stats %s: %w", targetURL, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxStatsBodyBytes))
	if err != nil {
		return fmt.Errorf("read stats response: %w", err)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
		return &RateLimitError{
			StatusCode: http.StatusTooManyRequests,
			RetryAfter: retryAfter,
			Detail:     extractUpstreamDetail(body, "Too Many Requests"),
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &UpstreamError{
			StatusCode: resp.StatusCode,
			Detail:     extractUpstreamDetail(body, resp.Status),
		}
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return &UpstreamError{
			StatusCode: resp.StatusCode,
			Detail:     fmt.Sprintf("invalid stats JSON: %v", err),
		}
	}
	return nil
}

func (s *Service) getSearchCache(key string) (cachedSearchEntry, bool) {
	now := time.Now()
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	e, ok := s.searchCache[key]
	if !ok {
		return cachedSearchEntry{}, false
	}
	if !e.expiresAt.IsZero() && now.After(e.expiresAt) {
		delete(s.searchCache, key)
		return cachedSearchEntry{}, false
	}
	return e, true
}

func (s *Service) putSearchCache(key string, entry cachedSearchEntry) {
	now := time.Now()
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if _, exists := s.searchCache[key]; !exists && len(s.searchCache) >= maxSearchCacheItems {
		for k, v := range s.searchCache {
			if now.After(v.expiresAt) {
				delete(s.searchCache, k)
			}
		}
		if len(s.searchCache) >= maxSearchCacheItems {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range s.searchCache {
				if oldestKey == "" || v.createdAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.createdAt
				}
			}
			if oldestKey != "" {
				delete(s.searchCache, oldestKey)
			}
		}
	}
	s.searchCache[key] = entry
}

func (s *Service) prepareImageBounded(ctx context.Context, raw []byte, filename string, opts PrepareOptions) (PreparedImage, error) {
	if s.prepSem != nil {
		select {
		case s.prepSem <- struct{}{}:
			defer func() { <-s.prepSem }()
		case <-ctx.Done():
			return PreparedImage{}, ctx.Err()
		}
	}
	return PrepareImage(raw, filename, opts)
}

func isAllowedThumbContentType(ct string) bool {
	switch ct {
	case "image/webp", "image/jpeg", "image/png", "image/gif":
		return true
	default:
		return false
	}
}

func (s *Service) getThumbCache(key string) (cachedThumbEntry, bool) {
	now := time.Now()
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	e, ok := s.thumbCache[key]
	if !ok {
		return cachedThumbEntry{}, false
	}
	if now.After(e.expiresAt) {
		delete(s.thumbCache, key)
		s.thumbCacheBytes -= int64(len(e.data))
		if s.thumbCacheBytes < 0 {
			s.thumbCacheBytes = 0
		}
		return cachedThumbEntry{}, false
	}
	return e, true
}

func (s *Service) putThumbCache(key string, entry cachedThumbEntry) {
	entryBytes := int64(len(entry.data))
	if entryBytes > maxSingleCacheThumbLen {
		return
	}
	now := time.Now()
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()

	if prev, exists := s.thumbCache[key]; exists {
		s.thumbCacheBytes -= int64(len(prev.data))
		delete(s.thumbCache, key)
	}
	for k, v := range s.thumbCache {
		if now.After(v.expiresAt) {
			s.thumbCacheBytes -= int64(len(v.data))
			delete(s.thumbCache, k)
		}
	}
	if s.thumbCacheBytes < 0 {
		s.thumbCacheBytes = 0
	}

	for len(s.thumbCache) > 0 && (len(s.thumbCache) >= maxThumbCacheItems || s.thumbCacheBytes+entryBytes > maxThumbCacheBytes) {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range s.thumbCache {
			if oldestKey == "" || v.createdAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.createdAt
			}
		}
		if oldestKey == "" {
			break
		}
		s.thumbCacheBytes -= int64(len(s.thumbCache[oldestKey].data))
		delete(s.thumbCache, oldestKey)
	}
	if s.thumbCacheBytes < 0 {
		s.thumbCacheBytes = 0
	}

	if len(s.thumbCache) < maxThumbCacheItems && s.thumbCacheBytes+entryBytes <= maxThumbCacheBytes {
		s.thumbCache[key] = entry
		s.thumbCacheBytes += entryBytes
	}
}

func buildHTTPClient(cfg Config, proxyOverride string) (*http.Client, *http.Transport, error) {
	baseTr, ok := http.DefaultTransport.(*http.Transport)
	var tr *http.Transport
	if ok {
		tr = baseTr.Clone()
	} else {
		tr = &http.Transport{}
	}

	baseDialer := &net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr.DialContext = baseDialer.DialContext
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ResponseHeaderTimeout = 25 * time.Second
	tr.MaxIdleConns = 32
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = 60 * time.Second
	tr.Proxy = nil

	proxyRaw := strings.TrimSpace(cfg.ProxyURL)
	if strings.TrimSpace(proxyOverride) != "" {
		proxyRaw = strings.TrimSpace(proxyOverride)
	}
	if proxyRaw != "" {
		if err := ValidateProxyURL(proxyRaw); err != nil {
			return nil, nil, err
		}
		pu, err := url.Parse(proxyRaw)
		if err != nil {
			return nil, nil, &ValidationError{Cause: ErrInvalidInput, Message: "invalid proxyUrl"}
		}
		switch strings.ToLower(pu.Scheme) {
		case "http", "https":
			tr.Proxy = func(req *http.Request) (*url.URL, error) {
				if req != nil && req.URL != nil && IsInternalHost(req.URL.Hostname()) {
					return nil, nil
				}
				return pu, nil
			}
		case "socks5", "socks5h":
			var auth *proxy.Auth
			if pu.User != nil {
				pass, _ := pu.User.Password()
				auth = &proxy.Auth{
					User:     pu.User.Username(),
					Password: pass,
				}
			}
			socksDialer, err := proxy.SOCKS5("tcp", pu.Host, auth, baseDialer)
			if err != nil {
				return nil, nil, fmt.Errorf("configure socks5 proxy: %w", err)
			}
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, _, splitErr := net.SplitHostPort(addr)
				if splitErr == nil && IsInternalHost(host) {
					return baseDialer.DialContext(ctx, network, addr)
				}
				if cd, ok := socksDialer.(proxy.ContextDialer); ok {
					return cd.DialContext(ctx, network, addr)
				}
				return socksDialer.Dial(network, addr)
			}
		}
	}

	baseIsPublic := true
	if bu, bErr := url.Parse(strings.TrimSpace(cfg.BaseURL)); bErr == nil && IsInternalHost(bu.Hostname()) {
		baseIsPublic = false
	}

	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = time.Duration(DefaultTimeoutSec) * time.Second
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URL == nil {
				return &ValidationError{Cause: ErrSSRFBlocked, Message: "invalid redirect url"}
			}
			sch := strings.ToLower(req.URL.Scheme)
			if sch != "http" && sch != "https" {
				return &ValidationError{Cause: ErrSSRFBlocked, Message: "blocked redirect scheme: " + sch}
			}
			if baseIsPublic {
				h := req.URL.Hostname()
				if IsInternalHost(h) {
					return &ValidationError{Cause: ErrSSRFBlocked, Message: "blocked redirect to internal host: " + h}
				}
				if ip := net.ParseIP(h); ip != nil && isPrivateOrReservedIP(ip) {
					return &ValidationError{Cause: ErrSSRFBlocked, Message: "blocked redirect to private ip"}
				}
			}
			return nil
		},
	}
	return client, tr, nil
}

func (s *Service) buildSSRFClient(cfg Config) (*http.Client, *http.Transport) {
	baseTr, ok := http.DefaultTransport.(*http.Transport)
	var tr *http.Transport
	if ok {
		tr = baseTr.Clone()
	} else {
		tr = &http.Transport{}
	}
	baseDialer := &net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr.Proxy = nil
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ResponseHeaderTimeout = 25 * time.Second
	tr.MaxIdleConns = 4
	tr.IdleConnTimeout = 30 * time.Second

	if s.allowPrivateURLsForTest {
		tr.DialContext = baseDialer.DialContext
	} else {
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if IsInternalHost(host) {
				return nil, &ValidationError{Cause: ErrSSRFBlocked, Message: "blocked internal host: " + host}
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("no IP addresses resolved for %s", host)
			}
			for _, ipAddr := range ips {
				if isPrivateOrReservedIP(ipAddr.IP) {
					return nil, &ValidationError{Cause: ErrSSRFBlocked, Message: "blocked non-public IP for host: " + host}
				}
			}
			var lastErr error
			for _, ipAddr := range ips {
				target := net.JoinHostPort(ipAddr.IP.String(), port)
				conn, dErr := baseDialer.DialContext(ctx, network, target)
				if dErr == nil {
					return conn, nil
				}
				lastErr = dErr
			}
			return nil, lastErr
		}
	}

	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = time.Duration(DefaultTimeoutSec) * time.Second
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxURLRedirects {
				return &ValidationError{Cause: ErrSSRFBlocked, Message: "too many redirects"}
			}
			scheme := strings.ToLower(req.URL.Scheme)
			if scheme != "http" && scheme != "https" {
				return &ValidationError{Cause: ErrSSRFBlocked, Message: "redirect to unsupported scheme"}
			}
			if req.URL.User != nil {
				return &ValidationError{Cause: ErrSSRFBlocked, Message: "redirect URL contains credentials"}
			}
			if !s.allowPrivateURLsForTest && IsInternalHost(req.URL.Hostname()) {
				return &ValidationError{Cause: ErrSSRFBlocked, Message: "redirect to non-public host blocked"}
			}
			return nil
		},
	}
	return client, tr
}

// IsInternalHost reports whether host refers to localhost, a local domain, or a private/loopback/reserved IP.
func IsInternalHost(host string) bool {
	h := strings.TrimSpace(host)
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if zone := strings.IndexByte(h, '%'); zone >= 0 {
		h = h[:zone]
	}
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if h == "" {
		return true
	}
	if h == "localhost" ||
		strings.HasSuffix(h, ".localhost") ||
		strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return isPrivateOrReservedIP(ip)
	}
	return false
}

func isPrivateOrReservedIP(ip net.IP) bool {
	if len(ip) == 0 {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok || !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	for _, pfx := range blockedIPPrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func parseRetryAfter(val string) time.Duration {
	v := strings.TrimSpace(val)
	if v == "" {
		return defaultCooldownDur
	}
	if sec, err := strconv.Atoi(v); err == nil {
		if sec <= 0 {
			return defaultCooldownDur
		}
		d := time.Duration(sec) * time.Second
		if d > maxCooldownDur {
			return maxCooldownDur
		}
		return d
	}
	if t, err := http.ParseTime(v); err == nil {
		d := time.Until(t)
		if d <= 0 {
			return time.Second
		}
		if d > maxCooldownDur {
			return maxCooldownDur
		}
		return time.Duration(math.Ceil(d.Seconds())) * time.Second
	}
	return defaultCooldownDur
}

func extractUpstreamDetail(body []byte, fallback string) string {
	var parsed struct {
		Detail string `json:"detail"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		if d := strings.TrimSpace(parsed.Detail); d != "" {
			return d
		}
		if e := strings.TrimSpace(parsed.Error); e != "" {
			return e
		}
	}
	txt := strings.TrimSpace(string(body))
	if txt != "" {
		if len(txt) > 256 {
			txt = txt[:256]
		}
		return txt
	}
	return strings.TrimSpace(fallback)
}

func baseOriginOf(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return DefaultBaseURL
	}
	return u.Scheme + "://" + u.Host
}

func (s *Service) buildSignedProxyThumbURL(proxyBase, thumbPath string) string {
	base := buildProxyThumbURL(proxyBase, thumbPath)
	if base == "" {
		return ""
	}
	exp, sig := s.SignThumbPath(thumbPath, defaultThumbSigTTL)
	if sig == "" {
		return base
	}
	return base + "&exp=" + strconv.FormatInt(exp, 10) + "&sig=" + sig
}

func buildProxyThumbURL(proxyBase, thumbPath string) string {
	base := strings.TrimSpace(proxyBase)
	if base == "" {
		return ""
	}
	if strings.Contains(base, "?") {
		return base + "&path=" + url.QueryEscape(thumbPath)
	}
	return strings.TrimRight(base, "/") + "?path=" + url.QueryEscape(thumbPath)
}

func escapeMIMEParam(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", "")
	return r.Replace(s)
}
