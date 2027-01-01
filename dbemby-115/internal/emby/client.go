package emby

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
	"path"
	"strings"
	"sync"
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

// EmbyMediaStream describes one video/audio/subtitle stream reported by Emby.
type EmbyMediaStream struct {
	Type         string `json:"Type"`
	Codec        string `json:"Codec"`
	Width        int    `json:"Width"`
	Height       int    `json:"Height"`
	BitRate      int64  `json:"BitRate"`
	DisplayTitle string `json:"DisplayTitle"`
}

// MediaInfoSummary summarizes Emby MediaInfo persisted via PlaybackInfo probe.
type MediaInfoSummary struct {
	ItemID      string `json:"itemId"`
	Container   string `json:"container,omitempty"`
	VideoCodec  string `json:"videoCodec,omitempty"`
	AudioCodec  string `json:"audioCodec,omitempty"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	Bitrate     int64  `json:"bitrate,omitempty"`
	Size        int64  `json:"size,omitempty"`
	DurationSec int64  `json:"durationSec,omitempty"`
	StreamCount int    `json:"streamCount"`
	PartsProbed int    `json:"partsProbed"`
	ElapsedMs   int64  `json:"elapsedMs"`
}

// Label formats a compact human-readable badge such as "1080p H264/AAC · 2:00:20".
func (s *MediaInfoSummary) Label() string {
	if s == nil || s.StreamCount == 0 {
		return ""
	}
	var head []string
	switch {
	case s.Height >= 2160 || s.Width >= 3840:
		head = append(head, "4K")
	case s.Height >= 1440 || s.Width >= 2560:
		head = append(head, "1440p")
	case s.Height >= 1000 || s.Width >= 1800:
		head = append(head, "1080p")
	case s.Height >= 700 || s.Width >= 1200:
		head = append(head, "720p")
	case s.Height > 0:
		head = append(head, fmt.Sprintf("%dp", s.Height))
	}
	vc := strings.ToUpper(strings.TrimSpace(s.VideoCodec))
	ac := strings.ToUpper(strings.TrimSpace(s.AudioCodec))
	if vc != "" && ac != "" {
		head = append(head, vc+"/"+ac)
	} else if vc != "" {
		head = append(head, vc)
	} else if ac != "" {
		head = append(head, ac)
	} else if c := strings.ToUpper(strings.TrimSpace(s.Container)); c != "" {
		head = append(head, c)
	}
	out := strings.Join(head, " ")
	if s.DurationSec > 0 {
		h := s.DurationSec / 3600
		m := (s.DurationSec % 3600) / 60
		sec := s.DurationSec % 60
		dur := fmt.Sprintf("%d:%02d", m, sec)
		if h > 0 {
			dur = fmt.Sprintf("%d:%02d:%02d", h, m, sec)
		}
		if out != "" {
			out += " · " + dur
		} else {
			out = dur
		}
	}
	return out
}

// EmbyMovieItem represents an Emby Movie returned by /Items.
type EmbyMovieItem struct {
	ID                string            `json:"Id"`
	ServerID          string            `json:"ServerId"`
	Name              string            `json:"Name"`
	SortName          string            `json:"SortName"`
	Path              string            `json:"Path"`
	ProviderIds       map[string]string `json:"ProviderIds"`
	ImageTags         map[string]string `json:"ImageTags"`
	BackdropImageTags []string          `json:"BackdropImageTags"`
	LocalTrailerCount int               `json:"LocalTrailerCount"`
	PartCount         int               `json:"PartCount"`
	RunTimeTicks      int64             `json:"RunTimeTicks"`
	MediaStreams      []EmbyMediaStream `json:"MediaStreams"`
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
	hc          *http.Client
	userMu      sync.RWMutex
	adminUserID map[string]string
}

func NewClient() *Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.MaxIdleConns = 32
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = 90 * time.Second
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ResponseHeaderTimeout = 25 * time.Second
	return &Client{
		hc: &http.Client{
			Transport: tr,
			Timeout:   30 * time.Second,
		},
		adminUserID: make(map[string]string),
	}
}

// InvalidateAdminUserID clears cached Emby admin UserId(s) (pass empty serverURL to clear all).
func (c *Client) InvalidateAdminUserID(serverURL string) {
	if c == nil {
		return
	}
	key := strings.TrimRight(strings.TrimSpace(serverURL), "/")
	c.userMu.Lock()
	if key == "" {
		clear(c.adminUserID)
	} else {
		delete(c.adminUserID, key)
	}
	c.userMu.Unlock()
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
	req.Header.Set("X-Emby-Authorization", `MediaBrowser Client="dbemby-115", Device="dbemby-115", DeviceId="dbemby-115-server", Version="1.8.1"`)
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
		add(p)
		if strings.HasSuffix(strings.ToLower(p), ".strm") {
			add(path.Dir(p))
		}
	}
	_, _, err := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/Library/Media/Updated"), apiKey, map[string]any{
		"Updates": updates,
	}, nil)
	return err
}

// RefreshLibrary triggers a non-destructive new-file scan via POST /Library/Refresh.
// NOTE: We intentionally avoid POST /Items/{LibraryId}/Refresh?Recursive=true because on Emby 4.8
// recursive metadata refresh resets MediaStreams on existing .strm items across the whole library.
func (c *Client) RefreshLibrary(ctx context.Context, serverURL, apiKey, _ string) error {
	_, _, err := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/Library/Refresh"), apiKey, nil, nil)
	return err
}

// FindMovieByCode locates a Movie in Emby by folder/file path or code without relying solely on
// SearchTerm (Emby SearchTerm only matches Name/OriginalTitle and misses pure Japanese/Chinese NFO titles).
func (c *Client) FindMovieByCode(ctx context.Context, serverURL, apiKey, code, embyFolderPath string, embyFilePaths ...string) (*EmbyMovieItem, error) {
	return c.findMovieByCodeInternal(ctx, serverURL, apiKey, code, embyFolderPath, true, embyFilePaths...)
}

// FindMovieByCodeFast performs ONLY O(1) DateCreated DESC + exact Path lookup without full-library SearchTerm,
// preventing scan polling from putting unnecessary text-search pressure on Emby SQLite.
func (c *Client) FindMovieByCodeFast(ctx context.Context, serverURL, apiKey, code, embyFolderPath string, embyFilePaths ...string) (*EmbyMovieItem, error) {
	return c.findMovieByCodeInternal(ctx, serverURL, apiKey, code, embyFolderPath, false, embyFilePaths...)
}

func (c *Client) findMovieByCodeInternal(ctx context.Context, serverURL, apiKey, code, embyFolderPath string, allowSearchTerm bool, embyFilePaths ...string) (*EmbyMovieItem, error) {
	const itemFields = "ProviderIds,Path,SortName,ImageTags,BackdropImageTags,LocalTrailerCount,PartCount,MediaStreams,RunTimeTicks"
	wantDir := strings.ToLower(strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(embyFolderPath), `\`, "/"), "/"))
	wantCode := strings.ToUpper(strings.TrimSpace(code))

	matchMovie := func(items []EmbyMovieItem) *EmbyMovieItem {
		for i := range items {
			it := &items[i]
			pLow := strings.ToLower(strings.ReplaceAll(it.Path, `\`, "/"))
			if wantDir != "" && strings.HasPrefix(pLow, wantDir+"/") {
				return it
			}
		}
		if wantCode != "" {
			for i := range items {
				it := &items[i]
				if strings.Contains(strings.ToUpper(it.Path), wantCode) ||
					strings.Contains(strings.ToUpper(it.Name), wantCode) ||
					strings.Contains(strings.ToUpper(it.SortName), wantCode) {
					return it
				}
			}
		}
		return nil
	}

	queryItems := func(q url.Values) ([]EmbyMovieItem, error) {
		q.Set("Recursive", "true")
		q.Set("IncludeItemTypes", "Movie")
		q.Set("Fields", itemFields)
		var payload struct {
			Items []EmbyMovieItem `json:"Items"`
		}
		_, _, err := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/Items?"+q.Encode()), apiKey, nil, &payload)
		return payload.Items, err
	}

	// 1. O(1) recent-items lookup (~3ms): newly ingested movies are always at the top of DateCreated DESC
	//    regardless of Japanese/Chinese NFO title language.
	qRecent := url.Values{}
	qRecent.Set("SortBy", "DateCreated")
	qRecent.Set("SortOrder", "Descending")
	qRecent.Set("Limit", "30")
	if items, err := queryItems(qRecent); err != nil {
		return nil, err
	} else if hit := matchMovie(items); hit != nil {
		return hit, nil
	}

	// 2. Exact Path lookup (~15ms): finds older movies in large libraries even with pure Japanese titles.
	candidates := make([]string, 0, len(embyFilePaths)+1)
	for _, fp := range embyFilePaths {
		fp = strings.ReplaceAll(strings.TrimSpace(fp), `\`, "/")
		if fp != "" && strings.HasSuffix(strings.ToLower(fp), ".strm") {
			candidates = append(candidates, fp)
		}
	}
	if len(candidates) == 0 && embyFolderPath != "" && wantCode != "" {
		candidates = append(candidates, path.Join(strings.ReplaceAll(strings.TrimSpace(embyFolderPath), `\`, "/"), wantCode+".strm"))
	}
	for _, fp := range candidates {
		qPath := url.Values{}
		qPath.Set("Path", fp)
		qPath.Set("Limit", "5")
		if items, err := queryItems(qPath); err == nil && len(items) > 0 {
			return &items[0], nil
		}
	}

	// 3. Fallback SearchTerm lookup (skipped during high-frequency scan polls)
	if allowSearchTerm && wantCode != "" {
		qSearch := url.Values{}
		qSearch.Set("SearchTerm", code)
		qSearch.Set("Limit", "20")
		if items, err := queryItems(qSearch); err != nil {
			return nil, err
		} else if hit := matchMovie(items); hit != nil {
			return hit, nil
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
		q.Set("Fields", "ProviderIds,Path,ImageTags,BackdropImageTags,LocalTrailerCount,PartCount,MediaStreams,RunTimeTicks")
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

// GetAdminUserID resolves and caches an Emby administrator UserId (needed by PlaybackInfo & AdditionalParts).
func (c *Client) GetAdminUserID(ctx context.Context, serverURL, apiKey string) (string, error) {
	key := strings.TrimRight(strings.TrimSpace(serverURL), "/")
	c.userMu.RLock()
	if uid := c.adminUserID[key]; uid != "" {
		c.userMu.RUnlock()
		return uid, nil
	}
	c.userMu.RUnlock()

	var users []struct {
		ID     string `json:"Id"`
		Policy struct {
			IsAdministrator bool `json:"IsAdministrator"`
		} `json:"Policy"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/Users"), apiKey, nil, &users); err != nil {
		return "", err
	}
	picked := ""
	for _, u := range users {
		if u.ID != "" && u.Policy.IsAdministrator {
			picked = u.ID
			break
		}
	}
	if picked == "" {
		for _, u := range users {
			if u.ID != "" {
				picked = u.ID
				break
			}
		}
	}
	if picked == "" {
		return "", errors.New("未在 Emby 中找到可用用户")
	}
	c.userMu.Lock()
	if len(c.adminUserID) >= 16 {
		clear(c.adminUserID)
	}
	c.adminUserID[key] = picked
	c.userMu.Unlock()
	return picked, nil
}

// ProbeMediaInfo calls Emby native POST /Items/{ItemId}/PlaybackInfo?AutoOpenLiveStream=false
// so Emby executes ffprobe once on the .strm stream and persists video/audio streams & duration
// in its database. Subsequent client playback starts instantaneously with zero ffprobe stall.
// For stacked multi-part movies (cd1/cd2/...), AdditionalParts are probed as well.
func (c *Client) ProbeMediaInfo(ctx context.Context, serverURL, apiKey, itemID string) (*MediaInfoSummary, error) {
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return nil, errors.New("Emby ItemId 不能为空")
	}
	started := time.Now()
	userID, err := c.GetAdminUserID(ctx, serverURL, apiKey)
	if err != nil {
		return nil, err
	}
	sum, statusCode, err := c.probeSingleItem(ctx, serverURL, apiKey, userID, itemID)
	// If cached adminUserID went stale (e.g. Emby recreated or user changed), refresh once and retry.
	if err != nil && (statusCode == http.StatusBadRequest || statusCode == http.StatusUnauthorized || statusCode == http.StatusNotFound) {
		c.InvalidateAdminUserID(serverURL)
		if freshUID, uErr := c.GetAdminUserID(ctx, serverURL, apiKey); uErr == nil && freshUID != "" && freshUID != userID {
			userID = freshUID
			sum, _, err = c.probeSingleItem(ctx, serverURL, apiKey, userID, itemID)
		}
	}
	if err != nil {
		return nil, err
	}
	sum.PartsProbed = 1

	// Best-effort probe stacked AdditionalParts (cd2/cd3/...) so multi-part works also start instantly.
	var partsResp struct {
		Items []struct {
			ID string `json:"Id"`
		} `json:"Items"`
	}
	ep := fmt.Sprintf("/Videos/%s/AdditionalParts?UserId=%s", url.PathEscape(itemID), url.QueryEscape(userID))
	if _, _, pErr := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, ep), apiKey, nil, &partsResp); pErr == nil {
		for _, part := range partsResp.Items {
			pid := strings.TrimSpace(part.ID)
			if pid == "" || pid == itemID || ctx.Err() != nil {
				continue
			}
			if _, _, aErr := c.probeSingleItem(ctx, serverURL, apiKey, userID, pid); aErr == nil {
				sum.PartsProbed++
			}
		}
	}
	sum.ElapsedMs = time.Since(started).Milliseconds()
	return sum, nil
}

func (c *Client) probeSingleItem(ctx context.Context, serverURL, apiKey, userID, itemID string) (*MediaInfoSummary, int, error) {
	ep := fmt.Sprintf("/Items/%s/PlaybackInfo?UserId=%s&AutoOpenLiveStream=false", url.PathEscape(itemID), url.QueryEscape(userID))
	reqBody := map[string]any{
		"DeviceProfile": map[string]any{
			"MaxStreamingBitrate": 140000000,
			"DirectPlayProfiles": []map[string]any{
				{"Type": "Video"},
			},
		},
	}
	var resp struct {
		MediaSources []struct {
			Container    string            `json:"Container"`
			Bitrate      int64             `json:"Bitrate"`
			Size         int64             `json:"Size"`
			RunTimeTicks int64             `json:"RunTimeTicks"`
			MediaStreams []EmbyMediaStream `json:"MediaStreams"`
		} `json:"MediaSources"`
	}
	stCode, _, err := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, ep), apiKey, reqBody, &resp)
	if err != nil {
		return nil, stCode, err
	}
	sum := &MediaInfoSummary{ItemID: itemID}
	for _, ms := range resp.MediaSources {
		if len(ms.MediaStreams) == 0 && len(resp.MediaSources) > 1 {
			continue
		}
		sum.Container = ms.Container
		sum.Bitrate = ms.Bitrate
		sum.Size = ms.Size
		if ms.RunTimeTicks > 0 {
			sum.DurationSec = ms.RunTimeTicks / 10_000_000
		}
		fillStreamsIntoSummary(sum, ms.MediaStreams)
		if sum.StreamCount > 0 {
			break
		}
	}
	if sum.StreamCount == 0 {
		return sum, stCode, errors.New("Emby 未能提取到音视频流信息（请检查 .strm 直链是否可达）")
	}
	return sum, stCode, nil
}

func fillStreamsIntoSummary(sum *MediaInfoSummary, streams []EmbyMediaStream) {
	if sum == nil {
		return
	}
	sum.StreamCount = len(streams)
	for _, st := range streams {
		switch strings.ToLower(strings.TrimSpace(st.Type)) {
		case "video":
			if sum.VideoCodec == "" {
				sum.VideoCodec = st.Codec
			}
			if st.Width > sum.Width {
				sum.Width = st.Width
			}
			if st.Height > sum.Height {
				sum.Height = st.Height
			}
		case "audio":
			if sum.AudioCodec == "" {
				sum.AudioCodec = st.Codec
			}
		}
	}
}

// SummarizeMovieMediaStreams formats MediaInfo already present on an EmbyMovieItem.
func SummarizeMovieMediaStreams(m *EmbyMovieItem) string {
	if m == nil || len(m.MediaStreams) == 0 {
		return ""
	}
	sum := &MediaInfoSummary{
		ItemID:      m.ID,
		DurationSec: m.RunTimeTicks / 10_000_000,
	}
	fillStreamsIntoSummary(sum, m.MediaStreams)
	return sum.Label()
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
		monitorDelay = 1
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

// UpdateExistingWebhookToken refreshes api_key=... on any already-configured dbemby-115 MTT Webhook in Emby.
// It never creates a new Webhook if none is currently configured.
func (c *Client) UpdateExistingWebhookToken(ctx context.Context, serverURL, apiKey, newToken string) (bool, error) {
	userID, err := c.GetAdminUserID(ctx, serverURL, apiKey)
	if err != nil || userID == "" {
		return false, err
	}
	var existing []map[string]any
	if _, _, err := c.doJSON(ctx, http.MethodGet, embyEndpoint(serverURL, "/Notifications/Services/Configured?UserId="+url.QueryEscape(userID)), apiKey, nil, &existing); err != nil {
		return false, err
	}
	updatedAny := false
	for _, entry := range existing {
		name, _ := entry["FriendlyName"].(string)
		opts, _ := entry["Options"].(map[string]any)
		if opts == nil {
			continue
		}
		oldURL, _ := opts["Url"].(string)
		if !strings.EqualFold(name, "dbemby-115 MTT") && !strings.Contains(oldURL, "/api/v1/webhooks/mediaserver") {
			continue
		}
		parsed, err := url.Parse(strings.TrimSpace(oldURL))
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			continue
		}
		q := parsed.Query()
		if strings.TrimSpace(newToken) != "" {
			q.Set("api_key", strings.TrimSpace(newToken))
		} else {
			q.Del("api_key")
		}
		parsed.RawQuery = q.Encode()
		opts["Url"] = parsed.String()
		entry["Options"] = opts
		if _, _, err := c.doJSON(ctx, http.MethodPost, embyEndpoint(serverURL, "/Notifications/Services/Configured"), apiKey, entry, nil); err != nil {
			return updatedAny, err
		}
		updatedAny = true
	}
	return updatedAny, nil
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
