package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dbemby-115/internal/emby"
	"dbemby-115/internal/media"
	"dbemby-115/internal/push"
)

func sameHTTPOrigin(a, b string) bool {
	ua, errA := url.Parse(strings.TrimSpace(a))
	ub, errB := url.Parse(strings.TrimSpace(b))
	if errA != nil || errB != nil || ua == nil || ub == nil {
		return false
	}
	sa := strings.ToLower(strings.TrimSpace(ua.Scheme))
	sb := strings.ToLower(strings.TrimSpace(ub.Scheme))
	ha := strings.ToLower(strings.TrimSpace(ua.Host))
	hb := strings.ToLower(strings.TrimSpace(ub.Host))
	return sa != "" && ha != "" && sa == sb && ha == hb
}

func (s *Server) registerEmbyRoutes() {
	if s.emby == nil {
		return
	}
	s.mux.HandleFunc("GET /api/emby/settings", s.requireAuth(s.handleEmbySettingsGet))
	s.mux.HandleFunc("PUT /api/emby/settings", s.requireAuth(s.handleEmbySettingsUpdate))
	s.mux.HandleFunc("POST /api/emby/test", s.requireAuth(s.handleEmbyTest))
	s.mux.HandleFunc("POST /api/emby/bootstrap", s.requireAuth(s.handleEmbyBootstrap))
	s.mux.HandleFunc("POST /api/emby/sync", s.requireAuth(s.handleEmbySync))
	s.mux.HandleFunc("POST /api/emby/mediainfo", s.requireAuth(s.handleEmbyMediaInfoExtract))
	s.mux.HandleFunc("GET /api/emby/items", s.requireAuth(s.handleEmbyItemsList))
	s.mux.HandleFunc("DELETE /api/emby/items/{code}", s.requireAuth(s.handleEmbyItemDelete))
	s.mux.HandleFunc("POST /api/emby/prewarm", s.requireAuth(s.handleEmbyPrewarm))
	s.mux.HandleFunc("POST /api/emby/ingest", s.requireAuth(s.handleEmbyIngest))
	s.mux.HandleFunc("GET /api/emby/status", s.handleEmbyStatusGet)
	s.mux.HandleFunc("POST /api/emby/status/batch", s.handleEmbyStatusBatch)
}

func (s *Server) wireEmbyPushHook() {
	if s.queue == nil || s.emby == nil {
		return
	}
	s.queue.SetOnPlayReady(func(job *push.Job, items []media.Item) {
		if job == nil || !job.EmbySync || job.EmbyOnly || len(items) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(s.shutdownCtx, 60*time.Second)
		defer cancel()
		s.emby.FinalizeAfterPush(ctx, job.ID, job.Code, items, job.PlayBaseURL, s.queue.UpdateJobEmby)
	})
}

func (s *Server) handleEmbySettingsGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"settings": s.emby.Config().PublicView(),
		"stats":    s.emby.Store().Stats(),
	})
}

func (s *Server) handleEmbySettingsUpdate(w http.ResponseWriter, r *http.Request) {
	var patch emby.ConfigPatch
	if err := readJSONBody(r, &patch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	updated, err := s.emby.ConfigManager().Update(patch)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"settings": updated.PublicView(),
		"stats":    s.emby.Store().Stats(),
	})
}

func (s *Server) handleEmbyTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ServerURL    string `json:"serverUrl"`
		APIKey       string `json:"apiKey"`
		StrmLocalDir string `json:"strmLocalDir"`
	}
	_ = readJSONBody(r, &body)

	cur := s.emby.Config()
	targetURL := strings.TrimSpace(body.ServerURL)
	if targetURL == "" {
		targetURL = cur.ServerURL
	}
	apiKey := strings.TrimSpace(body.APIKey)
	if apiKey == "" || strings.Contains(apiKey, "****") {
		// Only reuse saved API key when testing the exact same saved server origin (scheme + host).
		if cur.ServerURL != "" && sameHTTPOrigin(targetURL, cur.ServerURL) {
			apiKey = cur.APIKey
		} else {
			apiKey = ""
		}
	}
	strmDir := strings.TrimSpace(body.StrmLocalDir)
	if strmDir == "" {
		strmDir = cur.StrmLocalDir
	}

	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	info, err := s.emby.Client().TestConnection(ctx, targetURL, apiKey)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	libs, _ := s.emby.Client().ListLibraries(ctx, targetURL, apiKey)

	writable := false
	writeErr := ""
	if strmDir != "" {
		if mkErr := os.MkdirAll(strmDir, 0o755); mkErr != nil {
			writeErr = mkErr.Error()
		} else {
			probe := filepath.Join(strmDir, fmt.Sprintf(".dbemby-probe-%d", time.Now().UnixNano()))
			if wErr := os.WriteFile(probe, []byte("ok"), 0o644); wErr != nil {
				writeErr = wErr.Error()
			} else {
				_ = os.Remove(probe)
				writable = true
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"info":            info,
		"libraries":       libs,
		"strmLocalDir":    strmDir,
		"strmDirWritable": writable,
		"strmDirError":    writeErr,
	})
}

func (s *Server) handleEmbyBootstrap(w http.ResponseWriter, r *http.Request) {
	var req emby.BootstrapRequest
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	base := s.baseURL(r)
	if strings.TrimSpace(req.PlayBaseURL) == "" {
		req.PlayBaseURL = base
	}
	if strings.TrimSpace(req.MTTPublicURL) == "" {
		req.MTTPublicURL = base + "/mtt"
	}

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	res, updated, err := s.emby.BootstrapFreshEmby(ctx, req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":     false,
			"error":  err.Error(),
			"result": res,
		})
		return
	}
	log.Printf("EMBY BOOTSTRAP OK: server=%s (%s) lib=%s mt=%v wh=%v", res.ServerName, res.ServerVersion, res.LibraryID, res.MetaTubeConfigured, res.WebhookConfigured)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"result":   res,
		"settings": updated.PublicView(),
		"stats":    s.emby.Store().Stats(),
	})
}

func (s *Server) handleEmbySync(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	res, err := s.emby.SyncFromEmby(ctx)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"result": res,
		"stats":  s.emby.Store().Stats(),
	})
}

func (s *Server) handleEmbyMediaInfoExtract(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code  string `json:"code"`
		Limit int    `json:"limit"`
	}
	_ = readJSONBody(r, &body)

	// Single-item MediaInfo extraction if code specified
	if norm := media.NormalizeCode(body.Code); norm != "" {
		rec, ok := s.emby.Store().Get(norm)
		cfg := s.emby.Config()
		if !ok || rec.EmbyItemID == "" {
			// Try finding directly in Emby
			ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
			found, err := s.emby.Client().FindMovieByCode(ctx, cfg.ServerURL, cfg.APIKey, norm, emby.EmbyWorkDir(cfg.StrmEmbyPath, norm))
			cancel()
			if err != nil || found == nil {
				writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "Emby 中尚未找到该影片"})
				return
			}
			rec.EmbyItemID = found.ID
			rec.ServerID = found.ServerID
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		sum, err := s.emby.Client().ProbeMediaInfo(ctx, cfg.ServerURL, cfg.APIKey, rec.EmbyItemID)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		label := sum.Label()
		_ = s.emby.Store().Upsert(emby.ItemRecord{
			Code:       norm,
			EmbyItemID: rec.EmbyItemID,
			ServerID:   rec.ServerID,
			MediaInfo:  label,
			Status:     "ready",
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"code":      norm,
			"mediaInfo": label,
			"summary":   sum,
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	probed, skipped, failed, elapsedMs, err := s.emby.ExtractMissingMediaInfo(ctx, body.Limit)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"probed":    probed,
		"skipped":   skipped,
		"failed":    failed,
		"elapsedMs": elapsedMs,
		"stats":     s.emby.Store().Stats(),
	})
}

func (s *Server) handleEmbyItemsList(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	if limit <= 0 || limit > 300 {
		limit = 100
	}
	records := s.emby.Store().List(q, limit)
	cfg := s.emby.Config()
	pub := cfg.EffectivePublicURL()

	type rowView struct {
		emby.ItemRecord
		EmbyURL string `json:"embyUrl,omitempty"`
	}
	items := make([]rowView, len(records))
	for i, rec := range records {
		srvID := rec.ServerID
		if srvID == "" {
			srvID = cfg.ServerID
		}
		items[i] = rowView{
			ItemRecord: rec,
			EmbyURL:    emby.BuildWebItemURL(pub, rec.EmbyItemID, srvID),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"stats": s.emby.Store().Stats(),
		"items": items,
	})
}

func (s *Server) handleEmbyItemDelete(w http.ResponseWriter, r *http.Request) {
	code := media.NormalizeCode(strings.TrimSpace(r.PathValue("code")))
	if code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid code"})
		return
	}
	deleteFiles := r.URL.Query().Get("deleteFiles") == "1" || strings.EqualFold(r.URL.Query().Get("deleteFiles"), "true")
	removedFiles, notifiedEmby, err := s.emby.DeleteItem(r.Context(), code, deleteFiles)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"code":         code,
		"removedFiles": removedFiles,
		"notifiedEmby": notifiedEmby,
		"stats":        s.emby.Store().Stats(),
	})
}

func (s *Server) handleEmbyPrewarm(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code       string          `json:"code"`
		Prepare115 bool            `json:"prepare115"`
		Hints      *emby.WorkHints `json:"hints"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	var prepFn func(context.Context, string) error
	if body.Prepare115 && s.queue != nil && s.client != nil && s.client.IsLoggedIn() {
		prepFn = func(ctx context.Context, code string) error {
			_, _, err := s.queue.PrepareFolder(ctx, code, "")
			return err
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	res, err := s.emby.Prewarm(ctx, body.Code, body.Hints, prepFn)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleEmbyIngest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code          string          `json:"code"`
		Magnet        string          `json:"magnet"`
		Root          string          `json:"root"`
		MinSizeMB     *int64          `json:"minSizeMb"`
		AutoPlay      bool            `json:"autoPlay"`
		ForceRescrape bool            `json:"forceRescrape"`
		Hints         *emby.WorkHints `json:"hints"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	code := media.NormalizeCode(body.Code)
	if code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "无效番号"})
		return
	}
	cfg := s.emby.Config()
	if !cfg.IsReady() {
		writeJSON(w, http.StatusPreconditionRequired, map[string]any{
			"ok":    false,
			"error": "Emby 尚未启用或未配置完整，请先访问 /admin「Emby 对接」完成配置或一键初始化",
		})
		return
	}
	base := s.baseURL(r)

	// Case A: Already indexed in 115 media library -> skip 115 push, run STRM + MTT scrape concurrently!
	existingItems := s.store.LookupByCode(code)
	if len(existingItems) > 0 {
		var job *push.Job
		var deduped bool
		var err error
		if s.queue != nil {
			job, deduped, err = s.queue.CreateEmbyOnlyJob(code, existingItems)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
		}
		if !deduped {
			jobID := ""
			var updateFn emby.JobStatusUpdater
			var doneFn func(bool, string)
			if job != nil && s.queue != nil {
				jobID = job.ID
				updateFn = s.queue.UpdateJobEmby
				doneFn = func(ok bool, errMsg string) {
					s.queue.FinishEmbyOnlyJob(jobID, ok, errMsg)
				}
			}
			s.emby.IngestFromLibraryAsync(jobID, code, existingItems, body.Hints, body.ForceRescrape, base, updateFn, doneFn)
		}
		resp := map[string]any{
			"ok":      true,
			"mode":    "library",
			"code":    code,
			"deduped": deduped,
		}
		if s.queue != nil {
			resp["rev"] = s.queue.Rev()
		}
		if job != nil {
			resp["job"] = s.decorateJob(base, job)
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	// Case B: Neither in 115 nor in Emby -> parallel 115 offline push + Emby MTT pre-scrape & trailer staging!
	if !s.client.IsLoggedIn() {
		writeJSON(w, http.StatusPreconditionRequired, map[string]any{
			"ok":    false,
			"error": "115 尚未登录，请先访问 /admin 扫码登录",
		})
		return
	}
	if s.queue == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "push queue unavailable"})
		return
	}
	if strings.TrimSpace(body.Magnet) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":            false,
			"needsMagnet":   true,
			"error":         "作品尚未入库 115，请提供磁力或 ED2K 链接",
		})
		return
	}
	cur := s.settings.Get()
	root := strings.TrimSpace(body.Root)
	if !isSafeRootPath(root) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid root path"})
		return
	}
	if root == "" {
		root = cur.Root
	}
	minSizeMB := cur.MinSizeMB
	if body.MinSizeMB != nil && *body.MinSizeMB >= 0 {
		minSizeMB = *body.MinSizeMB
	}

	job, deduped, needsPreStage, err := s.queue.EnqueueEmby(code, body.Magnet, root, minSizeMB, body.AutoPlay, base)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Launch Thread A immediately in parallel with 115 push queue (skip if duplicate job already running Emby sync)!
	if needsPreStage || body.ForceRescrape {
		s.emby.StartPreStageAsync(job.ID, code, body.Hints, body.ForceRescrape, s.queue.UpdateJobEmby)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"mode":    "push_parallel",
		"code":    code,
		"deduped": deduped,
		"rev":     s.queue.Rev(),
		"job":     s.decorateJob(base, job),
	})
}

func (s *Server) handleEmbyStatusGet(w http.ResponseWriter, r *http.Request) {
	code := media.NormalizeCode(strings.TrimSpace(r.URL.Query().Get("code")))
	if code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing code"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"code":    code,
		"enabled": s.emby.Config().IsReady(),
		"emby":    s.emby.StatusFor(code),
	})
}

func (s *Server) handleEmbyStatusBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Codes []string `json:"codes"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	limit := len(body.Codes)
	if limit > 300 {
		limit = 300
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"enabled": s.emby.Config().IsReady(),
		"items":   s.emby.StatusBatch(body.Codes[:limit]),
	})
}
