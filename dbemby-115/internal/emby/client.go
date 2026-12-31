package emby

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// ServerInfo mirrors Emby GET /System/Info response.
type ServerInfo struct {
	ServerName             string `json:"ServerName"`
	Version                string `json:"Version"`
	ID                     string `json:"Id"`
	StartupWizardCompleted *bool  `json:"StartupWizardCompleted,omitempty"`
}

// VirtualFolderInfo represents an Emby media library.
type VirtualFolderInfo struct {
	Name           string         `json:"Name"`
	ItemID         string         `json:"ItemId"`
	CollectionType string         `json:"CollectionType"`
	Locations      []string       `json:"Locations"`
	LibraryOptions map[string]any `json:"LibraryOptions,omitempty"`
}

// EmbyMovieItem represents an Emby Movie returned by /Items.
type EmbyMovieItem struct {
	ID                string            `json:"Id"`
	ServerID          string            `json:"ServerId"`
	Name              string            `json:"Name"`
	Path              string            `json:"Path"`
	ProviderIds       map[string]string `json:"ProviderIds"`
	ImageTags         map[string]string `json:"ImageTags"`
	BackdropImageTags []string          `json:"BackdropImageTags"`
	LocalTrailerCount int               `json:"LocalTrailerCount"`
	PartCount         int               `json:"PartCount"`
}

// BootstrapRequest configures automated zero-touch Emby initialization.
type BootstrapRequest struct {
	ServerURL            string `json:"serverUrl"`
	PublicURL            string `json:"publicUrl"`
	AdminUsername        string `json:"adminUsername"`
	AdminPassword        string `json:"adminPassword"`
	LibraryName          string `json:"libraryName"`
	StrmLocalDir         string `json:"strmLocalDir"`
	StrmEmbyPath         string `json:"strmEmbyPath"`
	PlayBaseURL          string `json:"playBaseUrl"`
	MTTPublicURL         string `json:"mttPublicUrl"`
	WebhookURL           string `json:"webhookUrl"`
	MonitorDelaySec      int    `json:"monitorDelaySec"`
	ConfigureMetaTube    *bool  `json:"configureMetaTube"`
	ConfigureWebhook     *bool  `json:"configureWebhook"`
	CreateLibrary        *bool  `json:"createLibrary"`
}

// BootstrapStep records the outcome of one stage of Emby zero-touch initialization.
type BootstrapStep struct {
	Step   string `json:"step"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// BootstrapResult summarizes the completed automated setup.
type BootstrapResult struct {
	OK                 bool            `json:"ok"`
	ServerID           string          `json:"serverId"`
	ServerName         string          `json:"serverName"`
	ServerVersion      string          `json:"serverVersion"`
	APIKeyMasked       string          `json:"apiKeyMasked"`
	APIKey             string          `json:"-"` // never echoed raw in API JSON
	LibraryID          string          `json:"libraryId"`
	LibraryName        string          `json:"libraryName"`
	MetaTubeConfigured bool            `json:"metaTubeConfigured"`
	WebhookConfigured  bool            `json:"webhookConfigured"`
	Steps              []BootstrapStep `json:"steps"`
}

// Client talks to Emby Server REST APIs.
type Client struct {
	hc *http.Client
}

func NewClient() *Client {
	return &Client{
		hc: &http.Client{
			Timeout: 25 * time.Second,
		},
	}
}

func (c *Client) CloseIdleConnections() {
	if c != nil && c.hc != nil {
		c.hc.CloseIdleConnections()
	}
}

func embyEndpoint(baseURL, ep string) string {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if !strings.HasSuffix(strings.ToLower(b), "/emby") {
		b += "/emby"
	}
	if !strings.HasPrefix(ep, "/") {
		ep = "/" + ep
	}
	return b + ep
}

// BuildWebItemURL returns the Emby Web client URL for directly opening a movie item.
func BuildWebItemURL(publicBaseURL, itemID, serverID string) string {
	base := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	if base == "" || strings.TrimSpace(itemID) == "" {
		return ""
	}
	if strings.HasSuffix(strings.ToLower(base), "/emby") {
		base = base[:len(base)-5]
	}
	u := fmt.Sprintf("%s/web/index.html#!/item?id=%s", base, url.QueryEscape(strings.TrimSpace(itemID)))
	if strings.TrimSpace(serverID) != "" {
		u += "&serverId=" + url.QueryEscape(strings.TrimSpace(serverID))
	}
	return u
}

func (c *Client) doJSON(ctx context.Context, method, fullURL, token string, body any, out any) (int, []byte, error) {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("X-Emby-Token", token)
		req.Header.Set("X-MediaBrowser-Token", token)
	}
	req.Header.Set("X-Emby-Authorization", `MediaBrowser Client="dbemby-115", Device="dbemby-115", DeviceId="dbemby-115-server", Version="1.8.0"`)
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 220 {
			msg = msg[:220]
		}
		return resp.StatusCode, data, fmt.Errorf("Emby HTTP %d: %s", resp.StatusCode, msg)
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, data, err
		}
	}
	return resp.StatusCode, data, nil
}

// GetPublicInfo queries unauthenticated /System/Info/Public.
func (c *Client) GetPublicInfo(ctx context.Context, serverURL string) (*ServerInfo, error) {
	var info ServerInfo
	_, _, err := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/System/Info/Public"), "", nil, &info)
	if err != nil {
		return nil, err
	}
	return &info, nil
}

// TestConnection verifies Emby reachability and API Key via GET /System/Info.
func (c *Client) TestConnection(ctx context.Context, serverURL, apiKey string) (*ServerInfo, error) {
	if strings.TrimSpace(serverURL) == "" || strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("Emby 地址与 API Key 不能为空")
	}
	var info ServerInfo
	_, _, err := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/System/Info"), apiKey, nil, &info)
	if err != nil {
		return nil, err
	}
	return &info, nil
}

// ListLibraries fetches all VirtualFolders from Emby.
func (c *Client) ListLibraries(ctx context.Context, serverURL, apiKey string) ([]VirtualFolderInfo, error) {
	var libs []VirtualFolderInfo
	_, _, err := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/Library/VirtualFolders"), apiKey, nil, &libs)
	if err != nil {
		return nil, err
	}
	return libs, nil
}

// NotifyPathUpdated invokes O(1) targeted single-path refresh via POST /Library/Media/Updated.
func (c *Client) NotifyPathUpdated(ctx context.Context, serverURL, apiKey string, embyPaths []string) error {
	if len(embyPaths) == 0 {
		return nil
	}
	type updateItem struct {
		Path       string `json:"Path"`
		UpdateType string `json:"UpdateType"`
	}
	seen := make(map[string]struct{}, len(embyPaths)*2)
	updates := make([]updateItem, 0, len(embyPaths)*2)
	add := func(p string) {
		p = strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"), "/")
		if p == "" || p == "/" {
			return
		}
		if _, dup := seen[p]; dup {
			return
		}
		seen[p] = struct{}{}
		updates = append(updates, updateItem{Path: p, UpdateType: "Created"})
	}
	for _, p := range embyPaths {
		add(path.Dir(p))
		add(p)
	}
	_, _, err := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/Library/Media/Updated"), apiKey, map[string]any{
		"Updates": updates,
	}, nil)
	return err
}

// RefreshLibrary triggers a targeted refresh on a single library ItemId (or global refresh if empty).
func (c *Client) RefreshLibrary(ctx context.Context, serverURL, apiKey, libraryID string) error {
	ep := "/Library/Refresh"
	if strings.TrimSpace(libraryID) != "" {
		ep = fmt.Sprintf("/Items/%s/Refresh?Recursive=true&ImageRefreshMode=Default&MetadataRefreshMode=Default&ReplaceAllImages=false&ReplaceAllMetadata=false", url.PathEscape(strings.TrimSpace(libraryID)))
	}
	_, _, err := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, ep), apiKey, nil, nil)
	return err
}

// FindMovieByCode searches Emby for a Movie matching code or folder path.
func (c *Client) FindMovieByCode(ctx context.Context, serverURL, apiKey, code, embyFolderPath string) (*EmbyMovieItem, error) {
	q := url.Values{}
	q.Set("Recursive", "true")
	q.Set("IncludeItemTypes", "Movie")
	q.Set("SearchTerm", code)
	q.Set("Fields", "ProviderIds,Path,ImageTags,BackdropImageTags,LocalTrailerCount,PartCount")
	q.Set("Limit", "20")
	var payload struct {
		Items []EmbyMovieItem `json:"Items"`
	}
	_, _, err := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/Items?"+q.Encode()), apiKey, nil, &payload)
	if err != nil {
		return nil, err
	}
	wantDir := strings.ToLower(strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(embyFolderPath), `\`, "/"), "/"))
	wantCode := strings.ToUpper(strings.TrimSpace(code))
	for i := range payload.Items {
		it := &payload.Items[i]
		pLow := strings.ToLower(strings.ReplaceAll(it.Path, `\`, "/"))
		if wantDir != "" && strings.HasPrefix(pLow, wantDir+"/") {
			return it, nil
		}
	}
	for i := range payload.Items {
		it := &payload.Items[i]
		if strings.Contains(strings.ToUpper(it.Path), wantCode) || strings.Contains(strings.ToUpper(it.Name), wantCode) {
			return it, nil
		}
	}
	return nil, nil
}

// ListAllMovies paginates through all Movie items in Emby (up to maxItems).
func (c *Client) ListAllMovies(ctx context.Context, serverURL, apiKey, parentLibraryID string, maxItems int) ([]EmbyMovieItem, error) {
	if maxItems <= 0 {
		maxItems = 5000
	}
	const pageSize = 200
	var out []EmbyMovieItem
	for start := 0; start < maxItems; start += pageSize {
		q := url.Values{}
		q.Set("Recursive", "true")
		q.Set("IncludeItemTypes", "Movie")
		q.Set("Fields", "ProviderIds,Path,ImageTags,BackdropImageTags,LocalTrailerCount,PartCount")
		q.Set("StartIndex", fmt.Sprintf("%d", start))
		q.Set("Limit", fmt.Sprintf("%d", pageSize))
		if strings.TrimSpace(parentLibraryID) != "" {
			q.Set("ParentId", strings.TrimSpace(parentLibraryID))
		}
		var payload struct {
			Items            []EmbyMovieItem `json:"Items"`
			TotalRecordCount int             `json:"TotalRecordCount"`
		}
		_, _, err := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/Items?"+q.Encode()), apiKey, nil, &payload)
		if err != nil {
			return out, err
		}
		out = append(out, payload.Items...)
		if len(payload.Items) < pageSize || (payload.TotalRecordCount > 0 && len(out) >= payload.TotalRecordCount) {
			break
		}
	}
	return out, nil
}

// Bootstrap executes full zero-touch Emby initialization:
// Startup Wizard -> Admin Login -> Persistent API Key -> LibraryMonitorDelaySeconds tuning ->
// MetaTube Plugin config -> Emby 4.8 Webhook registration -> Movie Library creation.
func (c *Client) Bootstrap(ctx context.Context, req BootstrapRequest) (*BootstrapResult, error) {
	serverURL := normalizeHTTPURL(req.ServerURL)
	if serverURL == "" {
		return nil, errors.New("serverUrl 必须是有效的 http/https 地址")
	}
	adminUser := strings.TrimSpace(req.AdminUsername)
	if adminUser == "" {
		adminUser = "admin"
	}
	adminPass := req.AdminPassword
	if strings.TrimSpace(adminPass) == "" {
		return nil, errors.New("adminPassword 不能为空")
	}
	libName := strings.TrimSpace(req.LibraryName)
	if libName == "" {
		libName = "JAV"
	}
	embyPath := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(req.StrmEmbyPath), `\`, "/"), "/")
	if embyPath == "" {
		embyPath = "/strm"
	}
	wantMetaTube := req.ConfigureMetaTube == nil || *req.ConfigureMetaTube
	wantWebhook := req.ConfigureWebhook == nil || *req.ConfigureWebhook
	wantLibrary := req.CreateLibrary == nil || *req.CreateLibrary
	monitorDelay := req.MonitorDelaySec
	if monitorDelay <= 0 {
		monitorDelay = 2
	}

	res := &BootstrapResult{
		LibraryName: libName,
	}
	addStep := func(name string, ok bool, detail string) {
		res.Steps = append(res.Steps, BootstrapStep{Step: name, OK: ok, Detail: detail})
	}

	// 1. Check /System/Info/Public & complete Startup Wizard if fresh
	pubInfo, err := c.GetPublicInfo(ctx, serverURL)
	if err != nil {
		return nil, fmt.Errorf("无法连接 Emby Server (%s): %w", serverURL, err)
	}
	res.ServerID = pubInfo.ID
	res.ServerName = pubInfo.ServerName
	res.ServerVersion = pubInfo.Version

	// Try GET /Startup/Configuration — returns 200 on fresh servers, 401/404 when already initialized.
	if stCode, _, sErr := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/Startup/Configuration"), "", nil, nil); sErr == nil && stCode < 300 {
		_, _, _ = c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/Startup/Configuration"), "", map[string]any{
			"UICulture":                 "zh-cn",
			"MetadataCountryCode":       "CN",
			"PreferredMetadataLanguage": "zh",
		}, nil)
		_, _, _ = c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/Startup/User"), "", nil, nil)
		if _, _, uErr := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/Startup/User"), "", map[string]any{
			"Name":     adminUser,
			"Password": adminPass,
		}, nil); uErr != nil {
			addStep("初始化管理员账号", false, uErr.Error())
			return res, fmt.Errorf("初始化 Emby 管理员失败: %w", uErr)
		}
		if _, _, cErr := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/Startup/Complete"), "", nil, nil); cErr != nil {
			addStep("完成初始化向导", false, cErr.Error())
			return res, fmt.Errorf("完成 Emby 向导失败: %w", cErr)
		}
		addStep("初始化向导与管理员账号", true, fmt.Sprintf("已自动创建管理员 %s 并完成向导（zh-cn）", adminUser))
	} else {
		addStep("初始化向导检测", true, "Emby 已完成过初始化向导，直接登录现有管理员")
	}

	// 2. Authenticate admin user to obtain user session token & UserId
	var authResp struct {
		AccessToken string `json:"AccessToken"`
		User        struct {
			ID string `json:"Id"`
		} `json:"User"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/Users/AuthenticateByName"), "", map[string]any{
		"Username": adminUser,
		"Pw":       adminPass,
	}, &authResp); err != nil || authResp.AccessToken == "" {
		addStep("管理员登录认证", false, fmt.Sprintf("登录 %s 失败: %v", adminUser, err))
		return res, fmt.Errorf("管理员登录失败（请确认用户名/密码）: %w", err)
	}
	userToken := authResp.AccessToken
	userID := authResp.User.ID
	addStep("管理员登录认证", true, fmt.Sprintf("已登录 %s（UserId=%s）", adminUser, userID))

	// 3. Create or reuse persistent API Key for App=dbemby-115
	findKey := func() string {
		var keysResp struct {
			Items []struct {
				AppName     string `json:"AppName"`
				AccessToken string `json:"AccessToken"`
				IsActive    bool   `json:"IsActive"`
			} `json:"Items"`
		}
		if _, _, kErr := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/Auth/Keys"), userToken, nil, &keysResp); kErr == nil {
			for _, k := range keysResp.Items {
				if strings.EqualFold(k.AppName, "dbemby-115") && k.AccessToken != "" {
					return k.AccessToken
				}
			}
		}
		return ""
	}
	apiKey := findKey()
	if apiKey == "" {
		if _, _, cErr := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/Auth/Keys?App=dbemby-115"), userToken, nil, nil); cErr != nil {
			addStep("生成持久 API Key", false, cErr.Error())
			return res, fmt.Errorf("生成 Emby API Key 失败: %w", cErr)
		}
		apiKey = findKey()
	}
	if apiKey == "" {
		addStep("生成持久 API Key", false, "未能从 /Auth/Keys 读取新密钥")
		return res, errors.New("未能读取 Emby API Key")
	}
	res.APIKey = apiKey
	res.APIKeyMasked = maskKey(apiKey)
	addStep("生成持久 API Key", true, "已获取 dbemby-115 持久 API Key ("+res.APIKeyMasked+")")

	// Refresh full ServerInfo with API key
	if fullInfo, err := c.TestConnection(ctx, serverURL, apiKey); err == nil && fullInfo != nil {
		res.ServerID = fullInfo.ID
		res.ServerName = fullInfo.ServerName
		res.ServerVersion = fullInfo.Version
	}

	// 4. Tune LibraryMonitorDelaySeconds for fast O(1) incremental scan
	var sysCfg map[string]any
	if _, _, err := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/System/Configuration"), apiKey, nil, &sysCfg); err == nil && sysCfg != nil {
		sysCfg["LibraryMonitorDelaySeconds"] = monitorDelay
		if _, _, pErr := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/System/Configuration"), apiKey, sysCfg, nil); pErr == nil {
			addStep("扫库延迟优化", true, fmt.Sprintf("LibraryMonitorDelaySeconds 已调优为 %ds（原默认 90s）", monitorDelay))
		} else {
			addStep("扫库延迟优化", false, pErr.Error())
		}
	}

	// Inspect installed plugins
	var plugins []struct {
		ID      string `json:"Id"`
		Name    string `json:"Name"`
		Version string `json:"Version"`
	}
	_, _, _ = c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/Plugins"), apiKey, nil, &plugins)
	hasMetaTube := false
	hasWebhooks := false
	for _, p := range plugins {
		low := strings.ToLower(p.Name)
		if strings.Contains(low, "metatube") {
			hasMetaTube = true
		}
		if strings.Contains(low, "webhook") {
			hasWebhooks = true
		}
	}

	// 5. Configure MetaTube plugin via GenericUI (/UI/View + /UI/Command using userToken!)
	if wantMetaTube && strings.TrimSpace(req.MTTPublicURL) != "" {
		if !hasMetaTube {
			addStep("配置 MetaTube 插件", false, "未检测到已安装的 MetaTube 插件（仍可使用 dbemby-115 本地 NFO/封面预刮削）")
		} else if err := c.configureMetaTubePlugin(ctx, serverURL, userToken, strings.TrimSpace(req.MTTPublicURL)); err != nil {
			addStep("配置 MetaTube 插件", false, err.Error())
		} else {
			res.MetaTubeConfigured = true
			addStep("配置 MetaTube 插件", true, "已将 MetaTube Server 指向 "+strings.TrimSpace(req.MTTPublicURL)+" 并开启预告片")
		}
	}

	// 6. Configure Emby 4.8 Webhook via /Notifications/Services/Configured
	if wantWebhook && strings.TrimSpace(req.WebhookURL) != "" {
		if !hasWebhooks {
			addStep("注册 Emby Webhook", false, "未检测到 Webhooks 插件")
		} else if err := c.configureWebhook(ctx, serverURL, apiKey, userID, strings.TrimSpace(req.WebhookURL)); err != nil {
			addStep("注册 Emby Webhook", false, err.Error())
		} else {
			res.WebhookConfigured = true
			addStep("注册 Emby Webhook", true, "已注册 library.new Webhook 回调至 MTT")
		}
	}

	// 7. Create or update Movie library pointing to embyPath
	if wantLibrary {
		libID, detail, err := c.ensureMovieLibrary(ctx, serverURL, apiKey, libName, embyPath, hasMetaTube)
		if err != nil {
			addStep("创建/配置电影媒体库", false, err.Error())
		} else {
			res.LibraryID = libID
			addStep("创建/配置电影媒体库", true, detail)
		}
	}

	res.OK = true
	return res, nil
}

func (c *Client) configureMetaTubePlugin(ctx context.Context, serverURL, userToken, mttURL string) error {
	var pages []struct {
		Name        string `json:"Name"`
		DisplayName string `json:"DisplayName"`
		Href        string `json:"Href"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/web/ConfigurationPages?PageType=PluginConfiguration"), userToken, nil, &pages); err != nil {
		return err
	}
	pageID := ""
	for _, p := range pages {
		if strings.Contains(strings.ToLower(p.DisplayName), "metatube") || strings.Contains(strings.ToLower(p.Name), "metatube") {
			if idx := strings.Index(p.Href, "PageId="); idx >= 0 {
				rawID := p.Href[idx+len("PageId="):]
				if amp := strings.IndexByte(rawID, '&'); amp >= 0 {
					rawID = rawID[:amp]
				}
				if dec, err := url.QueryUnescape(rawID); err == nil && dec != "" {
					pageID = dec
				} else {
					pageID = rawID
				}
			}
			break
		}
	}
	if pageID == "" {
		return errors.New("未找到 MetaTube GenericUI 配置页")
	}

	var view struct {
		PageID              string `json:"PageId"`
		EditObjectContainer struct {
			Object map[string]any `json:"Object"`
		} `json:"EditObjectContainer"`
	}
	viewURL := embyEndpoint(serverURL, "/UI/View?PageId="+url.QueryEscape(pageID)+"&ClientLocale=en-us")
	if _, _, err := c.doJSON(ctx, http.MethodGet, viewURL, userToken, nil, &view); err != nil {
		return err
	}
	obj := view.EditObjectContainer.Object
	if obj == nil {
		obj = make(map[string]any)
	}
	obj["Server"] = strings.TrimRight(mttURL, "/")
	obj["EnableTrailers"] = true
	obj["EnableRatings"] = true
	objJSON, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	_, _, err = c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/UI/Command"), userToken, map[string]any{
		"PageId":       pageID,
		"CommandId":    "PageSave",
		"ClientLocale": "en-us",
		"Data":         string(objJSON),
	}, nil)
	return err
}

func (c *Client) configureWebhook(ctx context.Context, serverURL, apiKey, userID, webhookURL string) error {
	var existing []map[string]any
	_, _, _ = c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/Notifications/Services/Configured?UserId="+url.QueryEscape(userID)), apiKey, nil, &existing)

	var target map[string]any
	for _, entry := range existing {
		name, _ := entry["FriendlyName"].(string)
		opts, _ := entry["Options"].(map[string]any)
		oldURL, _ := opts["Url"].(string)
		if strings.EqualFold(name, "dbemby-115 MTT") || strings.Contains(oldURL, "/api/v1/webhooks/mediaserver") {
			target = entry
			break
		}
	}
	if target == nil {
		if _, _, err := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/Notifications/Services/Defaults?UserId="+url.QueryEscape(userID)+"&NotifierKey=webhooknotifications"), apiKey, nil, &target); err != nil {
			return err
		}
		if target == nil {
			target = make(map[string]any)
		}
	}
	target["FriendlyName"] = "dbemby-115 MTT"
	target["Enabled"] = true
	if target["UserId"] == nil || target["UserId"] == "" {
		target["UserId"] = userID
	}
	target["EventIds"] = []string{"library.new"}
	opts, _ := target["Options"].(map[string]any)
	if opts == nil {
		opts = make(map[string]any)
	}
	opts["Url"] = webhookURL
	opts["EnableMultipartFormData"] = "false"
	target["Options"] = opts

	_, _, err := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/Notifications/Services/Configured"), apiKey, target, nil)
	return err
}

func (c *Client) ensureMovieLibrary(ctx context.Context, serverURL, apiKey, libName, embyPath string, hasMetaTube bool) (string, string, error) {
	libs, err := c.ListLibraries(ctx, serverURL, apiKey)
	if err != nil {
		return "", "", err
	}
	var matched *VirtualFolderInfo
	for i := range libs {
		if strings.EqualFold(libs[i].Name, libName) {
			matched = &libs[i]
			break
		}
		for _, loc := range libs[i].Locations {
			if strings.EqualFold(strings.TrimRight(loc, "/"), embyPath) {
				matched = &libs[i]
				break
			}
		}
	}

	created := false
	if matched == nil {
		q := url.Values{}
		q.Set("Name", libName)
		q.Set("CollectionType", "movies")
		q.Set("RefreshLibrary", "false")
		body := map[string]any{
			"LibraryOptions": map[string]any{
				"EnableRealtimeMonitor": true,
				"SaveLocalMetadata":     true,
				"MetadataSavers":        []string{"Nfo"},
				"PathInfos":             []map[string]string{{"Path": embyPath}},
			},
		}
		if _, _, err := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/Library/VirtualFolders?"+q.Encode()), apiKey, body, nil); err != nil {
			return "", "", err
		}
		created = true
		libs, err = c.ListLibraries(ctx, serverURL, apiKey)
		if err != nil {
			return "", "", err
		}
		for i := range libs {
			if strings.EqualFold(libs[i].Name, libName) {
				matched = &libs[i]
				break
			}
		}
	}
	if matched == nil {
		return "", "", errors.New("创建媒体库后未能查到对应 Library ItemId")
	}

	opts := matched.LibraryOptions
	if opts == nil {
		opts = make(map[string]any)
	}
	opts["EnableRealtimeMonitor"] = true
	opts["SaveLocalMetadata"] = true
	opts["MetadataSavers"] = []string{"Nfo"}
	opts["DisabledLocalMetadataReaders"] = []string{}
	if hasMetaTube {
		opts["TypeOptions"] = []map[string]any{
			{
				"Type":                 "Movie",
				"MetadataFetchers":     []string{"MetaTube"},
				"MetadataFetcherOrder": []string{"MetaTube", "TheMovieDb", "The Open Movie Database"},
				"ImageFetchers":        []string{"MetaTube"},
				"ImageFetcherOrder":    []string{"MetaTube", "TheMovieDb", "FanArt", "Image Capture"},
				"ImageOptions": []map[string]any{
					{"Type": "Primary", "Limit": 1, "MinWidth": 0},
					{"Type": "Backdrop", "Limit": 10, "MinWidth": 0},
					{"Type": "Thumb", "Limit": 1, "MinWidth": 0},
				},
			},
		}
	}
	_, _, _ = c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/Library/VirtualFolders/LibraryOptions"), apiKey, map[string]any{
		"Id":             matched.ItemID,
		"LibraryOptions": opts,
	}, nil)

	verb := "复用已有"
	if created {
		verb = "已新建"
	}
	mtNote := "NFO 本地元数据"
	if hasMetaTube {
		mtNote = "MetaTube + NFO"
	}
	return matched.ItemID, fmt.Sprintf("%s电影媒体库 %s (ItemId=%s, Path=%s, %s)", verb, matched.Name, matched.ItemID, embyPath, mtNote), nil
}
