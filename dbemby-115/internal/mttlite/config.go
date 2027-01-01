package mttlite

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

const AppVersion = "0.2.0"

const secretMaskPrefix = "****"

const (
	defaultOpenAIOrigin = "https://api.openai.com"
	defaultDeepLOrigin  = "https://api-free.deepl.com"
)

// ErrValidation indicates invalid user-supplied runtime settings.
var ErrValidation = errors.New("invalid settings")

// Bootstrap holds startup configuration loaded from environment variables or
// provided programmatically by an embedding application (e.g., dbemby-115).
type Bootstrap struct {
	ListenAddr      string `json:"listen_addr"`
	WebUIListenAddr string `json:"webui_listen_addr"`
	DataDir         string `json:"data_dir"`
	PublicBaseURL   string `json:"public_base_url"`
	AuthDisabled    bool   `json:"auth_disabled"`
	InitialUser     string `json:"initial_user"`
	InitialPass     string `json:"-"`
	APIKey          string `json:"-"`
	MetaTubeURL     string `json:"metatube_url"`
	MetaTubeToken   string `json:"-"`
	HTTPProxy       string `json:"http_proxy"`
	HTTPSProxy      string `json:"https_proxy"`
	DevMockMetaTube bool   `json:"dev_mock_metatube"`
	HMACSecret      string `json:"-"`
}

// RuntimeSettings holds mutable Lite-only runtime configuration persisted in SQLite.
// Plus-only organizer/watcher/washer/trash/subtitle/crop/audit/qb/notify fields are excluded.
type RuntimeSettings struct {
	MetaTubeURL              string            `json:"metatube_url"`
	MetaTubeToken            string            `json:"metatube_token"`
	ProxyURL                 string            `json:"proxy_url"`
	PublicBaseURL            string            `json:"public_base_url"`
	TranslateEnabled         bool              `json:"translate_enabled"`
	TranslateTitle           bool              `json:"translate_title"`
	TranslateSummary         bool              `json:"translate_summary"`
	TranslateTargetLang      string            `json:"translate_target_lang"`
	TranslatePrimaryEngine   string            `json:"translate_primary_engine"`
	TranslateFallbackEngine  string            `json:"translate_fallback_engine"`
	TranslateTimeoutSec      int               `json:"translate_timeout_sec"`
	TranslateOpenAIURL       string            `json:"translate_openai_url"`
	TranslateOpenAIKey       string            `json:"translate_openai_key"`
	TranslateOpenAIModel     string            `json:"translate_openai_model"`
	TranslateOpenAIPrompt    string            `json:"translate_openai_prompt"`
	TranslateDeepLKey        string            `json:"translate_deepl_key"`
	TranslateDeepLURL        string            `json:"translate_deepl_url"`
	TranslateGoogleKey       string            `json:"translate_google_key"`
	TranslateBaiduAppID      string            `json:"translate_baidu_app_id"`
	TranslateBaiduAppKey     string            `json:"translate_baidu_app_key"`
	TitleTemplate            string            `json:"title_template"`
	ActorSubstitutions       map[string]string `json:"actor_substitutions"`
	ProviderPriority         []string          `json:"provider_priority"`
	DisabledProviders        []string          `json:"disabled_providers"`
	ImageOverrideEnabled     bool              `json:"image_override_enabled"`
	ImagePrimaryRatio        float64           `json:"image_primary_ratio"`
	ImagePrimaryPos          float64           `json:"image_primary_pos"`
	ImageQuality             int               `json:"image_quality"`
	ImageAutoCrop            bool              `json:"image_auto_crop"`
	ImageBadgeURL            string            `json:"image_badge_url"`
	MaxStillsCount           int               `json:"max_stills_count"`
	TrailerProxyMode         bool              `json:"trailer_proxy_mode"`
	TrailerIdleTimeoutSec    int               `json:"trailer_idle_timeout_sec"`
	TrailerCooldownMinutes   int               `json:"trailer_cooldown_minutes"`
	TrailerQualityOrder      []string          `json:"trailer_quality_order"`
	BackupRetentionCount     int               `json:"backup_retention_count"`
	CleanerWords             []string          `json:"cleaner_words"`
	CleanerRegexes           []string          `json:"cleaner_regexes"`
	GenreSubstitutions       map[string]string `json:"genre_substitutions"`
	MediaServerType          string            `json:"media_server_type"` // emby | jellyfin | none
	MediaServerURL           string            `json:"media_server_url"`
	MediaServerAPIKey        string            `json:"media_server_api_key"`
	MediaServerDebounceSec   int               `json:"media_server_debounce_sec"`
	MediaServerAutoActorSync bool              `json:"media_server_auto_actor_sync"`
}

// RuntimeSettingsPatch supports partial (or full) JSON updates to RuntimeSettings.
// Nil pointer fields leave the corresponding existing value untouched.
type RuntimeSettingsPatch struct {
	MetaTubeURL              *string            `json:"metatube_url"`
	MetaTubeToken            *string            `json:"metatube_token"`
	ProxyURL                 *string            `json:"proxy_url"`
	PublicBaseURL            *string            `json:"public_base_url"`
	TranslateEnabled         *bool              `json:"translate_enabled"`
	TranslateTitle           *bool              `json:"translate_title"`
	TranslateSummary         *bool              `json:"translate_summary"`
	TranslateTargetLang      *string            `json:"translate_target_lang"`
	TranslatePrimaryEngine   *string            `json:"translate_primary_engine"`
	TranslateFallbackEngine  *string            `json:"translate_fallback_engine"`
	TranslateTimeoutSec      *int               `json:"translate_timeout_sec"`
	TranslateOpenAIURL       *string            `json:"translate_openai_url"`
	TranslateOpenAIKey       *string            `json:"translate_openai_key"`
	TranslateOpenAIModel     *string            `json:"translate_openai_model"`
	TranslateOpenAIPrompt    *string            `json:"translate_openai_prompt"`
	TranslateDeepLKey        *string            `json:"translate_deepl_key"`
	TranslateDeepLURL        *string            `json:"translate_deepl_url"`
	TranslateGoogleKey       *string            `json:"translate_google_key"`
	TranslateBaiduAppID      *string            `json:"translate_baidu_app_id"`
	TranslateBaiduAppKey     *string            `json:"translate_baidu_app_key"`
	TitleTemplate            *string            `json:"title_template"`
	ActorSubstitutions       *map[string]string `json:"actor_substitutions"`
	ProviderPriority         *[]string          `json:"provider_priority"`
	DisabledProviders        *[]string          `json:"disabled_providers"`
	ImageOverrideEnabled     *bool              `json:"image_override_enabled"`
	ImagePrimaryRatio        *float64           `json:"image_primary_ratio"`
	ImagePrimaryPos          *float64           `json:"image_primary_pos"`
	ImageQuality             *int               `json:"image_quality"`
	ImageAutoCrop            *bool              `json:"image_auto_crop"`
	ImageBadgeURL            *string            `json:"image_badge_url"`
	MaxStillsCount           *int               `json:"max_stills_count"`
	TrailerProxyMode         *bool              `json:"trailer_proxy_mode"`
	TrailerIdleTimeoutSec    *int               `json:"trailer_idle_timeout_sec"`
	TrailerCooldownMinutes   *int               `json:"trailer_cooldown_minutes"`
	TrailerQualityOrder      *[]string          `json:"trailer_quality_order"`
	BackupRetentionCount     *int               `json:"backup_retention_count"`
	CleanerWords             *[]string          `json:"cleaner_words"`
	CleanerRegexes           *[]string          `json:"cleaner_regexes"`
	GenreSubstitutions       *map[string]string `json:"genre_substitutions"`
	MediaServerType          *string            `json:"media_server_type"`
	MediaServerURL           *string            `json:"media_server_url"`
	MediaServerAPIKey        *string            `json:"media_server_api_key"`
	MediaServerDebounceSec   *int               `json:"media_server_debounce_sec"`
	MediaServerAutoActorSync *bool              `json:"media_server_auto_actor_sync"`
}

// RuntimeSettingsPublicView is a safe API view of RuntimeSettings with secrets
// (tokens, API keys, and proxy credentials) redacted for display.
type RuntimeSettingsPublicView struct {
	RuntimeSettings
	HasMetaTubeToken   bool `json:"has_metatube_token"`
	HasMediaServerKey  bool `json:"has_media_server_api_key"`
	HasTranslateOpenAI bool `json:"has_translate_openai_key"`
	HasTranslateDeepL  bool `json:"has_translate_deepl_key"`
	HasTranslateGoogle bool `json:"has_translate_google_key"`
	HasTranslateBaidu  bool `json:"has_translate_baidu_app_key"`
}

func DefaultBootstrap() *Bootstrap {
	return &Bootstrap{
		ListenAddr:    ":9300",
		DataDir:       "./data",
		PublicBaseURL: "http://127.0.0.1:9300",
		MetaTubeURL:   "http://127.0.0.1:8080",
	}
}

// LoadBootstrapFromEnv loads Bootstrap configuration from environment variables,
// ensures data/backups/cache directories exist, and loads or generates the HMAC secret.
func LoadBootstrapFromEnv() (*Bootstrap, error) {
	cfg := DefaultBootstrap()

	if v := strings.TrimSpace(os.Getenv("MTT_LISTEN")); v != "" {
		cfg.ListenAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_WEBUI_LISTEN")); v != "" {
		cfg.WebUIListenAddr = v
	} else if v := strings.TrimSpace(os.Getenv("MTT_WEBUI_ADDR")); v != "" {
		cfg.WebUIListenAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_DATA_DIR")); v != "" {
		cfg.DataDir = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_PUBLIC_BASE_URL")); v != "" {
		cfg.PublicBaseURL = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(os.Getenv("MTT_AUTH_DISABLED")); v != "" {
		cfg.AuthDisabled = parseBool(v)
	}
	if v := strings.TrimSpace(os.Getenv("MTT_USERNAME")); v != "" {
		cfg.InitialUser = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_PASSWORD")); v != "" {
		cfg.InitialPass = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_API_KEY")); v != "" {
		cfg.APIKey = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_SERVER_URL")); v != "" {
		cfg.MetaTubeURL = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(os.Getenv("MTT_SERVER_TOKEN")); v != "" {
		cfg.MetaTubeToken = v
	}
	if v := strings.TrimSpace(os.Getenv("HTTP_PROXY")); v != "" {
		cfg.HTTPProxy = v
	}
	if v := strings.TrimSpace(os.Getenv("HTTPS_PROXY")); v != "" {
		cfg.HTTPSProxy = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_DEV_MOCK_METATUBE")); v != "" {
		cfg.DevMockMetaTube = parseBool(v)
	}

	if err := prepareBootstrapDirs(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

func prepareBootstrapDirs(cfg *Bootstrap) error {
	if strings.TrimSpace(cfg.ListenAddr) == "" {
		cfg.ListenAddr = ":9300"
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		cfg.DataDir = "./data"
	}
	if strings.TrimSpace(cfg.PublicBaseURL) == "" {
		cfg.PublicBaseURL = "http://127.0.0.1:9300"
	} else {
		cfg.PublicBaseURL = strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	}
	if strings.TrimSpace(cfg.MetaTubeURL) == "" {
		cfg.MetaTubeURL = "http://127.0.0.1:8080"
	} else {
		cfg.MetaTubeURL = strings.TrimRight(strings.TrimSpace(cfg.MetaTubeURL), "/")
	}

	if absData, err := filepath.Abs(cfg.DataDir); err == nil {
		cfg.DataDir = absData
	}
	for _, d := range []string{
		cfg.DataDir,
		filepath.Join(cfg.DataDir, "backups"),
		filepath.Join(cfg.DataDir, "cache"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	if strings.TrimSpace(cfg.HMACSecret) == "" {
		secret, err := EnsureHMACSecret(cfg.DataDir)
		if err != nil {
			return err
		}
		cfg.HMACSecret = secret
	}
	return nil
}

func DefaultProviderPriority() []string {
	return []string{
		"FANZA", "MGS", "FC2", "SOD", "PRESTIGE", "JAV321",
		"JAVBUS", "JAVDB", "DUGA", "CARIBBEAN", "1PONDO", "HEYZO",
	}
}

func DefaultTrailerQualityOrder() []string {
	return []string{
		"4k", "vruhq", "hhb_w", "hhb", "1080p",
		"hmb_w", "hmb", "720p", "mhb_w", "mhb",
		"576p", "540p", "mmb_w", "mmb", "480p",
		"dmb_w", "dmb", "360p", "dm_w", "dm",
		"288p", "sm_w", "sm", "240p",
	}
}

func DefaultCleanerWords() []string {
	return []string{
		"hhd800.com@", "hhd800.com", "thzu.cc", "sis001.com", "sehuatang.org",
		"sehuatang.net", "98t.tv", "javdb.com", "javbus.com", "1080p", "2160p",
		"4k60fps", "4k60", "60fps", "h265", "h264", "x264", "x265", "hevc",
		"fullhd", "fhd", "10bit", "第一会所", "色花堂", "草榴社区",
	}
}

func DefaultCleanerRegexes() []string {
	return []string{
		`(?i)\[[a-z0-9.-]+\.(?:com|net|org|cc|tv|me|xyz|info|vip|top|la|io|uk|pw|club|site|casa)\]@?`,
		`(?i)(?:^|[\s_\-\[\(])(?:www\.)?[a-z0-9-]+\.(?:com|net|org|cc|tv|me|xyz|info|vip|top|la|casa)(?:@|[\s_\-\]\)]|$)`,
		`【[^】]{1,24}(?:论坛|社区|网址|地址|发布|首发|会所|堂)[^】]*】`,
	}
}

func DefaultRuntimeSettings(b *Bootstrap) *RuntimeSettings {
	if b == nil {
		b = DefaultBootstrap()
	}
	proxyURL := b.HTTPSProxy
	if proxyURL == "" {
		proxyURL = b.HTTPProxy
	}
	return &RuntimeSettings{
		MetaTubeURL:             strings.TrimRight(strings.TrimSpace(b.MetaTubeURL), "/"),
		MetaTubeToken:           strings.TrimSpace(b.MetaTubeToken),
		ProxyURL:                strings.TrimSpace(proxyURL),
		PublicBaseURL:           strings.TrimRight(strings.TrimSpace(b.PublicBaseURL), "/"),
		TranslateEnabled:        false,
		TranslateTitle:          true,
		TranslateSummary:        true,
		TranslateTargetLang:     "zh-CN",
		TranslatePrimaryEngine:  "googlefree",
		TranslateFallbackEngine: "",
		TranslateTimeoutSec:     60,
		TitleTemplate:           "",
		ActorSubstitutions:      map[string]string{},
		ProviderPriority:        DefaultProviderPriority(),
		DisabledProviders:       []string{},
		ImageOverrideEnabled:    false,
		ImagePrimaryRatio:       0.7,
		ImagePrimaryPos:         -1,
		ImageQuality:            90,
		ImageAutoCrop:           true,
		ImageBadgeURL:           "",
		MaxStillsCount:          8,
		TrailerProxyMode:        true,
		TrailerIdleTimeoutSec:   30,
		TrailerCooldownMinutes:  30,
		TrailerQualityOrder:     DefaultTrailerQualityOrder(),
		BackupRetentionCount:    7,
		CleanerWords:            DefaultCleanerWords(),
		CleanerRegexes:          DefaultCleanerRegexes(),
		GenreSubstitutions:      map[string]string{},
		MediaServerType:         "none",
		MediaServerDebounceSec:  15,
	}
}

// Clone returns a deep copy of RuntimeSettings safe for concurrent modification.
func (rt *RuntimeSettings) Clone() *RuntimeSettings {
	if rt == nil {
		return DefaultRuntimeSettings(nil)
	}
	cp := *rt
	if rt.TrailerQualityOrder != nil {
		cp.TrailerQualityOrder = append([]string{}, rt.TrailerQualityOrder...)
	}
	if rt.CleanerWords != nil {
		cp.CleanerWords = append([]string{}, rt.CleanerWords...)
	}
	if rt.CleanerRegexes != nil {
		cp.CleanerRegexes = append([]string{}, rt.CleanerRegexes...)
	}
	cp.GenreSubstitutions = make(map[string]string, len(rt.GenreSubstitutions))
	for k, v := range rt.GenreSubstitutions {
		cp.GenreSubstitutions[k] = v
	}
	cp.ActorSubstitutions = make(map[string]string, len(rt.ActorSubstitutions))
	for k, v := range rt.ActorSubstitutions {
		cp.ActorSubstitutions[k] = v
	}
	if rt.ProviderPriority != nil {
		cp.ProviderPriority = append([]string{}, rt.ProviderPriority...)
	}
	if rt.DisabledProviders != nil {
		cp.DisabledProviders = append([]string{}, rt.DisabledProviders...)
	}
	return &cp
}

// NormalizeDefaults ensures numeric bounds and non-nil maps/slices are populated.
func (rt *RuntimeSettings) NormalizeDefaults(defaults *RuntimeSettings) {
	if defaults == nil {
		defaults = DefaultRuntimeSettings(nil)
	}
	rt.MetaTubeURL = strings.TrimRight(strings.TrimSpace(rt.MetaTubeURL), "/")
	rt.PublicBaseURL = strings.TrimRight(strings.TrimSpace(rt.PublicBaseURL), "/")
	rt.MediaServerURL = strings.TrimRight(strings.TrimSpace(rt.MediaServerURL), "/")
	if rt.TranslateTargetLang == "" {
		rt.TranslateTargetLang = defaults.TranslateTargetLang
	}
	if rt.TranslatePrimaryEngine == "" {
		rt.TranslatePrimaryEngine = defaults.TranslatePrimaryEngine
	}
	if rt.TranslateTimeoutSec <= 0 {
		rt.TranslateTimeoutSec = defaults.TranslateTimeoutSec
	}
	if rt.TranslateTimeoutSec < 10 {
		rt.TranslateTimeoutSec = 10
	} else if rt.TranslateTimeoutSec > 180 {
		rt.TranslateTimeoutSec = 180
	}
	if rt.MaxStillsCount <= 0 {
		rt.MaxStillsCount = defaults.MaxStillsCount
	} else if rt.MaxStillsCount > 15 {
		rt.MaxStillsCount = 15
	}
	if rt.TrailerIdleTimeoutSec <= 0 {
		rt.TrailerIdleTimeoutSec = defaults.TrailerIdleTimeoutSec
	}
	if rt.TrailerCooldownMinutes <= 0 {
		rt.TrailerCooldownMinutes = defaults.TrailerCooldownMinutes
	}
	if len(rt.TrailerQualityOrder) == 0 {
		rt.TrailerQualityOrder = append([]string{}, defaults.TrailerQualityOrder...)
	}
	if len(rt.ProviderPriority) == 0 {
		rt.ProviderPriority = DefaultProviderPriority()
	}
	if rt.DisabledProviders == nil {
		rt.DisabledProviders = []string{}
	}
	if rt.ImagePrimaryRatio <= 0 {
		rt.ImagePrimaryRatio = -1
	} else if rt.ImagePrimaryRatio < 0.2 {
		rt.ImagePrimaryRatio = 0.2
	} else if rt.ImagePrimaryRatio > 3.0 {
		rt.ImagePrimaryRatio = 3.0
	}
	if rt.ImagePrimaryPos < 0 {
		rt.ImagePrimaryPos = -1
	} else if rt.ImagePrimaryPos > 1.0 {
		rt.ImagePrimaryPos = 1.0
	}
	if rt.ImageQuality <= 0 {
		rt.ImageQuality = 90
	} else if rt.ImageQuality < 50 {
		rt.ImageQuality = 50
	} else if rt.ImageQuality > 100 {
		rt.ImageQuality = 100
	}
	if rt.BackupRetentionCount <= 0 {
		rt.BackupRetentionCount = defaults.BackupRetentionCount
	}
	if rt.MediaServerType == "" {
		rt.MediaServerType = "none"
	}
	if rt.MediaServerDebounceSec <= 0 {
		rt.MediaServerDebounceSec = defaults.MediaServerDebounceSec
	}
	if rt.CleanerWords == nil {
		rt.CleanerWords = []string{}
	}
	if rt.CleanerRegexes == nil {
		rt.CleanerRegexes = []string{}
	}
	if rt.GenreSubstitutions == nil {
		rt.GenreSubstitutions = map[string]string{}
	}
	if rt.ActorSubstitutions == nil {
		rt.ActorSubstitutions = map[string]string{}
	}
}

// Validate checks URL schemes/hosts and compiles CleanerRegexes, returning
// an error wrapping ErrValidation if any setting is malformed.
func (rt *RuntimeSettings) Validate() error {
	if rt == nil {
		return nil
	}
	for _, item := range []struct {
		name string
		val  string
	}{
		{"metatube_url", rt.MetaTubeURL},
		{"media_server_url", rt.MediaServerURL},
		{"translate_openai_url", rt.TranslateOpenAIURL},
		{"translate_deepl_url", rt.TranslateDeepLURL},
		{"image_badge_url", rt.ImageBadgeURL},
		{"public_base_url", rt.PublicBaseURL},
	} {
		if err := validateHTTPURL(item.name, item.val); err != nil {
			return err
		}
	}
	if err := validateProxyURL(rt.ProxyURL); err != nil {
		return err
	}
	if len(rt.CleanerRegexes) > 100 {
		return fmt.Errorf("%w: cleaner_regexes exceeds maximum of 100 rules", ErrValidation)
	}
	for i, expr := range rt.CleanerRegexes {
		expr = strings.TrimSpace(expr)
		if expr == "" {
			continue
		}
		if _, err := regexp.Compile(expr); err != nil {
			return fmt.Errorf("%w: cleaner_regexes[%d] invalid regex: %v", ErrValidation, i, err)
		}
	}
	return nil
}

func validateHTTPURL(field, raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("%w: %s is not a valid URL: %v", ErrValidation, field, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Hostname()) == "" {
		return fmt.Errorf("%w: %s must be an http:// or https:// URL with a host", ErrValidation, field)
	}
	return nil
}

func validateProxyURL(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("%w: proxy_url is not a valid URL: %v", ErrValidation, err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return fmt.Errorf("%w: proxy_url scheme must be http, https, socks5, or socks5h", ErrValidation)
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return fmt.Errorf("%w: proxy_url must include a host", ErrValidation)
	}
	return nil
}

func clampTranslateTimeout(sec int) time.Duration {
	if sec <= 0 {
		sec = 60
	}
	if sec < 10 {
		sec = 10
	} else if sec > 180 {
		sec = 180
	}
	return time.Duration(sec) * time.Second
}

// PublicView returns a redacted copy of RuntimeSettings safe for API responses.
func (rt *RuntimeSettings) PublicView() RuntimeSettingsPublicView {
	cp := rt.Clone()
	view := RuntimeSettingsPublicView{
		RuntimeSettings:    *cp,
		HasMetaTubeToken:   strings.TrimSpace(cp.MetaTubeToken) != "",
		HasMediaServerKey:  strings.TrimSpace(cp.MediaServerAPIKey) != "",
		HasTranslateOpenAI: strings.TrimSpace(cp.TranslateOpenAIKey) != "",
		HasTranslateDeepL:  strings.TrimSpace(cp.TranslateDeepLKey) != "",
		HasTranslateGoogle: strings.TrimSpace(cp.TranslateGoogleKey) != "",
		HasTranslateBaidu:  strings.TrimSpace(cp.TranslateBaiduAppKey) != "",
	}
	view.MetaTubeToken = maskSecret(cp.MetaTubeToken)
	view.MediaServerAPIKey = maskSecret(cp.MediaServerAPIKey)
	view.TranslateOpenAIKey = maskSecret(cp.TranslateOpenAIKey)
	view.TranslateDeepLKey = maskSecret(cp.TranslateDeepLKey)
	view.TranslateGoogleKey = maskSecret(cp.TranslateGoogleKey)
	view.TranslateBaiduAppKey = maskSecret(cp.TranslateBaiduAppKey)
	view.ProxyURL = maskProxyURL(cp.ProxyURL)
	return view
}

func isMaskOrEmpty(p *string, existing string) bool {
	if p == nil {
		return true
	}
	v := strings.TrimSpace(*p)
	if v == "" || v == secretMaskPrefix {
		return true
	}
	if existing != "" && v == maskSecret(existing) {
		return true
	}
	return false
}

func normalizeOrigin(raw, defaultOrigin string) (scheme string, host string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		s = strings.TrimSpace(defaultOrigin)
	}
	if s == "" {
		return "", "", false
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || strings.TrimSpace(u.Hostname()) == "" {
		return "", "", false
	}
	scheme = strings.ToLower(u.Scheme)
	h := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(h, port)
	} else {
		host = h
	}
	return scheme, host, true
}

func sameEndpointHost(a, b, defaultOrigin string) bool {
	sa, ha, oka := normalizeOrigin(a, defaultOrigin)
	sb, hb, okb := normalizeOrigin(b, defaultOrigin)
	if !oka || !okb {
		return !oka && !okb && strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	return sa == sb && ha == hb
}

func resolveProxyURLUpdate(incoming *string, existing string) string {
	if incoming == nil {
		return existing
	}
	v := strings.TrimSpace(*incoming)
	if v == "" {
		return ""
	}
	inU, errIn := url.Parse(v)
	if errIn != nil {
		return v
	}
	exU, errEx := url.Parse(strings.TrimSpace(existing))
	sameProxy := errEx == nil && strings.TrimSpace(existing) != "" &&
		strings.EqualFold(inU.Scheme, exU.Scheme) &&
		strings.EqualFold(inU.Host, exU.Host)

	if inU.User != nil {
		inUser := inU.User.Username()
		inPass, _ := inU.User.Password()
		isMasked := inUser == secretMaskPrefix || inPass == secretMaskPrefix || v == maskProxyURL(existing)
		if isMasked {
			if sameProxy && exU.User != nil {
				inU.User = exU.User
				return inU.String()
			}
			inU.User = nil
			return inU.String()
		}
	}
	return v
}

// ApplyTo merges non-nil patch fields onto dst, preserving existing secrets when
// the incoming value matches the masked placeholder from PublicView(), and
// clearing bound secrets whenever the corresponding endpoint host/scheme changes.
func (p *RuntimeSettingsPatch) ApplyTo(dst *RuntimeSettings) {
	if p == nil || dst == nil {
		return
	}
	applySecret := func(incoming *string, target *string) {
		if incoming == nil {
			return
		}
		v := strings.TrimSpace(*incoming)
		if v != "" && (v == maskSecret(*target) || v == secretMaskPrefix) {
			return // keep existing secret unchanged
		}
		*target = v
	}
	applyHostBoundSecret := func(oldURL, nextURL, defaultOrigin string, incomingSecret *string, target *string) {
		if !sameEndpointHost(oldURL, nextURL, defaultOrigin) {
			if isMaskOrEmpty(incomingSecret, *target) {
				*target = ""
				return
			}
			*target = strings.TrimSpace(*incomingSecret)
			return
		}
		applySecret(incomingSecret, target)
	}

	oldProxyURL := dst.ProxyURL
	if p.ProxyURL != nil {
		dst.ProxyURL = resolveProxyURLUpdate(p.ProxyURL, dst.ProxyURL)
	}
	proxyChanged := p.ProxyURL != nil && !sameEndpointHost(oldProxyURL, dst.ProxyURL, "")
	if p.MetaTubeURL != nil {
		oldURL := dst.MetaTubeURL
		nextURL := strings.TrimRight(strings.TrimSpace(*p.MetaTubeURL), "/")
		dst.MetaTubeURL = nextURL
		if proxyChanged && isPlainExternalHTTPURL(nextURL) && isMaskOrEmpty(p.MetaTubeToken, dst.MetaTubeToken) {
			dst.MetaTubeToken = ""
		} else {
			applyHostBoundSecret(oldURL, nextURL, "", p.MetaTubeToken, &dst.MetaTubeToken)
		}
	} else if proxyChanged && isPlainExternalHTTPURL(dst.MetaTubeURL) && isMaskOrEmpty(p.MetaTubeToken, dst.MetaTubeToken) {
		dst.MetaTubeToken = ""
	} else {
		applySecret(p.MetaTubeToken, &dst.MetaTubeToken)
	}
	if p.PublicBaseURL != nil {
		dst.PublicBaseURL = strings.TrimRight(strings.TrimSpace(*p.PublicBaseURL), "/")
	}
	if p.TranslateEnabled != nil {
		dst.TranslateEnabled = *p.TranslateEnabled
	}
	if p.TranslateTitle != nil {
		dst.TranslateTitle = *p.TranslateTitle
	}
	if p.TranslateSummary != nil {
		dst.TranslateSummary = *p.TranslateSummary
	}
	if p.TranslateTargetLang != nil {
		dst.TranslateTargetLang = strings.TrimSpace(*p.TranslateTargetLang)
	}
	if p.TranslatePrimaryEngine != nil {
		dst.TranslatePrimaryEngine = strings.TrimSpace(*p.TranslatePrimaryEngine)
	}
	if p.TranslateFallbackEngine != nil {
		dst.TranslateFallbackEngine = strings.TrimSpace(*p.TranslateFallbackEngine)
	}
	if p.TranslateTimeoutSec != nil {
		dst.TranslateTimeoutSec = *p.TranslateTimeoutSec
	}
	if p.TranslateOpenAIURL != nil {
		oldURL := dst.TranslateOpenAIURL
		nextURL := strings.TrimSpace(*p.TranslateOpenAIURL)
		dst.TranslateOpenAIURL = nextURL
		applyHostBoundSecret(oldURL, nextURL, defaultOpenAIOrigin, p.TranslateOpenAIKey, &dst.TranslateOpenAIKey)
	} else {
		applySecret(p.TranslateOpenAIKey, &dst.TranslateOpenAIKey)
	}
	if p.TranslateOpenAIModel != nil {
		dst.TranslateOpenAIModel = strings.TrimSpace(*p.TranslateOpenAIModel)
	}
	if p.TranslateOpenAIPrompt != nil {
		dst.TranslateOpenAIPrompt = *p.TranslateOpenAIPrompt
	}
	if p.TranslateDeepLURL != nil {
		oldURL := dst.TranslateDeepLURL
		nextURL := strings.TrimSpace(*p.TranslateDeepLURL)
		dst.TranslateDeepLURL = nextURL
		applyHostBoundSecret(oldURL, nextURL, defaultDeepLOrigin, p.TranslateDeepLKey, &dst.TranslateDeepLKey)
	} else {
		applySecret(p.TranslateDeepLKey, &dst.TranslateDeepLKey)
	}
	applySecret(p.TranslateGoogleKey, &dst.TranslateGoogleKey)
	if p.TranslateBaiduAppID != nil {
		dst.TranslateBaiduAppID = strings.TrimSpace(*p.TranslateBaiduAppID)
	}
	applySecret(p.TranslateBaiduAppKey, &dst.TranslateBaiduAppKey)
	if p.TitleTemplate != nil {
		dst.TitleTemplate = strings.TrimSpace(*p.TitleTemplate)
	}
	if p.ActorSubstitutions != nil {
		m := make(map[string]string, len(*p.ActorSubstitutions))
		for k, v := range *p.ActorSubstitutions {
			k = strings.TrimSpace(k)
			if k != "" {
				m[k] = strings.TrimSpace(v)
			}
		}
		dst.ActorSubstitutions = m
	}
	if p.ProviderPriority != nil {
		var out []string
		for _, s := range *p.ProviderPriority {
			if u := strings.ToUpper(strings.TrimSpace(s)); u != "" {
				out = append(out, u)
			}
		}
		dst.ProviderPriority = out
	}
	if p.DisabledProviders != nil {
		var out []string
		for _, s := range *p.DisabledProviders {
			if u := strings.ToUpper(strings.TrimSpace(s)); u != "" {
				out = append(out, u)
			}
		}
		dst.DisabledProviders = out
	}
	if p.ImageOverrideEnabled != nil {
		dst.ImageOverrideEnabled = *p.ImageOverrideEnabled
	}
	if p.ImagePrimaryRatio != nil {
		dst.ImagePrimaryRatio = *p.ImagePrimaryRatio
	}
	if p.ImagePrimaryPos != nil {
		dst.ImagePrimaryPos = *p.ImagePrimaryPos
	}
	if p.ImageQuality != nil {
		dst.ImageQuality = *p.ImageQuality
	}
	if p.ImageAutoCrop != nil {
		dst.ImageAutoCrop = *p.ImageAutoCrop
	}
	if p.ImageBadgeURL != nil {
		dst.ImageBadgeURL = strings.TrimSpace(*p.ImageBadgeURL)
	}
	if p.MaxStillsCount != nil {
		dst.MaxStillsCount = *p.MaxStillsCount
	}
	if p.TrailerProxyMode != nil {
		dst.TrailerProxyMode = *p.TrailerProxyMode
	}
	if p.TrailerIdleTimeoutSec != nil {
		dst.TrailerIdleTimeoutSec = *p.TrailerIdleTimeoutSec
	}
	if p.TrailerCooldownMinutes != nil {
		dst.TrailerCooldownMinutes = *p.TrailerCooldownMinutes
	}
	if p.TrailerQualityOrder != nil {
		dst.TrailerQualityOrder = append([]string{}, (*p.TrailerQualityOrder)...)
	}
	if p.BackupRetentionCount != nil {
		dst.BackupRetentionCount = *p.BackupRetentionCount
	}
	if p.CleanerWords != nil {
		dst.CleanerWords = append([]string{}, (*p.CleanerWords)...)
	}
	if p.CleanerRegexes != nil {
		dst.CleanerRegexes = append([]string{}, (*p.CleanerRegexes)...)
	}
	if p.GenreSubstitutions != nil {
		m := make(map[string]string, len(*p.GenreSubstitutions))
		for k, v := range *p.GenreSubstitutions {
			k = strings.TrimSpace(k)
			if k != "" {
				m[k] = strings.TrimSpace(v)
			}
		}
		dst.GenreSubstitutions = m
	}
	if p.MediaServerType != nil {
		dst.MediaServerType = strings.TrimSpace(*p.MediaServerType)
	}
	if p.MediaServerURL != nil {
		oldURL := dst.MediaServerURL
		nextURL := strings.TrimRight(strings.TrimSpace(*p.MediaServerURL), "/")
		dst.MediaServerURL = nextURL
		applyHostBoundSecret(oldURL, nextURL, "", p.MediaServerAPIKey, &dst.MediaServerAPIKey)
	} else {
		applySecret(p.MediaServerAPIKey, &dst.MediaServerAPIKey)
	}
	if p.MediaServerDebounceSec != nil {
		dst.MediaServerDebounceSec = *p.MediaServerDebounceSec
	}
	if p.MediaServerAutoActorSync != nil {
		dst.MediaServerAutoActorSync = *p.MediaServerAutoActorSync
	}
}

func maskSecret(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) <= 6 {
		return secretMaskPrefix
	}
	return secretMaskPrefix + s[len(s)-4:]
}

func maskProxyURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err == nil && u.User != nil {
		u.User = url.UserPassword(secretMaskPrefix, secretMaskPrefix)
		return u.String()
	}
	return reCredURL.ReplaceAllString(raw, `$1://****:****@`)
}

// EnsureHMACSecret loads or persists a 256-bit random HMAC secret inside dataDir/.hmac_secret.
func EnsureHMACSecret(dataDir string) (string, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return "", err
	}
	return loadOrCreateSecret(filepath.Join(dataDir, ".hmac_secret"))
}

func loadOrCreateSecret(path string) (string, error) {
	if raw, err := os.ReadFile(path); err == nil {
		s := strings.TrimSpace(string(raw))
		if len(s) >= 32 {
			return s, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	s := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(s+"\n"), 0o600); err != nil {
		return "", err
	}
	return s, nil
}

// IsWebUIDisabled reports whether the optional WebUI listen address is unset or explicitly disabled.
func IsWebUIDisabled(addr string) bool {
	switch strings.ToLower(strings.TrimSpace(addr)) {
	case "", "0", "off", "false", "none", "disabled":
		return true
	default:
		return false
	}
}

func parseBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// ---------- Proxy-Aware HTTP Client ----------

// IsInternalHost reports whether host is loopback, private RFC1918/ULA IP,
// or a dotless Docker/container short service name (e.g. "metatube", "emby").
func IsInternalHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "" {
		return true
	}
	if stripped, _, err := net.SplitHostPort(h); err == nil {
		h = stripped
	}
	h = strings.Trim(h, "[]")
	if idx := strings.IndexByte(h, '%'); idx >= 0 {
		h = h[:idx]
	}
	h = strings.TrimRight(h, ".")
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
	}
	// Docker service short names contain no dot (e.g., metatube, emby).
	return !strings.Contains(h, ".")
}

// isRestrictedPublicIP reports whether ip is non-routable on the public internet
// (loopback, RFC1918/ULA, link-local, CGNAT, unspecified, multicast, IPv6 transitions, etc.).
func isRestrictedPublicIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4.IsLoopback() || ip4.IsPrivate() || ip4.IsLinkLocalUnicast() || ip4.IsLinkLocalMulticast() || ip4.IsMulticast() || ip4.IsUnspecified() {
			return true
		}
		// 0.0.0.0/8 ("this network")
		if ip4[0] == 0 {
			return true
		}
		// 100.64.0.0/10 (CGNAT / RFC 6598)
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
		// 192.0.0.0/24 (IETF protocol assignments)
		if ip4[0] == 192 && ip4[1] == 0 && ip4[2] == 0 {
			return true
		}
		// 198.18.0.0/15 (benchmarking)
		if ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19) {
			return true
		}
		// 240.0.0.0/4 (reserved / broadcast)
		if ip4[0] >= 240 {
			return true
		}
		return false
	}

	// Pure IPv6
	ip16 := ip.To16()
	if ip16 == nil {
		return true
	}
	if ip16.IsLoopback() || ip16.IsPrivate() || ip16.IsLinkLocalUnicast() || ip16.IsLinkLocalMulticast() || ip16.IsMulticast() || ip16.IsUnspecified() {
		return true
	}
	// IPv4-compatible ::/96
	allZero12 := true
	for i := 0; i < 12; i++ {
		if ip16[i] != 0 {
			allZero12 = false
			break
		}
	}
	if allZero12 {
		return true
	}
	// NAT64 well-known 64:ff9b::/96 & local-use 64:ff9b:1::/48
	if ip16[0] == 0x00 && ip16[1] == 0x64 && ip16[2] == 0xff && ip16[3] == 0x9b {
		return true
	}
	// 6to4 2002::/16 (embeds IPv4 in bytes 2..5)
	if ip16[0] == 0x20 && ip16[1] == 0x02 {
		return true
	}
	// Teredo 2001:0000::/32
	if ip16[0] == 0x20 && ip16[1] == 0x01 && ip16[2] == 0x00 && ip16[3] == 0x00 {
		return true
	}
	// Discard-only 100::/64
	if ip16[0] == 0x01 && ip16[1] == 0x00 && ip16[2] == 0x00 && ip16[3] == 0x00 {
		return true
	}
	return false
}

// ValidatePublicMediaURL validates an external media URL (trailer, HLS segment,
// still, or avatar) against SSRF: requires http/https, forbids userinfo, and
// blocks private/internal/reserved hosts unless allowPrivateForTest is true.
func ValidatePublicMediaURL(rawURL string, allowPrivateForTest bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid media URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported media URL scheme %q", u.Scheme)
	}
	if u.User != nil {
		return nil, errors.New("media URL must not contain userinfo credentials")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return nil, errors.New("media URL missing host")
	}
	if !allowPrivateForTest {
		if err := validatePublicHostName(host); err != nil {
			return nil, err
		}
	}
	return u, nil
}

func validatePublicHostName(host string) error {
	h := strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]")))
	if idx := strings.IndexByte(h, '%'); idx >= 0 {
		h = h[:idx]
	}
	h = strings.TrimRight(h, ".")
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".localhost") {
		return fmt.Errorf("blocked internal media host %q", host)
	}
	if ip := net.ParseIP(h); ip != nil {
		if isRestrictedPublicIP(ip) {
			return fmt.Errorf("blocked non-public media IP %q", host)
		}
		return nil
	}
	if !strings.Contains(h, ".") {
		return fmt.Errorf("blocked internal short hostname %q", host)
	}
	return nil
}

// NewHTTPTransport creates an http.Transport supporting HTTP/HTTPS/SOCKS5 proxies
// while automatically bypassing the proxy for internal LAN and Docker short hostnames.
func NewHTTPTransport(proxyRaw string) *http.Transport {
	baseDialer := &net.Dialer{
		Timeout:   20 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	tr := &http.Transport{
		DialContext:           baseDialer.DialContext,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     true,
	}

	raw := strings.TrimSpace(proxyRaw)
	if raw == "" {
		return tr
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return tr
	}

	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		tr.Proxy = func(req *http.Request) (*url.URL, error) {
			if req != nil && req.URL != nil && IsInternalHost(req.URL.Hostname()) {
				return nil, nil
			}
			return u, nil
		}
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if u.User != nil {
			pw, _ := u.User.Password()
			auth = &proxy.Auth{
				User:     u.User.Username(),
				Password: pw,
			}
		}
		socksDialer, err := proxy.SOCKS5("tcp", u.Host, auth, baseDialer)
		if err != nil {
			return tr
		}
		tr.Proxy = nil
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
	return tr
}

// NewHTTPClient builds an HTTP client with smart internal-bypass proxy transport.
func NewHTTPClient(proxyRaw string, timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: NewHTTPTransport(proxyRaw),
		Timeout:   timeout,
	}
}

type publicSafeRoundTripper struct {
	base                *http.Transport
	allowPrivateForTest bool
}

func (rt *publicSafeRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errors.New("nil request URL")
	}
	if _, err := ValidatePublicMediaURL(req.URL.String(), rt.allowPrivateForTest); err != nil {
		return nil, err
	}
	return rt.base.RoundTrip(req)
}

func (rt *publicSafeRoundTripper) CloseIdleConnections() {
	if rt != nil && rt.base != nil {
		rt.base.CloseIdleConnections()
	}
}

// isPlainExternalHTTPURL reports whether rawURL uses cleartext http:// to a non-internal host
// (where switching HTTP proxy without clearing secrets could expose Bearer tokens to the new proxy).
func isPlainExternalHTTPURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	return u.Hostname() != "" && !IsInternalHost(u.Hostname())
}

func verifyProxyTargetPublicDNS(ctx context.Context, host string) error {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if err := validatePublicHostName(h); err != nil {
		return err
	}
	if ip := net.ParseIP(h); ip != nil {
		if isRestrictedPublicIP(ip) {
			return fmt.Errorf("blocked non-public media IP %q", h)
		}
		return nil
	}
	// Quick best-effort DNS check to block obvious DNS-rebinding domains like 127.0.0.1.nip.io
	// before forwarding through a local proxy, while allowing pure remote-resolved proxy hosts when local DNS is unavailable.
	dCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(dCtx, h)
	if err != nil || len(ips) == 0 {
		return nil
	}
	for _, ipAddr := range ips {
		ip4 := ipAddr.IP.To4()
		// Allow Clash/Mihomo TUN Fake-IP (198.18.0.0/15) when routing via proxy, while blocking loopback/RFC1918/metadata.
		if ip4 != nil && ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19) {
			continue
		}
		if isRestrictedPublicIP(ipAddr.IP) {
			return fmt.Errorf("blocked non-public resolved IP %s for %q", ipAddr.IP.String(), h)
		}
	}
	return nil
}

func newPublicSafeTransport(proxyRaw string, allowPrivateForTest bool) *publicSafeRoundTripper {
	baseDialer := &net.Dialer{
		Timeout:   20 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	safeDirectDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if allowPrivateForTest {
			return baseDialer.DialContext(ctx, network, addr)
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
		}
		if err := validatePublicHostName(host); err != nil {
			return nil, err
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
			if isRestrictedPublicIP(ip) {
				return nil, fmt.Errorf("blocked non-public dial IP %q", host)
			}
			return baseDialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no IP addresses resolved for %q", host)
		}
		for _, ipAddr := range ips {
			if isRestrictedPublicIP(ipAddr.IP) {
				return nil, fmt.Errorf("blocked non-public resolved IP %s for %q", ipAddr.IP.String(), host)
			}
		}
		var lastErr error
		for _, ipAddr := range ips {
			conn, dialErr := baseDialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}

	tr := &http.Transport{
		DialContext:           safeDirectDial,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     true,
	}

	raw := strings.TrimSpace(proxyRaw)
	if raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
			switch strings.ToLower(u.Scheme) {
			case "http", "https":
				// Dial the configured proxy itself using baseDialer (proxies commonly
				// run on 127.0.0.1 / LAN), while NEVER bypassing the proxy for internal
				// target hosts — internal target URLs are blocked outright in tr.Proxy
				// and publicSafeRoundTripper before any connection is made.
				tr.DialContext = baseDialer.DialContext
				tr.Proxy = func(req *http.Request) (*url.URL, error) {
					if req != nil && req.URL != nil {
						if _, err := ValidatePublicMediaURL(req.URL.String(), allowPrivateForTest); err != nil {
							return nil, err
						}
						if !allowPrivateForTest {
							if err := verifyProxyTargetPublicDNS(req.Context(), req.URL.Hostname()); err != nil {
								return nil, err
							}
						}
					}
					return u, nil
				}
			case "socks5", "socks5h":
				var auth *proxy.Auth
				if u.User != nil {
					pw, _ := u.User.Password()
					auth = &proxy.Auth{
						User:     u.User.Username(),
						Password: pw,
					}
				}
				if socksDialer, err := proxy.SOCKS5("tcp", u.Host, auth, baseDialer); err == nil {
					tr.Proxy = nil
					isRemoteDNS := strings.EqualFold(u.Scheme, "socks5h")
					tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
						host, _, splitErr := net.SplitHostPort(addr)
						if !allowPrivateForTest {
							if splitErr != nil {
								return nil, fmt.Errorf("invalid dial address %q: %w", addr, splitErr)
							}
							if err := validatePublicHostName(host); err != nil {
								return nil, err
							}
							if !isRemoteDNS {
								if err := verifyProxyTargetPublicDNS(ctx, host); err != nil {
									return nil, err
								}
							}
						}
						if cd, ok := socksDialer.(proxy.ContextDialer); ok {
							return cd.DialContext(ctx, network, addr)
						}
						return socksDialer.Dial(network, addr)
					}
				}
			}
		}
	}

	return &publicSafeRoundTripper{
		base:                tr,
		allowPrivateForTest: allowPrivateForTest,
	}
}

func publicSafeCheckRedirect(allowPrivateForTest bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("stopped after 5 redirects")
		}
		if req == nil || req.URL == nil {
			return errors.New("empty redirect target")
		}
		_, err := ValidatePublicMediaURL(req.URL.String(), allowPrivateForTest)
		return err
	}
}

// NewPublicSafeHTTPClient builds an SSRF-hardened HTTP client for fetching
// untrusted external media (trailers, HLS segments, stills, actor avatars).
// It blocks non-http(s) schemes, userinfo credentials, and private/internal IPs
// at URL check, DialContext, and CheckRedirect (max 5 hops), and never bypasses
// a configured proxy for internal hosts.
func NewPublicSafeHTTPClient(proxyURL string, timeout time.Duration, allowPrivateForTest bool) *http.Client {
	return &http.Client{
		Transport:     newPublicSafeTransport(proxyURL, allowPrivateForTest),
		Timeout:       timeout,
		CheckRedirect: publicSafeCheckRedirect(allowPrivateForTest),
	}
}

// ---------- Diagnostic Sanitization ----------

var (
	reIPv4      = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?\b`)
	reIPv6      = regexp.MustCompile(`(?i)\[[0-9a-f:]+:[0-9a-f:]+(?:%[^\]\s]+)?\](?::\d{1,5})?|\b(?:[0-9a-f]{1,4}:){7}[0-9a-f]{1,4}\b|\b(?:[0-9a-f]{1,4}:){1,6}:[0-9a-f:]+\b|::[0-9a-f]{1,4}(?::[0-9a-f]{1,4})*\b`)
	reBearerTok = regexp.MustCompile(`(?i)(bearer\s+|(?:baidu-app-key|openai-api-key|deepl-api-key|google-api-key|x-emby-token|x-api-key|api[_-]?key|token|sig|password|secret)[=:\s]+)([a-zA-Z0-9._\-/+%]{6,})`)
	reJSONSec   = regexp.MustCompile(`(?i)("[^"]*(?:token|secret|password|api[_-]?key|app[_-]?key)"\s*:\s*")([^"]+)(")`)
	rePrefTok   = regexp.MustCompile(`\b(?:db115|mtt)_[a-zA-Z0-9._\-]{4,}\b`)
	reCredURL   = regexp.MustCompile(`(https?|socks5h?)://([^:@\s]+):([^@\s]+)@`)
)

// SanitizeDiagnosticText strips Lite secrets, API keys, proxy credentials,
// IP addresses, and private hostnames so diagnostic logs can be safely shared.
func SanitizeDiagnosticText(input string, rt *RuntimeSettings, extraSecrets ...string) string {
	out := input

	secrets := append([]string{}, extraSecrets...)
	if rt != nil {
		secrets = append(secrets,
			rt.MetaTubeToken,
			rt.TranslateOpenAIKey,
			rt.TranslateDeepLKey,
			rt.TranslateGoogleKey,
			rt.TranslateBaiduAppKey,
			rt.MediaServerAPIKey,
		)
	}

	// Replace longer secrets first so shorter substrings do not leave partial fragments.
	cleanSecrets := make([]string, 0, len(secrets))
	for _, sec := range secrets {
		sec = strings.TrimSpace(sec)
		if len(sec) >= 4 {
			cleanSecrets = append(cleanSecrets, sec)
		}
	}
	sort.Slice(cleanSecrets, func(i, j int) bool { return len(cleanSecrets[i]) > len(cleanSecrets[j]) })
	for _, sec := range cleanSecrets {
		out = strings.ReplaceAll(out, sec, "[REDACTED_SECRET]")
	}

	if rt != nil {
		for _, rawURL := range []string{
			rt.MetaTubeURL,
			rt.PublicBaseURL,
			rt.MediaServerURL,
			rt.ProxyURL,
			rt.TranslateOpenAIURL,
			rt.TranslateDeepLURL,
		} {
			if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && u.Host != "" {
				host := u.Hostname()
				if host != "" && host != "localhost" && host != "127.0.0.1" {
					out = strings.ReplaceAll(out, host, "[REDACTED_HOST]")
				}
			}
		}
	}

	out = reCredURL.ReplaceAllString(out, `$1://[REDACTED_USER]:[REDACTED_PASS]@`)
	out = reJSONSec.ReplaceAllString(out, `${1}[REDACTED_SECRET]${3}`)
	out = rePrefTok.ReplaceAllString(out, `[REDACTED_SECRET]`)
	out = reBearerTok.ReplaceAllString(out, `${1}[REDACTED_SECRET]`)
	out = reIPv4.ReplaceAllString(out, `[REDACTED_IP]`)
	out = reIPv6.ReplaceAllString(out, `[REDACTED_IP]`)

	return out
}
