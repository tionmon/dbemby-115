package mttlite

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Options configures a standalone or embedded mttlite Module.
type Options struct {
	Bootstrap                *Bootstrap
	WriteDB                  *sql.DB // optional shared SQLite writer (if nil, opens DataDir/mtt.db)
	ReadDB                   *sql.DB // optional shared SQLite reader (defaults to WriteDB when shared)
	TablePrefix              string  // e.g. "mtt_" when sharing dbemby-115's media.db
	ExternalAuth             func(*http.Request) bool
	ExtraRedactSecrets       []string
	AllowPrivateMediaForTest bool
	DisableMaintenance       bool
	DevMockMetaTube          bool
}

// Module is the self-contained facade bundling the MetaTube enhanced gateway,
// dynamic trailer proxy, Emby/Jellyfin integration, SQLite persistence, and
// Lite admin REST APIs.
type Module struct {
	boot               *Bootstrap
	store              *Store
	auth               *AuthManager
	resilience         *ResilienceManager
	mt                 *MetaTubeClient
	trailers           *TrailerService
	ms                 *MediaServerService
	gw                 *gatewayHandler
	mockMT             *MockMetaTubeServer
	redactMu           sync.RWMutex
	extraRedactSecrets []string

	settingsWriteMu sync.Mutex
	rtMu            sync.RWMutex
	rt              *RuntimeSettings

	maintCancel context.CancelFunc
	maintWg     sync.WaitGroup
	closeOnce   sync.Once
}

// New initializes all mttlite components and optionally starts the 12-hour
// background maintenance loop (VACUUM INTO backup, log prune, cache eviction).
func New(opts Options) (*Module, error) {
	var boot Bootstrap
	if opts.Bootstrap != nil {
		boot = *opts.Bootstrap
	} else {
		boot = *DefaultBootstrap()
	}
	if opts.DevMockMetaTube {
		boot.DevMockMetaTube = true
	}

	if err := prepareBootstrapDirs(&boot); err != nil {
		return nil, err
	}

	cacheDir := filepath.Join(boot.DataDir, "cache")
	backupDir := filepath.Join(boot.DataDir, "backups")

	var store *Store
	var err error
	if opts.WriteDB != nil {
		store, err = NewStoreFromDB(opts.WriteDB, opts.ReadDB, backupDir, opts.TablePrefix)
	} else {
		store, err = OpenStore(filepath.Join(boot.DataDir, "mtt.db"), backupDir)
	}
	if err != nil {
		return nil, err
	}

	var mockMT *MockMetaTubeServer
	if boot.DevMockMetaTube {
		mockMT = NewMockMetaTubeServer("mtt-dev-mock-token")
		boot.MetaTubeURL = mockMT.URL()
		boot.MetaTubeToken = "mtt-dev-mock-token"
	}

	rt, err := store.LoadRuntimeSettings(&boot)
	if err != nil {
		rt = DefaultRuntimeSettings(&boot)
	}
	if mockMT != nil {
		rt.MetaTubeURL = boot.MetaTubeURL
		rt.MetaTubeToken = boot.MetaTubeToken
	}

	authMgr, err := NewAuthManager(store, &boot, boot.HMACSecret, opts.ExternalAuth)
	if err != nil {
		if mockMT != nil {
			mockMT.Close()
		}
		_ = store.Close()
		return nil, err
	}

	allowPrivate := opts.AllowPrivateMediaForTest || boot.DevMockMetaTube

	mod := &Module{
		boot:               &boot,
		store:              store,
		auth:               authMgr,
		resilience:         NewResilienceManager(cacheDir),
		mockMT:             mockMT,
		extraRedactSecrets: append([]string{}, opts.ExtraRedactSecrets...),
		rt:                 rt,
	}

	mod.mt = NewMetaTubeClient(rt.MetaTubeURL, rt.MetaTubeToken, rt.ProxyURL, store, mod.resilience)
	mod.trailers = newTrailerService(mod.mt, boot.HMACSecret, rt, allowPrivate)
	mod.ms = NewMediaServerService(mod.mt, mod.Settings, func(level, msg string) {
		store.AddEventLog("mediaserver", level, msg, nil)
	})
	mod.ms.SetAllowPrivateMediaForTest(allowPrivate)
	mod.gw = newGatewayHandler(mod)

	if !opts.DisableMaintenance {
		maintCtx, maintCancel := context.WithCancel(context.Background())
		mod.maintCancel = maintCancel
		mod.maintWg.Add(1)
		go mod.runMaintenance(maintCtx, backupDir)
	}

	return mod, nil
}

// AddExtraRedactSecrets appends additional secrets (e.g. hot-rotated parent API tokens)
// to be scrubbed from diagnostic exports and gateway errors.
func (m *Module) AddExtraRedactSecrets(secrets ...string) {
	if m == nil || len(secrets) == 0 {
		return
	}
	m.redactMu.Lock()
	defer m.redactMu.Unlock()
	for _, raw := range secrets {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		dup := false
		for _, cur := range m.extraRedactSecrets {
			if cur == s {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		m.extraRedactSecrets = append(m.extraRedactSecrets, s)
	}
	if len(m.extraRedactSecrets) > 16 {
		m.extraRedactSecrets = m.extraRedactSecrets[len(m.extraRedactSecrets)-16:]
	}
}

func (m *Module) getExtraRedactSecrets() []string {
	if m == nil {
		return nil
	}
	m.redactMu.RLock()
	out := make([]string, len(m.extraRedactSecrets))
	copy(out, m.extraRedactSecrets)
	m.redactMu.RUnlock()
	return out
}

func (m *Module) runMaintenance(ctx context.Context, backupDir string) {
	defer m.maintWg.Done()
	ticker := time.NewTicker(12 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if backupDir != "" && m.store.OwnsDB() {
				if p, err := m.store.BackupNowContext(ctx, "daily", m.Settings().BackupRetentionCount); err == nil {
					m.store.AddEventLog("db", "info", "scheduled backup created: "+filepath.Base(p), nil)
				}
			}
			if pruned, err := m.store.PruneEventLogs(5000); err == nil && pruned > 0 {
				m.store.AddEventLog("db", "info", fmt.Sprintf("pruned %d old event log rows", pruned), nil)
			}
			if pruned, err := m.store.PruneTranslationCache(50000); err == nil && pruned > 0 {
				m.store.AddEventLog("db", "info", fmt.Sprintf("pruned %d old translation cache rows", pruned), nil)
			}
			_ = m.store.CheckpointWAL()
			m.resilience.PruneExpired()
			m.trailers.PruneExpired()
		}
	}
}

// GatewayHandler returns the pure headless MetaTube gateway + trailer proxy +
// webhook handler with strict port isolation and subpath-mounting support.
func (m *Module) GatewayHandler() http.Handler {
	return recoverMiddleware(m.gw)
}

func (m *Module) Auth() *AuthManager             { return m.auth }
func (m *Module) MetaTube() *MetaTubeClient      { return m.mt }
func (m *Module) Resilience() *ResilienceManager { return m.resilience }
func (m *Module) Trailers() *TrailerService      { return m.trailers }
func (m *Module) MediaServer() *MediaServerService {
	return m.ms
}
func (m *Module) Store() *Store { return m.store }

// Settings returns a concurrency-safe deep copy of the active RuntimeSettings.
func (m *Module) Settings() *RuntimeSettings {
	m.rtMu.RLock()
	defer m.rtMu.RUnlock()
	return m.rt.Clone()
}

// UpdateSettings validates, persists, and hot-applies a complete RuntimeSettings object.
func (m *Module) UpdateSettings(next *RuntimeSettings) error {
	if next == nil {
		return nil
	}
	m.settingsWriteMu.Lock()
	defer m.settingsWriteMu.Unlock()
	return m.updateSettingsLocked(next)
}

func (m *Module) updateSettingsLocked(next *RuntimeSettings) error {
	cp := next.Clone()
	cp.NormalizeDefaults(DefaultRuntimeSettings(m.boot))
	if err := cp.Validate(); err != nil {
		return err
	}
	if err := m.store.SaveRuntimeSettings(cp); err != nil {
		return err
	}
	m.rtMu.Lock()
	m.rt = cp
	m.rtMu.Unlock()

	m.mt.Reconfigure(cp.MetaTubeURL, cp.MetaTubeToken, cp.ProxyURL)
	m.trailers.ApplySettings(cp)
	if m.ms != nil {
		m.ms.invalidateSummaryCache()
	}
	m.store.AddEventLog("settings", "info", "runtime settings updated (lite)", nil)
	return nil
}

// UpdateSettingsPatch merges non-nil fields from patch onto the current settings,
// preserving existing secrets when masked placeholders are passed back, persists
// them to SQLite, and hot-reconfigures MetaTube and Trailer services.
func (m *Module) UpdateSettingsPatch(patch *RuntimeSettingsPatch) (*RuntimeSettings, error) {
	m.settingsWriteMu.Lock()
	defer m.settingsWriteMu.Unlock()
	cp := m.Settings()
	patch.ApplyTo(cp)
	if err := m.updateSettingsLocked(cp); err != nil {
		return nil, err
	}
	return m.Settings(), nil
}

// SignImagePath builds an HMAC-signed gateway image path with a 24-hour TTL:
// /v1/images/{kind}/{provider}/{id}?exp=<unix>&sig=<hex>
// so browser <img> tags (e.g. /admin) can load covers even when /v1/images/* requires auth.
func (m *Module) SignImagePath(kind, provider, id string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	p := strings.TrimSpace(provider)
	i := strings.TrimSpace(id)
	exp := time.Now().Add(24 * time.Hour).Unix()
	sig := m.signImage(k, p, i, exp)
	return fmt.Sprintf("/v1/images/%s/%s/%s?exp=%d&sig=%s",
		url.PathEscape(k), url.PathEscape(p), url.PathEscape(i), exp, sig)
}

func (m *Module) signImage(kind, provider, id string, exp int64) string {
	secret := ""
	if m != nil && m.boot != nil {
		secret = m.boot.HMACSecret
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("img\x00" + kind + "\x00" + provider + "\x00" + id + "\x00" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func (m *Module) verifyImageSig(kind, provider, id, expStr, sig string) bool {
	if m == nil || m.boot == nil || m.boot.HMACSecret == "" {
		return false
	}
	sig = strings.TrimSpace(sig)
	expStr = strings.TrimSpace(expStr)
	if sig == "" || expStr == "" {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || exp <= 0 || time.Now().Unix() > exp {
		return false
	}
	expected := m.signImage(strings.ToLower(strings.TrimSpace(kind)), strings.TrimSpace(provider), strings.TrimSpace(id), exp)
	return hmac.Equal([]byte(expected), []byte(sig))
}

// StartGatewayServer binds addr immediately and launches an HTTP server serving
// GatewayHandler(), gracefully shutting down when ctx is cancelled.
func (m *Module) StartGatewayServer(ctx context.Context, addr string) (*http.Server, error) {
	srv, _, err := m.StartGatewayServerWithWait(ctx, addr)
	return srv, err
}

// StartGatewayServerWithWait binds addr immediately and launches an HTTP server
// serving GatewayHandler(). The returned channel closes only AFTER srv.Shutdown
// completes and the server goroutine has exited.
func (m *Module) StartGatewayServerWithWait(ctx context.Context, addr string) (*http.Server, <-chan struct{}, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = m.boot.ListenAddr
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	srv := &http.Server{
		Addr:              ln.Addr().String(),
		Handler:           m.GatewayHandler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
	}

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(ln)
	}()

	done := make(chan struct{})
	go func() {
		defer close(done)
		if ctx != nil {
			select {
			case <-ctx.Done():
				shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := srv.Shutdown(shCtx); err != nil {
					_ = srv.Close()
				}
				<-serveDone
			case <-serveDone:
			}
		} else {
			<-serveDone
		}
	}()

	return srv, done, nil
}

// Close shuts down background maintenance, MediaServer timers/workers,
// optional embedded mock server, and owned SQLite connections cleanly.
func (m *Module) Close() error {
	var closeErr error
	m.closeOnce.Do(func() {
		if m.maintCancel != nil {
			m.maintCancel()
			m.maintWg.Wait()
		}
		if m.ms != nil {
			m.ms.Stop()
		}
		if m.mt != nil {
			m.mt.Close()
		}
		if m.trailers != nil {
			m.trailers.CloseIdleConnections()
		}
		if m.resilience != nil {
			m.resilience.Wait()
		}
		if m.mockMT != nil {
			m.mockMT.Close()
		}
		if m.store != nil {
			closeErr = m.store.Close()
		}
	})
	return closeErr
}
