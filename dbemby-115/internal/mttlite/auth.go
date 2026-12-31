package mttlite

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const sessionCookieName = "mtt_session"

// ErrStandaloneAuthDisabled is returned when standalone auth mutations are invoked
// while external authentication is attached or auth is disabled.
var ErrStandaloneAuthDisabled = errors.New("standalone auth is disabled")

type authState struct {
	Username     string `json:"username"`
	PasswordSalt string `json:"password_salt"`
	PasswordHash string `json:"password_hash"`
	APIKey       string `json:"api_key"`
}

type loginBucket struct {
	tokens   float64
	lastTime time.Time
}

// AuthManager supports BOTH:
//  1. External injected auth (e.g., dbemby-115's unified db115_* Bearer/query token)
//  2. Standalone built-in auth (mtt_* API key, 100k-round HMAC-SHA256 salted password, 7-day session cookie)
type AuthManager struct {
	store        *Store
	hmacSecret   string
	authDisabled bool
	externalAuth func(*http.Request) bool

	mu    sync.RWMutex
	state *authState

	loginSem     chan struct{}
	loginMu      sync.Mutex
	loginBuckets map[string]*loginBucket
}

func NewAuthManager(store *Store, boot *Bootstrap, hmacSecret string, externalAuth func(*http.Request) bool) (*AuthManager, error) {
	if boot == nil {
		boot = DefaultBootstrap()
	}
	am := &AuthManager{
		store:        store,
		hmacSecret:   hmacSecret,
		authDisabled: boot.AuthDisabled,
		externalAuth: externalAuth,
		loginSem:     make(chan struct{}, 4),
		loginBuckets: make(map[string]*loginBucket),
	}
	if err := am.loadOrSeed(boot); err != nil {
		return nil, err
	}
	return am, nil
}

func (a *AuthManager) loadOrSeed(boot *Bootstrap) error {
	var loaded *authState
	if a.store != nil {
		raw, ok, err := a.store.GetSetting("auth_state")
		if err != nil {
			return err
		}
		if ok && strings.TrimSpace(raw) != "" {
			var st authState
			if json.Unmarshal([]byte(raw), &st) == nil && (st.Username != "" || st.APIKey != "") {
				if st.Username != "" {
					if st.APIKey == "" {
						st.APIKey = generateAPIKey()
						_ = a.persist(&st)
					}
					a.state = &st
					return nil
				}
				loaded = &st
			}
		}
	}

	if boot.InitialUser != "" && boot.InitialPass != "" {
		apiKey := strings.TrimSpace(boot.APIKey)
		if loaded != nil && loaded.APIKey != "" {
			apiKey = loaded.APIKey
		}
		if apiKey == "" {
			apiKey = generateAPIKey()
		}
		salt := randomHex(16)
		st := &authState{
			Username:     boot.InitialUser,
			PasswordSalt: salt,
			PasswordHash: hashPassword(boot.InitialPass, salt),
			APIKey:       apiKey,
		}
		if err := a.persist(st); err != nil {
			return err
		}
		a.state = st
		return nil
	}

	if loaded != nil {
		a.state = loaded
		return nil
	}

	if strings.TrimSpace(boot.APIKey) != "" {
		a.state = &authState{APIKey: strings.TrimSpace(boot.APIKey)}
	}
	return nil
}

func (a *AuthManager) persist(st *authState) error {
	if a.store == nil {
		return nil
	}
	b, _ := json.Marshal(st)
	return a.store.SetSetting("auth_state", string(b))
}

func (a *AuthManager) NeedsSetup() bool {
	if a.authDisabled || a.externalAuth != nil {
		return false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.state == nil || a.state.Username == "" || a.state.PasswordHash == ""
}

func (a *AuthManager) APIKey() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.state == nil {
		return ""
	}
	return a.state.APIKey
}

func (a *AuthManager) Setup(username, password string) (string, error) {
	if a.externalAuth != nil || a.authDisabled {
		return "", ErrStandaloneAuthDisabled
	}
	username = strings.TrimSpace(username)
	if len(username) < 2 || len(password) < 6 {
		return "", errors.New("用户名至少 2 位，密码至少 6 位")
	}
	if strings.Contains(username, "|") {
		return "", errors.New("用户名不能包含字符 '|'")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state != nil && a.state.Username != "" && a.state.PasswordHash != "" {
		return "", errors.New("管理员账号已初始化")
	}
	apiKey := ""
	if a.state != nil && a.state.APIKey != "" {
		apiKey = a.state.APIKey
	} else {
		apiKey = generateAPIKey()
	}
	salt := randomHex(16)
	st := &authState{
		Username:     username,
		PasswordSalt: salt,
		PasswordHash: hashPassword(password, salt),
		APIKey:       apiKey,
	}
	if err := a.persist(st); err != nil {
		return "", err
	}
	a.state = st
	return apiKey, nil
}

func (a *AuthManager) VerifyPassword(username, password string) bool {
	if a.externalAuth != nil || a.authDisabled {
		return false
	}
	a.mu.RLock()
	st := a.state
	a.mu.RUnlock()
	if st == nil || st.Username == "" || st.PasswordHash == "" {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(username), []byte(st.Username)) != 1 {
		return false
	}
	got := hashPassword(password, st.PasswordSalt)
	return subtle.ConstantTimeCompare([]byte(got), []byte(st.PasswordHash)) == 1
}

func (a *AuthManager) RotateAPIKey() (string, error) {
	if a.externalAuth != nil || a.authDisabled {
		return "", ErrStandaloneAuthDisabled
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state == nil {
		a.state = &authState{}
	}
	a.state.APIKey = generateAPIKey()
	if err := a.persist(a.state); err != nil {
		return "", err
	}
	return a.state.APIKey, nil
}

// acquireLoginSlot applies a per-IP token bucket (burst 10, 0.5 req/s) and
// a concurrency cap of 4 to prevent 100k-round HMAC CPU DoS on /api/v1/auth/login.
func (a *AuthManager) acquireLoginSlot(r *http.Request) (func(), bool) {
	ip := clientIPFromRemoteAddr(r)
	const (
		burst      = 10.0
		refillRate = 0.5 // 1 token per 2 seconds
		maxBuckets = 1024
	)
	now := time.Now()
	a.loginMu.Lock()
	if len(a.loginBuckets) >= maxBuckets {
		for k, b := range a.loginBuckets {
			if now.Sub(b.lastTime) > 10*time.Minute {
				delete(a.loginBuckets, k)
			}
		}
		if len(a.loginBuckets) >= maxBuckets {
			a.loginBuckets = make(map[string]*loginBucket)
		}
	}
	b, ok := a.loginBuckets[ip]
	if !ok {
		b = &loginBucket{tokens: burst, lastTime: now}
		a.loginBuckets[ip] = b
	} else {
		elapsed := now.Sub(b.lastTime).Seconds()
		if elapsed > 0 {
			b.tokens += elapsed * refillRate
			if b.tokens > burst {
				b.tokens = burst
			}
			b.lastTime = now
		}
	}
	if b.tokens < 1.0 {
		a.loginMu.Unlock()
		return nil, false
	}
	b.tokens -= 1.0
	a.loginMu.Unlock()

	select {
	case a.loginSem <- struct{}{}:
		return func() { <-a.loginSem }, true
	default:
		return nil, false
	}
}

func clientIPFromRemoteAddr(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return "unknown"
	}
	return host
}

func (a *AuthManager) IssueSessionCookie(w http.ResponseWriter, r *http.Request, username string) {
	exp := time.Now().Add(7 * 24 * time.Hour).Unix()
	payload := fmt.Sprintf("%s|%d", username, exp)
	sig := a.sign(payload)
	token := base64.RawURLEncoding.EncodeToString([]byte(payload + "|" + sig))
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		MaxAge:   7 * 24 * 3600,
	})
}

func (a *AuthManager) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
}

func (a *AuthManager) IsAuthenticated(r *http.Request) (bool, string) {
	if a.authDisabled {
		return true, "anonymous"
	}

	// Strict isolation: when ExternalAuth is configured, NEVER fall through to
	// standalone mtt_* API keys or mtt_session cookies.
	if a.externalAuth != nil {
		return a.externalAuth(r), "external"
	}

	a.mu.RLock()
	st := a.state
	a.mu.RUnlock()

	if st != nil && st.APIKey != "" {
		candidates := []string{
			strings.TrimSpace(r.Header.Get("X-API-Key")),
			strings.TrimSpace(r.URL.Query().Get("api_key")),
			strings.TrimSpace(r.URL.Query().Get("token")),
		}
		if authz := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authz), "bearer ") {
			candidates = append(candidates, strings.TrimSpace(authz[7:]))
		}
		for _, c := range candidates {
			if c != "" && subtle.ConstantTimeCompare([]byte(c), []byte(st.APIKey)) == 1 {
				return true, "api_key"
			}
		}
	}

	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return false, ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return false, ""
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 3 {
		return false, ""
	}
	user, expStr, sig := parts[0], parts[1], parts[2]
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false, ""
	}
	expected := a.sign(user + "|" + expStr)
	if expected == "" || !hmac.Equal([]byte(expected), []byte(sig)) {
		return false, ""
	}
	return true, user
}

// RequireAuth enforces strict authentication (ExternalAuth, API key/token, or session cookie).
func (a *AuthManager) RequireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ok, _ := a.IsAuthenticated(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

// RequireGatewayAuth accepts authenticated requests OR private RFC1918 LAN / loopback
// clients for frictionless Emby/Jellyfin MetaTube plugin pairing.
func (a *AuthManager) RequireGatewayAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ok, _ := a.IsAuthenticated(r); ok {
			next(w, r)
			return
		}
		if isPrivateLANRequest(r) {
			next(w, r)
			return
		}
		writeGatewayError(w, http.StatusUnauthorized, "Unauthorized")
	}
}

var proxyForwardHeaders = []string{
	"X-Forwarded-For",
	"X-Real-IP",
	"Forwarded",
	"CF-Connecting-IP",
	"True-Client-IP",
}

func isPrivateLANRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, h := range proxyForwardHeaders {
		if len(r.Header.Values(h)) > 0 {
			return false
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

func (a *AuthManager) sign(payload string) string {
	if a == nil || a.hmacSecret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(a.hmacSecret))
	mac.Write([]byte("session|" + payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// hashPassword computes iterated HMAC-SHA256 key stretching (100,000 rounds, zero external deps).
func hashPassword(password, salt string) string {
	h := sha256.Sum256([]byte(salt + ":" + password))
	for i := 0; i < 100000; i++ {
		mac := hmac.New(sha256.New, []byte(salt))
		mac.Write(h[:])
		copy(h[:], mac.Sum(nil))
	}
	return hex.EncodeToString(h[:])
}

func randomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func generateAPIKey() string {
	return "mtt_" + randomHex(20)
}
