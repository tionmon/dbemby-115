package config

import (
	"encoding/json"
	"net/url"
	"strings"
	"sync"
)

const metaKeyRuntimeSettings = "runtime_settings_v1"

// MagnetPriorityRule defines one ordered tie-breaking criterion for auto-selecting the best magnet/ed2k link.
type MagnetPriorityRule struct {
	Type  string `json:"type"`
	Value string `json:"value,omitempty"`
}

// DefaultMagnetPriorityRules returns the sensible out-of-the-box priority chain.
func DefaultMagnetPriorityRules() []MagnetPriorityRule {
	return []MagnetPriorityRule{
		{Type: "subtitle"},
		{Type: "hd"},
		{Type: "size_desc"},
	}
}

// RuntimeSettings holds mutable server-side settings managed via /admin and persisted in SQLite kv_meta.
type RuntimeSettings struct {
	Root                string               `json:"root"`
	MinSizeMB           int64                `json:"minSizeMb"`
	SuspendAfterSec     int                  `json:"suspendAfterSec"`
	SuspendPollSec      int                  `json:"suspendPollSec"`
	TrailerProxyURL     string               `json:"trailerProxyUrl"`
	TrailerProxyToken   string               `json:"trailerProxyToken,omitempty"`
	TrailerProxyVideo   bool                 `json:"trailerProxyVideo"`
	AdminPlayerScheme   string               `json:"adminPlayerScheme"`
	AdminVRPlayerScheme string               `json:"adminVrPlayerScheme"`
	PlayerMultiWindow   bool                 `json:"playerMultiWindow"`
	MagnetAutoSearch    bool                 `json:"magnetAutoSearch"`
	MagnetPriorityRules []MagnetPriorityRule `json:"magnetPriorityRules"`
	TranslateMode       string               `json:"translateMode"`     // off | click | auto
	TranslateProvider   string               `json:"translateProvider"` // google | openai
	TranslateTargetLang string               `json:"translateTargetLang"`
	OpenAIBaseURL       string               `json:"openaiBaseUrl"`
	OpenAIAPIKey        string               `json:"openaiApiKey,omitempty"`
	OpenAIModel         string               `json:"openaiModel"`
	OpenAIPrompt        string               `json:"openaiPrompt"`
}

// RuntimeSettingsPatch allows partial updates without accidentally clearing secrets like trailerProxyToken.
type RuntimeSettingsPatch struct {
	Root                   *string               `json:"root"`
	MinSizeMB              *int64                `json:"minSizeMb"`
	SuspendAfterSec        *int                  `json:"suspendAfterSec"`
	SuspendPollSec         *int                  `json:"suspendPollSec"`
	TrailerProxyURL        *string               `json:"trailerProxyUrl"`
	TrailerProxyToken      *string               `json:"trailerProxyToken"`
	ClearTrailerProxyToken bool                  `json:"clearTrailerProxyToken"`
	TrailerProxyVideo      *bool                 `json:"trailerProxyVideo"`
	AdminPlayerScheme      *string               `json:"adminPlayerScheme"`
	AdminVRPlayerScheme    *string               `json:"adminVrPlayerScheme"`
	PlayerMultiWindow      *bool                 `json:"playerMultiWindow"`
	MagnetAutoSearch       *bool                 `json:"magnetAutoSearch"`
	MagnetPriorityRules    *[]MagnetPriorityRule `json:"magnetPriorityRules"`
	TranslateMode          *string               `json:"translateMode"`
	TranslateProvider      *string               `json:"translateProvider"`
	TranslateTargetLang    *string               `json:"translateTargetLang"`
	OpenAIBaseURL          *string               `json:"openaiBaseUrl"`
	OpenAIAPIKey           *string               `json:"openaiApiKey"`
	ClearOpenAIAPIKey      bool                  `json:"clearOpenaiApiKey"`
	OpenAIModel            *string               `json:"openaiModel"`
	OpenAIPrompt           *string               `json:"openaiPrompt"`
}

// RuntimeSettingsPublicView masks secret tokens while exposing token presence for the /admin UI.
type RuntimeSettingsPublicView struct {
	Root                 string               `json:"root"`
	MinSizeMB            int64                `json:"minSizeMb"`
	SuspendAfterSec      int                  `json:"suspendAfterSec"`
	SuspendPollSec       int                  `json:"suspendPollSec"`
	TrailerProxyURL      string               `json:"trailerProxyUrl"`
	TrailerProxyTokenSet bool                 `json:"trailerProxyTokenSet"`
	TrailerProxyVideo    bool                 `json:"trailerProxyVideo"`
	AdminPlayerScheme    string               `json:"adminPlayerScheme"`
	AdminVRPlayerScheme  string               `json:"adminVrPlayerScheme"`
	PlayerMultiWindow    bool                 `json:"playerMultiWindow"`
	MagnetAutoSearch     bool                 `json:"magnetAutoSearch"`
	MagnetPriorityRules  []MagnetPriorityRule `json:"magnetPriorityRules"`
	TranslateMode        string               `json:"translateMode"`
	TranslateProvider    string               `json:"translateProvider"`
	TranslateTargetLang  string               `json:"translateTargetLang"`
	OpenAIBaseURL        string               `json:"openaiBaseUrl"`
	OpenAIAPIKeySet      bool                 `json:"openaiApiKeySet"`
	OpenAIModel          string               `json:"openaiModel"`
	OpenAIPrompt         string               `json:"openaiPrompt"`
}

// PublicView converts RuntimeSettings into a safe API view without echoing raw proxy tokens.
func (s RuntimeSettings) PublicView() RuntimeSettingsPublicView {
	rules := make([]MagnetPriorityRule, len(s.MagnetPriorityRules))
	copy(rules, s.MagnetPriorityRules)
	return RuntimeSettingsPublicView{
		Root:                 s.Root,
		MinSizeMB:            s.MinSizeMB,
		SuspendAfterSec:      s.SuspendAfterSec,
		SuspendPollSec:       s.SuspendPollSec,
		TrailerProxyURL:      s.TrailerProxyURL,
		TrailerProxyTokenSet: strings.TrimSpace(s.TrailerProxyToken) != "",
		TrailerProxyVideo:    s.TrailerProxyVideo,
		AdminPlayerScheme:    s.AdminPlayerScheme,
		AdminVRPlayerScheme:  s.AdminVRPlayerScheme,
		PlayerMultiWindow:    s.PlayerMultiWindow,
		MagnetAutoSearch:     s.MagnetAutoSearch,
		MagnetPriorityRules:  rules,
		TranslateMode:        s.TranslateMode,
		TranslateProvider:    s.TranslateProvider,
		TranslateTargetLang:  s.TranslateTargetLang,
		OpenAIBaseURL:        s.OpenAIBaseURL,
		OpenAIAPIKeySet:      strings.TrimSpace(s.OpenAIAPIKey) != "",
		OpenAIModel:          s.OpenAIModel,
		OpenAIPrompt:         s.OpenAIPrompt,
	}
}

// DefaultRuntimeSettings builds initial runtime settings from startup Config.
func DefaultRuntimeSettings(cfg Config) RuntimeSettings {
	defRules := DefaultMagnetPriorityRules()
	return SanitizeRuntimeSettings(RuntimeSettings{
		Root:                cfg.Root,
		MinSizeMB:           cfg.MinSizeMB,
		SuspendAfterSec:     cfg.SuspendAfterSec,
		SuspendPollSec:      cfg.SuspendPollSec,
		AdminPlayerScheme:   "mpv",
		PlayerMultiWindow:   true,
		MagnetAutoSearch:    true,
		MagnetPriorityRules: defRules,
		TranslateMode:       "click",
		TranslateProvider:   "google",
		TranslateTargetLang: "zh-CN",
		OpenAIBaseURL:       "https://api.openai.com/v1",
		OpenAIModel:         "gpt-4o-mini",
	}, RuntimeSettings{
		Root:                "nsfw/dbemby",
		MinSizeMB:           1024,
		SuspendAfterSec:     15,
		SuspendPollSec:      20,
		AdminPlayerScheme:   "mpv",
		PlayerMultiWindow:   true,
		MagnetAutoSearch:    true,
		MagnetPriorityRules: defRules,
		TranslateMode:       "click",
		TranslateProvider:   "google",
		TranslateTargetLang: "zh-CN",
		OpenAIBaseURL:       "https://api.openai.com/v1",
		OpenAIModel:         "gpt-4o-mini",
	})
}

func sanitizeMagnetPriorityRules(in []MagnetPriorityRule, fallback []MagnetPriorityRule) []MagnetPriorityRule {
	if in == nil {
		out := make([]MagnetPriorityRule, len(fallback))
		copy(out, fallback)
		return out
	}
	out := make([]MagnetPriorityRule, 0, len(in))
	seenNonKW := make(map[string]struct{}, 8)
	for _, r := range in {
		if len(out) >= 12 {
			break
		}
		typ := strings.ToLower(strings.TrimSpace(r.Type))
		val := strings.TrimSpace(r.Value)
		switch typ {
		case "keyword", "exclude_keyword":
			if val == "" {
				continue
			}
			runes := []rune(val)
			if len(runes) > 80 {
				val = string(runes[:80])
			}
			out = append(out, MagnetPriorityRule{Type: typ, Value: val})
		case "subtitle", "uncensored", "hd", "vr", "size_desc", "size_asc", "date_desc", "sources_desc", "native_first":
			if _, dup := seenNonKW[typ]; dup {
				continue
			}
			seenNonKW[typ] = struct{}{}
			out = append(out, MagnetPriorityRule{Type: typ})
		}
	}
	return out
}

func sanitizeRootPath(raw, fallback string) string {
	clean := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	clean = strings.Trim(clean, "/")
	if clean != "" {
		valid := true
		var parts []string
		for _, seg := range strings.Split(clean, "/") {
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			if seg == "." || seg == ".." || strings.ContainsAny(seg, "\r\n\t") {
				valid = false
				break
			}
			parts = append(parts, seg)
		}
		if valid && len(parts) > 0 {
			return strings.Join(parts, "/")
		}
	}
	fb := strings.Trim(strings.TrimSpace(fallback), "/")
	if fb != "" && !strings.Contains(fb, "..") {
		return fb
	}
	return "nsfw/dbemby"
}

// SanitizeRuntimeSettings clamps numeric fields and normalizes strings safely.
func SanitizeRuntimeSettings(in, fallback RuntimeSettings) RuntimeSettings {
	out := in
	out.Root = sanitizeRootPath(out.Root, fallback.Root)
	if out.MinSizeMB < 0 {
		out.MinSizeMB = 0
	} else if out.MinSizeMB > 100000 {
		out.MinSizeMB = 100000
	}
	if out.SuspendAfterSec < 5 {
		if fallback.SuspendAfterSec >= 5 {
			out.SuspendAfterSec = fallback.SuspendAfterSec
		} else {
			out.SuspendAfterSec = 15
		}
	} else if out.SuspendAfterSec > 300 {
		out.SuspendAfterSec = 300
	}
	if out.SuspendPollSec < 5 {
		if fallback.SuspendPollSec >= 5 {
			out.SuspendPollSec = fallback.SuspendPollSec
		} else {
			out.SuspendPollSec = 20
		}
	} else if out.SuspendPollSec > 300 {
		out.SuspendPollSec = 300
	}
	out.TrailerProxyURL = strings.TrimSpace(out.TrailerProxyURL)
	if out.TrailerProxyURL != "" {
		if pu, pErr := url.Parse(out.TrailerProxyURL); pErr != nil || pu.Hostname() == "" {
			out.TrailerProxyURL = ""
		} else {
			switch strings.ToLower(pu.Scheme) {
			case "http", "https":
			case "socks5", "socks5h":
				out.TrailerProxyToken = ""
			default:
				out.TrailerProxyURL = ""
			}
		}
	}
	out.TrailerProxyToken = strings.TrimSpace(out.TrailerProxyToken)
	switch strings.ToLower(strings.TrimSpace(out.AdminPlayerScheme)) {
	case "mpv", "mpv-handler", "potplayer", "vlc", "copy":
		out.AdminPlayerScheme = strings.ToLower(strings.TrimSpace(out.AdminPlayerScheme))
	default:
		if fallback.AdminPlayerScheme != "" {
			out.AdminPlayerScheme = fallback.AdminPlayerScheme
		} else {
			out.AdminPlayerScheme = "mpv"
		}
	}
	switch strings.ToLower(strings.TrimSpace(out.AdminVRPlayerScheme)) {
	case "", "mpv", "mpv-handler", "potplayer", "vlc", "copy":
		out.AdminVRPlayerScheme = strings.ToLower(strings.TrimSpace(out.AdminVRPlayerScheme))
	default:
		out.AdminVRPlayerScheme = ""
	}
	switch strings.ToLower(strings.TrimSpace(out.TranslateMode)) {
	case "off", "click", "auto":
		out.TranslateMode = strings.ToLower(strings.TrimSpace(out.TranslateMode))
	default:
		out.TranslateMode = "click"
	}
	switch strings.ToLower(strings.TrimSpace(out.TranslateProvider)) {
	case "google", "openai":
		out.TranslateProvider = strings.ToLower(strings.TrimSpace(out.TranslateProvider))
	default:
		out.TranslateProvider = "google"
	}
	switch strings.TrimSpace(out.TranslateTargetLang) {
	case "zh-CN", "zh-TW", "en":
		out.TranslateTargetLang = strings.TrimSpace(out.TranslateTargetLang)
	default:
		out.TranslateTargetLang = "zh-CN"
	}
	out.OpenAIBaseURL = strings.TrimSpace(out.OpenAIBaseURL)
	if out.OpenAIBaseURL != "" {
		low := strings.ToLower(out.OpenAIBaseURL)
		if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
			out.OpenAIBaseURL = "https://api.openai.com/v1"
		}
	} else {
		out.OpenAIBaseURL = "https://api.openai.com/v1"
	}
	out.OpenAIAPIKey = strings.TrimSpace(out.OpenAIAPIKey)
	out.OpenAIModel = strings.TrimSpace(out.OpenAIModel)
	if out.OpenAIModel == "" {
		out.OpenAIModel = "gpt-4o-mini"
	}
	out.OpenAIPrompt = strings.TrimSpace(out.OpenAIPrompt)
	out.MagnetPriorityRules = sanitizeMagnetPriorityRules(out.MagnetPriorityRules, fallback.MagnetPriorityRules)
	return out
}

// MetaStore is the minimal kv_meta interface satisfied by *media.Store.
type MetaStore interface {
	GetMeta(key, def string) string
	SetMeta(key, value string) error
}

// SettingsManager stores live RuntimeSettings in RAM + SQLite kv_meta and notifies listeners on updates.
type SettingsManager struct {
	store     MetaStore
	defaults  RuntimeSettings
	mu        sync.RWMutex
	current   RuntimeSettings
	listeners []func(RuntimeSettings)
}

// NewSettingsManager loads persisted RuntimeSettings or falls back to startup Config defaults.
func NewSettingsManager(store MetaStore, cfg Config) *SettingsManager {
	defaults := DefaultRuntimeSettings(cfg)
	cur := defaults
	if store != nil {
		if raw := strings.TrimSpace(store.GetMeta(metaKeyRuntimeSettings, "")); raw != "" {
			// Default PlayerMultiWindow & MagnetAutoSearch to true when upgrading from older settings JSON.
			loaded := RuntimeSettings{PlayerMultiWindow: true, MagnetAutoSearch: true}
			if err := json.Unmarshal([]byte(raw), &loaded); err == nil {
				cur = SanitizeRuntimeSettings(loaded, defaults)
			}
		}
	}
	return &SettingsManager{
		store:    store,
		defaults: defaults,
		current:  cur,
	}
}

// Get returns a snapshot of the active runtime settings.
func (m *SettingsManager) Get() RuntimeSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.current
}

// OnChange registers a listener invoked whenever settings are updated.
func (m *SettingsManager) OnChange(fn func(RuntimeSettings)) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	m.listeners = append(m.listeners, fn)
	m.mu.Unlock()
}

func urlOriginOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return ""
	}
	sch := strings.ToLower(strings.TrimSpace(u.Scheme))
	host := strings.ToLower(strings.TrimSpace(u.Host))
	if sch == "" || host == "" {
		return ""
	}
	return sch + "://" + host
}

// Update applies a partial patch, persists it to SQLite, and notifies all listeners.
func (m *SettingsManager) Update(patch RuntimeSettingsPatch) (RuntimeSettings, error) {
	m.mu.Lock()
	prev := m.current
	next := m.current
	if patch.Root != nil {
		next.Root = *patch.Root
	}
	if patch.MinSizeMB != nil {
		next.MinSizeMB = *patch.MinSizeMB
	}
	if patch.SuspendAfterSec != nil {
		next.SuspendAfterSec = *patch.SuspendAfterSec
	}
	if patch.SuspendPollSec != nil {
		next.SuspendPollSec = *patch.SuspendPollSec
	}
	if patch.TrailerProxyURL != nil {
		newURL := strings.TrimSpace(*patch.TrailerProxyURL)
		// Prevent secret exfiltration: changing or clearing proxy origin without supplying a new token clears the old token.
		if (newURL == "" || urlOriginOf(newURL) != urlOriginOf(prev.TrailerProxyURL)) && (patch.TrailerProxyToken == nil || strings.TrimSpace(*patch.TrailerProxyToken) == "") {
			next.TrailerProxyToken = ""
		}
		if low := strings.ToLower(newURL); strings.HasPrefix(low, "socks5://") || strings.HasPrefix(low, "socks5h://") {
			next.TrailerProxyToken = ""
		}
		next.TrailerProxyURL = newURL
	}
	if patch.ClearTrailerProxyToken {
		next.TrailerProxyToken = ""
	} else if patch.TrailerProxyToken != nil && strings.TrimSpace(*patch.TrailerProxyToken) != "" {
		next.TrailerProxyToken = strings.TrimSpace(*patch.TrailerProxyToken)
	}
	if patch.TrailerProxyVideo != nil {
		next.TrailerProxyVideo = *patch.TrailerProxyVideo
	}
	if patch.AdminPlayerScheme != nil {
		next.AdminPlayerScheme = *patch.AdminPlayerScheme
	}
	if patch.AdminVRPlayerScheme != nil {
		next.AdminVRPlayerScheme = *patch.AdminVRPlayerScheme
	}
	if patch.PlayerMultiWindow != nil {
		next.PlayerMultiWindow = *patch.PlayerMultiWindow
	}
	if patch.MagnetAutoSearch != nil {
		next.MagnetAutoSearch = *patch.MagnetAutoSearch
	}
	if patch.MagnetPriorityRules != nil {
		copied := make([]MagnetPriorityRule, len(*patch.MagnetPriorityRules))
		copy(copied, *patch.MagnetPriorityRules)
		next.MagnetPriorityRules = copied
	}
	if patch.TranslateMode != nil {
		next.TranslateMode = *patch.TranslateMode
	}
	if patch.TranslateProvider != nil {
		next.TranslateProvider = *patch.TranslateProvider
	}
	if patch.TranslateTargetLang != nil {
		next.TranslateTargetLang = *patch.TranslateTargetLang
	}
	if patch.OpenAIBaseURL != nil {
		newBase := strings.TrimSpace(*patch.OpenAIBaseURL)
		if (newBase == "" || urlOriginOf(newBase) != urlOriginOf(prev.OpenAIBaseURL)) && (patch.OpenAIAPIKey == nil || strings.TrimSpace(*patch.OpenAIAPIKey) == "") {
			next.OpenAIAPIKey = ""
		}
		next.OpenAIBaseURL = newBase
	}
	if patch.ClearOpenAIAPIKey {
		next.OpenAIAPIKey = ""
	} else if patch.OpenAIAPIKey != nil && strings.TrimSpace(*patch.OpenAIAPIKey) != "" {
		next.OpenAIAPIKey = strings.TrimSpace(*patch.OpenAIAPIKey)
	}
	if patch.OpenAIModel != nil {
		next.OpenAIModel = *patch.OpenAIModel
	}
	if patch.OpenAIPrompt != nil {
		next.OpenAIPrompt = *patch.OpenAIPrompt
	}
	next = SanitizeRuntimeSettings(next, m.defaults)

	if m.store != nil {
		b, err := json.Marshal(next)
		if err != nil {
			m.mu.Unlock()
			return prev, err
		}
		if err := m.store.SetMeta(metaKeyRuntimeSettings, string(b)); err != nil {
			m.mu.Unlock()
			return prev, err
		}
	}
	m.current = next
	listeners := make([]func(RuntimeSettings), len(m.listeners))
	copy(listeners, m.listeners)
	m.mu.Unlock()

	for _, fn := range listeners {
		fn(next)
	}
	return next, nil
}
