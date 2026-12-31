package avscan

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	DefaultBaseURL           = "https://avscan.cc"
	DefaultTimeoutSec        = 30
	MinTimeoutSec            = 5
	MaxTimeoutSec            = 120
	DefaultMaxSide           = 1024
	MinMaxSide               = 256
	MaxMaxSide               = 4096
	DefaultJPEGQuality       = 85
	MinJPEGQuality           = 50
	MaxJPEGQuality           = 98
	DefaultMaxUploadBytes    = int64(8 * 1024 * 1024)
	MaxAllowedUploadBytes    = int64(64 * 1024 * 1024)
	DefaultMaxVideos         = 5
	DefaultMaxFramesPerVideo = 4
	DefaultCacheTTLSec       = 3600
	DefaultHistoryLimit      = 200

	MetaKeySettings    = "avscan_settings_v1"
	MetaKeyThumbSecret = "avscan_thumb_secret_v1"

	maskedPasswordSentinel = "***"
)

var (
	// ErrInvalidInput marks client input or configuration validation errors.
	ErrInvalidInput = errors.New("avscan: invalid input")
	// ErrSSRFBlocked marks blocked private/internal URL fetch attempts.
	ErrSSRFBlocked = errors.New("avscan: blocked internal or non-public URL")
	// ErrInvalidThumbPath marks rejected thumbnail proxy paths.
	ErrInvalidThumbPath = errors.New("avscan: invalid thumbnail path")
)

// ValidationError wraps client-facing input validation errors (mapped to HTTP 400).
type ValidationError struct {
	Cause   error
	Message string
}

func (e *ValidationError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return ErrInvalidInput.Error()
}

func (e *ValidationError) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.Cause != nil {
		return e.Cause
	}
	return ErrInvalidInput
}

// RateLimitError indicates upstream HTTP 429 or an active local cooldown window.
type RateLimitError struct {
	StatusCode int
	RetryAfter time.Duration
	Detail     string
}

func (e *RateLimitError) Error() string {
	if e == nil {
		return ""
	}
	sec := int(e.RetryAfter.Round(time.Second).Seconds())
	if sec < 1 {
		sec = 1
	}
	if strings.TrimSpace(e.Detail) != "" {
		return fmt.Sprintf("avscan rate limited (%d): %s (retry after %ds)", e.StatusCode, strings.TrimSpace(e.Detail), sec)
	}
	return fmt.Sprintf("avscan rate limited (%d), retry after %ds", e.StatusCode, sec)
}

// UpstreamError represents a non-2xx HTTP error returned by the upstream avscan service.
type UpstreamError struct {
	StatusCode int
	Detail     string
}

func (e *UpstreamError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Detail) != "" {
		return fmt.Sprintf("avscan upstream error (%d): %s", e.StatusCode, strings.TrimSpace(e.Detail))
	}
	return fmt.Sprintf("avscan upstream error (%d)", e.StatusCode)
}

// Config controls avscan client behavior, image preprocessing, caching, and history retention.
type Config struct {
	BaseURL           string `json:"baseUrl"`
	ProxyURL          string `json:"proxyUrl,omitempty"`
	TimeoutSec        int    `json:"timeoutSec"`
	Compress          bool   `json:"compress"`
	MaxSide           int    `json:"maxSide"`
	JPEGQuality       int    `json:"jpegQuality"`
	MaxUploadBytes    int64  `json:"maxUploadBytes"`
	MaxVideos         int    `json:"maxVideos"`
	MaxFramesPerVideo int    `json:"maxFramesPerVideo"`
	CacheTTLSec       int    `json:"cacheTtlSec"`
	HistoryLimit      int    `json:"historyLimit"`
}

// ConfigPatch enables partial live updates without unintentionally clobbering unset fields or secrets.
type ConfigPatch struct {
	BaseURL           *string `json:"baseUrl"`
	ProxyURL          *string `json:"proxyUrl"`
	ClearProxyURL     bool    `json:"clearProxyUrl"`
	TimeoutSec        *int    `json:"timeoutSec"`
	Compress          *bool   `json:"compress"`
	MaxSide           *int    `json:"maxSide"`
	JPEGQuality       *int    `json:"jpegQuality"`
	MaxUploadBytes    *int64  `json:"maxUploadBytes"`
	MaxVideos         *int    `json:"maxVideos"`
	MaxFramesPerVideo *int    `json:"maxFramesPerVideo"`
	CacheTTLSec       *int    `json:"cacheTtlSec"`
	HistoryLimit      *int    `json:"historyLimit"`
}

// ConfigPublicView is a secret-safe view of Config suitable for /admin API responses.
type ConfigPublicView struct {
	BaseURL           string `json:"baseUrl"`
	ProxyURLMasked    string `json:"proxyUrlMasked"`
	ProxyAuthSet      bool   `json:"proxyAuthSet"`
	TimeoutSec        int    `json:"timeoutSec"`
	Compress          bool   `json:"compress"`
	MaxSide           int    `json:"maxSide"`
	JPEGQuality       int    `json:"jpegQuality"`
	MaxUploadBytes    int64  `json:"maxUploadBytes"`
	MaxVideos         int    `json:"maxVideos"`
	MaxFramesPerVideo int    `json:"maxFramesPerVideo"`
	CacheTTLSec       int    `json:"cacheTtlSec"`
	HistoryLimit      int    `json:"historyLimit"`
}

// DefaultConfig returns the recommended production defaults matching avscan.cc client rules.
func DefaultConfig() Config {
	return Config{
		BaseURL:           DefaultBaseURL,
		ProxyURL:          "",
		TimeoutSec:        DefaultTimeoutSec,
		Compress:          true,
		MaxSide:           DefaultMaxSide,
		JPEGQuality:       DefaultJPEGQuality,
		MaxUploadBytes:    DefaultMaxUploadBytes,
		MaxVideos:         DefaultMaxVideos,
		MaxFramesPerVideo: DefaultMaxFramesPerVideo,
		CacheTTLSec:       DefaultCacheTTLSec,
		HistoryLimit:      DefaultHistoryLimit,
	}
}

// PublicView converts Config to a public-safe view with any proxy userinfo password redacted.
func (c Config) PublicView() ConfigPublicView {
	masked, authSet := MaskProxyURL(c.ProxyURL)
	return ConfigPublicView{
		BaseURL:           c.BaseURL,
		ProxyURLMasked:    masked,
		ProxyAuthSet:      authSet,
		TimeoutSec:        c.TimeoutSec,
		Compress:          c.Compress,
		MaxSide:           c.MaxSide,
		JPEGQuality:       c.JPEGQuality,
		MaxUploadBytes:    c.MaxUploadBytes,
		MaxVideos:         c.MaxVideos,
		MaxFramesPerVideo: c.MaxFramesPerVideo,
		CacheTTLSec:       c.CacheTTLSec,
		HistoryLimit:      c.HistoryLimit,
	}
}

// SanitizeConfig clamps numeric ranges and normalizes BaseURL/ProxyURL safely.
func SanitizeConfig(in Config) Config {
	out := in

	out.BaseURL = strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
	if out.BaseURL == "" {
		out.BaseURL = DefaultBaseURL
	} else if err := ValidateBaseURL(out.BaseURL); err != nil {
		out.BaseURL = DefaultBaseURL
	}

	out.ProxyURL = strings.TrimSpace(out.ProxyURL)
	if out.ProxyURL != "" {
		if err := ValidateProxyURL(out.ProxyURL); err != nil {
			out.ProxyURL = ""
		}
	}

	if out.TimeoutSec <= 0 {
		out.TimeoutSec = DefaultTimeoutSec
	} else if out.TimeoutSec < MinTimeoutSec {
		out.TimeoutSec = MinTimeoutSec
	} else if out.TimeoutSec > MaxTimeoutSec {
		out.TimeoutSec = MaxTimeoutSec
	}

	if out.MaxSide <= 0 {
		out.MaxSide = DefaultMaxSide
	} else if out.MaxSide < MinMaxSide {
		out.MaxSide = MinMaxSide
	} else if out.MaxSide > MaxMaxSide {
		out.MaxSide = MaxMaxSide
	}

	if out.JPEGQuality <= 0 {
		out.JPEGQuality = DefaultJPEGQuality
	} else if out.JPEGQuality < MinJPEGQuality {
		out.JPEGQuality = MinJPEGQuality
	} else if out.JPEGQuality > MaxJPEGQuality {
		out.JPEGQuality = MaxJPEGQuality
	}

	if out.MaxUploadBytes <= 0 {
		out.MaxUploadBytes = DefaultMaxUploadBytes
	} else if out.MaxUploadBytes > MaxAllowedUploadBytes {
		out.MaxUploadBytes = MaxAllowedUploadBytes
	}

	if out.MaxVideos < 0 {
		out.MaxVideos = 0
	}
	if out.MaxFramesPerVideo < 0 {
		out.MaxFramesPerVideo = 0
	}
	if out.CacheTTLSec < 0 {
		out.CacheTTLSec = 0
	}
	if out.HistoryLimit < 0 {
		out.HistoryLimit = 0
	}

	return out
}

func normalizeInitConfig(in Config) Config {
	if in == (Config{}) {
		return DefaultConfig()
	}
	if strings.TrimSpace(in.BaseURL) == "" {
		in.BaseURL = DefaultBaseURL
	}
	if in.TimeoutSec == 0 {
		in.TimeoutSec = DefaultTimeoutSec
	}
	if in.MaxSide == 0 {
		in.MaxSide = DefaultMaxSide
	}
	if in.JPEGQuality == 0 {
		in.JPEGQuality = DefaultJPEGQuality
	}
	if in.MaxUploadBytes == 0 {
		in.MaxUploadBytes = DefaultMaxUploadBytes
	}
	if in.CacheTTLSec == 0 {
		in.CacheTTLSec = DefaultCacheTTLSec
	}
	if in.HistoryLimit == 0 {
		in.HistoryLimit = DefaultHistoryLimit
	}
	return SanitizeConfig(in)
}

// ValidateBaseURL verifies BaseURL is a valid http:// or https:// URL with a host.
func ValidateBaseURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return &ValidationError{Cause: ErrInvalidInput, Message: "invalid baseUrl"}
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return &ValidationError{Cause: ErrInvalidInput, Message: "baseUrl must use http:// or https://"}
	}
	if strings.TrimSpace(u.Host) == "" || strings.TrimSpace(u.Hostname()) == "" {
		return &ValidationError{Cause: ErrInvalidInput, Message: "baseUrl must include a host"}
	}
	if u.User != nil {
		return &ValidationError{Cause: ErrInvalidInput, Message: "baseUrl must not contain credentials"}
	}
	return nil
}

// ValidateProxyURL verifies ProxyURL is empty or a valid http/https/socks5/socks5h URL.
func ValidateProxyURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return &ValidationError{Cause: ErrInvalidInput, Message: "invalid proxyUrl"}
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return &ValidationError{Cause: ErrInvalidInput, Message: "proxyUrl scheme must be http, https, socks5, or socks5h"}
	}
	if strings.TrimSpace(u.Host) == "" || strings.TrimSpace(u.Hostname()) == "" {
		return &ValidationError{Cause: ErrInvalidInput, Message: "proxyUrl must include a host"}
	}
	return nil
}

// MaskProxyURL redacts any userinfo password in ProxyURL and reports whether proxy credentials are set.
func MaskProxyURL(raw string) (masked string, authSet bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", false
	}
	if u.User == nil {
		return u.String(), false
	}
	user := u.User.Username()
	_, hasPass := u.User.Password()
	authSet = user != "" || hasPass
	if !hasPass {
		return u.String(), authSet
	}

	uNoUser := *u
	uNoUser.User = nil
	full := uNoUser.String()
	prefix := u.Scheme + "://"
	rest := strings.TrimPrefix(full, prefix)
	userEnc := url.User(user).String()
	return prefix + userEnc + ":" + maskedPasswordSentinel + "@" + rest, authSet
}

func isMaskedPassword(pass string) bool {
	return pass == maskedPasswordSentinel || pass == "xxxxx" || pass == "******"
}

func sameProxyTarget(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// resolveProxyURLUpdate validates a new proxy URL and enforces host-change credential clearing:
//   - If the proxy host/scheme changed without new real credentials, any old credentials or masked
//     placeholders are dropped so secrets can never be exfiltrated to a new proxy host.
//   - If the proxy host/scheme stayed the same and the caller echoed the masked placeholder (or
//     omitted credentials), the existing credentials are preserved.
func resolveProxyURLUpdate(prevRaw, nextRaw string) (string, error) {
	nextRaw = strings.TrimSpace(nextRaw)
	if nextRaw == "" {
		return "", nil
	}
	if err := ValidateProxyURL(nextRaw); err != nil {
		return "", err
	}
	nextU, err := url.Parse(nextRaw)
	if err != nil {
		return "", &ValidationError{Cause: ErrInvalidInput, Message: "invalid proxyUrl"}
	}

	var prevU *url.URL
	if strings.TrimSpace(prevRaw) != "" {
		if pu, pErr := url.Parse(strings.TrimSpace(prevRaw)); pErr == nil {
			prevU = pu
		}
	}

	if sameProxyTarget(prevU, nextU) {
		if prevU != nil && prevU.User != nil {
			if nextU.User == nil {
				nextU.User = prevU.User
				return nextU.String(), nil
			}
			newPass, hasNewPass := nextU.User.Password()
			if hasNewPass && isMaskedPassword(newPass) {
				nextU.User = prevU.User
				return nextU.String(), nil
			}
		}
		// Even on same host without previous credentials, strip stray masked password sentinel.
		if nextU.User != nil {
			if newPass, hasNewPass := nextU.User.Password(); hasNewPass && isMaskedPassword(newPass) {
				nextU.User = nil
			}
		}
		return nextU.String(), nil
	}

	// Host or scheme changed: NEVER carry over old credentials, and clear any masked sentinel.
	if nextU.User != nil {
		newPass, hasNewPass := nextU.User.Password()
		if hasNewPass && isMaskedPassword(newPass) {
			nextU.User = nil
		}
	}
	return nextU.String(), nil
}

// MetaStore is a narrow key-value metadata store interface structurally matching *media.Store.
type MetaStore interface {
	GetMeta(key, def string) string
	SetMeta(key, value string) error
}

// CodeNormalizer normalizes raw video codes (e.g. "dvdms912" -> "DVDMS-912").
type CodeNormalizer func(raw string) string

// LibraryItem represents a matched file in the local media library.
type LibraryItem struct {
	PickCode string `json:"pickCode"`
	FileName string `json:"fileName"`
	Size     int64  `json:"size"`
	Path     string `json:"path"`
}

// LibraryLookup batch-resolves normalized video codes against the local library.
type LibraryLookup interface {
	LookupBatch(normCodes []string) map[string][]LibraryItem
}

// WorkSummary holds optional enriched metadata for a matched work.
type WorkSummary struct {
	Title       string   `json:"title,omitempty"`
	TitleZh     string   `json:"titleZh,omitempty"`
	CoverURL    string   `json:"coverUrl,omitempty"`
	ReleaseDate string   `json:"releaseDate,omitempty"`
	Actors      []string `json:"actors,omitempty"`
}

// MetadataLookup optionally resolves work summaries by normalized video code.
type MetadataLookup interface {
	GetSummary(normCode string) (WorkSummary, bool)
}

// FrameMatch represents a single matched video frame or cover returned by avscan.
type FrameMatch struct {
	ImageName     string  `json:"imageName"`
	Similarity    float64 `json:"similarity"`
	Tier          string  `json:"tier"`
	Timestamp     string  `json:"timestamp"`
	IsCover       bool    `json:"isCover"`
	ThumbPath     string  `json:"thumbPath"`
	ThumbURL      string  `json:"thumbUrl"`
	ProxyThumbURL string  `json:"proxyThumbUrl,omitempty"`
}

// WorkResult represents a matched video work and its top matching frames.
type WorkResult struct {
	VideoCode      string        `json:"videoCode"`
	NormalizedCode string        `json:"normalizedCode"`
	BestSimilarity float64       `json:"bestSimilarity"`
	Tier           string        `json:"tier"`
	Frames         []FrameMatch  `json:"frames"`
	InLibrary      bool          `json:"inLibrary"`
	LibraryItems   []LibraryItem `json:"libraryItems,omitempty"`
	Work           *WorkSummary  `json:"work,omitempty"`
}

// SearchResponse is the full enriched response for an avscan image search.
type SearchResponse struct {
	Results       []WorkResult    `json:"results"`
	Community     json.RawMessage `json:"community,omitempty"`
	ImageSHA256   string          `json:"imageSha256"`
	Filename      string          `json:"filename"`
	Compressed    bool            `json:"compressed"`
	OriginalBytes int             `json:"originalBytes"`
	UploadedBytes int             `json:"uploadedBytes"`
	Width         int             `json:"width"`
	Height        int             `json:"height"`
	Cached        bool            `json:"cached"`
	ElapsedMs     int64           `json:"elapsedMs"`
}

// SearchOptions customizes a single Search or SearchByURL call.
type SearchOptions struct {
	Force             bool
	Compress          *bool
	MaxVideos         int
	MaxFramesPerVideo int
	SaveHistory       *bool
	ThumbProxyBase    string
}

// DailyStats represents GET /stats/daily.
type DailyStats struct {
	Date  string `json:"date"`
	Count int64  `json:"count"`
}

// IndexedStats represents GET /stats/indexed.
type IndexedStats struct {
	TitleCount int64 `json:"title_count"`
	FrameCount int64 `json:"frame_count"`
}

// HotCode represents an entry from GET /stats/hot.
type HotCode struct {
	Code  string `json:"code"`
	Count int64  `json:"count"`
}

// CombinedStats aggregates daily, indexed, and hot stats.
type CombinedStats struct {
	Daily   *DailyStats   `json:"daily,omitempty"`
	Indexed *IndexedStats `json:"indexed,omitempty"`
	Hot     []HotCode     `json:"hot,omitempty"`
	Errors  []string      `json:"errors,omitempty"`
}

// TestConnectionResult describes the outcome of a connectivity probe against /stats/indexed.
type TestConnectionResult struct {
	OK        bool          `json:"ok"`
	BaseURL   string        `json:"baseUrl"`
	ElapsedMs int64         `json:"elapsedMs"`
	Indexed   *IndexedStats `json:"indexed,omitempty"`
	Error     string        `json:"error,omitempty"`
}

// HistoryRecord represents a persisted image search record in SQLite avscan_history.
type HistoryRecord struct {
	ID             int64        `json:"id"`
	ImageSHA256    string       `json:"imageSha256"`
	Filename       string       `json:"filename"`
	TopCode        string       `json:"topCode"`
	BestSimilarity float64      `json:"bestSimilarity"`
	ResultCount    int          `json:"resultCount"`
	Results        []WorkResult `json:"results"`
	CreatedAt      int64        `json:"createdAt"`
}

// PagedHistory is a paginated history listing.
type PagedHistory struct {
	Items    []HistoryRecord `json:"items"`
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"pageSize"`
}

var (
	reNormSep      = regexp.MustCompile(`[\s_]+`)
	reMultiHyphen  = regexp.MustCompile(`-{2,}`)
	reFC2Norm      = regexp.MustCompile(`^FC2-?PPV-?(\d+)$`)
	reCompactAlpha = regexp.MustCompile(`^([A-Z]{2,10})(\d{2,5})$`)
)

// DefaultNormalizeCode provides a clean uppercase/hyphen video code normalizer when no external
// CodeNormalizer is supplied.
func DefaultNormalizeCode(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = reNormSep.ReplaceAllString(s, "-")
	s = reMultiHyphen.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return ""
	}
	if m := reFC2Norm.FindStringSubmatch(s); len(m) == 2 {
		return "FC2-PPV-" + m[1]
	}
	if m := reCompactAlpha.FindStringSubmatch(s); len(m) == 3 {
		return m[1] + "-" + m[2]
	}
	return s
}
