package drive

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SheltonZhu/115driver/pkg/crypto/m115"
	"github.com/SheltonZhu/115driver/pkg/driver"
	"github.com/google/uuid"
	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"
)

// CredentialStore persists 115 credentials across restarts (backed by SQLite kv_meta).
type CredentialStore interface {
	GetMeta(key, def string) string
	SetMeta(key, value string) error
}

const (
	metaKeyCookieCred = "cookie_credential_v1"
	metaKeyLoginApp   = "cookie_login_app"
)

type persistedCred struct {
	UID       string `json:"UID"`
	CID       string `json:"CID"`
	SEID      string `json:"SEID"`
	KID       string `json:"KID"`
	App       string `json:"app"`
	UpdatedAt int64  `json:"updatedAt"`
}

type qrHolder struct {
	mu        sync.Mutex
	session   *driver.QRCodeSession
	app       driver.LoginApp
	createdAt time.Time
	completed bool
}

type cachedFolder struct {
	cid       string
	expiresAt time.Time
}

type offlineTrack struct {
	InfoHash        string
	SaveDirID       string
	KnownSize       int64
	KnownName       string
	WasEmpty        bool
	SubmittedAt     time.Time
	LastProbeAt     time.Time
	LastSig         string
	StableSince     time.Time
	LastRawSummary  string
	RawFinished     bool
	VerifiedDone    bool
	DeleteScheduled bool
}

const (
	folderCacheTTL      = 30 * time.Minute
	folderCacheMaxSize  = 2048
	authStatusCacheTTL  = 10 * time.Second
	offlineSignTTL      = 4 * time.Minute
	emptyDirTrackTTL    = 90 * time.Second
	offlineTrackTTL     = 5 * time.Minute
	offlineProbeMaxAge  = 90 * time.Second
	offlineProbeMinGap  = 400 * time.Millisecond
	deferredTaskDelWait = 35 * time.Second
)

const (
	apiWebOfflineSpace     = "https://115.com/?ct=offline&ac=space"
	apiWebOfflineTaskLists = "https://115.com/web/lixian/?ct=lixian&ac=task_lists"
)

// CookieClient implements DriveClient using github.com/SheltonZhu/115driver with
// non-conflicting channel QR login, WAF cooldown protection, and global token-bucket QPS throttling.
type CookieClient struct {
	mu               sync.RWMutex
	raw              *driver.Pan115Client
	cred             *driver.Credential
	app              string
	loggedIn         bool
	userID           int64
	userName         string
	vip              int
	lastErr          string
	authGen          uint64
	wafCooldownUntil time.Time
	store            CredentialStore
	limiter          *rate.Limiter
	qrMu             sync.Mutex
	qrSessions       map[string]*qrHolder
	folderMu         sync.RWMutex
	folderCache      map[string]cachedFolder

	authCacheMu      sync.RWMutex
	authStatusCache  AuthStatus
	authStatusExp    time.Time
	authStatusGen    uint64
	authSF           singleflight.Group

	signMu        sync.Mutex
	signValue     string
	signTime      string
	signExpiresAt time.Time

	trackMu       sync.Mutex
	emptyDirSeen  map[string]time.Time
	recentOffline map[string]*offlineTrack
}

// NewCookieClient constructs a rate-limited 115 Cookie client and restores saved credentials if present.
func NewCookieClient(store CredentialStore, qps float64, burst int) *CookieClient {
	if qps <= 0 {
		qps = 2.5
	}
	if burst < 1 {
		burst = 4
	}
	c := &CookieClient{
		raw:           newRawDriver(),
		app:           string(driver.LoginAppTV),
		store:         store,
		limiter:       rate.NewLimiter(rate.Limit(qps), burst),
		qrSessions:    make(map[string]*qrHolder),
		folderCache:   make(map[string]cachedFolder),
		emptyDirSeen:  make(map[string]time.Time),
		recentOffline: make(map[string]*offlineTrack),
	}
	c.restoreFromStore()
	return c
}

func newBounded115Transport(maxIdle, maxPerHost int, idleTimeout, respHdrTimeout time.Duration) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ResponseHeaderTimeout = respHdrTimeout
	tr.MaxIdleConns = maxIdle
	tr.MaxIdleConnsPerHost = maxPerHost
	tr.IdleConnTimeout = idleTimeout
	return tr
}

var sharedQRPollHTTPClient = &http.Client{
	Timeout:   10 * time.Second,
	Transport: newBounded115Transport(8, 4, 30*time.Second, 10*time.Second),
}

func closeRawDriverIdle(cli *driver.Pan115Client) {
	if cli == nil || cli.Client == nil {
		return
	}
	if hc := cli.Client.GetClient(); hc != nil {
		hc.CloseIdleConnections()
	}
}

func newRawDriver() *driver.Pan115Client {
	httpClient := &http.Client{
		Timeout:   30 * time.Second,
		Transport: newBounded115Transport(32, 16, 90*time.Second, 20*time.Second),
	}
	cli := driver.Default()
	cli.SetHttpClient(httpClient)
	// CRITICAL: SetHttpClient replaces resty.Client and drops default headers!
	// Always re-apply genuine 115Browser UA + Referer so requests NEVER leak "go-resty/2.x" to 115 WAF!
	cli.SetUserAgent(driver.UA115Browser)
	cli.Client.SetHeader("Referer", "https://115.com/")
	return cli
}

func importCredentialClean(cli *driver.Pan115Client, cred *driver.Credential) *driver.Pan115Client {
	if cli == nil || cred == nil {
		return cli
	}
	cookies := map[string]string{
		driver.CookieNameUid:  cred.UID,
		driver.CookieNameCid:  cred.CID,
		driver.CookieNameSeid: cred.SEID,
	}
	if strings.TrimSpace(cred.KID) != "" {
		cookies[driver.CookieNameKid] = strings.TrimSpace(cred.KID)
	}
	cli.ImportCookies(cookies, driver.CookieDomain115)
	return cli
}

func (c *CookieClient) restoreFromStore() {
	if c.store == nil {
		return
	}
	rawJSON := strings.TrimSpace(c.store.GetMeta(metaKeyCookieCred, ""))
	if rawJSON == "" {
		return
	}
	var pc persistedCred
	if err := json.Unmarshal([]byte(rawJSON), &pc); err != nil || pc.UID == "" || pc.CID == "" || pc.SEID == "" {
		return
	}
	cred := &driver.Credential{
		UID:  pc.UID,
		CID:  pc.CID,
		SEID: pc.SEID,
		KID:  pc.KID,
	}
	c.mu.Lock()
	oldRaw := c.raw
	c.cred = cred
	if pc.App != "" {
		c.app = pc.App
	}
	c.raw = importCredentialClean(newRawDriver(), cred)
	c.loggedIn = true
	c.mu.Unlock()
	closeRawDriverIdle(oldRaw)
}

func (c *CookieClient) saveCredentialLocked(cred *driver.Credential, app string) error {
	if c.store == nil || cred == nil {
		return nil
	}
	pc := persistedCred{
		UID:       cred.UID,
		CID:       cred.CID,
		SEID:      cred.SEID,
		KID:       cred.KID,
		App:       app,
		UpdatedAt: time.Now().Unix(),
	}
	b, err := json.Marshal(pc)
	if err != nil {
		return err
	}
	_ = c.store.SetMeta(metaKeyLoginApp, app)
	return c.store.SetMeta(metaKeyCookieCred, string(b))
}

func (c *CookieClient) waitRate(ctx context.Context) error {
	c.mu.RLock()
	cool := c.wafCooldownUntil
	c.mu.RUnlock()
	if rem := time.Until(cool); rem > 0 {
		if rem > 4*time.Second {
			return fmt.Errorf("触发 115 频率风控冷却保护中（剩余 %d 秒），已暂停请求以保护账号", int(rem.Seconds())+1)
		}
		t := time.NewTimer(rem)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return c.limiter.Wait(ctx)
}

func (c *CookieClient) getClientWithGen() (*driver.Pan115Client, uint64, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.loggedIn || c.raw == nil {
		return nil, c.authGen, errors.New("115 尚未登录，请访问 /admin 扫码或导入 Cookie")
	}
	// Return an isolated shallow Pan115Client sharing the connection pool (resty.Client)
	// so concurrent goroutines never race on 115driver's mutable c.Request / c.UserID fields!
	return &driver.Pan115Client{
		Client: c.raw.Client,
		UserID: c.userID,
	}, c.authGen, nil
}

func (c *CookieClient) getClient() (*driver.Pan115Client, error) {
	cli, _, err := c.getClientWithGen()
	return cli, err
}

func (c *CookieClient) Mode() string { return "cookie" }

func (c *CookieClient) IsLoggedIn() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.loggedIn
}

func (c *CookieClient) invalidateAuthStatusCache() {
	c.authCacheMu.Lock()
	c.authStatusExp = time.Time{}
	c.authCacheMu.Unlock()
}

func (c *CookieClient) AuthStatus(ctx context.Context) AuthStatus {
	c.mu.RLock()
	gen := c.authGen
	st := AuthStatus{
		LoggedIn:  c.loggedIn,
		Mode:      "cookie",
		App:       c.app,
		UserID:    c.userID,
		UserName:  c.userName,
		VIP:       c.vip,
		LastError: c.lastErr,
	}
	c.mu.RUnlock()

	cli, err := c.getClient()
	if !st.LoggedIn || err != nil {
		return st
	}

	c.authCacheMu.RLock()
	if c.authStatusGen == gen && c.authStatusExp.After(time.Now()) {
		cached := c.authStatusCache
		c.authCacheMu.RUnlock()
		return cached
	}
	c.authCacheMu.RUnlock()

	ch := c.authSF.DoChan(fmt.Sprintf("auth:%d", gen), func() (any, error) {
		callCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		curSt := st
		if err := c.waitRate(callCtx); err != nil {
			return curSt, nil
		}
		// CRITICAL: Use direct ApiStatusCheck (my.115.com/?ct=guide&ac=status) with explicit transport/WAF check,
		// NEVER 115driver's CookieCheck() (which swallows TCP timeouts/5xx/WAF as ErrBadCookie) and NEVER LoginCheck() (kicks other sessions)!
		var statusRes struct {
			State json.RawMessage `json:"state"`
			ErrNo int             `json:"errno"`
			Code  int             `json:"code"`
		}
		resp, reqErr := cli.NewRequest().
			SetContext(callCtx).
			ForceContentType("application/json;charset=UTF-8").
			SetResult(&statusRes).
			Get(driver.ApiStatusCheck)
		if wafErr := c.checkWAF(resp); wafErr != nil {
			c.mu.Lock()
			if c.authGen == gen {
				c.lastErr = wafErr.Error()
			}
			curSt.LoggedIn = c.loggedIn
			curSt.LastError = c.lastErr
			c.mu.Unlock()
			return curSt, nil
		}
		if reqErr != nil || resp == nil || resp.StatusCode() != http.StatusOK {
			// Transient network/5xx error: keep c.loggedIn intact so transient blips never permanently brick 115!
			msg := "115 网络检查临时失败"
			if reqErr != nil {
				msg = reqErr.Error()
			} else if resp != nil {
				msg = fmt.Sprintf("115 状态检查 HTTP %d", resp.StatusCode())
			}
			c.mu.Lock()
			if c.authGen == gen {
				c.lastErr = msg
			}
			curSt.LoggedIn = c.loggedIn
			curSt.LastError = c.lastErr
			c.mu.Unlock()
			return curSt, nil
		}
		rawState := strings.TrimSpace(string(statusRes.State))
		stateExplicitFalse := rawState == "false" || rawState == "0" || rawState == `"0"` || rawState == `"false"`
		authRejected := statusRes.ErrNo == 99 || statusRes.ErrNo == 990001 || statusRes.Code == 99 || statusRes.Code == 990001
		if stateExplicitFalse || authRejected {
			c.mu.Lock()
			if c.authGen == gen {
				c.lastErr = "115 登录会话已失效，请重新扫码或导入 Cookie"
				c.loggedIn = false
			}
			curSt.LoggedIn = c.loggedIn
			curSt.LastError = c.lastErr
			c.mu.Unlock()
			return curSt, nil
		}
		if err := c.waitRate(callCtx); err == nil {
			if user, err := cli.GetUser(); err == nil && user != nil {
				c.mu.Lock()
				if c.authGen == gen {
					c.userID = user.UserID
					c.userName = user.UserName
					c.vip = user.Vip
					c.lastErr = ""
					c.loggedIn = true
					curSt.UserID = user.UserID
					curSt.UserName = user.UserName
					curSt.VIP = user.Vip
					curSt.LastError = ""
					curSt.LoggedIn = true
				} else {
					curSt.LoggedIn = c.loggedIn
					curSt.UserID = c.userID
					curSt.UserName = c.userName
					curSt.VIP = c.vip
					curSt.LastError = c.lastErr
				}
				c.mu.Unlock()
			}
		}
		if curSt.LoggedIn {
			if err := c.waitRate(callCtx); err == nil {
				if tasks, err := cli.ListOfflineTask(1); err == nil {
					curSt.Quota = tasks.Quota
				}
			}
			c.authCacheMu.Lock()
			c.authStatusCache = curSt
			c.authStatusGen = gen
			c.authStatusExp = time.Now().Add(authStatusCacheTTL)
			c.authCacheMu.Unlock()
		}
		return curSt, nil
	})
	select {
	case <-ctx.Done():
		return st
	case res := <-ch:
		if out, ok := res.Val.(AuthStatus); ok {
			return out
		}
		return st
	}
}

// ParseCookieCredential tolerantly extracts UID/CID/SEID/KID from:
// - Raw browser Cookie header ("Cookie: UID=...; CID=...; SEID=...; KID=...; other=a=b;")
// - Semicolon or newline separated key=value pairs
// - JSON object {"UID":"...","CID":"...","SEID":"...","KID":"..."}
func ParseCookieCredential(raw string) (*driver.Credential, error) {
	clean := strings.TrimSpace(raw)
	clean = strings.Trim(clean, `"'`)
	if clean == "" {
		return nil, errors.New("Cookie 不能为空")
	}

	kv := make(map[string]string)

	// 1. JSON format support
	if strings.HasPrefix(clean, "{") && strings.HasSuffix(clean, "}") {
		var m map[string]any
		if err := json.Unmarshal([]byte(clean), &m); err == nil {
			for k, v := range m {
				if v == nil {
					continue
				}
				kv[strings.ToUpper(strings.TrimSpace(k))] = strings.TrimSpace(fmt.Sprint(v))
			}
		}
	}

	// 2. Standard Cookie / multi-line key=value format
	if len(kv) == 0 {
		// Strip optional leading "Cookie:" header label
		if len(clean) >= 7 && strings.EqualFold(clean[:7], "cookie:") {
			clean = strings.TrimSpace(clean[7:])
		}
		splitter := func(r rune) bool {
			return r == ';' || r == '\n' || r == '\r'
		}
		for _, part := range strings.FieldsFunc(clean, splitter) {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			// Also handle "Cookie: UID=..." appearing on a line
			if len(part) >= 7 && strings.EqualFold(part[:7], "cookie:") {
				part = strings.TrimSpace(part[7:])
			}
			eq := strings.IndexByte(part, '=')
			if eq <= 0 {
				continue
			}
			key := strings.ToUpper(strings.TrimSpace(part[:eq]))
			val := strings.Trim(strings.TrimSpace(part[eq+1:]), `"'`)
			if key != "" && val != "" {
				kv[key] = val
			}
		}
	}

	cred := &driver.Credential{
		UID:  kv["UID"],
		CID:  kv["CID"],
		SEID: kv["SEID"],
		KID:  kv["KID"],
	}
	var missing []string
	if cred.UID == "" {
		missing = append(missing, "UID")
	}
	if cred.CID == "" {
		missing = append(missing, "CID")
	}
	if cred.SEID == "" {
		missing = append(missing, "SEID")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("Cookie 缺少必需字段: %s（至少需要 UID、CID、SEID，可选 KID）", strings.Join(missing, "、"))
	}
	return cred, nil
}

func (c *CookieClient) SetCookie(ctx context.Context, cookie string, app string) (AuthStatus, error) {
	cred, err := ParseCookieCredential(cookie)
	if err != nil {
		return AuthStatus{}, err
	}
	if strings.TrimSpace(app) == "" {
		app = "manual"
	}
	return c.applyCredential(ctx, cred, app)
}

// ImportEnvCookie loads an initial Cookie from DBEMBY_COOKIE if the client is not already logged in.
func (c *CookieClient) ImportEnvCookie(ctx context.Context, rawCookie string) error {
	if strings.TrimSpace(rawCookie) == "" || c.IsLoggedIn() {
		return nil
	}
	cred, err := ParseCookieCredential(rawCookie)
	if err != nil {
		return err
	}
	_, err = c.applyCredential(ctx, cred, "env")
	return err
}

func (c *CookieClient) applyCredential(ctx context.Context, cred *driver.Credential, app string) (AuthStatus, error) {
	if err := c.waitRate(ctx); err != nil {
		return AuthStatus{}, err
	}
	cli := importCredentialClean(newRawDriver(), cred)
	// Use non-kicking CookieCheck() + GetUser() instead of LoginCheck() so other 115 sessions stay alive!
	if err := cli.CookieCheck(); err != nil {
		closeRawDriverIdle(cli)
		return AuthStatus{}, fmt.Errorf("115 Cookie 校验失败（可能已过期或无效）: %w", err)
	}
	user, err := cli.GetUser()
	if err != nil {
		closeRawDriverIdle(cli)
		return AuthStatus{}, fmt.Errorf("读取 115 账号信息失败: %w", err)
	}

	c.mu.Lock()
	oldRaw := c.raw
	c.raw = cli
	c.cred = cred
	c.app = app
	c.loggedIn = true
	c.lastErr = ""
	c.authGen++
	if user != nil {
		c.userID = user.UserID
		c.userName = user.UserName
		c.vip = user.Vip
	}
	saveErr := c.saveCredentialLocked(cred, app)
	c.mu.Unlock()
	closeRawDriverIdle(oldRaw)
	c.invalidateAuthStatusCache()
	c.clearFolderCache()
	c.clearOfflineCaches()
	if saveErr != nil {
		return AuthStatus{}, saveErr
	}
	return c.AuthStatus(ctx), nil
}

func (c *CookieClient) Logout() error {
	c.mu.Lock()
	oldRaw := c.raw
	c.raw = newRawDriver()
	c.cred = nil
	c.loggedIn = false
	c.userID = 0
	c.userName = ""
	c.vip = 0
	c.lastErr = ""
	c.authGen++
	c.mu.Unlock()
	closeRawDriverIdle(oldRaw)
	c.invalidateAuthStatusCache()
	c.clearFolderCache()
	c.clearOfflineCaches()
	if c.store != nil {
		return c.store.SetMeta(metaKeyCookieCred, "")
	}
	return nil
}

func parseLoginApp(app string) driver.LoginApp {
	switch strings.ToLower(strings.TrimSpace(app)) {
	case "tv", "":
		return driver.LoginAppTV
	case "qandroid":
		return driver.LoginQAppAndroid
	case "alipaymini":
		return driver.LoginAppAlipayMini
	case "wechatmini":
		return driver.LoginAppWechatMini
	case "android":
		return driver.LoginAppAndroid
	case "ios":
		return driver.LoginAppIOS
	case "web":
		return driver.LoginAppWeb
	default:
		return driver.LoginAppTV
	}
}

func (c *CookieClient) StartQRCode(ctx context.Context, app string) (*QRSessionState, error) {
	if err := c.waitRate(ctx); err != nil {
		return nil, err
	}
	loginApp := parseLoginApp(app)
	tmp := newRawDriver()
	defer closeRawDriverIdle(tmp)
	sess, err := tmp.QRCodeStart()
	if err != nil {
		return nil, fmt.Errorf("获取 115 登录二维码失败: %w", err)
	}
	pngBytes, err := qrcode.Encode(sess.QrcodeContent, qrcode.Medium, 256)
	if err != nil {
		return nil, fmt.Errorf("生成二维码图片失败: %w", err)
	}

	sid := uuid.NewString()
	c.qrMu.Lock()
	now := time.Now()
	for k, v := range c.qrSessions {
		if now.Sub(v.createdAt) > 10*time.Minute {
			delete(c.qrSessions, k)
		}
	}
	c.qrSessions[sid] = &qrHolder{
		session:   sess,
		app:       loginApp,
		createdAt: now,
	}
	c.qrMu.Unlock()

	return &QRSessionState{
		SessionID:   sid,
		App:         string(loginApp),
		QRContent:   sess.QrcodeContent,
		QRImageData: "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes),
		Status:      "waiting",
		Message:     "请使用手机 115 App 扫码登录",
	}, nil
}

func (c *CookieClient) PollQRCode(ctx context.Context, sessionID string) (*QRSessionState, *AuthStatus, error) {
	c.qrMu.Lock()
	holder, ok := c.qrSessions[sessionID]
	c.qrMu.Unlock()
	if !ok || holder == nil {
		return &QRSessionState{
			SessionID: sessionID,
			Status:    "expired",
			Message:   "二维码会话不存在或已过期，请刷新二维码",
		}, nil, nil
	}

	// Serialize polls per session so long-polling requests can never race into QRCodeLoginWithApp twice!
	holder.mu.Lock()
	defer holder.mu.Unlock()
	if holder.completed {
		authSt := c.AuthStatus(ctx)
		return &QRSessionState{
			SessionID: sessionID,
			App:       string(holder.app),
			Status:    "allowed",
			Message:   fmt.Sprintf("登录成功（通道：%s）", holder.app),
		}, &authSt, nil
	}

	// 115 QR status endpoint is a ~30s long-poll; reuse shared 10s HTTP client so polling never leaks idle Transports.
	tmp := driver.Default()
	tmp.SetHttpClient(sharedQRPollHTTPClient)
	tmp.SetUserAgent(driver.UA115Browser)
	tmp.Client.SetHeader("Referer", "https://115.com/")
	st, err := tmp.QRCodeStatus(holder.session)
	if err != nil {
		if errors.Is(err, driver.ErrQrcodeExpired) || strings.Contains(strings.ToLower(err.Error()), "expired") {
			c.qrMu.Lock()
			delete(c.qrSessions, sessionID)
			c.qrMu.Unlock()
			return &QRSessionState{
				SessionID: sessionID,
				App:       string(holder.app),
				Status:    "expired",
				Message:   "二维码已过期，请重新获取",
			}, nil, nil
		}
		if isTimeoutErr(err) {
			return &QRSessionState{
				SessionID: sessionID,
				App:       string(holder.app),
				QRContent: holder.session.QrcodeContent,
				Status:    "waiting",
				Message:   "等待扫码…",
			}, nil, nil
		}
		return nil, nil, err
	}

	state := &QRSessionState{
		SessionID: sessionID,
		App:       string(holder.app),
		QRContent: holder.session.QrcodeContent,
	}
	switch {
	case st.IsWaiting():
		state.Status = "waiting"
		state.Message = "等待扫码…"
		return state, nil, nil
	case st.IsScanned():
		state.Status = "scanned"
		state.Message = "已扫码，请在手机 115 App 上点击确认登录"
		return state, nil, nil
	case st.IsCanceled():
		c.qrMu.Lock()
		delete(c.qrSessions, sessionID)
		c.qrMu.Unlock()
		state.Status = "canceled"
		state.Message = "已取消登录"
		return state, nil, nil
	case st.IsExpired():
		c.qrMu.Lock()
		delete(c.qrSessions, sessionID)
		c.qrMu.Unlock()
		state.Status = "expired"
		state.Message = "二维码已过期，请重新获取"
		return state, nil, nil
	case st.IsAllowed():
		loginCli := newRawDriver()
		defer closeRawDriverIdle(loginCli)
		cred, err := loginCli.QRCodeLoginWithApp(holder.session, holder.app)
		if err != nil {
			return nil, nil, fmt.Errorf("扫码换取 Cookie 失败: %w", err)
		}
		authSt, err := c.applyCredential(ctx, cred, string(holder.app))
		if err != nil {
			return nil, nil, err
		}
		holder.completed = true
		c.qrMu.Lock()
		delete(c.qrSessions, sessionID)
		c.qrMu.Unlock()
		state.Status = "allowed"
		state.Message = fmt.Sprintf("登录成功（通道：%s）", holder.app)
		return state, &authSt, nil
	default:
		state.Status = "waiting"
		state.Message = st.Msg
		return state, nil, nil
	}
}

func (c *CookieClient) clearFolderCache() {
	c.folderMu.Lock()
	c.folderCache = make(map[string]cachedFolder)
	c.folderMu.Unlock()
}

func (c *CookieClient) deleteCachedPath(key string) {
	if key == "" {
		return
	}
	c.folderMu.Lock()
	delete(c.folderCache, key)
	c.folderMu.Unlock()
}

// evictFolderIDs invalidates cached folder entries matching ids.
// Crucially, "path:" full-path caches are only cleared when at least one mutated ID is actually a known cached folder
// (preventing routine video-file renames/deletes from wiping /nsfw/dbemby & A..Z directory caches!).
func (c *CookieClient) evictFolderIDs(ids ...string) {
	if len(ids) == 0 {
		return
	}
	drop := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id != "" {
			drop[id] = struct{}{}
		}
	}
	if len(drop) == 0 {
		return
	}
	c.folderMu.Lock()
	defer c.folderMu.Unlock()
	folderMutated := false
	// Transitively evict any descendant folder entries (e.g. cidA/sub1 -> cidB, cidB/sub2 -> cidC).
	for {
		expanded := false
		for k, cf := range c.folderCache {
			hit := false
			if _, ok := drop[cf.cid]; ok {
				hit = true
			} else {
				for id := range drop {
					if strings.HasPrefix(k, id+"/") {
						hit = true
						break
					}
				}
			}
			if hit {
				delete(c.folderCache, k)
				folderMutated = true
				if cf.cid != "" {
					if _, seen := drop[cf.cid]; !seen {
						drop[cf.cid] = struct{}{}
						expanded = true
					}
				}
			}
		}
		if !expanded {
			break
		}
	}
	if folderMutated {
		for k := range c.folderCache {
			if strings.HasPrefix(k, "path:") {
				delete(c.folderCache, k)
			}
		}
	}
}

func (c *CookieClient) getCachedFolder(key string) string {
	now := time.Now()
	c.folderMu.RLock()
	cf, ok := c.folderCache[key]
	c.folderMu.RUnlock()
	if !ok {
		return ""
	}
	if cf.cid == "" || !cf.expiresAt.After(now) {
		c.folderMu.Lock()
		if cur, still := c.folderCache[key]; still && (cur.cid == "" || !cur.expiresAt.After(now)) {
			delete(c.folderCache, key)
		}
		c.folderMu.Unlock()
		return ""
	}
	return cf.cid
}

func (c *CookieClient) putCachedFolder(key, cid string) {
	if key == "" || cid == "" {
		return
	}
	now := time.Now()
	c.folderMu.Lock()
	if len(c.folderCache) >= folderCacheMaxSize {
		for k, v := range c.folderCache {
			if !v.expiresAt.After(now) {
				delete(c.folderCache, k)
			}
		}
		if len(c.folderCache) >= folderCacheMaxSize {
			evict := len(c.folderCache) - folderCacheMaxSize + 256
			for k := range c.folderCache {
				delete(c.folderCache, k)
				evict--
				if evict <= 0 {
					break
				}
			}
		}
	}
	c.folderCache[key] = cachedFolder{cid: cid, expiresAt: now.Add(folderCacheTTL)}
	c.folderMu.Unlock()
}

func (c *CookieClient) FindFolderByPath(ctx context.Context, folderPath string) (string, error) {
	return c.findFolderByPathInternal(ctx, folderPath, true)
}

func (c *CookieClient) findFolderByPathInternal(ctx context.Context, folderPath string, cacheResult bool) (string, error) {
	cli, gen, err := c.getClientWithGen()
	if err != nil {
		return "", err
	}
	clean := strings.Trim(strings.TrimSpace(folderPath), "/")
	if clean == "" {
		return "0", nil
	}
	if cacheResult {
		if cid := c.getCachedFolder("path:" + clean); cid != "" {
			return cid, nil
		}
	}
	if err := c.waitRate(ctx); err != nil {
		return "", err
	}
	resp, err := cli.DirName2CID(clean)
	if err == nil && resp != nil {
		cid := strings.TrimSpace(string(resp.CategoryID))
		if cid != "" && cid != "0" {
			if cacheResult {
				c.putCachedFolder("path:"+clean, cid)
			}
			return cid, nil
		}
		// DirName2CID succeeded cleanly with id=0 -> folder genuinely does not exist; DO NOT waste 4 ListFiles calls walking root!
		return "", nil
	}
	if err != nil {
		wrapped := c.wrapAuthErrForGen(gen, err)
		if isAuthExpiredError(err) || strings.Contains(wrapped.Error(), "风控") || ctx.Err() != nil {
			return "", wrapped
		}
	}
	// Fallback walk ONLY when DirName2CID returned a non-auth transport/API error
	cur := "0"
	for _, seg := range strings.Split(clean, "/") {
		if seg == "" {
			continue
		}
		if cached := c.getCachedFolder(cur + "/" + seg); cached != "" {
			cur = cached
			continue
		}
		items, listErr := c.ListFiles(ctx, cur)
		if listErr != nil {
			return "", listErr
		}
		found := ""
		for _, it := range items {
			if it.IsDirectory {
				c.putCachedFolder(cur+"/"+it.Name, it.ID)
				if it.Name == seg {
					found = it.ID
				}
			}
		}
		if found == "" {
			return "", nil
		}
		cur = found
	}
	if cur != "0" {
		c.putCachedFolder("path:"+clean, cur)
	}
	return cur, nil
}

func (c *CookieClient) CreateFolderPath(ctx context.Context, parentID, relPath string) (string, error) {
	cli, gen, err := c.getClientWithGen()
	if err != nil {
		return "", err
	}
	cur := strings.TrimSpace(parentID)
	if cur == "" {
		cur = "0"
	}
	cleanRel := strings.Trim(strings.TrimSpace(relPath), "/")
	if cleanRel == "" {
		return cur, nil
	}

	segs := strings.Split(cleanRel, "/")
	startIdx := 0

	// Fast-path when starting from root: resolve immediate parent (e.g. "nsfw/dbemby/J") FIRST via cache or 1 DirName2CID call,
	// skipping a doomed lookup of the brand-new leaf folder!
	if cur == "0" {
		if cachedFull := c.getCachedFolder("path:" + cleanRel); cachedFull != "" {
			return cachedFull, nil
		}
		if len(segs) > 1 {
			parentRel := strings.Join(segs[:len(segs)-1], "/")
			if parentCID, fErr := c.FindFolderByPath(ctx, parentRel); fErr == nil && parentCID != "" {
				cur = parentCID
				startIdx = len(segs) - 1
			}
		}
	}

	retriedStaleParent := false
	for idx := startIdx; idx < len(segs); idx++ {
		seg := strings.TrimSpace(segs[idx])
		if seg == "" {
			continue
		}
		isLeaf := idx == len(segs)-1
		cacheKey := cur + "/" + seg
		if cid := c.getCachedFolder(cacheKey); cid != "" {
			cur = cid
			continue
		}
		if err := c.waitRate(ctx); err != nil {
			return "", err
		}
		cid, err := cli.Mkdir(cur, seg)
		if err == nil && cid != "" {
			if !isLeaf {
				c.putCachedFolder(cacheKey, cid)
			} else {
				c.markEmptyDir(cid)
			}
			cur = cid
			continue
		}
		// If cached parent or ancestor folder was externally deleted on 115 (70005 / ErrNotExist), clear folder cache & rebuild cleanly once.
		if !retriedStaleParent && cur != "0" && (errors.Is(err, driver.ErrNotExist) || strings.Contains(err.Error(), "70005") || strings.Contains(strings.ToLower(err.Error()), "not exist")) {
			c.clearFolderCache()
			cur = strings.TrimSpace(parentID)
			if cur == "" {
				cur = "0"
			}
			idx = -1
			retriedStaleParent = true
			continue
		}
		// If folder already exists (err_no 20004 / ErrExist): resolve immediately and warm all sibling dirs in cache!
		if isAlreadyExistError(err) {
			if isLeaf && parentID == "0" {
				// Never cache leaf work folders in folderCache so external deletion on 115 never causes 30m 70005s.
				if existing, fErr := c.findFolderByPathInternal(ctx, cleanRel, false); fErr == nil && existing != "" {
					return existing, nil
				}
			}
			items, listErr := c.ListFiles(ctx, cur)
			if listErr != nil {
				return "", listErr
			}
			found := ""
			for _, it := range items {
				if it.IsDirectory {
					if !isLeaf {
						// Warm all sibling folders (e.g. A..Z under /nsfw/dbemby) in one shot!
						c.putCachedFolder(cur+"/"+it.Name, it.ID)
					}
					if it.Name == seg {
						found = it.ID
					}
				}
			}
			if found != "" {
				cur = found
				continue
			}
		}
		return "", fmt.Errorf("创建目录 %s 失败: %w", seg, c.wrapAuthErrForGen(gen, err))
	}
	return cur, nil
}

func toFileItem(f driver.File) FileItem {
	return FileItem{
		ID:          f.FileID,
		ParentID:    f.ParentID,
		Name:        f.Name,
		Size:        f.Size,
		IsDirectory: f.IsDirectory,
		PickCode:    f.PickCode,
		Sha1:        f.Sha1,
		UpdatedAt:   f.UpdateTime,
	}
}

func isTransientNetErr(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "eof") ||
		strings.Contains(low, "connection reset") ||
		strings.Contains(low, "broken pipe") ||
		strings.Contains(low, "tls handshake timeout") ||
		strings.Contains(low, "use of closed network connection")
}

func (c *CookieClient) listFilesInternal(ctx context.Context, cid string, showDir string, maxPages int) ([]FileItem, error) {
	cli, gen, err := c.getClientWithGen()
	if err != nil {
		return nil, err
	}
	if cid == "" {
		cid = "0"
	}
	out := make([]FileItem, 0)
	offset := int64(0)
	const limit = int64(1150)
	useNatSort := false
	retriedPage := -1
	reachedEnd := false
	for page := 0; page < maxPages; page++ {
		if err := c.waitRate(ctx); err != nil {
			return nil, err
		}
		var result driver.FileListResp
		apiURL := driver.ApiFileList
		order := "user_ptime"
		natFlag := "0"
		if useNatSort {
			apiURL = driver.ApiFileListByName
			order = "file_name"
			natFlag = "1"
		}
		params := map[string]string{
			"aid":              "1",
			"cid":              cid,
			"o":                order,
			"asc":              "0",
			"offset":           strconv.FormatInt(offset, 10),
			"show_dir":         showDir,
			"limit":            strconv.FormatInt(limit, 10),
			"snap":             "0",
			"natsort":          natFlag,
			"record_open_time": "0",
			"format":           "json",
			"fc_mix":           "0",
		}
		req := cli.NewRequest().
			SetContext(ctx).
			ForceContentType("application/json;charset=UTF-8").
			SetQueryParams(params).
			SetResult(&result)
		resp, err := req.Get(apiURL)
		if wafErr := c.checkWAF(resp); wafErr != nil {
			return nil, wafErr
		}
		if err != nil && isTransientNetErr(err) && retriedPage != page {
			retriedPage = page
			page--
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			continue
		}
		checkErr := driver.CheckErr(err, &result, resp)
		// Famous 115 pitfall (errNo 20130827): folders sorted by file_name reject webapi/files and require aps.115.com/natsort/files.php!
		// Reset offset/out/page cleanly so switching sort order mid-pagination never produces duplicates or gaps.
		if checkErr != nil && !useNatSort && (errors.Is(checkErr, driver.ErrOrderNotSupport) || strings.Contains(checkErr.Error(), "20130827")) {
			useNatSort = true
			offset = 0
			out = out[:0]
			page = -1
			continue
		}
		if checkErr != nil {
			if cid != "0" && (errors.Is(checkErr, driver.ErrNotExist) || strings.Contains(checkErr.Error(), "70005")) {
				c.evictFolderIDs(cid)
			}
			return nil, c.wrapAuthErrForGen(gen, checkErr)
		}
		// CRITICAL safety guard: never fall back to root "0" if cid no longer exists!
		if cid != "0" && string(result.CategoryID) != "" && string(result.CategoryID) != cid {
			c.evictFolderIDs(cid)
			return nil, fmt.Errorf("[70005] 文件不存在或已删除 (cid=%s, got=%s)", cid, result.CategoryID)
		}
		for _, raw := range result.Files {
			f := (&driver.File{}).From(&raw)
			if showDir == "0" && f.IsDirectory {
				continue
			}
			out = append(out, toFileItem(*f))
		}
		offset = int64(result.Offset) + int64(len(result.Files))
		if offset >= int64(result.Count) || len(result.Files) == 0 {
			reachedEnd = true
			break
		}
	}
	if !reachedEnd {
		return nil, fmt.Errorf("目录文件数超过单次分页上限（已获取 %d 项），为避免同步截断误删已中止", len(out))
	}
	return out, nil
}

func (c *CookieClient) ListFiles(ctx context.Context, cid string) ([]FileItem, error) {
	items, err := c.listFilesInternal(ctx, cid, "1", 50)
	if err == nil && cid != "" && cid != "0" {
		if len(items) == 0 {
			c.markEmptyDir(cid)
		} else {
			c.unmarkEmptyDir(cid)
		}
	}
	return items, err
}

// ListAllFiles recursively lists all non-directory files under cid using 115's fast show_dir=0 endpoint.
func (c *CookieClient) ListAllFiles(ctx context.Context, cid string) ([]FileItem, error) {
	return c.listFilesInternal(ctx, cid, "0", 100)
}

func (c *CookieClient) GetFolderTree(ctx context.Context, cid string, depth int) (*FolderNode, error) {
	if depth <= 0 {
		depth = 4
	}
	rootName := ""
	if cid != "0" && cid != "" {
		if st, err := c.GetFileDetail(ctx, cid); err == nil && st != nil {
			rootName = st.FileName
		}
	}
	root := &FolderNode{CID: cid, Name: rootName}
	var walk func(node *FolderNode, remaining int) error
	walk = func(node *FolderNode, remaining int) error {
		if remaining <= 0 {
			return nil
		}
		items, err := c.ListFiles(ctx, node.CID)
		if err != nil {
			return err
		}
		for _, it := range items {
			if !it.IsDirectory {
				continue
			}
			child := &FolderNode{CID: it.ID, Name: it.Name}
			node.Children = append(node.Children, child)
			if remaining > 1 {
				if err := walk(child, remaining-1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(root, depth); err != nil {
		return nil, err
	}
	return root, nil
}

func (c *CookieClient) GetFileDetail(ctx context.Context, fileID string) (*FileDetail, error) {
	cli, gen, err := c.getClientWithGen()
	if err != nil {
		return nil, err
	}
	if err := c.waitRate(ctx); err != nil {
		return nil, err
	}
	st, err := cli.Stat(fileID)
	if err != nil {
		if errors.Is(err, driver.ErrNotExist) || strings.Contains(strings.ToLower(err.Error()), "not exist") || strings.Contains(err.Error(), "70005") {
			return nil, fmt.Errorf("[70005] 文件不存在或已删除 (%s): %w", fileID, err)
		}
		// Fallback to GetFile for non-folder items where category/get might reject (rate-limited)
		if rErr := c.waitRate(ctx); rErr == nil {
			if f, err2 := cli.GetFile(fileID); err2 == nil && f != nil && f.FileID != "" {
				return &FileDetail{
					FileID:      f.FileID,
					FileName:    f.Name,
					PickCode:    f.PickCode,
					IsDirectory: f.IsDirectory,
				}, nil
			}
		}
		return nil, c.wrapAuthErrForGen(gen, err)
	}
	paths := make([]string, 0, len(st.Parents))
	for _, p := range st.Parents {
		if p != nil && p.Name != "" && p.Name != "根目录" {
			paths = append(paths, p.Name)
		}
	}
	return &FileDetail{
		FileID:      fileID,
		FileName:    st.Name,
		PickCode:    st.PickCode,
		IsDirectory: st.IsDirectory,
		FileCount:   st.FileCount,
		FolderCount: st.DirCount,
		Paths:       paths,
	}, nil
}

// AddOfflineDownload calls 115's lixianssp add_task_urls with full per-item error inspection
// (avoiding 115driver's silent drop of per-task state=false / errcode / error_msg).
func (c *CookieClient) AddOfflineDownload(ctx context.Context, magnetOrURL, saveDirID string) (string, error) {
	cli, gen, err := c.getClientWithGen()
	if err != nil {
		return "", err
	}
	if cli.UserID <= 0 {
		if err := c.waitRate(ctx); err != nil {
			return "", err
		}
		userInfo, uErr := cli.GetUser()
		if uErr != nil {
			return "", c.wrapAuthErrForGen(gen, uErr)
		}
		cli.UserID = userInfo.UserID
		c.mu.Lock()
		if c.authGen == gen {
			c.userID = userInfo.UserID
			if userInfo.UserName != "" {
				c.userName = userInfo.UserName
			}
		}
		c.mu.Unlock()
	}
	if err := c.waitRate(ctx); err != nil {
		return "", err
	}

	key := m115.GenerateKey()
	params := map[string]string{
		"ac":         "add_task_urls",
		"wp_path_id": saveDirID,
		"app_ver":    "27.0.5.7",
		"uid":        strconv.FormatInt(cli.UserID, 10),
		"url[0]":     magnetOrURL,
	}
	paramsBytes, err := json.Marshal(params)
	if err != nil {
		return "", err
	}
	encoded := m115.Encode(paramsBytes, key)

	var result driver.DownloadResp
	req := cli.NewRequest().
		SetContext(ctx).
		SetQueryParam("t", strconv.FormatInt(time.Now().Unix(), 10)).
		SetFormData(map[string]string{"data": encoded}).
		ForceContentType("application/json").
		SetResult(&result)
	resp, err := req.Post(driver.ApiAddOfflineUrl)
	if wafErr := c.checkWAF(resp); wafErr != nil {
		return "", wafErr
	}
	if err := driver.CheckErr(err, &result, resp); err != nil {
		return "", c.wrapAuthErrForGen(gen, err)
	}
	decoded, err := m115.Decode(string(result.EncodedData), key)
	if err != nil {
		return "", fmt.Errorf("解密 115 离线响应失败: %w", err)
	}

	var parsed struct {
		State    bool   `json:"state"`
		ErrCode  int    `json:"errcode"`
		ErrNo    int    `json:"errno"`
		ErrorMsg string `json:"error_msg"`
		Message  string `json:"message"`
		Result   []struct {
			State    *bool  `json:"state"`
			ErrCode  int    `json:"errcode"`
			ErrNo    int    `json:"errno"`
			ErrorMsg string `json:"error_msg"`
			Message  string `json:"message"`
			InfoHash string `json:"info_hash"`
			URL      string `json:"url"`
		} `json:"result"`
	}
	if err := json.Unmarshal(decoded, &parsed); err != nil {
		return "", fmt.Errorf("解析 115 离线响应失败: %w", err)
	}
	if !parsed.State {
		msg := strings.TrimSpace(parsed.ErrorMsg)
		if msg == "" {
			msg = strings.TrimSpace(parsed.Message)
		}
		if msg == "" {
			msg = fmt.Sprintf("errno=%d errcode=%d", parsed.ErrNo, parsed.ErrCode)
		}
		return "", fmt.Errorf("115 离线提交拒绝: %s", msg)
	}
	for _, item := range parsed.Result {
		failed := (item.State != nil && !*item.State) || item.ErrCode != 0 || item.ErrNo != 0
		if failed {
			msg := strings.TrimSpace(item.ErrorMsg)
			if msg == "" {
				msg = strings.TrimSpace(item.Message)
			}
			if msg == "" {
				msg = fmt.Sprintf("errno=%d errcode=%d", item.ErrNo, item.ErrCode)
			}
			return "", fmt.Errorf("115 离线任务失败: %s", msg)
		}
		if h := strings.ToLower(strings.TrimSpace(item.InfoHash)); h != "" {
			c.recordOfflineSubmit(h, saveDirID)
			return h, nil
		}
	}
	if fallbackHash := extractMagnetHash(magnetOrURL); fallbackHash != "" {
		c.recordOfflineSubmit(fallbackHash, saveDirID)
		return fallbackHash, nil
	}
	return "", nil
}

type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" || s == "false" {
		*f = ""
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var unq string
		if err := json.Unmarshal(b, &unq); err == nil {
			*f = flexString(unq)
			return nil
		}
	}
	*f = flexString(strings.Trim(s, `"`))
	return nil
}

type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(strings.Trim(string(b), `"`))
	if s == "" || s == "null" || s == "false" {
		*f = 0
		return nil
	}
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		*f = flexInt64(v)
		return nil
	}
	if fv, err := strconv.ParseFloat(s, 64); err == nil {
		*f = flexInt64(fv)
		return nil
	}
	*f = 0
	return nil
}

type flexFloat64 float64

func (f *flexFloat64) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(strings.Trim(string(b), `"`))
	if s == "" || s == "null" || s == "false" {
		*f = 0
		return nil
	}
	if fv, err := strconv.ParseFloat(s, 64); err == nil {
		*f = flexFloat64(fv)
		return nil
	}
	*f = 0
	return nil
}

type rawOfflineTaskItem struct {
	InfoHash       flexString  `json:"info_hash"`
	Name           flexString  `json:"name"`
	Size           flexInt64   `json:"size"`
	URL            flexString  `json:"url"`
	Status         flexInt64   `json:"status"`
	DisplayStatus  flexString  `json:"display_status"`
	StatusText     flexString  `json:"status_text"`
	PercentDone    flexFloat64 `json:"percentDone"`
	DisplayPercent flexFloat64 `json:"display_percent"`
	FileID         flexString  `json:"file_id"`
	WPPathID       flexString  `json:"wp_path_id"`
	Move           flexInt64   `json:"move"`
	Err            flexInt64   `json:"err"`
}

type rawOfflineListResp struct {
	State     bool            `json:"state"`
	ErrCode   flexInt64       `json:"errcode"`
	ErrNo     flexInt64       `json:"errno"`
	ErrorMsg  flexString      `json:"error_msg"`
	Message   flexString      `json:"message"`
	Total     flexInt64       `json:"total"`
	Count     flexInt64       `json:"count"`
	Page      flexInt64       `json:"page"`
	PageCount flexInt64       `json:"page_count"`
	Quota     flexInt64       `json:"quota"`
	Tasks     json.RawMessage `json:"tasks"`
}

func (c *CookieClient) clearOfflineCaches() {
	c.signMu.Lock()
	c.signValue = ""
	c.signTime = ""
	c.signExpiresAt = time.Time{}
	c.signMu.Unlock()

	c.trackMu.Lock()
	c.emptyDirSeen = make(map[string]time.Time)
	c.recentOffline = make(map[string]*offlineTrack)
	c.trackMu.Unlock()
}

func (c *CookieClient) markEmptyDir(cid string) {
	if cid == "" || cid == "0" {
		return
	}
	c.trackMu.Lock()
	defer c.trackMu.Unlock()
	now := time.Now()
	for k, ts := range c.emptyDirSeen {
		if now.Sub(ts) > emptyDirTrackTTL {
			delete(c.emptyDirSeen, k)
		}
	}
	c.emptyDirSeen[cid] = now
}

func (c *CookieClient) unmarkEmptyDir(cid string) {
	if cid == "" {
		return
	}
	c.trackMu.Lock()
	delete(c.emptyDirSeen, cid)
	c.trackMu.Unlock()
}

// IsFreshEmptyDir reports whether cid was just newly created via Mkdir or confirmed empty within emptyDirTrackTTL.
func (c *CookieClient) IsFreshEmptyDir(cid string) bool {
	if cid == "" || cid == "0" {
		return false
	}
	c.trackMu.Lock()
	ts, ok := c.emptyDirSeen[cid]
	c.trackMu.Unlock()
	return ok && time.Since(ts) <= emptyDirTrackTTL
}

func (c *CookieClient) recordOfflineSubmit(infoHash, saveDirID string) {
	h := strings.ToLower(strings.TrimSpace(infoHash))
	if h == "" {
		return
	}
	dir := strings.TrimSpace(saveDirID)
	now := time.Now()

	c.trackMu.Lock()
	defer c.trackMu.Unlock()
	for k, tr := range c.recentOffline {
		if now.Sub(tr.SubmittedAt) > offlineTrackTTL {
			delete(c.recentOffline, k)
		}
	}
	wasEmpty := false
	if dir != "" && dir != "0" {
		if ts, ok := c.emptyDirSeen[dir]; ok && now.Sub(ts) <= emptyDirTrackTTL {
			wasEmpty = true
		}
		// ALWAYS clear WasEmpty on any other active tracked offline task targeting the exact same directory,
		// even after emptyDirSeen[dir] has been deleted by the 1st submission.
		for k, tr := range c.recentOffline {
			if k != h && tr.SaveDirID == dir && !tr.VerifiedDone && !tr.RawFinished && now.Sub(tr.SubmittedAt) <= offlineTrackTTL {
				wasEmpty = false
				tr.WasEmpty = false
			}
		}
		delete(c.emptyDirSeen, dir)
	}
	c.recentOffline[h] = &offlineTrack{
		InfoHash:    h,
		SaveDirID:   dir,
		WasEmpty:    wasEmpty,
		SubmittedAt: now,
	}
}

func (c *CookieClient) resolveNumericUID(ctx context.Context, cli *driver.Pan115Client) string {
	if cli != nil && cli.UserID > 0 {
		return strconv.FormatInt(cli.UserID, 10)
	}
	c.mu.RLock()
	gen := c.authGen
	uid := c.userID
	rawUID := ""
	if c.cred != nil {
		rawUID = c.cred.UID
	}
	c.mu.RUnlock()
	if uid > 0 {
		return strconv.FormatInt(uid, 10)
	}
	if rawUID != "" {
		prefix := strings.SplitN(strings.TrimSpace(rawUID), "_", 2)[0]
		if n, err := strconv.ParseInt(prefix, 10, 64); err == nil && n > 0 {
			c.mu.Lock()
			if c.authGen == gen {
				c.userID = n
			}
			c.mu.Unlock()
			return strconv.FormatInt(n, 10)
		}
	}
	if cli != nil {
		if err := c.waitRate(ctx); err == nil {
			if userInfo, err := cli.GetUser(); err == nil && userInfo != nil && userInfo.UserID > 0 {
				c.mu.Lock()
				if c.authGen == gen {
					c.userID = userInfo.UserID
				}
				c.mu.Unlock()
				return strconv.FormatInt(userInfo.UserID, 10)
			}
		}
	}
	return ""
}

func (c *CookieClient) getOfflineSign(ctx context.Context, cli *driver.Pan115Client) (string, string, error) {
	c.signMu.Lock()
	if c.signValue != "" && c.signTime != "" && time.Now().Before(c.signExpiresAt) {
		sv, st := c.signValue, c.signTime
		c.signMu.Unlock()
		return sv, st, nil
	}
	c.signMu.Unlock()

	if err := c.waitRate(ctx); err != nil {
		return "", "", err
	}
	var spaceResp struct {
		State bool       `json:"state"`
		Sign  flexString `json:"sign"`
		Time  flexString `json:"time"`
	}
	req := cli.NewRequest().
		SetContext(ctx).
		ForceContentType("application/json;charset=UTF-8").
		SetResult(&spaceResp)
	resp, err := req.Get(apiWebOfflineSpace)
	if wafErr := c.checkWAF(resp); wafErr != nil {
		return "", "", wafErr
	}
	if err != nil {
		return "", "", err
	}
	sv := strings.TrimSpace(string(spaceResp.Sign))
	st := strings.TrimSpace(string(spaceResp.Time))
	if !spaceResp.State || sv == "" || st == "" {
		return "", "", errors.New("获取 115 离线签名失败")
	}
	c.signMu.Lock()
	c.signValue = sv
	c.signTime = st
	c.signExpiresAt = time.Now().Add(offlineSignTTL)
	c.signMu.Unlock()
	return sv, st, nil
}

func (c *CookieClient) invalidateOfflineSign() {
	c.signMu.Lock()
	c.signValue = ""
	c.signTime = ""
	c.signExpiresAt = time.Time{}
	c.signMu.Unlock()
}

func parseRawOfflineTask(raw rawOfflineTaskItem) (OfflineTask, bool, int64) {
	status := int(raw.Status)
	move := int64(raw.Move)
	pct := float64(raw.PercentDone)
	if pct == 0 && float64(raw.DisplayPercent) > 0 {
		pct = float64(raw.DisplayPercent)
	}
	rawDisplay := strings.ToLower(strings.TrimSpace(string(raw.DisplayStatus)))
	statusText := strings.TrimSpace(string(raw.StatusText))

	display := rawDisplay
	rawFinished := false
	if status == -1 || status == 3 || status == 9 || rawDisplay == "failed" || (status == 2 && move == -1) {
		display = "failed"
		if status == 2 && move == -1 {
			status = -1
			if statusText == "" {
				statusText = "网盘空间不足"
			}
		} else if statusText == "" {
			statusText = "离线下载失败"
		}
	} else if status == 2 || status == 11 || rawDisplay == "finished" {
		display = "finished"
		rawFinished = true
		if statusText == "" {
			statusText = "离线下载完成"
		}
	} else if status == 0 {
		if display == "" {
			display = "pending"
		}
		if statusText == "" {
			statusText = "准备开始离线下载"
		}
	} else {
		if display == "" {
			display = "downloading"
		}
		if statusText == "" {
			statusText = "离线任务下载中"
		}
	}

	return OfflineTask{
		InfoHash:      strings.ToLower(strings.TrimSpace(string(raw.InfoHash))),
		Name:          string(raw.Name),
		Size:          int64(raw.Size),
		URL:           string(raw.URL),
		Status:        status,
		DisplayStatus: display,
		StatusText:    statusText,
		Percent:       pct,
		FileID:        string(raw.FileID),
		WPPathID:      string(raw.WPPathID),
	}, rawFinished, move
}

func (c *CookieClient) fetchRawOfflineTaskList(ctx context.Context, cli *driver.Pan115Client, page int) (*rawOfflineListResp, error) {
	c.mu.RLock()
	gen := c.authGen
	c.mu.RUnlock()
	pageStr := strconv.Itoa(page)
	uid := c.resolveNumericUID(ctx, cli)

	// Primary path: 115's official signed web/lixian endpoint (faster & matches 115 web client).
	if uid != "" {
		if sign, ts, sErr := c.getOfflineSign(ctx, cli); sErr == nil {
			if err := c.waitRate(ctx); err != nil {
				return nil, err
			}
			var rawResp rawOfflineListResp
			form := url.Values{}
			form.Set("page", pageStr)
			form.Set("uid", uid)
			form.Set("sign", sign)
			form.Set("time", ts)
			req := cli.NewRequest().
				SetContext(ctx).
				SetFormDataFromValues(form).
				ForceContentType("application/json;charset=UTF-8").
				SetResult(&rawResp)
			resp, err := req.Post(apiWebOfflineTaskLists)
			if wafErr := c.checkWAF(resp); wafErr != nil {
				return nil, wafErr
			}
			if err == nil && rawResp.State {
				return &rawResp, nil
			}
			// Sign may have expired -> invalidate and fall through cleanly.
			c.invalidateOfflineSign()
		}
	}

	// Fallback path: lixian.115.com endpoint (same as 115driver, but preserving full JSON fields).
	if err := c.waitRate(ctx); err != nil {
		return nil, err
	}
	var rawResp rawOfflineListResp
	req := cli.NewRequest().
		SetContext(ctx).
		SetQueryParam("page", pageStr).
		ForceContentType("application/json;charset=UTF-8").
		SetResult(&rawResp)
	resp, err := req.Post(driver.ApiListOfflineUrl)
	if wafErr := c.checkWAF(resp); wafErr != nil {
		return nil, wafErr
	}
	if err != nil {
		return nil, c.wrapAuthErrForGen(gen, err)
	}
	if !rawResp.State {
		msg := strings.TrimSpace(string(rawResp.ErrorMsg))
		if msg == "" {
			msg = strings.TrimSpace(string(rawResp.Message))
		}
		if msg == "" {
			msg = fmt.Sprintf("errno=%d errcode=%d", rawResp.ErrNo, rawResp.ErrCode)
		}
		return nil, c.wrapAuthErrForGen(gen, fmt.Errorf("获取 115 离线任务列表失败: %s", msg))
	}
	return &rawResp, nil
}

// isVideoFileName checks common video extensions used by direct-landing verification.
func isVideoFileName(name string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(name))) {
	case ".mp4", ".mkv", ".avi", ".wmv", ".mov", ".ts", ".m2ts", ".flv", ".webm", ".m4v", ".mpg", ".mpeg", ".rmvb", ".iso":
		return true
	default:
		return false
	}
}

// EvaluateDirectLanding strictly checks whether newly landed cloud files in a previously-empty target folder
// prove that an instant-offline task has ALREADY completed even while 115's Cookie task_lists status lags.
//
// Safety guarantees (zero false positives on partial / failed / multi-part downloads):
//   - Case A (task.Size > 0): total landed bytes must be >= 98% of declared torrent size (plus a real video if >= 50MB).
//     This strictly rejects failed 99% tasks with only junk files AND multi-part torrents missing a part.
//   - Case B (task.Size <= 0): stale task_lists has not even populated torrent size yet; require at least one
//     >= 300MB video file AND identical (count:totalBytes:maxVideoBytes) snapshot across >= 700ms.
func EvaluateDirectLanding(task OfflineTask, files []FileItem, prevSig string, stableSince time.Time, now time.Time) (done bool, sig string, nextStable time.Time, totalBytes int64, maxVideoBytes int64) {
	fileCount := 0
	for _, f := range files {
		if f.IsDirectory {
			continue
		}
		fileCount++
		totalBytes += f.Size
		if (isVideoFileName(f.Name) || f.Size >= 200*1024*1024) && f.Size > maxVideoBytes {
			maxVideoBytes = f.Size
		}
	}
	if fileCount == 0 || totalBytes <= 0 {
		return false, "", time.Time{}, 0, 0
	}
	sig = fmt.Sprintf("%d:%d:%d", fileCount, totalBytes, maxVideoBytes)
	if sig != prevSig || stableSince.IsZero() {
		nextStable = now
	} else {
		nextStable = stableSince
	}

	if task.Size > 0 {
		threshold := int64(float64(task.Size) * 0.98)
		sizeOK := totalBytes >= threshold
		videoOK := task.Size < 50*1024*1024 || maxVideoBytes >= 50*1024*1024
		if sizeOK && videoOK {
			return true, sig, nextStable, totalBytes, maxVideoBytes
		}
		return false, sig, nextStable, totalBytes, maxVideoBytes
	}

	// Case B: task.Size not yet reported by stale task_lists -> require a large committed video + stability window.
	if maxVideoBytes >= 300*1024*1024 && now.Sub(nextStable) >= 700*time.Millisecond {
		return true, sig, nextStable, totalBytes, maxVideoBytes
	}
	return false, sig, nextStable, totalBytes, maxVideoBytes
}

func extractMagnetHash(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	idx := strings.Index(low, "urn:btih:")
	if idx < 0 {
		return ""
	}
	rest := low[idx+len("urn:btih:"):]
	if amp := strings.IndexAny(rest, "&/#? "); amp >= 0 {
		rest = rest[:amp]
	}
	if len(rest) == 40 {
		if _, err := hex.DecodeString(rest); err == nil {
			return rest
		}
	}
	if len(rest) == 32 {
		if b, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(rest)); err == nil && len(b) == 20 {
			return hex.EncodeToString(b)
		}
	}
	return ""
}

func shortHash(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

func (c *CookieClient) ListOfflineTasks(ctx context.Context, page int) (*OfflineListResult, error) {
	cli, err := c.getClient()
	if err != nil {
		return nil, err
	}
	if page < 1 {
		page = 1
	}
	rawResp, err := c.fetchRawOfflineTaskList(ctx, cli, page)
	if err != nil {
		return nil, err
	}

	var rawItems []rawOfflineTaskItem
	trimmedTasks := strings.TrimSpace(string(rawResp.Tasks))
	if trimmedTasks != "" && trimmedTasks != "null" && trimmedTasks != "false" {
		_ = json.Unmarshal(rawResp.Tasks, &rawItems)
	}

	tasks := make([]OfflineTask, 0, len(rawItems))
	seenHashes := make(map[string]struct{}, len(rawItems))
	now := time.Now()

	for _, raw := range rawItems {
		t, rawFinished, move := parseRawOfflineTask(raw)
		if t.InfoHash != "" {
			seenHashes[t.InfoHash] = struct{}{}
		}

		// On page 1, check whether this recently-submitted task has already landed in its dedicated empty folder
		// while 115's Cookie task_lists status is still lagging behind cloud filesystem commits.
		if page == 1 && t.InfoHash != "" {
			c.trackMu.Lock()
			tr := c.recentOffline[t.InfoHash]
			var (
				hasTrack     bool
				wasEmpty     bool
				verifiedDone bool
				saveDirID    string
				submittedAt  time.Time
				lastProbeAt  time.Time
				prevSig      string
				prevStable   time.Time
				shouldLogRaw bool
			)
			if tr != nil && now.Sub(tr.SubmittedAt) <= offlineTrackTTL {
				hasTrack = true
				wasEmpty = tr.WasEmpty
				verifiedDone = tr.VerifiedDone
				saveDirID = tr.SaveDirID
				submittedAt = tr.SubmittedAt
				lastProbeAt = tr.LastProbeAt
				prevSig = tr.LastSig
				prevStable = tr.StableSince
				if t.Size > tr.KnownSize {
					tr.KnownSize = t.Size
				} else if t.Size <= 0 && tr.KnownSize > 0 {
					t.Size = tr.KnownSize
				}
				if t.Name != "" && tr.KnownName == "" {
					tr.KnownName = t.Name
				}
				if rawFinished {
					tr.RawFinished = true
				}
				summary := fmt.Sprintf("s=%d d=%s p=%.1f m=%d sz=%d", t.Status, t.DisplayStatus, t.Percent, move, t.Size)
				if summary != tr.LastRawSummary {
					tr.LastRawSummary = summary
					shouldLogRaw = true
				}
			}
			c.trackMu.Unlock()

			if hasTrack && shouldLogRaw {
				log.Printf("OFFLINE TRACK %s | raw status=%d display=%s pct=%.1f%% move=%d size=%d dir=%s elapsed=%.1fs",
					shortHash(t.InfoHash), t.Status, t.DisplayStatus, t.Percent, move, t.Size, saveDirID, now.Sub(submittedAt).Seconds())
			}

			if hasTrack && !t.IsFinished() && !t.IsFailed() {
				if verifiedDone {
					t.Status = 2
					t.DisplayStatus = "finished"
					t.StatusText = "下载成功（文件已直落）"
					t.Percent = 100
				} else if wasEmpty && saveDirID != "" && saveDirID != "0" &&
					(now.Sub(submittedAt) <= offlineProbeMaxAge || t.Percent >= 95) &&
					now.Sub(lastProbeAt) >= offlineProbeMinGap {
					files, probeErr := c.ListAllFiles(ctx, saveDirID)
					probeNow := time.Now()
					if probeErr == nil {
						done, sig, nextStable, totalBytes, _ := EvaluateDirectLanding(t, files, prevSig, prevStable, probeNow)
						c.trackMu.Lock()
						if tr2 := c.recentOffline[t.InfoHash]; tr2 != nil {
							tr2.LastProbeAt = probeNow
							tr2.LastSig = sig
							tr2.StableSince = nextStable
							if done {
								tr2.VerifiedDone = true
							}
						}
						c.trackMu.Unlock()
						if done {
							log.Printf("OFFLINE FAST-DONE %s | files=%d bytes=%d/%d | elapsed=%.1fs (bypassed stale task_lists status=%d pct=%.1f%%)",
								shortHash(t.InfoHash), len(files), totalBytes, t.Size, probeNow.Sub(submittedAt).Seconds(), t.Status, t.Percent)
							t.Status = 2
							t.DisplayStatus = "finished"
							t.StatusText = "下载成功（文件已直落）"
							t.Percent = 100
						}
					}
				}
			}
		}

		tasks = append(tasks, t)
	}

	// Edge case: task was just submitted and already landed in its dedicated empty folder,
	// even before 115's task_lists includes it on page 1.
	if page == 1 {
		type missingCandidate struct {
			hash        string
			saveDirID   string
			knownSize   int64
			knownName   string
			submittedAt time.Time
			verified    bool
			lastProbeAt time.Time
			prevSig     string
			prevStable  time.Time
		}
		var missing []missingCandidate
		c.trackMu.Lock()
		for h, tr := range c.recentOffline {
			if _, seen := seenHashes[h]; seen {
				continue
			}
			if !tr.WasEmpty || tr.SaveDirID == "" || tr.SaveDirID == "0" {
				continue
			}
			if now.Sub(tr.SubmittedAt) > offlineProbeMaxAge {
				continue
			}
			missing = append(missing, missingCandidate{
				hash:        h,
				saveDirID:   tr.SaveDirID,
				knownSize:   tr.KnownSize,
				knownName:   tr.KnownName,
				submittedAt: tr.SubmittedAt,
				verified:    tr.VerifiedDone,
				lastProbeAt: tr.LastProbeAt,
				prevSig:     tr.LastSig,
				prevStable:  tr.StableSince,
			})
		}
		c.trackMu.Unlock()

		for _, mc := range missing {
			if mc.verified {
				tasks = append([]OfflineTask{{
					InfoHash:      mc.hash,
					Name:          mc.knownName,
					Size:          mc.knownSize,
					Status:        2,
					DisplayStatus: "finished",
					StatusText:    "下载成功（文件已直落）",
					Percent:       100,
					WPPathID:      mc.saveDirID,
				}}, tasks...)
				continue
			}
			if now.Sub(mc.lastProbeAt) < offlineProbeMinGap {
				continue
			}
			files, probeErr := c.ListAllFiles(ctx, mc.saveDirID)
			probeNow := time.Now()
			if probeErr != nil {
				continue
			}
			synthetic := OfflineTask{
				InfoHash: mc.hash,
				Name:     mc.knownName,
				Size:     mc.knownSize,
				WPPathID: mc.saveDirID,
			}
			done, sig, nextStable, totalBytes, _ := EvaluateDirectLanding(synthetic, files, mc.prevSig, mc.prevStable, probeNow)
			c.trackMu.Lock()
			if tr2 := c.recentOffline[mc.hash]; tr2 != nil {
				tr2.LastProbeAt = probeNow
				tr2.LastSig = sig
				tr2.StableSince = nextStable
				if done {
					tr2.VerifiedDone = true
				}
			}
			c.trackMu.Unlock()
			if done {
				if mc.knownSize > 0 {
					log.Printf("OFFLINE FAST-DONE (unlisted) %s | files=%d bytes=%d/%d | elapsed=%.1fs",
						shortHash(mc.hash), len(files), totalBytes, mc.knownSize, probeNow.Sub(mc.submittedAt).Seconds())
				} else {
					log.Printf("OFFLINE FAST-DONE (unlisted) %s | files=%d bytes=%d | elapsed=%.1fs",
						shortHash(mc.hash), len(files), totalBytes, probeNow.Sub(mc.submittedAt).Seconds())
				}
				tasks = append([]OfflineTask{{
					InfoHash:      mc.hash,
					Name:          mc.knownName,
					Size:          mc.knownSize,
					Status:        2,
					DisplayStatus: "finished",
					StatusText:    "下载成功（文件已直落）",
					Percent:       100,
					WPPathID:      mc.saveDirID,
				}}, tasks...)
			}
		}
	}

	return &OfflineListResult{
		Tasks:     tasks,
		Total:     int64(rawResp.Total),
		Count:     int64(rawResp.Count),
		Page:      int64(rawResp.Page),
		PageCount: int64(rawResp.PageCount),
		Quota:     int64(rawResp.Quota),
	}, nil
}

// DeleteOfflineTask uses 115's exact PHP-array form `hash[0]=...&flag=0|1` so deletion reliably takes effect.
// When a record-only cleanup (deleteSourceFiles=false) is triggered immediately after direct-landing acceleration
// while 115's task_lists hasn't flipped to finished yet, defer the cosmetic record cleanup by 35s in the background
// so 115 finishes internal task bookkeeping cleanly without slowing down playback.
func (c *CookieClient) DeleteOfflineTask(ctx context.Context, infoHash string, deleteSourceFiles bool) error {
	cleanHash := strings.ToLower(strings.TrimSpace(infoHash))
	if cleanHash == "" {
		return nil
	}
	if !deleteSourceFiles {
		shouldDefer := false
		alreadyScheduled := false
		var expectSubmitted time.Time
		c.trackMu.Lock()
		if tr := c.recentOffline[cleanHash]; tr != nil && tr.VerifiedDone && !tr.RawFinished {
			if tr.DeleteScheduled {
				alreadyScheduled = true
			} else {
				tr.DeleteScheduled = true
				expectSubmitted = tr.SubmittedAt
				shouldDefer = true
			}
		}
		c.trackMu.Unlock()
		if alreadyScheduled {
			return nil
		}
		if shouldDefer {
			c.mu.RLock()
			gen := c.authGen
			c.mu.RUnlock()
			go func(h string, expectGen uint64, expectSub time.Time) {
				timer := time.NewTimer(deferredTaskDelWait)
				defer timer.Stop()
				<-timer.C
				c.mu.RLock()
				sameSession := c.loggedIn && c.authGen == expectGen
				c.mu.RUnlock()
				if !sameSession {
					return
				}
				// Verify this hash was not re-submitted within 35s before deleting its cloud task record!
				c.trackMu.Lock()
				cur := c.recentOffline[h]
				sameTrack := cur != nil && cur.SubmittedAt.Equal(expectSub)
				c.trackMu.Unlock()
				if !sameTrack {
					return
				}
				bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if err := c.deleteOfflineTaskNow(bgCtx, h, false); err != nil {
					log.Printf("OFFLINE DEFERRED-DEL %s | WARN: %v", shortHash(h), err)
				} else {
					log.Printf("OFFLINE DEFERRED-DEL %s | OK", shortHash(h))
				}
			}(cleanHash, gen, expectSubmitted)
			return nil
		}
	}
	return c.deleteOfflineTaskNow(ctx, cleanHash, deleteSourceFiles)
}

func (c *CookieClient) deleteOfflineTaskNow(ctx context.Context, cleanHash string, deleteSourceFiles bool) error {
	cli, err := c.getClient()
	if err != nil {
		return err
	}
	c.mu.RLock()
	gen := c.authGen
	c.mu.RUnlock()
	if err := c.waitRate(ctx); err != nil {
		return err
	}
	flag := "0"
	if deleteSourceFiles {
		flag = "1"
	}
	form := url.Values{}
	form.Set("hash[0]", cleanHash)
	form.Set("flag", flag)
	var result driver.BasicResp
	req := cli.NewRequest().
		SetContext(ctx).
		SetFormDataFromValues(form).
		SetResult(&result).
		ForceContentType("application/json;charset=UTF-8")
	resp, err := req.Post(driver.ApiDelOfflineUrl)
	if wafErr := c.checkWAF(resp); wafErr != nil {
		return wafErr
	}
	err = c.wrapAuthErrForGen(gen, driver.CheckErr(err, &result, resp))
	if err == nil {
		c.trackMu.Lock()
		delete(c.recentOffline, cleanHash)
		c.trackMu.Unlock()
	}
	return err
}

func (c *CookieClient) MoveFiles(ctx context.Context, fileIDs []string, toCID string) error {
	cli, gen, err := c.getClientWithGen()
	if err != nil {
		return err
	}
	if len(fileIDs) == 0 {
		return nil
	}
	const chunkSize = 50
	for i := 0; i < len(fileIDs); i += chunkSize {
		end := i + chunkSize
		if end > len(fileIDs) {
			end = len(fileIDs)
		}
		chunk := fileIDs[i:end]
		if err := c.waitRate(ctx); err != nil {
			return err
		}
		mErr := cli.Move(toCID, chunk...)
		if mErr != nil && isTransientNetErr(mErr) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			if err := c.waitRate(ctx); err != nil {
				return err
			}
			mErr = cli.Move(toCID, chunk...)
		}
		if err := c.wrapAuthErrForGen(gen, mErr); err != nil {
			return err
		}
		c.evictFolderIDs(chunk...)
		c.unmarkEmptyDir(toCID)
	}
	return nil
}

func (c *CookieClient) RenameFile(ctx context.Context, fileID, newName string) error {
	cli, gen, err := c.getClientWithGen()
	if err != nil {
		return err
	}
	if err := c.waitRate(ctx); err != nil {
		return err
	}
	rErr := cli.Rename(fileID, newName)
	if rErr != nil && isTransientNetErr(rErr) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
		if err := c.waitRate(ctx); err != nil {
			return err
		}
		rErr = cli.Rename(fileID, newName)
	}
	err = c.wrapAuthErrForGen(gen, rErr)
	if err == nil {
		c.evictFolderIDs(fileID)
	}
	return err
}

func (c *CookieClient) BatchRename(ctx context.Context, renames map[string]string) error {
	cli, gen, err := c.getClientWithGen()
	if err != nil {
		return err
	}
	if len(renames) == 0 {
		return nil
	}
	if len(renames) == 1 {
		for id, name := range renames {
			return c.RenameFile(ctx, id, name)
		}
	}
	ids := make([]string, 0, len(renames))
	for id := range renames {
		ids = append(ids, id)
	}

	const chunkSize = 50
	for i := 0; i < len(ids); i += chunkSize {
		end := i + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[i:end]
		form := make(map[string]string, len(chunk))
		for _, id := range chunk {
			form[fmt.Sprintf("files_new_name[%s]", id)] = renames[id]
		}
		if err := c.waitRate(ctx); err != nil {
			return err
		}
		var result driver.BasicResp
		req := cli.NewRequest().
			SetContext(ctx).
			SetFormData(form).
			ForceContentType("application/json;charset=UTF-8").
			SetResult(&result)
		resp, reqErr := req.Post(driver.ApiFileRename)
		if wafErr := c.checkWAF(resp); wafErr != nil {
			return wafErr
		}
		if reqErr != nil && isTransientNetErr(reqErr) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			if err := c.waitRate(ctx); err != nil {
				return err
			}
			result = driver.BasicResp{}
			req2 := cli.NewRequest().
				SetContext(ctx).
				SetFormData(form).
				ForceContentType("application/json;charset=UTF-8").
				SetResult(&result)
			resp, reqErr = req2.Post(driver.ApiFileRename)
			if wafErr := c.checkWAF(resp); wafErr != nil {
				return wafErr
			}
		}
		if err := c.wrapAuthErrForGen(gen, driver.CheckErr(reqErr, &result, resp)); err != nil {
			return err
		}
		c.evictFolderIDs(chunk...)
	}
	return nil
}

func (c *CookieClient) DeleteFiles(ctx context.Context, fileIDs []string, _ string) error {
	cli, gen, err := c.getClientWithGen()
	if err != nil {
		return err
	}
	if len(fileIDs) == 0 {
		return nil
	}
	const chunkSize = 50
	for i := 0; i < len(fileIDs); i += chunkSize {
		end := i + chunkSize
		if end > len(fileIDs) {
			end = len(fileIDs)
		}
		chunk := fileIDs[i:end]
		if err := c.waitRate(ctx); err != nil {
			return err
		}
		form := make(map[string]string, len(chunk))
		for idx, id := range chunk {
			form[fmt.Sprintf("fid[%d]", idx)] = id
		}
		var result driver.BasicResp
		req := cli.NewRequest().
			SetContext(ctx).
			SetFormData(form).
			ForceContentType("application/json;charset=UTF-8").
			SetResult(&result)
		resp, reqErr := req.Post(driver.ApiFileDelete)
		if wafErr := c.checkWAF(resp); wafErr != nil {
			return wafErr
		}
		if reqErr != nil && isTransientNetErr(reqErr) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			if err := c.waitRate(ctx); err != nil {
				return err
			}
			result = driver.BasicResp{}
			req2 := cli.NewRequest().
				SetContext(ctx).
				SetFormData(form).
				ForceContentType("application/json;charset=UTF-8").
				SetResult(&result)
			resp, reqErr = req2.Post(driver.ApiFileDelete)
			if wafErr := c.checkWAF(resp); wafErr != nil {
				return wafErr
			}
		}
		if err := c.wrapAuthErrForGen(gen, driver.CheckErr(reqErr, &result, resp)); err != nil {
			return err
		}
		c.evictFolderIDs(chunk...)
	}
	return nil
}

// GetDownloadURL resolves a direct CDN URL bound to the exact player User-Agent
// (including preserving empty UA "" via 115driver's sentinelEmptyUA so Windows PotPlayer empty-UA requests match!).
func (c *CookieClient) GetDownloadURL(ctx context.Context, pickCode, userAgent string) (*DownloadResult, error) {
	cli, err := c.getClient()
	if err != nil {
		return nil, err
	}
	cleanPC := strings.TrimSpace(pickCode)
	if cleanPC == "" {
		return nil, errors.New("pick_code 不能为空")
	}
	ua := strings.TrimSpace(userAgent)
	c.mu.RLock()
	gen := c.authGen
	c.mu.RUnlock()
	if err := c.waitRate(ctx); err != nil {
		return nil, err
	}
	info, err := cli.DownloadWithUA(cleanPC, ua)
	if err != nil {
		wrapped := c.wrapAuthErrForGen(gen, err)
		low := strings.ToLower(err.Error())
		// Never double-hit 115 Android fallback on WAF, expired auth, or deleted file (70005/231011/50003/50015).
		if isAuthExpiredError(err) || strings.Contains(low, "status 405") || strings.Contains(low, "http 405") || strings.Contains(low, "status 429") || strings.Contains(low, "invalid character '<'") || strings.Contains(low, "70005") || strings.Contains(low, "231011") || strings.Contains(low, "50003") || strings.Contains(low, "50015") {
			return nil, wrapped
		}
		err = wrapped
	}
	if err != nil || info == nil || strings.TrimSpace(info.Url.Url) == "" {
		// Automatic fallback to Android download API
		if err2 := c.waitRate(ctx); err2 == nil {
			info2, errAndroid := cli.DownloadWithUAByAndroidAPI(cleanPC, ua)
			if errAndroid == nil && info2 != nil && strings.TrimSpace(info2.Url.Url) != "" {
				info = info2
				err = nil
			} else if errAndroid != nil && err == nil {
				err = c.wrapAuthErrForGen(gen, errAndroid)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if info == nil || strings.TrimSpace(info.Url.Url) == "" {
		return nil, errors.New("115 未返回可用下载直链")
	}

	rawURL := strings.TrimSpace(info.Url.Url)
	requiresCookie := false
	if parsed, pErr := url.Parse(rawURL); pErr == nil {
		q := parsed.Query()
		// 115 CDN sets c=1 when Cookie header validation is enforced on the CDN edge.
		if q.Get("c") == "1" {
			requiresCookie = true
		}
	}

	return &DownloadResult{
		URL:            rawURL,
		FileName:       info.FileName,
		FileSize:       int64(info.FileSize),
		PickCode:       cleanPC,
		Headers:        info.Header,
		RequiresCookie: requiresCookie,
	}, nil
}

// UploadFile uploads a small file (such as an external .srt/.ass subtitle) into dirID via 115 rapid/OSS upload.
func (c *CookieClient) UploadFile(ctx context.Context, dirID, fileName string, data []byte) error {
	cleanDir := strings.TrimSpace(dirID)
	cleanName := strings.TrimSpace(fileName)
	if cleanDir == "" || cleanName == "" {
		return errors.New("dirID and fileName are required")
	}
	if len(data) == 0 {
		return errors.New("upload data is empty")
	}
	cli, gen, err := c.getClientWithGen()
	if err != nil {
		return err
	}
	if err := c.waitRate(ctx); err != nil {
		return err
	}
	if err := cli.RapidUploadOrByOSS(cleanDir, cleanName, int64(len(data)), bytes.NewReader(data)); err != nil {
		return c.wrapAuthErrForGen(gen, err)
	}
	c.unmarkEmptyDir(cleanDir)
	return nil
}

func isTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "timeout") || strings.Contains(low, "deadline exceeded")
}

func (c *CookieClient) checkWAF(resp interface{ StatusCode() int }) error {
	if resp == nil {
		return nil
	}
	code := resp.StatusCode()
	if code == http.StatusMethodNotAllowed || code == http.StatusPreconditionFailed || code == http.StatusTooManyRequests {
		c.mu.Lock()
		c.wafCooldownUntil = time.Now().Add(15 * time.Second)
		c.mu.Unlock()
		return fmt.Errorf("触发 115 频率风控（HTTP %d），已自动进入 15 秒冷却保护，请稍后重试", code)
	}
	return nil
}

func (c *CookieClient) wrapAuthErr(err error) error {
	c.mu.RLock()
	gen := c.authGen
	c.mu.RUnlock()
	return c.wrapAuthErrForGen(gen, err)
}

func (c *CookieClient) wrapAuthErrForGen(expectGen uint64, err error) error {
	if err == nil {
		return nil
	}
	low := strings.ToLower(err.Error())
	if strings.Contains(low, "10007") || strings.Contains(low, "云下载配额不足") {
		return errors.New("115 云下载配额不足，请稍后重试或补充配额")
	}
	if strings.Contains(low, "status 405") || strings.Contains(low, "http 405") || strings.Contains(low, "status 429") || strings.Contains(low, "invalid character '<'") {
		c.mu.Lock()
		c.wafCooldownUntil = time.Now().Add(15 * time.Second)
		c.mu.Unlock()
		return fmt.Errorf("触发 115 频率风控/WAF 拦截，已自动进入 15 秒冷却保护（原错误：%w）", err)
	}
	if isAuthExpiredError(err) {
		c.mu.Lock()
		if expectGen == 0 || c.authGen == expectGen {
			c.loggedIn = false
			c.lastErr = err.Error()
		}
		c.mu.Unlock()
	}
	return err
}

func isAuthExpiredError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, driver.ErrNotLogin) || errors.Is(err, driver.ErrDoesLoggedOut) || errors.Is(err, driver.ErrSessionExited) || errors.Is(err, driver.ErrCredentialInvalid) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "not login") || strings.Contains(low, "kicked out") || strings.Contains(low, "重新登录") || strings.Contains(low, "990001")
}

func isAlreadyExistError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, driver.ErrExist) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "20004") || strings.Contains(low, "already exist") || strings.Contains(low, "已存在")
}
