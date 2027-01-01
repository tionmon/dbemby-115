package trailer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
	"golang.org/x/sync/singleflight"

	"dbemby-115/internal/media"
)

const (
	DefaultGraphQLURL = "https://api.video.dmm.co.jp/graphql"
	DefaultHotTTL     = 15 * time.Minute
	NoSampleCacheTTL  = 24 * time.Hour
	NoSampleSentinel  = "__NO_SAMPLE__"
	maxRAMEntries     = 800
	fanzaContentFields = `
		id
		makerContentId
		contentType
		sampleMovie { hasVr has2d }
		sample2DMovie { highestMovieUrl }
		sampleVRMovie { highestMovieUrl }
	`
)

// NoSampleError indicates FANZA has the exact work record, but officially provides neither VR nor 2D preview video.
type NoSampleError struct {
	Code      string
	ContentID string
	IsVR      bool
}

func (e *NoSampleError) Error() string {
	kind := "该作品"
	if e.IsVR {
		kind = "该 VR 作品"
	}
	return fmt.Sprintf("FANZA 官方未提供 %s（%s）的预告视频（仅有剧照）", e.Code, kind)
}

var (
	reCodeSplit    = regexp.MustCompile(`^([A-Za-z0-9]+?)[\s_-]+(\d+)$`)
	reValidPrefix  = regexp.MustCompile(`^[a-z0-9_]{0,12}$`)
	reValidDigits  = regexp.MustCompile(`^\d{2,6}$`)
	reAllowedDMM   = regexp.MustCompile(`(?i)(?:^|\.)(?:dmm\.co\.jp|dmm\.com)$`)
	reTrailingSlsh = regexp.MustCompile(`/+$`)
	reGraphQLTail  = regexp.MustCompile(`(?i)/graphql$`)
)

// NetworkConfig controls optional upstream GraphQL/video proxy routing.
type NetworkConfig struct {
	ProxyURL   string
	ProxyToken string
	ProxyVideo bool
}

// Result is the resolved trailer metadata returned by the 3-layer resolver.
type Result struct {
	Code         string `json:"code"`
	ContentID    string `json:"contentId"`
	ContentType  string `json:"contentType"`
	IsVR         bool   `json:"isVr"`
	Field        string `json:"field"`
	RawURL       string `json:"rawUrl"`
	URL          string `json:"url"`
	ProxiedVideo bool   `json:"proxiedVideo"`
	CacheHit     string `json:"cacheHit"` // ram | db | live
	ElapsedMs    int64  `json:"elapsedMs"`
}

// TestResult reports live FANZA connectivity & RTT for /admin diagnostics.
type TestResult struct {
	OK         bool   `json:"ok"`
	ElapsedMs  int64  `json:"elapsedMs"`
	ViaProxy   bool   `json:"viaProxy"`
	SampleCode string `json:"sampleCode"`
}

// BuiltinPrefixes contains 50+ empirically verified FANZA non-default prefixes & zero-padding rules.
// Standard direct studios (S1/Moodyz/IdeaPocket/Madonna/Attackers/etc.) use prefix="" & pad=5 automatically.
var BuiltinPrefixes = []media.TrailerPrefix{
	// SOD / Faleno / Dahlia / NaturalHigh / Rocket / Switch / SadisticVillage / Ienergy / SilkLabo / Dandy
	{Series: "STARS", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "START", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SDDE", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SDJS", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SDMU", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SDMM", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SDAB", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SDNM", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SDMF", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SDMT", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SDTH", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "STCV", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "DLDSS", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "FSDSS", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "FLNS", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "FAVR", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "NHVR", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "NHDTB", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "NHDTC", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "RCTD", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SW", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SVDVD", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SVSHA", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "IENF", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "IESP", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SILK", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "DANDY", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "MTALL", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "MSFH", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "OKB", Prefix: "1", Pad: 5, Source: "builtin"},
	// Numeric & h_xxx studio prefixes (including verified VR labels)
	{Series: "GVG", Prefix: "13", Pad: 5, Source: "builtin"},
	{Series: "DSVR", Prefix: "13", Pad: 5, Source: "builtin"},
	{Series: "SPRD", Prefix: "18", Pad: 5, Source: "builtin"},
	{Series: "T28", Prefix: "55", Pad: 5, Source: "builtin"},
	{Series: "TMAVR", Prefix: "55", Pad: 5, Source: "builtin"},
	{Series: "MCSR", Prefix: "57", Pad: 5, Source: "builtin"},
	{Series: "KMVR", Prefix: "84", Pad: 5, Source: "builtin"},
	{Series: "EXVR", Prefix: "84", Pad: 5, Source: "builtin"},
	{Series: "BZVR", Prefix: "84", Pad: 5, Source: "builtin"},
	{Series: "KBVR", Prefix: "84", Pad: 5, Source: "builtin"},
	{Series: "UMD", Prefix: "125", Pad: 5, Source: "builtin"},
	{Series: "NEO", Prefix: "433", Pad: 5, Source: "builtin"},
	{Series: "HODV", Prefix: "5642", Pad: 5, Source: "builtin"},
	{Series: "FERA", Prefix: "h_086", Pad: 5, Source: "builtin"},
	{Series: "XMOM", Prefix: "h_086", Pad: 5, Source: "builtin"},
	{Series: "JRZE", Prefix: "h_086", Pad: 5, Source: "builtin"},
	{Series: "MESU", Prefix: "h_086", Pad: 5, Source: "builtin"},
	{Series: "NACR", Prefix: "h_237", Pad: 5, Source: "builtin"},
	{Series: "HDKA", Prefix: "h_237", Pad: 5, Source: "builtin"},
	{Series: "SAN", Prefix: "h_796", Pad: 5, Source: "builtin"},
	{Series: "VRTM", Prefix: "h_910", Pad: 5, Source: "builtin"},
	{Series: "HZGD", Prefix: "h_1100", Pad: 5, Source: "builtin"},
	{Series: "OTIN", Prefix: "h_1133", Pad: 5, Source: "builtin"},
	{Series: "CRVR", Prefix: "h_1155", Pad: 5, Source: "builtin"},
	{Series: "MILK", Prefix: "h_1240", Pad: 5, Source: "builtin"},
	{Series: "TPVR", Prefix: "h_1256", Pad: 5, Source: "builtin"},
	{Series: "SKMJ", Prefix: "h_1324", Pad: 5, Source: "builtin"},
	{Series: "STSK", Prefix: "h_1605", Pad: 5, Source: "builtin"},
	{Series: "MAAN", Prefix: "h_1711", Pad: 5, Source: "builtin"},
	{Series: "DANDYA", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SKTH", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SUWK", Prefix: "1", Pad: 5, Source: "builtin"},
	{Series: "SPLY", Prefix: "1", Pad: 5, Source: "builtin"},
	// Non-5-digit padding
	{Series: "MFCS", Prefix: "", Pad: 3, Source: "builtin"},
	{Series: "ORECO", Prefix: "", Pad: 3, Source: "builtin"},
	{Series: "SPAY", Prefix: "", Pad: 3, Source: "builtin"},
	{Series: "SIRO", Prefix: "", Pad: 4, Source: "builtin"},
}

// MultiSeriesPrefixes lists VR/series labels that switched FANZA prefixes mid-catalog so Batch 1 tries ALL of them in 1 RTT.
var MultiSeriesPrefixes = map[string][]string{
	"KIWVR": {"", "h_1248"},
	"CRVR":  {"", "h_1155"},
	"EXVR":  {"84", ""},
	"DSVR":  {"13", ""},
}

type ramEntry struct {
	code        string
	contentID   string
	contentType string
	isVR        bool
	field       string
	rawURL      string
	noSample    bool
	expiresAt   time.Time
}

var trailerBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 64*1024)
		return &b
	},
}

// Resolver executes the 3-layer FANZA trailer pipeline backed by SQLite + RAM cache + singleflight.
type Resolver struct {
	store      *media.Store
	graphqlURL string
	httpClient *http.Client
	streamCli  *http.Client
	hotTTL     time.Duration

	mu                sync.RWMutex
	netCfg            NetworkConfig
	ramCache          map[string]ramEntry
	proxyStreamClis   map[string]*http.Client
	forwardClients    map[string]*http.Client
	forwardStreamClis map[string]*http.Client
	sf                singleflight.Group
}

func cloneBoundedTransport(idleTimeout time.Duration, forceH2 bool) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ResponseHeaderTimeout = 15 * time.Second
	tr.MaxIdleConns = 64
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = idleTimeout
	tr.ForceAttemptHTTP2 = forceH2
	return tr
}

// NewResolver constructs a trailer resolver, seeds built-in studio prefixes in SQLite, and pools HTTP/2 connections.
func NewResolver(store *media.Store, initialNet NetworkConfig) *Resolver {
	if store != nil {
		_ = store.SeedTrailerPrefixes(BuiltinPrefixes)
	}
	transport := cloneBoundedTransport(90*time.Second, true)
	streamTransport := cloneBoundedTransport(60*time.Second, true)
	return &Resolver{
		store:      store,
		graphqlURL: DefaultGraphQLURL,
		httpClient: &http.Client{Timeout: 15 * time.Second, Transport: transport},
		streamCli: &http.Client{
			Timeout:   0,
			Transport: streamTransport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				if !IsAllowedDMMVideoURL(req.URL.String()) {
					return errors.New("redirect to disallowed host blocked")
				}
				return nil
			},
		},
		hotTTL:            DefaultHotTTL,
		netCfg:            initialNet,
		ramCache:          make(map[string]ramEntry),
		proxyStreamClis:   make(map[string]*http.Client),
		forwardClients:    make(map[string]*http.Client),
		forwardStreamClis: make(map[string]*http.Client),
	}
}

// SetGraphQLURL overrides the upstream FANZA GraphQL URL (used in unit tests).
func (r *Resolver) SetGraphQLURL(u string) {
	r.mu.Lock()
	if strings.TrimSpace(u) != "" {
		r.graphqlURL = strings.TrimSpace(u)
	}
	r.mu.Unlock()
}

// Close releases idle HTTP connections across direct and pooled proxy clients on server shutdown.
func (r *Resolver) Close() {
	if r == nil {
		return
	}
	if r.httpClient != nil {
		r.httpClient.CloseIdleConnections()
	}
	if r.streamCli != nil {
		r.streamCli.CloseIdleConnections()
	}
	r.mu.Lock()
	for _, c := range r.forwardClients {
		if c != nil {
			c.CloseIdleConnections()
		}
	}
	r.forwardClients = make(map[string]*http.Client)
	for _, c := range r.forwardStreamClis {
		if c != nil {
			c.CloseIdleConnections()
		}
	}
	r.forwardStreamClis = make(map[string]*http.Client)
	for _, c := range r.proxyStreamClis {
		if c != nil {
			c.CloseIdleConnections()
		}
	}
	r.proxyStreamClis = make(map[string]*http.Client)
	r.mu.Unlock()
}

// UpdateNetworkConfig updates proxy settings live without restarting the server.
func (r *Resolver) UpdateNetworkConfig(cfg NetworkConfig) {
	r.mu.Lock()
	r.netCfg = NetworkConfig{
		ProxyURL:   strings.TrimSpace(cfg.ProxyURL),
		ProxyToken: strings.TrimSpace(cfg.ProxyToken),
		ProxyVideo: cfg.ProxyVideo,
	}
	r.mu.Unlock()
}

// NetworkConfig returns a snapshot of the active trailer network configuration.
func (r *Resolver) NetworkConfig() NetworkConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.netCfg
}

// InvalidateCode evicts a single code from the in-memory RAM cache (e.g. after manual DMM binding).
func (r *Resolver) InvalidateCode(rawCode string) {
	norm := media.NormalizeCode(rawCode)
	if norm == "" {
		return
	}
	r.mu.Lock()
	delete(r.ramCache, norm)
	r.mu.Unlock()
}

// ClearCache clears the in-memory hot cache and SQLite trailer URLs (or all learned data if full=true).
func (r *Resolver) ClearCache(full bool) (int64, error) {
	r.mu.Lock()
	r.ramCache = make(map[string]ramEntry)
	r.mu.Unlock()
	if r.store == nil {
		return 0, nil
	}
	return r.store.ClearTrailerCache(full)
}

// Stats returns combined SQLite + live RAM cache statistics.
func (r *Resolver) Stats() map[string]any {
	now := time.Now()
	r.mu.Lock()
	for k, v := range r.ramCache {
		if !v.expiresAt.After(now) {
			delete(r.ramCache, k)
		}
	}
	ramWarm := 0
	for _, v := range r.ramCache {
		if !v.noSample && v.rawURL != "" {
			ramWarm++
		}
	}
	r.mu.Unlock()

	var dbStats media.TrailerStats
	if r.store != nil {
		dbStats = r.store.TrailerStats()
	}
	return map[string]any{
		"items":           dbStats.Items,
		"warmUrls":        maxInt(dbStats.WarmURLs, ramWarm),
		"noSamples":       dbStats.NoSamples,
		"ramWarm":         ramWarm,
		"prefixes":        dbStats.Prefixes,
		"learnedPrefixes": dbStats.LearnedPrefixes,
	}
}

func splitCode(code string) (string, string, int, error) {
	m := reCodeSplit.FindStringSubmatch(strings.TrimSpace(code))
	if len(m) != 3 {
		return "", "", 0, fmt.Errorf("无法解析番号: %s", code)
	}
	n, err := strconv.Atoi(m[2])
	if err != nil {
		return "", "", 0, fmt.Errorf("无效番号数字: %s", code)
	}
	return strings.ToUpper(m[1]), m[2], n, nil
}

func formatFanzaID(series string, numInt int, prefix string, pad int) string {
	if pad <= 0 {
		pad = 5
	}
	digits := fmt.Sprintf("%0*d", pad, numInt)
	return strings.ToLower(strings.TrimSpace(prefix) + strings.TrimSpace(series) + digits)
}

func extractLearnedPrefix(series, contentID string) (string, int, bool) {
	sLow := strings.ToLower(strings.TrimSpace(series))
	idLow := strings.ToLower(strings.TrimSpace(contentID))
	if sLow == "" || idLow == "" {
		return "", 0, false
	}
	idx := strings.Index(idLow, sLow)
	if idx < 0 {
		return "", 0, false
	}
	prefix := idLow[:idx]
	digits := idLow[idx+len(sLow):]
	if !reValidPrefix.MatchString(prefix) || !reValidDigits.MatchString(digits) {
		return "", 0, false
	}
	return prefix, len(digits), true
}

func buildDirectContentIDs(series, rawNum string, numInt int, cachedCID string, pref *media.TrailerPrefix) []string {
	var out []string
	seen := make(map[string]struct{})
	push := func(id string) {
		clean := strings.ToLower(strings.TrimSpace(id))
		if clean == "" {
			return
		}
		if _, dup := seen[clean]; !dup {
			seen[clean] = struct{}{}
			out = append(out, clean)
		}
	}
	if cachedCID != "" {
		push(cachedCID)
	}
	if pref != nil {
		push(formatFanzaID(series, numInt, pref.Prefix, pref.Pad))
	}
	// Handle 3DSVR-1650 <-> 13dsvr01650 alias cleanly in Batch 1
	altSeries := series
	if len(series) >= 4 && series[0] >= '0' && series[0] <= '9' && strings.HasSuffix(series, "VR") {
		altSeries = series[1:]
		push(formatFanzaID(altSeries, numInt, "13", 5))
		push(formatFanzaID(altSeries, numInt, "", 5))
	}
	for _, extraPref := range MultiSeriesPrefixes[series] {
		push(formatFanzaID(series, numInt, extraPref, 5))
	}
	// Standard 5-digit direct ID (covers ~65%+ major studios)
	push(formatFanzaID(series, numInt, "", 5))
	// Common "1" prefix (SOD / Faleno / Dahlia / etc.) right in Batch 1
	push(formatFanzaID(series, numInt, "1", 5))
	// Natural 3/4-digit unpadded IDs (amateur / indie series like mfcs172 / siro4723)
	rawDigits := strconv.Itoa(numInt)
	if len(rawDigits) >= 3 && len(rawDigits) < 5 {
		push(strings.ToLower(series) + rawDigits)
	}
	_ = rawNum
	return out
}

// isMatchingFanzaContent verifies FANZA content matches the requested code,
// tolerating leading-digit maker prefixes (e.g. 3DSVR-1650 <-> DSVR-1650) and empty makerContentId fallbacks.
func isMatchingFanzaContent(det *fanzaDetail, normCode, series string, numInt int) bool {
	if det == nil {
		return false
	}
	canonTarget := media.CanonicalCodeKey(normCode)
	maker := strings.TrimSpace(det.MakerContentID)
	if maker != "" {
		if media.CanonicalCodeKey(maker) == canonTarget {
			return true
		}
		// Match leading-digit VR studio aliases: e.g. maker "3DSVR-1650" vs target "DSVR-1650" (or vice versa)
		mSeries, _, mNum, mErr := splitCode(media.NormalizeCode(maker))
		if mErr == nil && mNum == numInt {
			trimLeadDigit := func(s string) string {
				i := 0
				for i < len(s) && s[i] >= '0' && s[i] <= '9' {
					i++
				}
				return s[i:]
			}
			tBase := trimLeadDigit(series)
			mBase := trimLeadDigit(mSeries)
			if len(tBase) >= 2 && tBase == mBase {
				return true
			}
		}
		return false
	}
	// Fallback when FANZA leaves makerContentId empty: verify contentId ends strictly with <series>0*<numInt>
	idLow := strings.ToLower(strings.TrimSpace(det.ID))
	sLow := strings.ToLower(series)
	idx := strings.LastIndex(idLow, sLow)
	if idx < 0 {
		return false
	}
	tail := idLow[idx+len(sLow):]
	if !reValidDigits.MatchString(tail) {
		return false
	}
	tailNum, err := strconv.Atoi(tail)
	return err == nil && tailNum == numInt
}

func isForwardProxyURL(raw, proxyToken string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "{url}") {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "socks5", "socks5h":
		return true
	case "http", "https":
		if strings.TrimSpace(proxyToken) != "" {
			return false
		}
		if u.Path != "" && u.Path != "/" {
			return false
		}
		if u.RawQuery != "" {
			return false
		}
		if u.User != nil {
			return true
		}
		switch u.Port() {
		case "7890", "7891", "7897", "1080", "1081", "10808", "10809", "20170", "20171", "20172", "3128", "8118", "8888", "9090":
			return true
		}
	}
	return false
}

func buildForwardProxyTransport(proxyRaw string, idleTimeout time.Duration) (*http.Transport, error) {
	pu, err := url.Parse(strings.TrimSpace(proxyRaw))
	if err != nil || pu.Host == "" {
		return nil, fmt.Errorf("invalid forward proxy url")
	}
	tr := cloneBoundedTransport(idleTimeout, true)
	switch strings.ToLower(pu.Scheme) {
	case "http", "https":
		tr.Proxy = http.ProxyURL(pu)
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if pu.User != nil {
			pw, _ := pu.User.Password()
			auth = &proxy.Auth{User: pu.User.Username(), Password: pw}
		}
		baseDialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
		socksDialer, err := proxy.SOCKS5("tcp", pu.Host, auth, baseDialer)
		if err != nil {
			return nil, fmt.Errorf("configure socks5 proxy: %w", err)
		}
		tr.Proxy = nil
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if cd, ok := socksDialer.(proxy.ContextDialer); ok {
				return cd.DialContext(ctx, network, addr)
			}
			return socksDialer.Dial(network, addr)
		}
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", pu.Scheme)
	}
	return tr, nil
}

func (r *Resolver) getForwardHTTPClient(proxyRaw string) (*http.Client, error) {
	key := strings.TrimSpace(proxyRaw)
	r.mu.RLock()
	if c, ok := r.forwardClients[key]; ok {
		r.mu.RUnlock()
		return c, nil
	}
	r.mu.RUnlock()
	tr, err := buildForwardProxyTransport(key, 90*time.Second)
	if err != nil {
		return nil, err
	}
	c := &http.Client{Timeout: 15 * time.Second, Transport: tr}
	r.mu.Lock()
	if existing, ok := r.forwardClients[key]; ok {
		r.mu.Unlock()
		tr.CloseIdleConnections()
		return existing, nil
	}
	if len(r.forwardClients) >= 16 {
		for _, old := range r.forwardClients {
			if old != nil {
				old.CloseIdleConnections()
			}
		}
		r.forwardClients = make(map[string]*http.Client)
	}
	r.forwardClients[key] = c
	r.mu.Unlock()
	return c, nil
}

func (r *Resolver) getForwardStreamClient(proxyRaw string) (*http.Client, error) {
	key := strings.TrimSpace(proxyRaw)
	r.mu.RLock()
	if c, ok := r.forwardStreamClis[key]; ok {
		r.mu.RUnlock()
		return c, nil
	}
	r.mu.RUnlock()
	tr, err := buildForwardProxyTransport(key, 60*time.Second)
	if err != nil {
		return nil, err
	}
	c := &http.Client{
		Timeout:   0,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if !IsAllowedDMMVideoURL(req.URL.String()) {
				return errors.New("redirect to disallowed host blocked")
			}
			return nil
		},
	}
	r.mu.Lock()
	if existing, ok := r.forwardStreamClis[key]; ok {
		r.mu.Unlock()
		tr.CloseIdleConnections()
		return existing, nil
	}
	if len(r.forwardStreamClis) >= 16 {
		for _, old := range r.forwardStreamClis {
			if old != nil {
				old.CloseIdleConnections()
			}
		}
		r.forwardStreamClis = make(map[string]*http.Client)
	}
	r.forwardStreamClis[key] = c
	r.mu.Unlock()
	return c, nil
}

func (r *Resolver) buildGraphQLTarget(net NetworkConfig) string {
	r.mu.RLock()
	baseGraphQL := r.graphqlURL
	r.mu.RUnlock()
	proxyURL := strings.TrimSpace(net.ProxyURL)
	if proxyURL == "" || isForwardProxyURL(proxyURL, net.ProxyToken) {
		return baseGraphQL
	}
	if strings.Contains(proxyURL, "{url}") {
		return strings.ReplaceAll(proxyURL, "{url}", url.QueryEscape(baseGraphQL))
	}
	clean := reTrailingSlsh.ReplaceAllString(proxyURL, "")
	if reGraphQLTail.MatchString(clean) {
		return clean
	}
	return clean + "/graphql"
}

func buildClientVideoURL(rawURL, serverBaseURL string, net NetworkConfig) (string, bool) {
	if !net.ProxyVideo || strings.TrimSpace(rawURL) == "" {
		return rawURL, false
	}
	base := strings.TrimRight(strings.TrimSpace(serverBaseURL), "/")
	lowBase := strings.ToLower(base)
	isSecureServer := strings.HasPrefix(lowBase, "https://") ||
		strings.HasPrefix(lowBase, "http://127.0.0.1") ||
		strings.HasPrefix(lowBase, "http://localhost")

	// When the server is plain HTTP on a LAN IP, Chrome on https://javdb.com blocks mixed-content <video>.
	// If the user configured a tokenless HTTPS reverse proxy (e.g. Cloudflare Worker), emit its HTTPS video URL directly!
	if !isSecureServer && !isForwardProxyURL(net.ProxyURL, net.ProxyToken) && strings.HasPrefix(strings.ToLower(strings.TrimSpace(net.ProxyURL)), "https://") && strings.TrimSpace(net.ProxyToken) == "" {
		if strings.Contains(net.ProxyURL, "{url}") {
			return strings.ReplaceAll(net.ProxyURL, "{url}", url.QueryEscape(rawURL)), true
		}
		pBase := reGraphQLTail.ReplaceAllString(reTrailingSlsh.ReplaceAllString(strings.TrimSpace(net.ProxyURL), ""), "")
		return pBase + "/video?url=" + url.QueryEscape(rawURL), true
	}
	if base != "" {
		return base + "/api/trailer/video?url=" + url.QueryEscape(rawURL), true
	}
	return rawURL, false
}

// IsAllowedDMMVideoURL strictly validates that a target preview URL is HTTPS on *.dmm.co.jp / *.dmm.com (anti-SSRF).
func IsAllowedDMMVideoURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return false
	}
	if parsed.User != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "" {
		return false
	}
	return reAllowedDMM.MatchString(host)
}

type fanzaMovie struct {
	HighestMovieURL string `json:"highestMovieUrl"`
}

type fanzaSampleFlags struct {
	HasVR bool `json:"hasVr"`
	Has2D bool `json:"has2d"`
}

type fanzaDetail struct {
	ID             string            `json:"id"`
	MakerContentID string            `json:"makerContentId"`
	ContentType    string            `json:"contentType"`
	SampleMovie    *fanzaSampleFlags `json:"sampleMovie"`
	Sample2DMovie  *fanzaMovie       `json:"sample2DMovie"`
	SampleVRMovie  *fanzaMovie       `json:"sampleVRMovie"`
}

func (r *Resolver) postGraphQL(ctx context.Context, query string, variables map[string]any, net NetworkConfig) (map[string]json.RawMessage, error) {
	fwdProxy := isForwardProxyURL(net.ProxyURL, net.ProxyToken)
	client := r.httpClient
	if fwdProxy {
		var cErr error
		client, cErr = r.getForwardHTTPClient(net.ProxyURL)
		if cErr != nil {
			return nil, cErr
		}
	}
	targetURL := r.buildGraphQLTarget(net)
	reqBody, err := json.Marshal(map[string]any{
		"query":     query,
		"variables": variables,
	})
	if err != nil {
		return nil, err
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(reqBody))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
		if net.ProxyURL == "" || fwdProxy {
			req.Header.Set("Referer", "https://video.dmm.co.jp/")
			req.Header.Set("Fanza-Device", "BROWSER")
		} else if net.ProxyToken != "" {
			req.Header.Set("Authorization", "Bearer "+net.ProxyToken)
		}

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			if net.ProxyURL != "" {
				return nil, fmt.Errorf("预告代理鉴权失败（HTTP %d），请检查代理 Token", resp.StatusCode)
			}
			return nil, fmt.Errorf("FANZA 拒绝访问（HTTP %d），可在 /admin 中配置预告代理", resp.StatusCode)
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("FANZA GraphQL HTTP %d", resp.StatusCode)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("FANZA GraphQL HTTP %d", resp.StatusCode)
		}

		var envelope struct {
			Data   map[string]json.RawMessage `json:"data"`
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(bodyBytes, &envelope); err != nil {
			return nil, fmt.Errorf("FANZA GraphQL 返回格式异常")
		}
		if len(envelope.Data) > 0 {
			return envelope.Data, nil
		}
		if len(envelope.Errors) > 0 {
			var msgs []string
			for _, e := range envelope.Errors {
				if e.Message != "" {
					msgs = append(msgs, e.Message)
				}
			}
			return nil, fmt.Errorf("FANZA GraphQL 错误: %s", strings.Join(msgs, "; "))
		}
		return map[string]json.RawMessage{}, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("FANZA GraphQL 请求失败")
}

func (r *Resolver) fetchDetailsBatch(ctx context.Context, ids []string, net NetworkConfig) ([]*fanzaDetail, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var varDefs, fields []string
	vars := make(map[string]any, len(ids))
	for i, id := range ids {
		varDefs = append(varDefs, fmt.Sprintf("$id%d: ID!", i))
		fields = append(fields, fmt.Sprintf("c%d: ppvContent(id: $id%d) { %s }", i, i, fanzaContentFields))
		vars[fmt.Sprintf("id%d", i)] = id
	}
	query := fmt.Sprintf("query BatchContent(%s) { %s }", strings.Join(varDefs, ", "), strings.Join(fields, "\n"))
	data, err := r.postGraphQL(ctx, query, vars, net)
	if err != nil {
		return nil, err
	}
	out := make([]*fanzaDetail, 0, len(ids))
	for i := range ids {
		raw, ok := data[fmt.Sprintf("c%d", i)]
		if !ok || len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var det fanzaDetail
		if err := json.Unmarshal(raw, &det); err == nil && det.ID != "" {
			out = append(out, &det)
		}
	}
	return out, nil
}

func (r *Resolver) searchCandidatesBatch(ctx context.Context, words []string, net NetworkConfig) ([]string, error) {
	if len(words) == 0 {
		return nil, nil
	}
	var varDefs, fields []string
	vars := make(map[string]any, len(words))
	for i, w := range words {
		varDefs = append(varDefs, fmt.Sprintf("$w%d: String!", i))
		fields = append(fields, fmt.Sprintf(`s%d: legacySearchPPV(limit: 12, offset: 0, sort: RECOMMENDED, queryWord: $w%d, includeExplicit: true, excludeUndelivered: false) { result { contents { id } } }`, i, i))
		vars[fmt.Sprintf("w%d", i)] = w
	}
	query := fmt.Sprintf("query BatchSearch(%s) { %s }", strings.Join(varDefs, ", "), strings.Join(fields, "\n"))
	data, err := r.postGraphQL(ctx, query, vars, net)
	if err != nil {
		return nil, err
	}
	var ids []string
	seen := make(map[string]struct{})
	for i := range words {
		raw, ok := data[fmt.Sprintf("s%d", i)]
		if !ok || len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var box struct {
			Result struct {
				Contents []struct {
					ID string `json:"id"`
				} `json:"contents"`
			} `json:"result"`
		}
		if err := json.Unmarshal(raw, &box); err == nil {
			for _, it := range box.Result.Contents {
				cid := strings.TrimSpace(it.ID)
				low := strings.ToLower(cid)
				if cid != "" {
					if _, dup := seen[low]; !dup {
						seen[low] = struct{}{}
						ids = append(ids, cid)
					}
				}
			}
		}
	}
	return ids, nil
}

func pickPreviewURL(det *fanzaDetail) (rawURL, field string, isVR bool, err error) {
	if det == nil {
		return "", "", false, errors.New("空的预告元数据")
	}
	if det.SampleVRMovie != nil && strings.TrimSpace(det.SampleVRMovie.HighestMovieURL) != "" {
		return strings.TrimSpace(det.SampleVRMovie.HighestMovieURL), "sampleVRMovie.highestMovieUrl", true, nil
	}
	if det.Sample2DMovie != nil && strings.TrimSpace(det.Sample2DMovie.HighestMovieURL) != "" {
		isVRType := strings.EqualFold(strings.TrimSpace(det.ContentType), "VR")
		return strings.TrimSpace(det.Sample2DMovie.HighestMovieURL), "sample2DMovie.highestMovieUrl", isVRType, nil
	}
	return "", "", false, fmt.Errorf("%s（%s）没有可用的预告地址", det.ID, det.ContentType)
}

func (r *Resolver) saveRAMEntry(code string, entry ramEntry) {
	r.mu.Lock()
	if len(r.ramCache) >= maxRAMEntries {
		now := time.Now()
		for k, v := range r.ramCache {
			if !v.expiresAt.After(now) {
				delete(r.ramCache, k)
			}
		}
		if len(r.ramCache) >= maxRAMEntries {
			evict := len(r.ramCache) - maxRAMEntries + 100
			for k := range r.ramCache {
				delete(r.ramCache, k)
				evict--
				if evict <= 0 {
					break
				}
			}
		}
	}
	r.ramCache[code] = entry
	r.mu.Unlock()
}

// Resolve runs the 3-layer FANZA trailer pipeline with RAM + SQLite caching and singleflight deduplication.
func (r *Resolver) Resolve(ctx context.Context, rawCode, serverBaseURL string, forceRefresh bool) (*Result, error) {
	started := time.Now()
	norm := media.NormalizeCode(rawCode)
	if norm == "" {
		return nil, fmt.Errorf("无效番号: %q", rawCode)
	}
	net := r.NetworkConfig()
	now := time.Now()

	// Layer 0a: Hot RAM cache (<1ms), including 24h official no-sample short-circuit
	if !forceRefresh {
		r.mu.RLock()
		entry, ok := r.ramCache[norm]
		r.mu.RUnlock()
		if ok && entry.expiresAt.After(now) {
			if entry.noSample {
				return nil, &NoSampleError{Code: norm, ContentID: entry.contentID, IsVR: entry.isVR}
			}
			if entry.rawURL != "" {
				u, proxied := buildClientVideoURL(entry.rawURL, serverBaseURL, net)
				return &Result{
					Code:         entry.code,
					ContentID:    entry.contentID,
					ContentType:  entry.contentType,
					IsVR:         entry.isVR,
					Field:        entry.field,
					RawURL:       entry.rawURL,
					URL:          u,
					ProxiedVideo: proxied,
					CacheHit:     "ram",
					ElapsedMs:    time.Since(started).Milliseconds(),
				}, nil
			}
		}
	}

	// Layer 0b: SQLite hot video URL or 24h no-sample hit (<2ms)
	var cachedCID string
	if r.store != nil {
		if item, ok := r.store.GetTrailerItem(norm); ok {
			cachedCID = item.ContentID
			if !forceRefresh && item.VideoURL == NoSampleSentinel && item.URLExpiresAt > now.Unix() {
				r.saveRAMEntry(norm, ramEntry{
					code:        norm,
					contentID:   item.ContentID,
					contentType: item.ContentType,
					isVR:        item.IsVR,
					noSample:    true,
					expiresAt:   time.Unix(item.URLExpiresAt, 0),
				})
				return nil, &NoSampleError{Code: norm, ContentID: item.ContentID, IsVR: item.IsVR}
			}
			if !forceRefresh && item.VideoURL != "" && item.VideoURL != NoSampleSentinel && item.URLExpiresAt > now.Unix()+30 {
				field := "sample2DMovie.highestMovieUrl"
				if item.IsVR {
					field = "sampleVRMovie.highestMovieUrl"
				}
				entry := ramEntry{
					code:        norm,
					contentID:   item.ContentID,
					contentType: item.ContentType,
					isVR:        item.IsVR,
					field:       field,
					rawURL:      item.VideoURL,
					expiresAt:   time.Unix(item.URLExpiresAt, 0),
				}
				r.saveRAMEntry(norm, entry)
				u, proxied := buildClientVideoURL(item.VideoURL, serverBaseURL, net)
				return &Result{
					Code:         norm,
					ContentID:    item.ContentID,
					ContentType:  item.ContentType,
					IsVR:         item.IsVR,
					Field:        field,
					RawURL:       item.VideoURL,
					URL:          u,
					ProxiedVideo: proxied,
					CacheHit:     "db",
					ElapsedMs:    time.Since(started).Milliseconds(),
				}, nil
			}
		}
	}

	ch := r.sf.DoChan(norm, func() (any, error) {
		callCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		series, rawNum, numInt, err := splitCode(norm)
		if err != nil {
			return nil, err
		}
		var knownPref *media.TrailerPrefix
		if r.store != nil {
			if p, ok := r.store.GetTrailerPrefix(series); ok {
				knownPref = &p
			}
		}

		checked := make(map[string]struct{})
		var errs []string

		matchBatch := func(details []*fanzaDetail) (*ramEntry, *NoSampleError) {
			var noSampleMatch *NoSampleError
			for _, det := range details {
				if det == nil {
					continue
				}
				if !isMatchingFanzaContent(det, norm, series, numInt) {
					continue
				}
				rawURL, field, isVR, pErr := pickPreviewURL(det)
				if pErr != nil {
					// Record exact match whose official FANZA record has neither VR nor 2D sample video!
					detIsVR := strings.EqualFold(strings.TrimSpace(det.ContentType), "VR") || media.DetectIsVR(norm, det.ID)
					if noSampleMatch == nil {
						noSampleMatch = &NoSampleError{Code: norm, ContentID: det.ID, IsVR: detIsVR}
						exp := time.Now().Add(NoSampleCacheTTL)
						r.saveRAMEntry(norm, ramEntry{
							code:        norm,
							contentID:   det.ID,
							contentType: det.ContentType,
							isVR:        detIsVR,
							noSample:    true,
							expiresAt:   exp,
						})
						if r.store != nil {
							_ = r.store.UpsertTrailerItem(media.TrailerItem{
								Code:         norm,
								ContentID:    det.ID,
								ContentType:  det.ContentType,
								IsVR:         detIsVR,
								VideoURL:     NoSampleSentinel,
								URLExpiresAt: exp.Unix(),
							})
							if pref, pad, ok := extractLearnedPrefix(series, det.ID); ok {
								_ = r.store.UpsertTrailerPrefix(media.TrailerPrefix{
									Series: series,
									Prefix: pref,
									Pad:    pad,
									Source: "learned",
								})
							}
						}
					}
					continue
				}
				exp := time.Now().Add(r.hotTTL)
				entry := ramEntry{
					code:        norm,
					contentID:   det.ID,
					contentType: det.ContentType,
					isVR:        isVR,
					field:       field,
					rawURL:      rawURL,
					expiresAt:   exp,
				}
				r.saveRAMEntry(norm, entry)
				if r.store != nil {
					_ = r.store.UpsertTrailerItem(media.TrailerItem{
						Code:         norm,
						ContentID:    det.ID,
						ContentType:  det.ContentType,
						IsVR:         isVR,
						VideoURL:     rawURL,
						URLExpiresAt: exp.Unix(),
					})
					if pref, pad, ok := extractLearnedPrefix(series, det.ID); ok {
						_ = r.store.UpsertTrailerPrefix(media.TrailerPrefix{
							Series: series,
							Prefix: pref,
							Pad:    pad,
							Source: "learned",
						})
					}
				}
				return &entry, nil
			}
			return nil, noSampleMatch
		}

		// Layer 1: Single batched ppvContent alias query (cached CID + learned/builtin/multi prefixes + direct + 1-prefix)
		directIDs := buildDirectContentIDs(series, rawNum, numInt, cachedCID, knownPref)
		for _, id := range directIDs {
			checked[strings.ToLower(id)] = struct{}{}
		}
		if len(directIDs) > 0 {
			details, bErr := r.fetchDetailsBatch(callCtx, directIDs, net)
			if bErr != nil {
				errs = append(errs, bErr.Error())
			} else if hit, noSample := matchBatch(details); hit != nil {
				return hit, nil
			} else if noSample != nil {
				// Official record confirmed hasVr=false & has2d=false -> short-circuit immediately!
				return nil, noSample
			}
		}

		// Layer 2: Single batched multi-keyword legacySearchPPV (only on Layer 1 miss)
		words := []string{
			fmt.Sprintf("%s %d", series, numInt),
			fmt.Sprintf("%s-%s", series, rawNum),
			fmt.Sprintf("%s %05d", series, numInt),
		}
		var candIDs []string
		searched, sErr := r.searchCandidatesBatch(callCtx, words, net)
		if sErr != nil {
			errs = append(errs, sErr.Error())
		} else {
			for _, id := range searched {
				low := strings.ToLower(id)
				if _, seen := checked[low]; seen {
					continue
				}
				checked[low] = struct{}{}
				candIDs = append(candIDs, id)
				if len(candIDs) >= 16 {
					break
				}
			}
		}

		// Layer 3: Single batched detail check for all search candidates
		if len(candIDs) > 0 {
			details, bErr := r.fetchDetailsBatch(callCtx, candIDs, net)
			if bErr != nil {
				errs = append(errs, bErr.Error())
			} else if hit, noSample := matchBatch(details); hit != nil {
				return hit, nil
			} else if noSample != nil {
				return nil, noSample
			}
		}

		if len(errs) > 0 {
			if len(errs) > 2 {
				errs = errs[:2]
			}
			return nil, fmt.Errorf("没有找到 %s 的 FANZA 预告：%s", norm, strings.Join(errs, "; "))
		}
		return nil, fmt.Errorf("没有找到 %s 的 FANZA 预告", norm)
	})
	var val any
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		val = res.Val
	}
	entry := val.(*ramEntry)
	u, proxied := buildClientVideoURL(entry.rawURL, serverBaseURL, net)
	return &Result{
		Code:         entry.code,
		ContentID:    entry.contentID,
		ContentType:  entry.contentType,
		IsVR:         entry.isVR,
		Field:        entry.field,
		RawURL:       entry.rawURL,
		URL:          u,
		ProxiedVideo: proxied,
		CacheHit:     "live",
		ElapsedMs:    time.Since(started).Milliseconds(),
	}, nil
}

// BuildCachedResult constructs a Result directly from a pre-fetched SQLite TrailerItem without re-querying DB.
func (r *Resolver) BuildCachedResult(item media.TrailerItem, serverBaseURL string) *Result {
	if item.VideoURL == "" || item.VideoURL == NoSampleSentinel {
		return nil
	}
	net := r.NetworkConfig()
	u, proxied := buildClientVideoURL(item.VideoURL, serverBaseURL, net)
	field := "sample2DMovie"
	if item.IsVR {
		field = "sampleVRMovie"
	}
	return &Result{
		Code:         item.Code,
		ContentID:    item.ContentID,
		ContentType:  item.ContentType,
		IsVR:         item.IsVR,
		Field:        field,
		RawURL:       item.VideoURL,
		URL:          u,
		ProxiedVideo: proxied,
		CacheHit:     "db",
	}
}

// TestConnection checks live FANZA GraphQL reachability (either direct or through configured proxy).
func (r *Resolver) TestConnection(ctx context.Context, override *NetworkConfig) (*TestResult, error) {
	started := time.Now()
	net := r.NetworkConfig()
	if override != nil {
		net = *override
	}
	details, err := r.fetchDetailsBatch(ctx, []string{"jur00963"}, net)
	if err != nil {
		return nil, err
	}
	if len(details) == 0 || details[0] == nil {
		return nil, errors.New("接口可达，但未返回有效作品数据（可能受地区 IP 限制）")
	}
	sample := details[0].MakerContentID
	if sample == "" {
		sample = details[0].ID
	}
	return &TestResult{
		OK:         true,
		ElapsedMs:  time.Since(started).Milliseconds(),
		ViaProxy:   net.ProxyURL != "",
		SampleCode: sample,
	}, nil
}

// ProxyVideo streams a DMM preview MP4 with Range + CORS headers, strictly restricted to *.dmm.co.jp / *.dmm.com.
func (r *Resolver) ProxyVideo(w http.ResponseWriter, req *http.Request, rawVideoURL string) {
	clean := strings.TrimSpace(rawVideoURL)
	if !IsAllowedDMMVideoURL(clean) {
		http.Error(w, "disallowed video host", http.StatusForbidden)
		return
	}
	net := r.NetworkConfig()
	fwdProxy := isForwardProxyURL(net.ProxyURL, net.ProxyToken)
	upstreamURL := clean
	useProxyAuth := false
	if net.ProxyURL != "" && !fwdProxy {
		if strings.Contains(net.ProxyURL, "{url}") {
			upstreamURL = strings.ReplaceAll(net.ProxyURL, "{url}", url.QueryEscape(clean))
		} else {
			base := reGraphQLTail.ReplaceAllString(reTrailingSlsh.ReplaceAllString(net.ProxyURL, ""), "")
			upstreamURL = base + "/video?url=" + url.QueryEscape(clean)
		}
		useProxyAuth = net.ProxyToken != ""
	}

	upReq, err := http.NewRequestWithContext(req.Context(), req.Method, upstreamURL, nil)
	if err != nil {
		http.Error(w, "invalid upstream url", http.StatusBadGateway)
		return
	}
	if rng := req.Header.Get("Range"); rng != "" {
		upReq.Header.Set("Range", rng)
	}
	upReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	if useProxyAuth {
		upReq.Header.Set("Authorization", "Bearer "+net.ProxyToken)
	}

	client := r.streamCli
	if fwdProxy {
		fc, fErr := r.getForwardStreamClient(net.ProxyURL)
		if fErr != nil {
			http.Error(w, fmt.Sprintf("proxy config failed: %v", fErr), http.StatusBadGateway)
			return
		}
		client = fc
	} else if net.ProxyURL != "" {
		proxyHost := ""
		if pu, pErr := url.Parse(strings.TrimSpace(net.ProxyURL)); pErr == nil {
			proxyHost = strings.ToLower(pu.Hostname())
		}
		client = r.getProxyStreamClient(proxyHost)
	}
	upResp, err := client.Do(upReq)
	if err != nil {
		http.Error(w, fmt.Sprintf("upstream video failed: %v", err), http.StatusBadGateway)
		return
	}
	defer upResp.Body.Close()

	rawCT := strings.TrimSpace(upResp.Header.Get(hdrContentType))
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(rawCT, ";")[0]))
	switch mediaType {
	case "text/html", "application/xhtml+xml", "image/svg+xml", "text/xml", "application/xml", "text/javascript", "application/javascript":
		http.Error(w, "unsafe upstream content-type", http.StatusBadGateway)
		return
	}

	for _, hdr := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := upResp.Header.Get(hdr); v != "" {
			w.Header().Set(hdr, v)
		}
	}
	if w.Header().Get(hdrContentType) == "" {
		w.Header().Set(hdrContentType, "video/mp4")
	}
	if w.Header().Get("Accept-Ranges") == "" {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.WriteHeader(upResp.StatusCode)
	if req.Method == http.MethodHead {
		return
	}
	bp := trailerBufPool.Get().(*[]byte)
	defer trailerBufPool.Put(bp)
	_, _ = io.CopyBuffer(w, upResp.Body, *bp)
}

const hdrContentType = "Content-Type"

func (r *Resolver) getProxyStreamClient(proxyHost string) *http.Client {
	r.mu.RLock()
	if c, ok := r.proxyStreamClis[proxyHost]; ok {
		r.mu.RUnlock()
		return c
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.proxyStreamClis[proxyHost]; ok {
		return c
	}
	if len(r.proxyStreamClis) >= 16 {
		r.proxyStreamClis = make(map[string]*http.Client)
	}
	c := &http.Client{
		Timeout:   0,
		Transport: r.streamCli.Transport,
		CheckRedirect: func(nextReq *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if nextReq.URL == nil || (!strings.EqualFold(nextReq.URL.Scheme, "https") && !strings.EqualFold(nextReq.URL.Scheme, "http")) {
				return errors.New("redirect to disallowed scheme blocked")
			}
			h := strings.ToLower(nextReq.URL.Hostname())
			if h != proxyHost && !IsAllowedDMMVideoURL(nextReq.URL.String()) {
				return errors.New("redirect to disallowed host blocked")
			}
			return nil
		},
	}
	r.proxyStreamClis[proxyHost] = c
	return c
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
