package emby

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
)

const metaKeyEmbyConfig = "emby_settings_v1"

// MetaStore is the minimal kv_meta interface satisfied by *media.Store.
type MetaStore interface {
	GetMeta(key, def string) string
	SetMeta(key, value string) error
}

// Config holds runtime Emby Server integration settings persisted in SQLite kv_meta.
type Config struct {
	Enabled      bool   `json:"enabled"`
	ServerURL    string `json:"serverUrl"`    // Internal/API URL used by dbemby-115 (e.g. http://127.0.0.1:8096)
	PublicURL    string `json:"publicUrl"`    // Browser URL opened when clicking "已在 Emby" (defaults to ServerURL)
	APIKey       string `json:"apiKey,omitempty"`
	ServerID     string `json:"serverId"`
	ServerName   string `json:"serverName"`
	LibraryID    string `json:"libraryId"`
	LibraryName  string `json:"libraryName"`
	StrmLocalDir string `json:"strmLocalDir"` // Host filesystem root where .strm/NFO/artwork are written
	StrmEmbyPath string `json:"strmEmbyPath"` // Corresponding mount path inside Emby container (e.g. /strm)
	PlayBaseURL  string `json:"playBaseUrl"`  // Base URL written inside .strm (e.g. http://192.168.1.164:11513)
	WriteNFO         bool   `json:"writeNfo"`
	WriteArtwork     bool   `json:"writeArtwork"`
	WriteTrailer     bool   `json:"writeTrailer"`
	ExtractMediaInfo bool   `json:"extractMediaInfo"`
	AutoPlayOnIngest bool   `json:"autoPlayOnIngest"`
	MaxBackdrops     int    `json:"maxBackdrops"`
	AutoSyncMTT      bool   `json:"autoSyncMtt"`
}

// ConfigPatch supports partial updates without accidentally wiping APIKey.
type ConfigPatch struct {
	Enabled          *bool   `json:"enabled"`
	ServerURL        *string `json:"serverUrl"`
	PublicURL        *string `json:"publicUrl"`
	APIKey           *string `json:"apiKey"`
	ClearAPIKey      bool    `json:"clearApiKey"`
	ServerID         *string `json:"serverId"`
	ServerName       *string `json:"serverName"`
	LibraryID        *string `json:"libraryId"`
	LibraryName      *string `json:"libraryName"`
	StrmLocalDir     *string `json:"strmLocalDir"`
	StrmEmbyPath     *string `json:"strmEmbyPath"`
	PlayBaseURL      *string `json:"playBaseUrl"`
	WriteNFO         *bool   `json:"writeNfo"`
	WriteArtwork     *bool   `json:"writeArtwork"`
	WriteTrailer     *bool   `json:"writeTrailer"`
	ExtractMediaInfo *bool   `json:"extractMediaInfo"`
	AutoPlayOnIngest *bool   `json:"autoPlayOnIngest"`
	MaxBackdrops     *int    `json:"maxBackdrops"`
	AutoSyncMTT      *bool   `json:"autoSyncMtt"`
}

// PublicView masks APIKey while exposing connection readiness for /admin and userscript.
type PublicView struct {
	Enabled          bool   `json:"enabled"`
	Configured       bool   `json:"configured"`
	ServerURL        string `json:"serverUrl"`
	PublicURL        string `json:"publicUrl"`
	APIKeySet        bool   `json:"apiKeySet"`
	APIKeyMasked     string `json:"apiKeyMasked,omitempty"`
	ServerID         string `json:"serverId"`
	ServerName       string `json:"serverName"`
	LibraryID        string `json:"libraryId"`
	LibraryName      string `json:"libraryName"`
	StrmLocalDir     string `json:"strmLocalDir"`
	StrmEmbyPath     string `json:"strmEmbyPath"`
	PlayBaseURL      string `json:"playBaseUrl"`
	WriteNFO         bool   `json:"writeNfo"`
	WriteArtwork     bool   `json:"writeArtwork"`
	WriteTrailer     bool   `json:"writeTrailer"`
	ExtractMediaInfo bool   `json:"extractMediaInfo"`
	AutoPlayOnIngest bool   `json:"autoPlayOnIngest"`
	MaxBackdrops     int    `json:"maxBackdrops"`
	AutoSyncMTT      bool   `json:"autoSyncMtt"`
}

// DefaultConfig returns sensible defaults for Emby STRM integration.
func DefaultConfig(defaultStrmDir string) Config {
	dir := strings.TrimSpace(defaultStrmDir)
	if dir == "" {
		dir = "/opt/dbemby-115/data/strm"
	}
	return Config{
		Enabled:      false,
		LibraryName:  "JAV",
		StrmLocalDir: dir,
		StrmEmbyPath: "/strm",
		WriteNFO:         true,
		WriteArtwork:     true,
		WriteTrailer:     true,
		ExtractMediaInfo: true,
		MaxBackdrops:     6,
		AutoSyncMTT:      true,
	}
}

func maskKey(k string) string {
	k = strings.TrimSpace(k)
	if k == "" {
		return ""
	}
	if len(k) <= 8 {
		return "****"
	}
	return k[:4] + "****" + k[len(k)-4:]
}

func normalizeHTTPURL(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	sch := strings.ToLower(u.Scheme)
	if (sch != "http" && sch != "https") || strings.TrimSpace(u.Hostname()) == "" {
		return ""
	}
	return s
}

func normalizeURLOrigin(raw string) (string, string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return "", ""
	}
	return strings.ToLower(u.Scheme), strings.ToLower(u.Host)
}

// SanitizeConfig normalizes and bounds Emby config fields safely.
func SanitizeConfig(in, fallback Config) Config {
	out := in
	out.ServerURL = normalizeHTTPURL(out.ServerURL)
	out.PublicURL = normalizeHTTPURL(out.PublicURL)
	out.PlayBaseURL = normalizeHTTPURL(out.PlayBaseURL)
	out.APIKey = strings.TrimSpace(out.APIKey)
	out.ServerID = strings.TrimSpace(out.ServerID)
	out.ServerName = strings.TrimSpace(out.ServerName)
	out.LibraryID = strings.TrimSpace(out.LibraryID)
	out.LibraryName = strings.TrimSpace(out.LibraryName)
	if out.LibraryName == "" {
		out.LibraryName = "JAV"
	}
	out.StrmLocalDir = strings.TrimSpace(out.StrmLocalDir)
	if out.StrmLocalDir == "" {
		out.StrmLocalDir = fallback.StrmLocalDir
	}
	if out.StrmLocalDir != "" {
		out.StrmLocalDir = filepath.Clean(out.StrmLocalDir)
	}
	out.StrmEmbyPath = strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(out.StrmEmbyPath), `\`, "/"), "/")
	if out.StrmEmbyPath == "" {
		out.StrmEmbyPath = filepath.ToSlash(out.StrmLocalDir)
	}
	if out.MaxBackdrops < 0 {
		out.MaxBackdrops = 0
	} else if out.MaxBackdrops > 15 {
		out.MaxBackdrops = 15
	}
	return out
}

// IsReady returns true when Emby integration is enabled and has minimum required settings.
func (c Config) IsReady() bool {
	return c.Enabled && c.ServerURL != "" && c.APIKey != "" && c.StrmLocalDir != ""
}

// EffectivePublicURL returns PublicURL if configured, otherwise ServerURL.
func (c Config) EffectivePublicURL() string {
	if c.PublicURL != "" {
		return c.PublicURL
	}
	return c.ServerURL
}

// PublicView converts Config to a safe JSON view without raw API keys.
func (c Config) PublicView() PublicView {
	return PublicView{
		Enabled:      c.Enabled,
		Configured:   c.IsReady(),
		ServerURL:    c.ServerURL,
		PublicURL:    c.PublicURL,
		APIKeySet:    c.APIKey != "",
		APIKeyMasked: maskKey(c.APIKey),
		ServerID:     c.ServerID,
		ServerName:   c.ServerName,
		LibraryID:    c.LibraryID,
		LibraryName:  c.LibraryName,
		StrmLocalDir: c.StrmLocalDir,
		StrmEmbyPath: c.StrmEmbyPath,
		PlayBaseURL:  c.PlayBaseURL,
		WriteNFO:         c.WriteNFO,
		WriteArtwork:     c.WriteArtwork,
		WriteTrailer:     c.WriteTrailer,
		ExtractMediaInfo: c.ExtractMediaInfo,
		AutoPlayOnIngest: c.AutoPlayOnIngest,
		MaxBackdrops:     c.MaxBackdrops,
		AutoSyncMTT:      c.AutoSyncMTT,
	}
}

// ConfigManager handles thread-safe persisted Emby settings.
type ConfigManager struct {
	store     MetaStore
	defaults  Config
	mu        sync.RWMutex
	current   Config
	listeners []func(Config)
}

func NewConfigManager(store MetaStore, defaultStrmDir string) *ConfigManager {
	def := DefaultConfig(defaultStrmDir)
	cur := def
	if store != nil {
		if raw := strings.TrimSpace(store.GetMeta(metaKeyEmbyConfig, "")); raw != "" {
			loaded := def
			if err := json.Unmarshal([]byte(raw), &loaded); err == nil {
				cur = SanitizeConfig(loaded, def)
			}
		}
	}
	return &ConfigManager{
		store:    store,
		defaults: def,
		current:  cur,
	}
}

func (m *ConfigManager) Get() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.current
}

func (m *ConfigManager) OnChange(fn func(Config)) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	m.listeners = append(m.listeners, fn)
	m.mu.Unlock()
}

func (m *ConfigManager) Update(patch ConfigPatch) (Config, error) {
	m.mu.Lock()
	prev := m.current
	next := prev
	oldScheme, oldHost := normalizeURLOrigin(next.ServerURL)
	if patch.Enabled != nil {
		next.Enabled = *patch.Enabled
	}
	if patch.ServerURL != nil {
		v := strings.TrimSpace(*patch.ServerURL)
		if v == "" {
			next.ServerURL = ""
		} else {
			norm := normalizeHTTPURL(v)
			if norm == "" {
				m.mu.Unlock()
				return prev, fmt.Errorf("emby serverUrl 必须是有效的 http/https 地址")
			}
			next.ServerURL = norm
		}
	}
	if patch.PublicURL != nil {
		v := strings.TrimSpace(*patch.PublicURL)
		if v == "" {
			next.PublicURL = ""
		} else {
			norm := normalizeHTTPURL(v)
			if norm == "" {
				m.mu.Unlock()
				return prev, fmt.Errorf("emby publicUrl 必须是有效的 http/https 地址")
			}
			next.PublicURL = norm
		}
	}
	if patch.PlayBaseURL != nil {
		v := strings.TrimSpace(*patch.PlayBaseURL)
		if v == "" {
			next.PlayBaseURL = ""
		} else {
			norm := normalizeHTTPURL(v)
			if norm == "" {
				m.mu.Unlock()
				return prev, fmt.Errorf("playBaseUrl 必须是有效的 http/https 地址")
			}
			next.PlayBaseURL = norm
		}
	}
	newScheme, newHost := normalizeURLOrigin(next.ServerURL)
	hostChanged := oldHost != "" && (newHost == "" || oldScheme != newScheme || oldHost != newHost)
	if patch.ClearAPIKey {
		next.APIKey = ""
	} else if patch.APIKey != nil {
		v := strings.TrimSpace(*patch.APIKey)
		if v != "" && v != maskKey(m.current.APIKey) && v != "****" {
			next.APIKey = v
		} else if hostChanged {
			next.APIKey = ""
		}
	} else if hostChanged {
		next.APIKey = ""
	}
	if patch.ServerID != nil {
		next.ServerID = strings.TrimSpace(*patch.ServerID)
	}
	if patch.ServerName != nil {
		next.ServerName = strings.TrimSpace(*patch.ServerName)
	}
	if patch.LibraryID != nil {
		next.LibraryID = strings.TrimSpace(*patch.LibraryID)
	}
	if patch.LibraryName != nil {
		next.LibraryName = strings.TrimSpace(*patch.LibraryName)
	}
	if patch.StrmLocalDir != nil {
		next.StrmLocalDir = strings.TrimSpace(*patch.StrmLocalDir)
	}
	if patch.StrmEmbyPath != nil {
		next.StrmEmbyPath = strings.TrimSpace(*patch.StrmEmbyPath)
	}
	if patch.WriteNFO != nil {
		next.WriteNFO = *patch.WriteNFO
	}
	if patch.WriteArtwork != nil {
		next.WriteArtwork = *patch.WriteArtwork
	}
	if patch.WriteTrailer != nil {
		next.WriteTrailer = *patch.WriteTrailer
	}
	if patch.ExtractMediaInfo != nil {
		next.ExtractMediaInfo = *patch.ExtractMediaInfo
	}
	if patch.AutoPlayOnIngest != nil {
		next.AutoPlayOnIngest = *patch.AutoPlayOnIngest
	}
	if patch.MaxBackdrops != nil {
		next.MaxBackdrops = *patch.MaxBackdrops
	}
	if patch.AutoSyncMTT != nil {
		next.AutoSyncMTT = *patch.AutoSyncMTT
	}
	next = SanitizeConfig(next, m.defaults)
	if m.store != nil {
		raw, err := json.Marshal(next)
		if err != nil {
			m.mu.Unlock()
			return prev, err
		}
		if err := m.store.SetMeta(metaKeyEmbyConfig, string(raw)); err != nil {
			m.mu.Unlock()
			return prev, err
		}
	}
	m.current = next
	listeners := append([]func(Config){}, m.listeners...)
	m.mu.Unlock()
	for _, fn := range listeners {
		fn(next)
	}
	return next, nil
}
