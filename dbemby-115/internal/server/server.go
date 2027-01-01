package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dbemby-115/internal/actor"
	"dbemby-115/internal/avscan"
	"dbemby-115/internal/config"
	"dbemby-115/internal/drive"
	"dbemby-115/internal/emby"
	"dbemby-115/internal/magnet"
	"dbemby-115/internal/media"
	"dbemby-115/internal/metadata"
	"dbemby-115/internal/mttlite"
	"dbemby-115/internal/playlog"
	"dbemby-115/internal/push"
	"dbemby-115/internal/subtitle"
	"dbemby-115/internal/trailer"
	"dbemby-115/internal/translate"
)

const Version = "1.8.3"

const (
	metaKeyAPIToken        = "api_token_v1"
	metaKeyAPITokenEnvHash = "api_token_env_hash_v1"
)

type hitLogEntry struct {
	lastAt     time.Time
	suppressed int
}

// Server wires together HTTP endpoints for playback 302, server-side push, trailer DB/proxy, magnet aggregation, subtitles, actor profiles/lists, title translation, settings, auth, admin UI, and MCP compatibility.
type Server struct {
	cfg        config.Config
	settings   *config.SettingsManager
	client     drive.DriveClient
	store      *media.Store
	resolver   *media.Resolver
	trailer    *trailer.Resolver
	magnets    *magnet.Aggregator
	subtitles  *subtitle.Service
	actors     *actor.Service
	meta       *metadata.Service
	playlog    *playlog.Service
	translator *translate.Translator
	avscan     *avscan.Service
	mttlite    *mttlite.Module
	emby       *emby.Service
	mttTempDir  string
	queue       *push.Queue
	tokenMu     sync.RWMutex
	apiToken    string
	tokenSource string
	mux         *http.ServeMux

	hitLogMu    sync.Mutex
	hitLogState map[string]hitLogEntry

	syncRunning    atomic.Bool
	shutdownCtx    context.Context
	shutdownCancel context.CancelFunc
}

func hashAPITokenEnv(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "none"
	}
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// GenerateRandomAPIToken creates a cryptographically strong db115_* token.
func GenerateRandomAPIToken() string {
	buf := make([]byte, 24)
	_, _ = rand.Read(buf)
	return "db115_" + hex.EncodeToString(buf)
}

// ValidateAPIToken ensures a custom API token is safe for HTTP headers & URLs (4..128 visible ASCII chars).
func ValidateAPIToken(raw string) (string, error) {
	tok := strings.TrimSpace(raw)
	if len(tok) < 4 {
		return "", fmt.Errorf("Token 长度不能少于 4 个字符")
	}
	if len(tok) > 128 {
		return "", fmt.Errorf("Token 长度不能超过 128 个字符")
	}
	for i := 0; i < len(tok); i++ {
		b := tok[i]
		if b < 0x21 || b > 0x7e {
			return "", fmt.Errorf("Token 仅支持可见英文字符、数字和符号（不可含空格、换行或中文）")
		}
	}
	return tok, nil
}

// MaskAPIToken returns a safe masked preview of an API token for UI display.
func MaskAPIToken(tok string) string {
	n := len(tok)
	if n == 0 {
		return ""
	}
	if n <= 8 {
		return tok[:1] + strings.Repeat("•", n-1)
	}
	if n <= 14 {
		return tok[:3] + "••••" + tok[n-2:]
	}
	return tok[:6] + "••••" + tok[n-4:]
}

func resolveInitialAPIToken(cfg config.Config, store *media.Store) (string, string) {
	envToken := strings.TrimSpace(cfg.APIToken)
	if store == nil {
		if envToken != "" {
			return envToken, "env"
		}
		return "", "open"
	}

	storedToken := strings.TrimSpace(store.GetMeta(metaKeyAPIToken, ""))
	storedEnvHash := strings.TrimSpace(store.GetMeta(metaKeyAPITokenEnvHash, ""))
	curEnvHash := hashAPITokenEnv(envToken)

	// If user previously customized the token via WebUI:
	// - Keep the customized token across restarts while DBEMBY_API_TOKEN remains unchanged.
	// - If operator explicitly changes DBEMBY_API_TOKEN in env (e.g. emergency recovery), honor the new env token.
	if storedEnvHash != "" && storedToken != "" {
		if envToken == "" || storedEnvHash == curEnvHash {
			return storedToken, "custom"
		}
		_ = store.SetMeta(metaKeyAPITokenEnvHash, "")
		return envToken, "env"
	}

	if envToken != "" {
		return envToken, "env"
	}
	if cfg.AllowOpenAdmin {
		return "", "open"
	}
	if storedToken != "" {
		return storedToken, "auto"
	}
	generated := GenerateRandomAPIToken()
	_ = store.SetMeta(metaKeyAPIToken, generated)
	return generated, "auto"
}

// New creates the HTTP server, loads persisted runtime settings + trailer DB, and ensures an API token exists unless AllowOpenAdmin is enabled.
func New(cfg config.Config, client drive.DriveClient, store *media.Store, resolver *media.Resolver, queue *push.Queue) *Server {
	token, tokenSource := resolveInitialAPIToken(cfg, store)

	sm := config.NewSettingsManager(store, cfg)
	cur := sm.Get()
	if queue != nil {
		queue.UpdateDefaults(
			cur.Root,
			cur.MinSizeMB,
			time.Duration(cur.SuspendAfterSec)*time.Second,
			time.Duration(cur.SuspendPollSec)*time.Second,
		)
	}
	tr := trailer.NewResolver(store, trailer.NetworkConfig{
		ProxyURL:   cur.TrailerProxyURL,
		ProxyToken: cur.TrailerProxyToken,
		ProxyVideo: cur.TrailerProxyVideo,
	})
	magAgg := magnet.NewAggregator()
	subSvc := subtitle.NewService()
	actorSvc := actor.NewService(store)
	metaSvc := metadata.NewService(store, tr)
	playlogSvc := playlog.NewService(store)
	trans := translate.New(store, translate.Config{
		Provider:      cur.TranslateProvider,
		TargetLang:    cur.TranslateTargetLang,
		OpenAIBaseURL: cur.OpenAIBaseURL,
		OpenAIAPIKey:  cur.OpenAIAPIKey,
		OpenAIModel:   cur.OpenAIModel,
		OpenAIPrompt:  cur.OpenAIPrompt,
	})
	sm.OnChange(func(next config.RuntimeSettings) {
		if queue != nil {
			queue.UpdateDefaults(
				next.Root,
				next.MinSizeMB,
				time.Duration(next.SuspendAfterSec)*time.Second,
				time.Duration(next.SuspendPollSec)*time.Second,
			)
		}
		tr.UpdateNetworkConfig(trailer.NetworkConfig{
			ProxyURL:   next.TrailerProxyURL,
			ProxyToken: next.TrailerProxyToken,
			ProxyVideo: next.TrailerProxyVideo,
		})
		trans.UpdateConfig(translate.Config{
			Provider:      next.TranslateProvider,
			TargetLang:    next.TranslateTargetLang,
			OpenAIBaseURL: next.OpenAIBaseURL,
			OpenAIAPIKey:  next.OpenAIAPIKey,
			OpenAIModel:   next.OpenAIModel,
			OpenAIPrompt:  next.OpenAIPrompt,
		})
	})

	avSvc := initAVScan(store)
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())
	s := &Server{
		cfg:            cfg,
		settings:       sm,
		client:         client,
		store:          store,
		resolver:       resolver,
		trailer:        tr,
		magnets:        magAgg,
		subtitles:      subSvc,
		actors:         actorSvc,
		meta:           metaSvc,
		playlog:        playlogSvc,
		translator:     trans,
		avscan:         avSvc,
		queue:          queue,
		apiToken:       token,
		tokenSource:    tokenSource,
		mux:            http.NewServeMux(),
		hitLogState:    make(map[string]hitLogEntry),
		shutdownCtx:    shutdownCtx,
		shutdownCancel: shutdownCancel,
	}

	mttMod, mttTmpDir := initMTTLite(cfg, store, s.APIToken)
	s.mttlite = mttMod
	s.mttTempDir = mttTmpDir

	defaultStrmDir := ""
	if strings.TrimSpace(cfg.DataDir) != "" {
		defaultStrmDir = cfg.DataDir + "/strm"
	} else if strings.TrimSpace(cfg.DBPath) != "" && cfg.DBPath != ":memory:" {
		defaultStrmDir = strings.TrimRight(cfg.DBPath, "/") + ".strm"
	}
	port := cfg.Port
	if port <= 0 {
		port = 11513
	}
	embySvc, embyErr := emby.NewService(emby.ServiceOptions{
		MediaStore:         store,
		Resolver:           resolver,
		MTTLite:            mttMod,
		Trailer:            tr,
		DefaultStrmDir:     defaultStrmDir,
		DefaultPlayBaseURL: fmt.Sprintf("http://127.0.0.1:%d", port),
		APITokenProvider:   s.APIToken,
	})
	if embyErr == nil {
		s.emby = embySvc
	}

	s.wireEmbyPushHook()
	s.registerRoutes()
	return s
}

// BeginShutdown signals long-lived SSE streams and long-poll handlers to terminate immediately.
func (s *Server) BeginShutdown() {
	if s.shutdownCancel != nil {
		s.shutdownCancel()
	}
}

// Settings returns the live runtime settings manager.
func (s *Server) Settings() *config.SettingsManager { return s.settings }

// Trailer returns the server-side 3-stage FANZA trailer resolver.
func (s *Server) Trailer() *trailer.Resolver { return s.trailer }

// AVScan returns the integrated avscan.cc image search service.
func (s *Server) AVScan() *avscan.Service { return s.avscan }

// MTTLite returns the integrated mtt-lite MetaTube enhanced gateway module.
func (s *Server) MTTLite() *mttlite.Module { return s.mttlite }

// Emby returns the integrated Emby Server STRM & parallel pre-scrape service.
func (s *Server) Emby() *emby.Service { return s.emby }

// Close stops background server workers such as the playlog retention scheduler and metadata crawler.
func (s *Server) Close() {
	s.BeginShutdown()
	if s.resolver != nil {
		s.resolver.Close()
	}
	if s.emby != nil {
		s.emby.Close()
	}
	if s.meta != nil {
		s.meta.Close()
	}
	if s.playlog != nil {
		s.playlog.Close()
	}
	if s.avscan != nil {
		s.avscan.Close()
	}
	if s.mttlite != nil {
		_ = s.mttlite.Close()
	}
	if s.mttTempDir != "" {
		_ = os.RemoveAll(s.mttTempDir)
	}
}

// APIToken returns the active API token (empty only if AllowOpenAdmin=true and no token set).
func (s *Server) APIToken() string {
	s.tokenMu.RLock()
	tok := s.apiToken
	s.tokenMu.RUnlock()
	return tok
}

// APITokenSource returns how the current API token was configured ("env" | "auto" | "custom" | "open").
func (s *Server) APITokenSource() string {
	s.tokenMu.RLock()
	src := s.tokenSource
	s.tokenMu.RUnlock()
	return src
}

// UpdateAPIToken validates, persists to SQLite, and hot-reloads the server API token across all subsystems without restart.
func (s *Server) UpdateAPIToken(raw string) (string, error) {
	newTok, err := ValidateAPIToken(raw)
	if err != nil {
		return "", err
	}
	s.tokenMu.Lock()
	if s.store != nil {
		if err := s.store.SetMeta(metaKeyAPIToken, newTok); err != nil {
			s.tokenMu.Unlock()
			return "", err
		}
		if err := s.store.SetMeta(metaKeyAPITokenEnvHash, hashAPITokenEnv(s.cfg.APIToken)); err != nil {
			s.tokenMu.Unlock()
			return "", err
		}
	}
	oldTok := s.apiToken
	s.apiToken = newTok
	s.tokenSource = "custom"
	s.tokenMu.Unlock()

	if s.mttlite != nil {
		s.mttlite.AddExtraRedactSecrets(oldTok, newTok)
	}
	log.Printf("API token hot-reloaded (len=%d, source=custom)", len(newTok))
	return newTok, nil
}

func (s *Server) registerRoutes() {
	// Root & Admin UI
	s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/admin", http.StatusFound)
	})
	s.mux.HandleFunc("GET /admin", s.handleAdminUI)
	s.mux.HandleFunc("GET /javdb-helper.user.js", s.handleUserscript)
	s.mux.HandleFunc("HEAD /javdb-helper.user.js", s.handleUserscript)

	// Health, Runtime Settings & Play Index
	s.mux.HandleFunc("GET /health", s.handleHealth)
	s.mux.HandleFunc("GET /api/settings", s.requireAuth(s.handleSettingsGet))
	s.mux.HandleFunc("PUT /api/settings", s.requireAuth(s.handleSettingsUpdate))
	s.mux.HandleFunc("GET /api/lookup", s.handleLookup)
	s.mux.HandleFunc("POST /api/lookup/batch", s.handleLookupBatch)
	s.mux.HandleFunc("POST /api/upsert", s.requireAuth(s.handleUpsert))
	s.mux.HandleFunc("POST /api/sync", s.requireAuth(s.handleSync))
	s.mux.HandleFunc("GET /api/items", s.requireAuth(s.handleListItems))
	s.mux.HandleFunc("DELETE /api/item/{pickcode}", s.requireAuth(s.handleDeleteItem))

	// Server-side 3-stage FANZA Trailer Resolver, SQLite Cache & Optional Video Proxy
	s.mux.HandleFunc("GET /api/trailer", s.handleTrailerResolve)
	s.mux.HandleFunc("POST /api/trailer/batch", s.handleTrailerBatch)
	s.mux.HandleFunc("GET /api/trailer/video", s.handleTrailerVideoProxy)
	s.mux.HandleFunc("HEAD /api/trailer/video", s.handleTrailerVideoProxy)
	s.mux.HandleFunc("POST /api/trailer/test", s.requireAuth(s.handleTrailerTest))
	s.mux.HandleFunc("POST /api/trailer/cache/clear", s.requireAuth(s.handleTrailerCacheClear))

	// Multi-Engine Magnet Aggregator
	s.mux.HandleFunc("GET /api/magnets", s.handleMagnetSearch)

	// External Subtitles (Xunlei Oracle + SubtitleCat) & One-Click 115 Upload
	s.mux.HandleFunc("GET /api/subtitles", s.handleSubtitleSearch)
	s.mux.HandleFunc("GET /api/subtitles/preview", s.handleSubtitlePreview)
	s.mux.HandleFunc("POST /api/subtitles/upload", s.requireAuth(s.handleSubtitleUpload))

	// Favorite/Blocked Actors (SQLite synced) & AVBase Actress Profiles
	s.mux.HandleFunc("GET /api/actors", s.handleActorsList)
	s.mux.HandleFunc("POST /api/actors", s.requireAuth(s.handleActorUpsert))
	s.mux.HandleFunc("DELETE /api/actors", s.requireAuth(s.handleActorDelete))
	s.mux.HandleFunc("DELETE /api/actors/{name}", s.requireAuth(s.handleActorDelete))
	s.mux.HandleFunc("GET /api/actor/profile", s.handleActorProfile)
	s.mux.HandleFunc("POST /api/actor/profiles", s.handleActorProfilesBatch)

	// Media Library Cards, Groups & Merged DMM + JavDB Metadata
	s.mux.HandleFunc("GET /api/library/cards", s.requireAuth(s.handleLibraryCards))
	s.mux.HandleFunc("POST /api/library/metadata/refresh", s.requireAuth(s.handleLibraryMetaRefresh))
	s.mux.HandleFunc("GET /api/library/metadata/status", s.requireAuth(s.handleLibraryMetaStatus))
	s.mux.HandleFunc("POST /api/library/metadata/merge", s.requireAuth(s.handleLibraryMetaMerge))
	s.mux.HandleFunc("GET /api/library/groups", s.requireAuth(s.handleLibraryGroupsList))
	s.mux.HandleFunc("POST /api/library/groups", s.requireAuth(s.handleLibraryGroupCreate))
	s.mux.HandleFunc("DELETE /api/library/groups/{id}", s.requireAuth(s.handleLibraryGroupDelete))
	s.mux.HandleFunc("PUT /api/library/groups/item", s.requireAuth(s.handleLibraryGroupItemUpdate))

	// Integrated Playback History, Instant-Close Alignment & 5-Field Cron Auto-Cleanup
	s.mux.HandleFunc("POST /api/playlog/report", s.handlePlaylogReport)
	s.mux.HandleFunc("POST /api/playlog/batch", s.handlePlaylogBatch)
	s.mux.HandleFunc("GET /api/playlog/resume", s.handlePlaylogResume)
	s.mux.HandleFunc("GET /api/playlog/history", s.requireAuth(s.handlePlaylogHistory))
	s.mux.HandleFunc("GET /api/playlog/stream", s.requireAuth(s.handlePlaylogStream))
	s.mux.HandleFunc("DELETE /api/playlog/history", s.requireAuth(s.handlePlaylogDeleteOrClear))
	s.mux.HandleFunc("DELETE /api/playlog/history/{key}", s.requireAuth(s.handlePlaylogDeleteOne))
	s.mux.HandleFunc("POST /api/playlog/clear-quick", s.requireAuth(s.handlePlaylogClearQuick))
	s.mux.HandleFunc("GET /api/playlog/retention", s.requireAuth(s.handlePlaylogRetentionGet))
	s.mux.HandleFunc("PUT /api/playlog/retention", s.requireAuth(s.handlePlaylogRetentionPut))
	s.mux.HandleFunc("POST /api/playlog/retention/run", s.requireAuth(s.handlePlaylogRetentionRun))

	// Title Translation (Google Free + OpenAI-Compatible, SQLite cached)
	s.mux.HandleFunc("POST /api/translate", s.handleTranslate)
	s.mux.HandleFunc("POST /api/translate/batch", s.handleTranslateBatch)
	s.mux.HandleFunc("POST /api/translate/test", s.requireAuth(s.handleTranslateTest))
	s.mux.HandleFunc("POST /api/translate/cache/clear", s.requireAuth(s.handleTranslateCacheClear))

	// 302 Direct Playback & M3U Playlists (public on LAN for PotPlayer zero-friction open)
	s.mux.HandleFunc("GET /p/{pickcode}", s.handlePlayRedirect)
	s.mux.HandleFunc("HEAD /p/{pickcode}", s.handlePlayRedirect)
	s.mux.HandleFunc("GET /p/{pickcode}/{filename}", s.handlePlayRedirect)
	s.mux.HandleFunc("HEAD /p/{pickcode}/{filename}", s.handlePlayRedirect)
	s.mux.HandleFunc("GET /m3u/{code}", s.handleM3U)

	// Server-side Push Queue & Long-Poll / SSE Stream
	s.mux.HandleFunc("POST /api/push/prepare", s.requireAuth(s.handlePushPrepare))
	s.mux.HandleFunc("POST /api/push", s.requireAuth(s.handlePushEnqueue))
	s.mux.HandleFunc("GET /api/jobs", s.requireAuth(s.handleJobsList))
	s.mux.HandleFunc("GET /api/jobs/stream", s.requireAuth(s.handleJobsStream))
	s.mux.HandleFunc("POST /api/jobs/poll-suspended", s.requireAuth(s.handlePollSuspended))
	s.mux.HandleFunc("POST /api/jobs/report-error", s.requireAuth(s.handleJobReportError))
	s.mux.HandleFunc("POST /api/jobs/{id}/retry", s.requireAuth(s.handleJobRetry))
	s.mux.HandleFunc("DELETE /api/jobs/{id}", s.requireAuth(s.handleJobDelete))

	// 115 Auth (QR Code Login + Manual Cookie) & API Token Hot-Reload
	s.mux.HandleFunc("GET /api/auth/status", s.requireAuth(s.handleAuthStatus))
	s.mux.HandleFunc("GET /api/auth/token", s.requireAuth(s.handleTokenInfo))
	s.mux.HandleFunc("PUT /api/auth/token", s.requireAuth(s.handleTokenUpdate))
	s.mux.HandleFunc("POST /api/auth/qrcode/start", s.requireAuth(s.handleQRStart))
	s.mux.HandleFunc("GET /api/auth/qrcode/poll", s.requireAuth(s.handleQRPoll))
	s.mux.HandleFunc("POST /api/auth/cookie", s.requireAuth(s.handleSetCookie))
	s.mux.HandleFunc("POST /api/auth/logout", s.requireAuth(s.handleLogout))

	// Drop-in MCP Streamable HTTP compatibility endpoint for javdb-helper v0.8.0!
	s.mux.HandleFunc("POST /mcp-server", s.requireAuth(s.handleMCP))
	s.mux.HandleFunc("GET /mcp-server", s.requireAuth(s.handleMCPGet))

	// Integrated AVScan & MTT-Lite modules
	s.registerModuleRoutes()
}

func isPrivateOrLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func isTrustedOrigin(origin, reqHost string) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return false
	}
	if isPrivateOrLoopbackHost(host) {
		return true
	}
	// Same host as request
	if rh, _, err := net.SplitHostPort(reqHost); err == nil {
		if strings.EqualFold(host, rh) {
			return true
		}
	} else if strings.EqualFold(host, strings.TrimSpace(reqHost)) {
		return true
	}
	// Trusted JavDB domains (needed for WebGL VR trailer <video crossorigin="anonymous">)
	if host == "javdb.com" || strings.HasSuffix(host, ".javdb.com") {
		return true
	}
	if strings.HasPrefix(host, "javdb") && strings.HasSuffix(host, ".com") {
		mid := host[len("javdb") : len(host)-len(".com")]
		allDigits := len(mid) > 0 && len(mid) <= 4
		for _, ch := range mid {
			if ch < '0' || ch > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return true
		}
	}
	return false
}

var gzipWriterPool = sync.Pool{
	New: func() any {
		gw, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return gw
	},
}

// bufferedGzipResponseWriter delays compression until Finish() so tiny (<1KB) or empty/204/304 responses pay zero gzip overhead.
type bufferedGzipResponseWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

// Unwrap exposes the underlying ResponseWriter so http.NewResponseController (SetReadDeadline/SetWriteDeadline) works seamlessly.
func (g *bufferedGzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *bufferedGzipResponseWriter) WriteHeader(code int) {
	if g.status == 0 {
		g.status = code
	}
}

func (g *bufferedGzipResponseWriter) Write(p []byte) (int, error) {
	if g.status == 0 {
		g.status = http.StatusOK
	}
	return g.buf.Write(p)
}

func (g *bufferedGzipResponseWriter) Finish() {
	code := g.status
	if code == 0 {
		code = http.StatusOK
	}
	raw := g.buf.Bytes()
	if code == http.StatusNoContent || code == http.StatusNotModified || len(raw) < 1024 || g.Header().Get("Content-Encoding") != "" {
		g.ResponseWriter.WriteHeader(code)
		if len(raw) > 0 {
			_, _ = g.ResponseWriter.Write(raw)
		}
		return
	}
	g.Header().Del("Content-Length")
	g.Header().Set("Content-Encoding", "gzip")
	g.Header().Add("Vary", "Accept-Encoding")
	g.ResponseWriter.WriteHeader(code)
	gw := gzipWriterPool.Get().(*gzip.Writer)
	gw.Reset(g.ResponseWriter)
	_, _ = gw.Write(raw)
	_ = gw.Close()
	gw.Reset(io.Discard)
	gzipWriterPool.Put(gw)
}

func shouldSkipDynamicGzip(r *http.Request) bool {
	if r.Method == http.MethodHead || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		return true
	}
	p := r.URL.Path
	// Skip binary streams, SSE event streams, and assets that already serve pre-compressed gzip + ETag.
	if strings.HasPrefix(p, "/p/") ||
		strings.HasPrefix(p, "/mtt/") ||
		strings.HasPrefix(p, "/v1/") ||
		p == "/mtt" ||
		strings.HasPrefix(p, "/api/avscan/thumb") ||
		strings.HasPrefix(p, "/api/trailer/video") ||
		p == "/api/jobs/stream" ||
		p == "/api/playlog/stream" ||
		p == "/admin" ||
		p == "/" ||
		p == "/javdb-helper.user.js" {
		return true
	}
	return false
}

// Handler returns the root HTTP handler wrapped with strict origin-aware CORS, CSRF protection, and pooled gzip compression.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" {
			if isTrustedOrigin(origin, r.Host) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Add("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, HEAD, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-API-Token, X-API-Key, Mcp-Session-Id, Accept")
				w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id, X-302-Cache, X-302-Mode")
			} else {
				if r.Method == http.MethodOptions {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
					writeJSON(w, http.StatusForbidden, map[string]any{
						"ok":    false,
						"error": "Forbidden cross-origin request",
					})
					return
				}
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// Restore default 30s body read deadline on standard mutating APIs (streaming uploads like /api/avscan/search override it via ResponseController).
		if (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete) && r.URL.Path != "/api/avscan/search" {
			rc := http.NewResponseController(w)
			_ = rc.SetReadDeadline(time.Now().Add(30 * time.Second))
		}
		if shouldSkipDynamicGzip(r) {
			s.mux.ServeHTTP(w, r)
			return
		}
		gzw := &bufferedGzipResponseWriter{ResponseWriter: w}
		s.mux.ServeHTTP(gzw, r)
		gzw.Finish()
	})
}

func (s *Server) isAuthenticated(r *http.Request) bool {
	active := s.APIToken()
	if active == "" {
		return true
	}
	provided := extractToken(r)
	return subtle.ConstantTimeCompare([]byte(provided), []byte(active)) == 1
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthenticated(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"ok":    false,
				"error": "Unauthorized: invalid or missing API token",
			})
			return
		}
		next(w, r)
	}
}

func extractToken(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			return strings.TrimSpace(auth[7:])
		}
		return auth
	}
	if hdr := strings.TrimSpace(r.Header.Get("X-API-Token")); hdr != "" {
		return hdr
	}
	return strings.TrimSpace(r.URL.Query().Get("token"))
}

func (s *Server) baseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		if remoteHost, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && isPrivateOrLoopbackHost(remoteHost) {
			scheme = "https"
		}
	}
	host := strings.TrimSpace(r.Host)
	if host == "" || strings.ContainsAny(host, " \t\r\n/@\\") {
		host = fmt.Sprintf("127.0.0.1:%d", s.cfg.Port)
	}
	return scheme + "://" + host
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, `{"ok":false,"error":"json marshal failed"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func readJSONBody(r *http.Request, dst any) error {
	defer r.Body.Close()
	limited := io.LimitReader(r.Body, 4*1024*1024)
	dec := json.NewDecoder(limited)
	return dec.Decode(dst)
}
