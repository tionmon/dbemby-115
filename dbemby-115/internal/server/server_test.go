package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dbemby-115/internal/config"
	"dbemby-115/internal/drive"
	"dbemby-115/internal/media"
	"dbemby-115/internal/push"
	"dbemby-115/internal/server"
)

type mockDrive struct {
	downCalls     atomic.Int32
	lastUA        atomic.Value
	cookieReq     bool
	downErr       atomic.Value
	listFiles     []drive.FileItem
	deletedIDs    []string
	uploadedDir   string
	uploadedName  string
	uploadedBytes []byte
}

func (m *mockDrive) Mode() string                                           { return "cookie" }
func (m *mockDrive) IsLoggedIn() bool                                       { return true }
func (m *mockDrive) AuthStatus(context.Context) drive.AuthStatus            { return drive.AuthStatus{LoggedIn: true, Mode: "cookie", App: "tv", UserName: "tester", Quota: 88} }
func (m *mockDrive) SetCookie(context.Context, string, string) (drive.AuthStatus, error) { return drive.AuthStatus{LoggedIn: true}, nil }
func (m *mockDrive) Logout() error                                          { return nil }
func (m *mockDrive) StartQRCode(context.Context, string) (*drive.QRSessionState, error) { return &drive.QRSessionState{SessionID: "s1", Status: "waiting"}, nil }
func (m *mockDrive) PollQRCode(context.Context, string) (*drive.QRSessionState, *drive.AuthStatus, error) { return &drive.QRSessionState{SessionID: "s1", Status: "waiting"}, nil, nil }
func (m *mockDrive) FindFolderByPath(context.Context, string) (string, error) { return "root1", nil }
func (m *mockDrive) CreateFolderPath(context.Context, string, string) (string, error) { return "dir99", nil }
func (m *mockDrive) ListFiles(context.Context, string) ([]drive.FileItem, error) {
	return m.listFiles, nil
}
func (m *mockDrive) ListAllFiles(context.Context, string) ([]drive.FileItem, error) { return nil, nil }
func (m *mockDrive) GetFolderTree(context.Context, string, int) (*drive.FolderNode, error) { return &drive.FolderNode{CID: "root1", Name: "dbemby"}, nil }
func (m *mockDrive) GetFileDetail(_ context.Context, id string) (*drive.FileDetail, error) { return &drive.FileDetail{FileID: id, FileName: "f.mp4"}, nil }
func (m *mockDrive) AddOfflineDownload(_ context.Context, _, _ string) (string, error) { return "1234567890abcdef1234567890abcdef12345678", nil }
func (m *mockDrive) ListOfflineTasks(context.Context, int) (*drive.OfflineListResult, error) { return &drive.OfflineListResult{Quota: 88}, nil }
func (m *mockDrive) DeleteOfflineTask(context.Context, string, bool) error { return nil }
func (m *mockDrive) MoveFiles(context.Context, []string, string) error     { return nil }
func (m *mockDrive) RenameFile(context.Context, string, string) error      { return nil }
func (m *mockDrive) BatchRename(context.Context, map[string]string) error  { return nil }
func (m *mockDrive) DeleteFiles(_ context.Context, ids []string, _ string) error {
	m.deletedIDs = append(m.deletedIDs, ids...)
	return nil
}
func (m *mockDrive) UploadFile(_ context.Context, dirID, fileName string, data []byte) error {
	m.uploadedDir = dirID
	m.uploadedName = fileName
	m.uploadedBytes = append([]byte(nil), data...)
	return nil
}
func (m *mockDrive) GetDownloadURL(_ context.Context, pc, ua string) (*drive.DownloadResult, error) {
	m.downCalls.Add(1)
	m.lastUA.Store(ua)
	if v := m.downErr.Load(); v != nil {
		if msg, ok := v.(string); ok && msg != "" {
			return nil, errors.New(msg)
		}
	}
	return &drive.DownloadResult{
		URL:            "https://cdn.115.test/video/" + pc + "?t=4102444800",
		FileName:       "JUR-952.mp4",
		FileSize:       5000000000,
		PickCode:       pc,
		Headers:        http.Header{"User-Agent": {ua}},
		RequiresCookie: m.cookieReq,
	}, nil
}

func TestServer_Play302CacheAndMCPCompat(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "media.db")
	store, err := media.OpenStore(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	md := &mockDrive{}
	resolver := media.NewResolver(store, md)
	cfg := config.Config{
		Host:            "127.0.0.1",
		Port:            11513,
		DBPath:          dbPath,
		Root:            "nsfw/dbemby",
		APIToken:        "secret-token",
		MinSizeMB:       1024,
		SuspendAfterSec: 15,
		SuspendPollSec:  20,
	}
	q := push.NewQueue(md, store, resolver, cfg.Root, cfg.MinSizeMB, 15*time.Second, 20*time.Second)
	srv := server.New(cfg, md, store, resolver, q)
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Upsert & Sync require Bearer token; authenticated upsert succeeds
	upsertBody := `{"code":"JUR-952","prewarm":false,"items":[{"pickCode":"pc952","fileId":"f952","fileName":"JUR-952.mp4","webdavPath":"/nsfw/dbemby/J/JUR-952/JUR-952.mp4","fileSize":5000000000}]}`
	rUnauthUpsert, err := http.Post(ts.URL+"/api/upsert", "application/json", bytes.NewBufferString(upsertBody))
	if err != nil || rUnauthUpsert.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauth /api/upsert, got err=%v status=%v", err, rUnauthUpsert)
	}
	rUnauthUpsert.Body.Close()

	rUnauthSync, err := http.Post(ts.URL+"/api/sync", "application/json", bytes.NewBufferString(`{}`))
	if err != nil || rUnauthSync.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauth /api/sync, got err=%v status=%v", err, rUnauthSync)
	}
	rUnauthSync.Body.Close()

	upsertReq, _ := http.NewRequest("POST", ts.URL+"/api/upsert", bytes.NewBufferString(upsertBody))
	upsertReq.Header.Set("Content-Type", "application/json")
	upsertReq.Header.Set("Authorization", "Bearer secret-token")
	resp, err := http.DefaultClient.Do(upsertReq)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("upsert failed: err=%v status=%v", err, resp)
	}
	resp.Body.Close()

	// 2. Lookup by canonical key (JUR-0952 -> JUR-952)
	resp, err = http.Get(ts.URL + "/api/lookup?code=JUR-0952")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("lookup failed: %v", err)
	}
	var lookupOut map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&lookupOut)
	resp.Body.Close()
	if lookupOut["found"] != true || lookupOut["code"] != "JUR-952" {
		t.Fatalf("unexpected lookup response: %+v", lookupOut)
	}

	// 3. Direct PickCode 302 redirect (MISS then HIT with 0 extra 115 calls!)
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req1, _ := http.NewRequest("GET", ts.URL+"/p/pc952/JUR-952.mp4", nil)
	req1.Header.Set("User-Agent", "PotPlayer/26.10.21")
	r1, err := noRedir.Do(req1)
	if err != nil || r1.StatusCode != http.StatusFound || r1.Header.Get("X-302-Cache") != "MISS" {
		t.Fatalf("first 302 failed: err=%v status=%v cache=%v", err, r1.StatusCode, r1.Header.Get("X-302-Cache"))
	}
	r1.Body.Close()

	req2, _ := http.NewRequest("GET", ts.URL+"/p/pc952/JUR-952.mp4", nil)
	req2.Header.Set("User-Agent", "PotPlayer/26.10.21")
	r2, err := noRedir.Do(req2)
	if err != nil || r2.StatusCode != http.StatusFound || r2.Header.Get("X-302-Cache") != "HIT" {
		t.Fatalf("second 302 should HIT cache: status=%v cache=%v", r2.StatusCode, r2.Header.Get("X-302-Cache"))
	}
	r2.Body.Close()
	if md.downCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 upstream GetDownloadURL call, got %d", md.downCalls.Load())
	}

	// 4. MCP compat endpoint requires Bearer token and executes initialize + create_folder_path
	mcpReqUnauth, _ := http.NewRequest("POST", ts.URL+"/mcp-server", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	ru, _ := http.DefaultClient.Do(mcpReqUnauth)
	if ru.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", ru.StatusCode)
	}
	ru.Body.Close()

	mcpInit, _ := http.NewRequest("POST", ts.URL+"/mcp-server", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	mcpInit.Header.Set("Authorization", "Bearer secret-token")
	ri, err := http.DefaultClient.Do(mcpInit)
	if err != nil || ri.StatusCode != 200 || ri.Header.Get("Mcp-Session-Id") == "" {
		t.Fatalf("MCP initialize failed: err=%v status=%v sid=%q", err, ri.StatusCode, ri.Header.Get("Mcp-Session-Id"))
	}
	ri.Body.Close()

	mcpTool, _ := http.NewRequest("POST", ts.URL+"/mcp-server", bytes.NewBufferString(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"create_folder_path","arguments":{"pid":"0","path":"nsfw/dbemby/J/JUR-952"}}}`))
	mcpTool.Header.Set("Authorization", "Bearer secret-token")
	rt, err := http.DefaultClient.Do(mcpTool)
	if err != nil || rt.StatusCode != 200 {
		t.Fatalf("MCP tools/call failed: %v", err)
	}
	var toolResp map[string]any
	_ = json.NewDecoder(rt.Body).Decode(&toolResp)
	rt.Body.Close()
	if toolResp["result"] == nil {
		t.Fatalf("unexpected MCP tool response: %+v", toolResp)
	}

	// 5. Empty User-Agent is preserved verbatim for Windows PotPlayer secondary requests
	reqEmptyUA, _ := http.NewRequest("GET", ts.URL+"/p/pc952/JUR-952.mp4", nil)
	reqEmptyUA.Header.Set("User-Agent", "")
	rEmpty, err := noRedir.Do(reqEmptyUA)
	if err != nil || rEmpty.StatusCode != http.StatusFound {
		t.Fatalf("empty UA 302 failed: err=%v status=%v", err, rEmpty.StatusCode)
	}
	rEmpty.Body.Close()
	if got, _ := md.lastUA.Load().(string); got != "" {
		t.Fatalf("expected empty UA to be passed verbatim to DriveClient, got %q", got)
	}

	// 6. Invalid pickcode format rejected with 404
	rBad, err := noRedir.Get(ts.URL + "/p/bad!pickcode")
	if err != nil || rBad.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for invalid pickcode, got err=%v status=%v", err, rBad.StatusCode)
	}
	rBad.Body.Close()

	// 7. MCP list_files returns empty JSON array [] (never null)
	mcpList, _ := http.NewRequest("POST", ts.URL+"/mcp-server", bytes.NewBufferString(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_files","arguments":{"cid":"0"}}}`))
	mcpList.Header.Set("Authorization", "Bearer secret-token")
	rl, err := http.DefaultClient.Do(mcpList)
	if err != nil || rl.StatusCode != 200 {
		t.Fatalf("MCP list_files failed: err=%v status=%v", err, rl.StatusCode)
	}
	var listResp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	_ = json.NewDecoder(rl.Body).Decode(&listResp)
	rl.Body.Close()
	if len(listResp.Result.Content) == 0 || !bytes.Contains([]byte(listResp.Result.Content[0].Text), []byte(`"files":[]`)) {
		t.Fatalf("expected files:[] JSON array, got %+v", listResp)
	}

	// 8. Negative offset / zero limit on MCP list_files must NOT panic
	mcpBadPage, _ := http.NewRequest("POST", ts.URL+"/mcp-server", bytes.NewBufferString(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"list_files","arguments":{"cid":"0","offset":-10,"limit":0}}}`))
	mcpBadPage.Header.Set("Authorization", "Bearer secret-token")
	rbp, err := http.DefaultClient.Do(mcpBadPage)
	if err != nil || rbp.StatusCode != 200 {
		t.Fatalf("negative offset list_files failed: err=%v status=%v", err, rbp.StatusCode)
	}
	rbp.Body.Close()

	// 9. Upsert with empty fileName & webdavPath returns 400 (must NOT panic!)
	badUpsertReq, _ := http.NewRequest("POST", ts.URL+"/api/upsert", bytes.NewBufferString(`{"code":"JUR-952","items":[{"pickCode":"pc_empty","fileName":"","webdavPath":"/"}]}`))
	badUpsertReq.Header.Set("Content-Type", "application/json")
	badUpsertReq.Header.Set("Authorization", "Bearer secret-token")
	rBadUpsert, err := http.DefaultClient.Do(badUpsertReq)
	if err != nil || rBadUpsert.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid upsert item, got err=%v status=%v", err, rBadUpsert.StatusCode)
	}
	rBadUpsert.Body.Close()

	// 10. ?refresh=1 forces cache invalidation and fetches fresh upstream 302
	callsBefore := md.downCalls.Load()
	reqRef, _ := http.NewRequest("GET", ts.URL+"/p/pc952/JUR-952.mp4?refresh=1", nil)
	reqRef.Header.Set("User-Agent", "PotPlayer/26.10.21")
	rRef, err := noRedir.Do(reqRef)
	if err != nil || rRef.StatusCode != http.StatusFound || rRef.Header.Get("X-302-Cache") != "MISS" || md.downCalls.Load() != callsBefore+1 {
		t.Fatalf("?refresh=1 did not bypass cache: err=%v status=%v cache=%v", err, rRef.StatusCode, rRef.Header.Get("X-302-Cache"))
	}
	rRef.Body.Close()

	// 11. POST /api/push/prepare + zero-latency long-poll GET /api/jobs?wait=1&since=<rev>
	prepReq, _ := http.NewRequest("POST", ts.URL+"/api/push/prepare", bytes.NewBufferString(`{"code":"JUR-777","root":"nsfw/dbemby"}`))
	prepReq.Header.Set("Authorization", "Bearer secret-token")
	rPrep, err := http.DefaultClient.Do(prepReq)
	if err != nil || rPrep.StatusCode != 200 {
		t.Fatalf("push/prepare failed: err=%v status=%v", err, rPrep)
	}
	var prepOut map[string]any
	_ = json.NewDecoder(rPrep.Body).Decode(&prepOut)
	rPrep.Body.Close()
	if prepOut["ok"] != true || prepOut["targetCid"] != "dir99" {
		t.Fatalf("unexpected push/prepare response: %+v", prepOut)
	}

	// Fetch current rev, then start long-poll waiting for next change
	jobsReq, _ := http.NewRequest("GET", ts.URL+"/api/jobs", nil)
	jobsReq.Header.Set("Authorization", "Bearer secret-token")
	rj, err := http.DefaultClient.Do(jobsReq)
	if err != nil || rj.StatusCode != 200 {
		t.Fatalf("jobs list failed: %v", err)
	}
	var jobsOut struct {
		OK  bool   `json:"ok"`
		Rev uint64 `json:"rev"`
	}
	_ = json.NewDecoder(rj.Body).Decode(&jobsOut)
	rj.Body.Close()
	if !jobsOut.OK || jobsOut.Rev == 0 {
		t.Fatalf("expected valid rev, got %+v", jobsOut)
	}

	waitDone := make(chan time.Duration, 1)
	go func(since uint64) {
		t0 := time.Now()
		wReq, _ := http.NewRequest("GET", ts.URL+"/api/jobs?wait=1&timeout=5&since="+jsonNumber(since), nil)
		wReq.Header.Set("Authorization", "Bearer secret-token")
		rw, wErr := http.DefaultClient.Do(wReq)
		if wErr == nil {
			rw.Body.Close()
		}
		waitDone <- time.Since(t0)
	}(jobsOut.Rev)

	time.Sleep(40 * time.Millisecond)
	enqReq, _ := http.NewRequest("POST", ts.URL+"/api/push", bytes.NewBufferString(`{"code":"JUR-777","magnet":"magnet:?xt=urn:btih:1234567890abcdef1234567890abcdef12345678","autoPlay":true}`))
	enqReq.Header.Set("Authorization", "Bearer secret-token")
	re, err := http.DefaultClient.Do(enqReq)
	if err != nil || re.StatusCode != 200 {
		t.Fatalf("push enqueue failed: err=%v status=%v", err, re)
	}
	re.Body.Close()

	select {
	case dur := <-waitDone:
		if dur > 1500*time.Millisecond {
			t.Fatalf("long-poll should wake immediately on enqueue, took %v", dur)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("long-poll timed out without waking on enqueue")
	}

	// 12. Runtime Settings GET/PUT hot-updates /health & masks proxy/openai keys (including independent VR player, multi-window, translation, magnetAutoSearch, root traversal protection, and minSizeMb=0!)
	putSetReq, _ := http.NewRequest("PUT", ts.URL+"/api/settings", bytes.NewBufferString(`{"root":"../evil/path","minSizeMb":0,"trailerProxyUrl":"https://proxy.test","trailerProxyToken":"super-secret","trailerProxyVideo":true,"adminPlayerScheme":"mpv-handler","adminVrPlayerScheme":"potplayer","playerMultiWindow":false,"magnetAutoSearch":true,"translateMode":"auto","translateProvider":"openai","translateTargetLang":"zh-TW","openaiBaseUrl":"https://api.example.test/v1","openaiApiKey":"sk-secret-xyz","openaiModel":"gpt-4o-mini"}`))
	putSetReq.Header.Set("Content-Type", "application/json")
	putSetReq.Header.Set("Authorization", "Bearer secret-token")
	rSet, err := http.DefaultClient.Do(putSetReq)
	if err != nil || rSet.StatusCode != 200 {
		t.Fatalf("PUT /api/settings failed: err=%v status=%v", err, rSet)
	}
	var setOut map[string]any
	_ = json.NewDecoder(rSet.Body).Decode(&setOut)
	rSet.Body.Close()
	setMap, _ := setOut["settings"].(map[string]any)
	// "../evil/path" must be rejected and safely fall back to default "nsfw/dbemby"; minSizeMb=0 must be preserved; secrets must be masked!
	if setMap["root"] != "nsfw/dbemby" || setMap["minSizeMb"] != float64(0) || setMap["adminVrPlayerScheme"] != "potplayer" || setMap["playerMultiWindow"] != false || setMap["magnetAutoSearch"] != true || setMap["translateMode"] != "auto" || setMap["translateProvider"] != "openai" || setMap["translateTargetLang"] != "zh-TW" || setMap["trailerProxyTokenSet"] != true || setMap["trailerProxyToken"] != nil || setMap["openaiApiKeySet"] != true || setMap["openaiApiKey"] != nil {
		t.Fatalf("unexpected settings response: %+v", setOut)
	}

	rHealth, err := http.Get(ts.URL + "/health")
	if err != nil || rHealth.StatusCode != 200 {
		t.Fatalf("/health failed: %v", err)
	}
	var healthOut map[string]any
	_ = json.NewDecoder(rHealth.Body).Decode(&healthOut)
	rHealth.Body.Close()
	if healthOut["root"] != "nsfw/dbemby" || healthOut["minSizeMb"] != float64(0) || healthOut["adminVrPlayerScheme"] != "potplayer" || healthOut["playerMultiWindow"] != false || healthOut["magnetAutoSearch"] != true || healthOut["translateMode"] != "auto" || healthOut["translateProvider"] != "openai" || healthOut["userscriptVersion"] != server.Version {
		t.Fatalf("expected updated settings & userscriptVersion=%s in /health, got %+v", server.Version, healthOut)
	}

	// 13. Userscript hosting returns current version with JS content-type + ETag + pre-compressed gzip
	rUS, err := http.Get(ts.URL + "/javdb-helper.user.js")
	if err != nil || rUS.StatusCode != 200 || !strings.Contains(rUS.Header.Get("Content-Type"), "javascript") || rUS.Header.Get("X-Userscript-Version") != server.Version {
		t.Fatalf("unexpected userscript response: err=%v status=%v ct=%q ver=%q", err, rUS.StatusCode, rUS.Header.Get("Content-Type"), rUS.Header.Get("X-Userscript-Version"))
	}
	usETag := rUS.Header.Get("ETag")
	rUS.Body.Close()
	if usETag == "" {
		t.Fatal("expected non-empty ETag on /javdb-helper.user.js")
	}

	// 14. Trailer video proxy blocks disallowed non-DMM hosts (SSRF protection)
	rSSRF, err := http.Get(ts.URL + "/api/trailer/video?url=https://127.0.0.1/secret")
	if err != nil || rSSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-DMM video proxy URL, got err=%v status=%v", err, rSSRF.StatusCode)
	}
	rSSRF.Body.Close()

	// 15. Server-side pagination + VR/2D/multipart filtering on GET /api/items
	batchUpsert := `{"code":"DSVR-1650","prewarm":false,"items":[
		{"pickCode":"pc_vr1","fileId":"fv1","fileName":"DSVR-1650-cd1.mp4","webdavPath":"/nsfw/dbemby/D/DSVR-1650/DSVR-1650-cd1.mp4","fileSize":4000000000,"partIndex":1,"isVr":true},
		{"pickCode":"pc_vr2","fileId":"fv2","fileName":"DSVR-1650-cd2.mp4","webdavPath":"/nsfw/dbemby/D/DSVR-1650/DSVR-1650-cd2.mp4","fileSize":4100000000,"partIndex":2,"isVr":true}
	]}`
	bReq, _ := http.NewRequest("POST", ts.URL+"/api/upsert", bytes.NewBufferString(batchUpsert))
	bReq.Header.Set("Content-Type", "application/json")
	bReq.Header.Set("Authorization", "Bearer secret-token")
	rb, err := http.DefaultClient.Do(bReq)
	if err != nil || rb.StatusCode != 200 {
		t.Fatalf("VR batch upsert failed: err=%v status=%v", err, rb)
	}
	rb.Body.Close()

	rPageReq, _ := http.NewRequest("GET", ts.URL+"/api/items?page=1&pageSize=2", nil)
	rPageReq.Header.Set("Authorization", "Bearer secret-token")
	rPage, err := http.DefaultClient.Do(rPageReq)
	if err != nil || rPage.StatusCode != 200 {
		t.Fatalf("GET /api/items page 1 failed: err=%v status=%v", err, rPage)
	}
	var pageOut struct {
		OK         bool             `json:"ok"`
		Total      int              `json:"total"`
		Filtered   int              `json:"filtered"`
		Page       int              `json:"page"`
		PageSize   int              `json:"pageSize"`
		TotalPages int              `json:"totalPages"`
		Items      []map[string]any `json:"items"`
	}
	_ = json.NewDecoder(rPage.Body).Decode(&pageOut)
	rPage.Body.Close()
	if !pageOut.OK || pageOut.Total != 3 || pageOut.Filtered != 3 || pageOut.TotalPages != 2 || len(pageOut.Items) != 2 {
		t.Fatalf("unexpected page 1 result: %+v", pageOut)
	}

	rVRReq, _ := http.NewRequest("GET", ts.URL+"/api/items?filter=vr", nil)
	rVRReq.Header.Set("Authorization", "Bearer secret-token")
	rVR, err := http.DefaultClient.Do(rVRReq)
	if err != nil || rVR.StatusCode != 200 {
		t.Fatalf("GET /api/items?filter=vr failed: err=%v status=%v", err, rVR)
	}
	var vrOut struct {
		Filtered int              `json:"filtered"`
		Items    []map[string]any `json:"items"`
	}
	_ = json.NewDecoder(rVR.Body).Decode(&vrOut)
	rVR.Body.Close()
	if vrOut.Filtered != 2 || len(vrOut.Items) != 2 {
		t.Fatalf("expected 2 VR items, got %+v", vrOut)
	}

	rMPReq, _ := http.NewRequest("GET", ts.URL+"/api/items?filter=multipart", nil)
	rMPReq.Header.Set("Authorization", "Bearer secret-token")
	rMP, err := http.DefaultClient.Do(rMPReq)
	if err != nil || rMP.StatusCode != 200 {
		t.Fatalf("GET /api/items?filter=multipart failed: err=%v status=%v", err, rMP)
	}
	var mpOut struct {
		Filtered int `json:"filtered"`
	}
	_ = json.NewDecoder(rMP.Body).Decode(&mpOut)
	rMP.Body.Close()
	if mpOut.Filtered != 2 {
		t.Fatalf("expected 2 multipart items (DSVR-1650 cd1+cd2), got %+v", mpOut)
	}

	// 16. Client error reporting (/api/jobs/report-error) & WebUI magnet repair retry (/api/jobs/{id}/retry)
	repReq, _ := http.NewRequest("POST", ts.URL+"/api/jobs/report-error", bytes.NewBufferString(`{"code":"MIDA-139","errorMessage":"未检测到可用的磁力或 ED2K 链接","note":"油猴脚本自动上报"}`))
	repReq.Header.Set("Content-Type", "application/json")
	repReq.Header.Set("Authorization", "Bearer secret-token")
	rRep, err := http.DefaultClient.Do(repReq)
	if err != nil || rRep.StatusCode != 200 {
		t.Fatalf("report-error failed: err=%v status=%v", err, rRep)
	}
	var repOut struct {
		OK  bool `json:"ok"`
		Job struct {
			ID           string `json:"id"`
			Status       string `json:"status"`
			ErrorMessage string `json:"errorMessage"`
		} `json:"job"`
	}
	_ = json.NewDecoder(rRep.Body).Decode(&repOut)
	rRep.Body.Close()
	if !repOut.OK || repOut.Job.ID == "" || repOut.Job.Status != "error" {
		t.Fatalf("unexpected report-error job: %+v", repOut)
	}

	retryReq, _ := http.NewRequest("POST", ts.URL+"/api/jobs/"+repOut.Job.ID+"/retry", bytes.NewBufferString(`{"magnet":"magnet:?xt=urn:btih:abcdef1234567890abcdef1234567890abcdef12"}`))
	retryReq.Header.Set("Content-Type", "application/json")
	retryReq.Header.Set("Authorization", "Bearer secret-token")
	rRetry, err := http.DefaultClient.Do(retryReq)
	if err != nil || rRetry.StatusCode != 200 {
		t.Fatalf("retry with override magnet failed: err=%v status=%v", err, rRetry)
	}
	var retryOut struct {
		OK  bool `json:"ok"`
		Job struct {
			ID     string `json:"id"`
			Magnet string `json:"magnet"`
		} `json:"job"`
	}
	_ = json.NewDecoder(rRetry.Body).Decode(&retryOut)
	rRetry.Body.Close()
	if !retryOut.OK || !strings.HasPrefix(retryOut.Job.Magnet, "magnet:?xt=urn:btih:abcdef") {
		t.Fatalf("expected override magnet to be saved on retry, got %+v", retryOut)
	}

	// 17. /admin renders the 5-section modern console HTML
	rAdmin, err := http.Get(ts.URL + "/admin")
	if err != nil || rAdmin.StatusCode != 200 {
		t.Fatalf("GET /admin failed: %v", err)
	}
	var adminBuf bytes.Buffer
	_, _ = adminBuf.ReadFrom(rAdmin.Body)
	rAdmin.Body.Close()
	adminHTML := adminBuf.String()
	for _, needle := range []string{"sec-overview", "sec-gallery", "sec-playlog", "sec-queue", "sec-library", "sec-trailers", "sec-settings", "tokenCard", "newServerTokenInput", "applyServerTokenBtn", "genServerTokenBtn", "headerTokenWarnBtn", "cfgAdminVrPlayer", "cfgMultiWindow", "cfgMagnetAutoSearch", "cfgTranslateMode", "cfgTranslateProvider", "cfgOpenAIBase", "testTransBtn", "pageSizeSelect", "actorAddInput", "favActorsList", "blkActorsList", "galGrid", "trailerModal", "galNsfwBtn", "galYearFacets", "galGroupFacets", "dmmBindModal", "plClearAllBtn", "plCronExpr"} {
		if !strings.Contains(adminHTML, needle) {
			t.Fatalf("/admin HTML missing expected section/control %q", needle)
		}
	}

	// 17e. Custom Groups & Year filtering + Integrated Playlog report/pagination/cron/clear
	grpCreateReq, _ := http.NewRequest("POST", ts.URL+"/api/library/groups", bytes.NewBufferString(`{"name":"最爱精选"}`))
	grpCreateReq.Header.Set("Content-Type", "application/json")
	grpCreateReq.Header.Set("Authorization", "Bearer secret-token")
	rGrp, err := http.DefaultClient.Do(grpCreateReq)
	if err != nil || rGrp.StatusCode != 200 {
		t.Fatalf("POST /api/library/groups failed: err=%v status=%v", err, rGrp)
	}
	var grpOut struct {
		OK    bool             `json:"ok"`
		Group media.MediaGroup `json:"group"`
	}
	_ = json.NewDecoder(rGrp.Body).Decode(&grpOut)
	rGrp.Body.Close()

	grpSetReq, _ := http.NewRequest("PUT", ts.URL+"/api/library/groups/item", bytes.NewBufferString(`{"code":"JUR-952","groupIds":[1]}`))
	grpSetReq.Header.Set("Content-Type", "application/json")
	grpSetReq.Header.Set("Authorization", "Bearer secret-token")
	rGrpSet, err := http.DefaultClient.Do(grpSetReq)
	if err != nil || rGrpSet.StatusCode != 200 {
		t.Fatalf("PUT /api/library/groups/item failed: err=%v status=%v", err, rGrpSet)
	}
	rGrpSet.Body.Close()

	// Playlog LAN report (no auth needed) + auth-protected paged history + cron retention + clear-all
	rPlRep, err := http.Post(ts.URL+"/api/playlog/report", "application/json", bytes.NewBufferString(`{"eventId":"pl1","sessionId":"ps1","seq":1,"event":"close","code":"JUR-952","positionSec":1200,"durationSec":5000,"watchedSec":60,"seekCount":2}`))
	if err != nil || rPlRep.StatusCode != 200 {
		t.Fatalf("POST /api/playlog/report failed: err=%v status=%v", err, rPlRep)
	}
	rPlRep.Body.Close()

	plHistReq, _ := http.NewRequest("GET", ts.URL+"/api/playlog/history?page=1&pageSize=20", nil)
	plHistReq.Header.Set("Authorization", "Bearer secret-token")
	rPlHist, err := http.DefaultClient.Do(plHistReq)
	if err != nil || rPlHist.StatusCode != 200 {
		t.Fatalf("GET /api/playlog/history failed: err=%v status=%v", err, rPlHist)
	}
	var plHistOut struct {
		OK    bool `json:"ok"`
		Total int  `json:"total"`
	}
	_ = json.NewDecoder(rPlHist.Body).Decode(&plHistOut)
	rPlHist.Body.Close()
	if !plHistOut.OK || plHistOut.Total != 1 {
		t.Fatalf("expected 1 playlog history entry, got %+v", plHistOut)
	}

	plRetReq, _ := http.NewRequest("PUT", ts.URL+"/api/playlog/retention", bytes.NewBufferString(`{"enabled":true,"mode":"weekly","keepDays":14}`))
	plRetReq.Header.Set("Content-Type", "application/json")
	plRetReq.Header.Set("Authorization", "Bearer secret-token")
	rPlRet, err := http.DefaultClient.Do(plRetReq)
	if err != nil || rPlRet.StatusCode != 200 {
		t.Fatalf("PUT /api/playlog/retention failed: err=%v status=%v", err, rPlRet)
	}
	rPlRet.Body.Close()

	plClrReq, _ := http.NewRequest("DELETE", ts.URL+"/api/playlog/history", nil)
	plClrReq.Header.Set("Authorization", "Bearer secret-token")
	rPlClr, err := http.DefaultClient.Do(plClrReq)
	if err != nil || rPlClr.StatusCode != 200 {
		t.Fatalf("DELETE /api/playlog/history failed: err=%v status=%v", err, rPlClr)
	}
	rPlClr.Body.Close()

	// 17d. Media Library Card Gallery + JavDB metadata merge + actor/tag search filtering
	mergeReq, _ := http.NewRequest("POST", ts.URL+"/api/library/metadata/merge", bytes.NewBufferString(`{"code":"JUR-952","javdbId":"xyz1","title":"測試標題","coverUrl":"https://pics.dmm.co.jp/digital/video/jur00952/jur00952pl.jpg","releaseDate":"2026-08-12","actors":["松本いちか"],"tags":["單體作品","癡女"]}`))
	mergeReq.Header.Set("Content-Type", "application/json")
	mergeReq.Header.Set("Authorization", "Bearer secret-token")
	rMerge, err := http.DefaultClient.Do(mergeReq)
	if err != nil || rMerge.StatusCode != 200 {
		t.Fatalf("POST /api/library/metadata/merge failed: err=%v status=%v", err, rMerge)
	}
	rMerge.Body.Close()

	cardsReq, _ := http.NewRequest("GET", ts.URL+"/api/library/cards?actor=%E6%9D%BE%E6%9C%AC%E3%81%84%E3%81%A1%E3%81%8B&tag=%E7%97%B4%E5%A5%B3", nil)
	cardsReq.Header.Set("Authorization", "Bearer secret-token")
	rCards, err := http.DefaultClient.Do(cardsReq)
	if err != nil || rCards.StatusCode != 200 {
		t.Fatalf("GET /api/library/cards failed: err=%v status=%v", err, rCards)
	}
	var cardsOut struct {
		OK       bool `json:"ok"`
		Filtered int  `json:"filtered"`
		Items    []struct {
			Code string `json:"code"`
		} `json:"items"`
	}
	_ = json.NewDecoder(rCards.Body).Decode(&cardsOut)
	rCards.Body.Close()
	if !cardsOut.OK || cardsOut.Filtered != 1 || len(cardsOut.Items) != 1 || cardsOut.Items[0].Code != "JUR-952" {
		t.Fatalf("expected 1 filtered card JUR-952, got %+v", cardsOut)
	}

	// 17a. Cross-device Favorite/Blocked Actors CRUD & auth protection
	rActUnauth, err := http.Post(ts.URL+"/api/actors", "application/json", bytes.NewBufferString(`{"name":"松本いちか","kind":"favorite"}`))
	if err != nil || rActUnauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauth POST /api/actors, got err=%v status=%v", err, rActUnauth)
	}
	rActUnauth.Body.Close()

	addFavReq, _ := http.NewRequest("POST", ts.URL+"/api/actors", bytes.NewBufferString(`{"name":"松本いちか","kind":"favorite","javdbId":"abc1"}`))
	addFavReq.Header.Set("Content-Type", "application/json")
	addFavReq.Header.Set("Authorization", "Bearer secret-token")
	rFav, err := http.DefaultClient.Do(addFavReq)
	if err != nil || rFav.StatusCode != 200 {
		t.Fatalf("POST /api/actors favorite failed: err=%v status=%v", err, rFav)
	}
	rFav.Body.Close()

	addBlkReq, _ := http.NewRequest("POST", ts.URL+"/api/actors", bytes.NewBufferString(`{"name":"屏蔽测试","kind":"blocked"}`))
	addBlkReq.Header.Set("Content-Type", "application/json")
	addBlkReq.Header.Set("Authorization", "Bearer secret-token")
	rBlk, err := http.DefaultClient.Do(addBlkReq)
	if err != nil || rBlk.StatusCode != 200 {
		t.Fatalf("POST /api/actors blocked failed: err=%v status=%v", err, rBlk)
	}
	rBlk.Body.Close()

	rActList, err := http.Get(ts.URL + "/api/actors")
	if err != nil || rActList.StatusCode != 200 {
		t.Fatalf("GET /api/actors failed: err=%v status=%v", err, rActList)
	}
	var actListOut struct {
		OK        bool                `json:"ok"`
		Favorites []media.ActorRecord `json:"favorites"`
		Blocked   []media.ActorRecord `json:"blocked"`
	}
	_ = json.NewDecoder(rActList.Body).Decode(&actListOut)
	rActList.Body.Close()
	if !actListOut.OK || len(actListOut.Favorites) != 1 || len(actListOut.Blocked) != 1 {
		t.Fatalf("unexpected /api/actors list: %+v", actListOut)
	}

	delActReq, _ := http.NewRequest("DELETE", ts.URL+"/api/actors/%E5%B1%8F%E8%94%BD%E6%B5%8B%E8%AF%95", nil)
	delActReq.Header.Set("Authorization", "Bearer secret-token")
	rDelAct, err := http.DefaultClient.Do(delActReq)
	if err != nil || rDelAct.StatusCode != 200 {
		t.Fatalf("DELETE /api/actors failed: err=%v status=%v", err, rDelAct)
	}
	rDelAct.Body.Close()
	if len(store.ListActors()) != 1 {
		t.Fatalf("expected 1 actor remaining after delete, got %d", len(store.ListActors()))
	}

	// 17c. Subtitle endpoint validation & SSRF protection
	rSubBad, err := http.Get(ts.URL + "/api/subtitles")
	if err != nil || rSubBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing code on /api/subtitles, got err=%v status=%v", err, rSubBad)
	}
	rSubBad.Body.Close()

	rSubSSRF, err := http.Get(ts.URL + "/api/subtitles/preview?url=http://127.0.0.1:11513/health")
	if err != nil || rSubSSRF.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for SSRF URL on /api/subtitles/preview, got err=%v status=%v", err, rSubSSRF)
	}
	rSubSSRF.Body.Close()

	rSubUploadUnauth, err := http.Post(ts.URL+"/api/subtitles/upload", "application/json", bytes.NewBufferString(`{"code":"JUR-952","url":"https://www.subtitlecat.com/subs/1/a.srt"}`))
	if err != nil || rSubUploadUnauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauth /api/subtitles/upload, got err=%v status=%v", err, rSubUploadUnauth)
	}
	rSubUploadUnauth.Body.Close()

	// 17b. /api/magnets & /api/translate validation
	rMagBad, err := http.Get(ts.URL + "/api/magnets")
	if err != nil || rMagBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing code on /api/magnets, got err=%v status=%v", err, rMagBad)
	}
	rMagBad.Body.Close()

	rClrReq, _ := http.NewRequest("POST", ts.URL+"/api/translate/cache/clear", bytes.NewBufferString(`{}`))
	rClrReq.Header.Set("Authorization", "Bearer secret-token")
	rClr, err := http.DefaultClient.Do(rClrReq)
	if err != nil || rClr.StatusCode != 200 {
		t.Fatalf("POST /api/translate/cache/clear failed: err=%v status=%v", err, rClr)
	}
	rClr.Body.Close()

	// Single-word glossary lookup returns instant accurate Chinese meaning
	rGloss, err := http.Post(ts.URL+"/api/translate", "application/json", bytes.NewBufferString(`{"text":"極上"}`))
	if err != nil || rGloss.StatusCode != 200 {
		t.Fatalf("POST /api/translate glossary lookup failed: err=%v status=%v", err, rGloss)
	}
	var glossOut map[string]any
	_ = json.NewDecoder(rGloss.Body).Decode(&glossOut)
	rGloss.Body.Close()
	if glossOut["provider"] != "glossary" || !strings.Contains(glossOut["translated"].(string), "最好") {
		t.Fatalf("expected instant glossary match for 極上, got %+v", glossOut)
	}

	// 18. Dead pickcode auto-pruning: transient timeout & 990001 auth expiry MUST keep item (502); explicit 70005 deletes from SQLite (404)!
	md.downErr.Store("context deadline exceeded (timeout)")
	reqTimeout, _ := http.NewRequest("GET", ts.URL+"/p/pc952/JUR-952.mp4?refresh=1", nil)
	rTO, err := noRedir.Do(reqTimeout)
	if err != nil || rTO.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on transient timeout, got err=%v status=%v", err, rTO.StatusCode)
	}
	rTO.Body.Close()
	if _, stillThere := store.GetByPickCode("pc952"); !stillThere {
		t.Fatal("transient timeout must NEVER prune pickcode from SQLite")
	}

	md.downErr.Store("[990001] user not login")
	reqAuthExp, _ := http.NewRequest("GET", ts.URL+"/p/pc952/JUR-952.mp4?refresh=1", nil)
	rAuthExp, err := noRedir.Do(reqAuthExp)
	if err != nil || rAuthExp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on 990001 expired session, got err=%v status=%v", err, rAuthExp.StatusCode)
	}
	rAuthExp.Body.Close()
	if _, stillThere := store.GetByPickCode("pc952"); !stillThere {
		t.Fatal("115 errno 990001 (user not login) must NEVER prune pickcode from SQLite")
	}

	md.downErr.Store("115 error 70005: 文件不存在")
	reqDead, _ := http.NewRequest("GET", ts.URL+"/p/pc952/JUR-952.mp4?refresh=1", nil)
	rDead, err := noRedir.Do(reqDead)
	if err != nil || rDead.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when 115 reports 70005 deleted file, got err=%v status=%v", err, rDead.StatusCode)
	}
	rDead.Body.Close()
	if _, stillThere := store.GetByPickCode("pc952"); stillThere {
		t.Fatal("expected deleted pickcode pc952 to be auto-pruned from SQLite")
	}

	// 19. Security & P0/P1 regression checks (v1.6.0)
	// 19a. Untrusted external Origin on mutating POST must be rejected with 403; trusted javdb.com allowed.
	evilReq, _ := http.NewRequest("POST", ts.URL+"/api/playlog/report", bytes.NewBufferString(`{"eventId":"evil1","sessionId":"es1","seq":1,"event":"open","code":"JUR-952"}`))
	evilReq.Header.Set("Content-Type", "application/json")
	evilReq.Header.Set("Origin", "https://evil.example.com")
	rEvil, err := http.DefaultClient.Do(evilReq)
	if err != nil || rEvil.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted cross-origin POST, got err=%v status=%v", err, rEvil)
	}
	rEvil.Body.Close()

	goodCorsReq, _ := http.NewRequest("OPTIONS", ts.URL+"/api/trailer/resolve", nil)
	goodCorsReq.Header.Set("Origin", "https://javdb.com")
	rGoodCors, err := http.DefaultClient.Do(goodCorsReq)
	if err != nil || rGoodCors.StatusCode != http.StatusNoContent || rGoodCors.Header.Get("Access-Control-Allow-Origin") != "https://javdb.com" {
		t.Fatalf("expected javdb.com CORS echo, got err=%v status=%v acao=%q", err, rGoodCors, rGoodCors.Header.Get("Access-Control-Allow-Origin"))
	}
	rGoodCors.Body.Close()

	// 19b. Unindexed /p/{pickcode} must reject unauthenticated callers with 404 (prevents unauth 115 oracle).
	rUnidx, err := noRedir.Get(ts.URL + "/p/unindexed_secret_pc/test.mp4")
	if err != nil || rUnidx.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unauthenticated unindexed /p/{pickcode}, got err=%v status=%v", err, rUnidx)
	}
	rUnidx.Body.Close()

	// 19c. Playlog sanitizes javascript: sourceUrl & supports ?key= delete even on lowercase keys.
	rXssPl, err := http.Post(ts.URL+"/api/playlog/report", "application/json", bytes.NewBufferString(`{"eventId":"xss1","sessionId":"xs1","seq":1,"event":"close","code":"jur-777","sourceUrl":"javascript:alert(1)","positionSec":120,"durationSec":3600,"watchedSec":30}`))
	if err != nil || rXssPl.StatusCode != 200 {
		t.Fatalf("POST /api/playlog/report failed: err=%v status=%v", err, rXssPl)
	}
	rXssPl.Body.Close()
	plHist2Req, _ := http.NewRequest("GET", ts.URL+"/api/playlog/history?page=1&pageSize=10", nil)
	plHist2Req.Header.Set("Authorization", "Bearer secret-token")
	rPlHist2, err := http.DefaultClient.Do(plHist2Req)
	if err != nil || rPlHist2.StatusCode != 200 {
		t.Fatalf("GET /api/playlog/history failed: err=%v status=%v", err, rPlHist2)
	}
	var plHist2Out struct {
		OK    bool `json:"ok"`
		Items []struct {
			WorkKey   string `json:"workKey"`
			SourceURL string `json:"sourceUrl"`
		} `json:"items"`
	}
	_ = json.NewDecoder(rPlHist2.Body).Decode(&plHist2Out)
	rPlHist2.Body.Close()
	if !plHist2Out.OK || len(plHist2Out.Items) != 1 || plHist2Out.Items[0].SourceURL != "" {
		t.Fatalf("expected javascript: sourceUrl to be stripped, got %+v", plHist2Out)
	}
	delPlKeyReq, _ := http.NewRequest("DELETE", ts.URL+"/api/playlog/history?key="+plHist2Out.Items[0].WorkKey, nil)
	delPlKeyReq.Header.Set("Authorization", "Bearer secret-token")
	rDelPlKey, err := http.DefaultClient.Do(delPlKeyReq)
	if err != nil || rDelPlKey.StatusCode != 200 {
		t.Fatalf("DELETE /api/playlog/history?key= failed: err=%v status=%v", err, rDelPlKey)
	}
	rDelPlKey.Body.Close()

	// 19d. /api/playlog/retention/run accepts keepDays payload and persists it.
	runRetReq, _ := http.NewRequest("POST", ts.URL+"/api/playlog/retention/run", bytes.NewBufferString(`{"keepDays":45}`))
	runRetReq.Header.Set("Content-Type", "application/json")
	runRetReq.Header.Set("Authorization", "Bearer secret-token")
	rRunRet, err := http.DefaultClient.Do(runRetReq)
	if err != nil || rRunRet.StatusCode != 200 {
		t.Fatalf("POST /api/playlog/retention/run failed: err=%v status=%v", err, rRunRet)
	}
	var runRetOut struct {
		OK        bool `json:"ok"`
		KeepDays  int  `json:"keepDays"`
		Retention struct {
			KeepDays int `json:"keepDays"`
		} `json:"retention"`
	}
	_ = json.NewDecoder(rRunRet.Body).Decode(&runRetOut)
	rRunRet.Body.Close()
	if !runRetOut.OK || runRetOut.KeepDays != 45 || runRetOut.Retention.KeepDays != 45 {
		t.Fatalf("expected keepDays=45 to be applied, got %+v", runRetOut)
	}

	// 19e. /api/library/metadata/refresh rejects malformed JSON with 400.
	badRefReq, _ := http.NewRequest("POST", ts.URL+"/api/library/metadata/refresh", bytes.NewBufferString(`{not-json`))
	badRefReq.Header.Set("Content-Type", "application/json")
	badRefReq.Header.Set("Authorization", "Bearer secret-token")
	rBadRef, err := http.DefaultClient.Do(badRefReq)
	if err != nil || rBadRef.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed JSON on metadata/refresh, got err=%v status=%v", err, rBadRef)
	}
	rBadRef.Body.Close()

	// 19f. /api/translate rejects unauthenticated force/openai requests with 401.
	rTransForce, err := http.Post(ts.URL+"/api/translate", "application/json", bytes.NewBufferString(`{"text":"hello","provider":"openai"}`))
	if err != nil || rTransForce.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated openai translate, got err=%v status=%v", err, rTransForce)
	}
	rTransForce.Body.Close()

	// 19g. /api/actors DELETE supports ?name= query parameter cleanly.
	delActQReq, _ := http.NewRequest("DELETE", ts.URL+"/api/actors?name=%E6%9D%BE%E6%9C%AC%E3%81%84%E3%81%A1%E3%81%8B", nil)
	delActQReq.Header.Set("Authorization", "Bearer secret-token")
	rDelActQ, err := http.DefaultClient.Do(delActQReq)
	if err != nil || rDelActQ.StatusCode != 200 {
		t.Fatalf("DELETE /api/actors?name= failed: err=%v status=%v", err, rDelActQ)
	}
	rDelActQ.Body.Close()
	if len(store.ListActors()) != 0 {
		t.Fatalf("expected 0 actors remaining after ?name= delete, got %d", len(store.ListActors()))
	}

	// 20. v1.7.0 performance & stability checks
	// 20a. Pre-compressed Gzip + ETag 304 on /admin and /javdb-helper.user.js
	rawCli := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	gzAdminReq, _ := http.NewRequest("GET", ts.URL+"/admin", nil)
	gzAdminReq.Header.Set("Accept-Encoding", "gzip")
	rGzAdmin, err := rawCli.Do(gzAdminReq)
	if err != nil || rGzAdmin.StatusCode != 200 || rGzAdmin.Header.Get("Content-Encoding") != "gzip" || rGzAdmin.Header.Get("ETag") == "" {
		t.Fatalf("expected gzip + ETag on /admin, got err=%v status=%v ce=%q etag=%q", err, rGzAdmin, rGzAdmin.Header.Get("Content-Encoding"), rGzAdmin.Header.Get("ETag"))
	}
	adminETag := rGzAdmin.Header.Get("ETag")
	rGzAdmin.Body.Close()

	req304, _ := http.NewRequest("GET", ts.URL+"/admin", nil)
	req304.Header.Set("If-None-Match", adminETag)
	r304, err := rawCli.Do(req304)
	if err != nil || r304.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304 on /admin with matching ETag, got err=%v status=%v", err, r304)
	}
	r304.Body.Close()

	reqUS304, _ := http.NewRequest("GET", ts.URL+"/javdb-helper.user.js", nil)
	reqUS304.Header.Set("If-None-Match", usETag)
	rUS304, err := rawCli.Do(reqUS304)
	if err != nil || rUS304.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304 on /javdb-helper.user.js with matching ETag, got err=%v status=%v", err, rUS304)
	}
	rUS304.Body.Close()

	// 20b. Single-transaction /api/playlog/batch ingests 100 events quickly and deduplicates on replay.
	var batchBuf bytes.Buffer
	batchBuf.WriteString(`{"events":[`)
	for i := 0; i < 100; i++ {
		if i > 0 {
			batchBuf.WriteByte(',')
		}
		batchBuf.WriteString(`{"eventId":"b_` + jsonNumber(uint64(i)) + `","sessionId":"bs1","seq":` + jsonNumber(uint64(i+1)) + `,"event":"heartbeat","code":"JUR-952","positionSec":` + jsonNumber(uint64(i*10)) + `,"durationSec":5000,"watchedSec":` + jsonNumber(uint64(i*5)) + `}`)
	}
	batchBuf.WriteString(`]}`)
	tBatch0 := time.Now()
	rBatch, err := http.Post(ts.URL+"/api/playlog/batch", "application/json", bytes.NewReader(batchBuf.Bytes()))
	if err != nil || rBatch.StatusCode != 200 {
		t.Fatalf("POST /api/playlog/batch failed: err=%v status=%v", err, rBatch)
	}
	var batchOut struct {
		OK         bool `json:"ok"`
		Applied    int  `json:"applied"`
		Duplicates int  `json:"duplicates"`
	}
	_ = json.NewDecoder(rBatch.Body).Decode(&batchOut)
	rBatch.Body.Close()
	if !batchOut.OK || batchOut.Applied != 100 || time.Since(tBatch0) > 2*time.Second {
		t.Fatalf("unexpected batch result or slow tx (%v): %+v", time.Since(tBatch0), batchOut)
	}
	// Replay identical batch -> 0 applied, 100 duplicates!
	rBatchDup, err := http.Post(ts.URL+"/api/playlog/batch", "application/json", bytes.NewReader(batchBuf.Bytes()))
	if err != nil || rBatchDup.StatusCode != 200 {
		t.Fatalf("replay batch failed: err=%v status=%v", err, rBatchDup)
	}
	var batchDupOut struct {
		Applied    int `json:"applied"`
		Duplicates int `json:"duplicates"`
	}
	_ = json.NewDecoder(rBatchDup.Body).Decode(&batchDupOut)
	rBatchDup.Body.Close()
	if batchDupOut.Applied != 0 || batchDupOut.Duplicates != 100 {
		t.Fatalf("expected 0 applied / 100 duplicates on replay, got %+v", batchDupOut)
	}

	// 20c. Active SSE stream wakes and terminates cleanly in milliseconds on srv.BeginShutdown().
	sseDone := make(chan time.Duration, 1)
	sseConnected := make(chan struct{}, 1)
	go func() {
		req, _ := http.NewRequest("GET", ts.URL+"/api/playlog/stream?token=secret-token", nil)
		resp, sErr := http.DefaultClient.Do(req)
		if sErr != nil {
			sseDone <- 0
			return
		}
		buf := make([]byte, 64)
		_, _ = resp.Body.Read(buf)
		sseConnected <- struct{}{}
		t0 := time.Now()
		for {
			_, rErr := resp.Body.Read(buf)
			if rErr != nil {
				break
			}
		}
		resp.Body.Close()
		sseDone <- time.Since(t0)
	}()
	select {
	case <-sseConnected:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE failed to connect")
	}
	srv.BeginShutdown()
	select {
	case d := <-sseDone:
		if d > 500*time.Millisecond {
			t.Fatalf("SSE took too long to terminate on BeginShutdown: %v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SSE hung after BeginShutdown (would stall graceful shutdown for 10s)")
	}
}

func jsonNumber(v uint64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestAPITokenHotReloadAndRestartPersistence(t *testing.T) {
	dbPath := t.TempDir() + "/token_test.db"
	store, err := media.OpenStore(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	fc := &mockDrive{}
	resolver := media.NewResolver(store, fc)
	cfg := config.Config{
		DBPath:   dbPath,
		APIToken: "initial-env-token-001",
		Root:     "nsfw/dbemby",
	}
	srv := server.New(cfg, fc, store, resolver, nil)
	ts := httptest.NewServer(srv.Handler())

	doReq := func(method, path, tok, body string) *http.Response {
		t.Helper()
		var rBody io.Reader
		if body != "" {
			rBody = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, ts.URL+path, rBody)
		if err != nil {
			t.Fatalf("new req: %v", err)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return resp
	}

	// 1. Unauthenticated /api/auth/token returns 401; authenticated returns source=env
	r := doReq("GET", "/api/auth/token", "", "")
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", r.StatusCode)
	}
	r.Body.Close()

	r = doReq("GET", "/api/auth/token", "initial-env-token-001", "")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with env token, got %d", r.StatusCode)
	}
	var info struct {
		OK         bool   `json:"ok"`
		Configured bool   `json:"configured"`
		Source     string `json:"source"`
		Length     int    `json:"length"`
	}
	_ = json.NewDecoder(r.Body).Decode(&info)
	r.Body.Close()
	if !info.OK || !info.Configured || info.Source != "env" || info.Length != len("initial-env-token-001") {
		t.Fatalf("unexpected token info: %+v", info)
	}

	// 2. Reject invalid tokens (too short, spaces, non-ASCII)
	for _, bad := range []string{"123", "has space", "中文token"} {
		rb := doReq("PUT", "/api/auth/token", "initial-env-token-001", `{"token":"`+bad+`"}`)
		if rb.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid token %q, got %d", bad, rb.StatusCode)
		}
		rb.Body.Close()
	}

	// 3. Hot-reload to a custom token (no restart!)
	r = doReq("PUT", "/api/auth/token", "initial-env-token-001", `{"token":"custom-hot-token-999","syncEmbyWebhook":false}`)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on PUT /api/auth/token, got %d", r.StatusCode)
	}
	var rot struct {
		OK     bool   `json:"ok"`
		Token  string `json:"token"`
		Source string `json:"source"`
	}
	_ = json.NewDecoder(r.Body).Decode(&rot)
	r.Body.Close()
	if !rot.OK || rot.Token != "custom-hot-token-999" || rot.Source != "custom" {
		t.Fatalf("unexpected rotate response: %+v", rot)
	}

	// 4. Old token is IMMEDIATELY rejected on main API, MTT admin API, and MTT webhook!
	for _, tc := range []struct {
		method, path, tok, body string
	}{
		{"GET", "/api/auth/status", "initial-env-token-001", ""},
		{"GET", "/api/mtt/health", "initial-env-token-001", ""},
		{"POST", "/mtt/api/v1/webhooks/mediaserver?api_key=initial-env-token-001", "", `{"Event":"system.test"}`},
	} {
		ro := doReq(tc.method, tc.path, tc.tok, tc.body)
		if ro.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 with old token on %s %s, got %d", tc.method, tc.path, ro.StatusCode)
		}
		ro.Body.Close()
	}

	// 5. New token IMMEDIATELY succeeds on main API, MTT admin API, and MTT webhook!
	for _, tc := range []struct {
		method, path, tok, body string
	}{
		{"GET", "/api/auth/status", "custom-hot-token-999", ""},
		{"GET", "/api/mtt/health", "custom-hot-token-999", ""},
		{"POST", "/mtt/api/v1/webhooks/mediaserver?api_key=custom-hot-token-999", "", `{"Event":"system.test"}`},
	} {
		rn := doReq(tc.method, tc.path, tc.tok, tc.body)
		if rn.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 with new token on %s %s, got %d", tc.method, tc.path, rn.StatusCode)
		}
		rn.Body.Close()
	}

	// 6. Server-side random generation works too
	r = doReq("PUT", "/api/auth/token", "custom-hot-token-999", `{"generate":true,"syncEmbyWebhook":false}`)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on generate token, got %d", r.StatusCode)
	}
	var genOut struct {
		OK    bool   `json:"ok"`
		Token string `json:"token"`
	}
	_ = json.NewDecoder(r.Body).Decode(&genOut)
	r.Body.Close()
	if !genOut.OK || !strings.HasPrefix(genOut.Token, "db115_") || len(genOut.Token) != 54 {
		t.Fatalf("unexpected generated token: %+v", genOut)
	}
	finalCustomTok := genOut.Token

	ts.Close()
	srv.Close()
	_ = store.Close()

	// 7. Restart with the SAME DBEMBY_API_TOKEN env -> custom token MUST persist!
	store2, err := media.OpenStore(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	srv2 := server.New(cfg, fc, store2, media.NewResolver(store2, fc), nil)
	if srv2.APIToken() != finalCustomTok || srv2.APITokenSource() != "custom" {
		t.Fatalf("expected custom token %q persisted across restart, got %q (src=%s)", finalCustomTok, srv2.APIToken(), srv2.APITokenSource())
	}
	srv2.Close()

	// 8. Restart with a CHANGED DBEMBY_API_TOKEN env (emergency operator recovery) -> new env overrides!
	cfg3 := cfg
	cfg3.APIToken = "emergency-recovery-env-token"
	srv3 := server.New(cfg3, fc, store2, media.NewResolver(store2, fc), nil)
	if srv3.APIToken() != "emergency-recovery-env-token" || srv3.APITokenSource() != "env" {
		t.Fatalf("expected changed env token to override on restart, got %q (src=%s)", srv3.APIToken(), srv3.APITokenSource())
	}
	srv3.Close()
	_ = store2.Close()
}
