package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"dbemby-115/internal/push"
)

type playRecordView struct {
	Code        string        `json:"code"`
	Count       int           `json:"count"`
	IsMultiPart bool          `json:"isMultiPart"`
	ShortURL    string        `json:"shortUrl"`
	M3UURL      string        `json:"m3uUrl"`
	Items       []apiItemView `json:"items"`
}

type apiJobView struct {
	*push.Job
	PlayRecord *playRecordView `json:"playRecord,omitempty"`
}

func (s *Server) decorateJob(base string, job *push.Job) *apiJobView {
	if job == nil {
		return nil
	}
	v := &apiJobView{Job: job}
	if len(job.PlayItems) > 0 {
		items := make([]apiItemView, len(job.PlayItems))
		for i, it := range job.PlayItems {
			items[i] = s.itemView(base, it)
		}
		m3uURL := ""
		if len(items) > 1 {
			m3uURL = fmt.Sprintf("%s/m3u/%s.m3u", base, url.PathEscape(job.PlayItems[0].Code))
		}
		v.PlayRecord = &playRecordView{
			Code:        job.PlayItems[0].Code,
			Count:       len(items),
			IsMultiPart: len(items) > 1,
			ShortURL:    items[0].ShortURL,
			M3UURL:      m3uURL,
			Items:       items,
		}
	}
	return v
}

func (s *Server) decorateJobs(base string, jobs []*push.Job) []*apiJobView {
	out := make([]*apiJobView, len(jobs))
	for i, j := range jobs {
		out[i] = s.decorateJob(base, j)
	}
	return out
}

// handlePushPrepare pre-creates the target archive folder on 115 in parallel while the browser fetches detail-page magnets.
func (s *Server) handlePushPrepare(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
		Root string `json:"root"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	if s.queue == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "push queue unavailable"})
		return
	}
	if !isSafeRootPath(strings.TrimSpace(body.Root)) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid root path"})
		return
	}
	if !s.client.IsLoggedIn() {
		writeJSON(w, http.StatusPreconditionRequired, map[string]any{
			"ok":    false,
			"error": "115 尚未登录，请先访问 /admin 扫码登录",
		})
		return
	}
	started := time.Now()
	cid, existingCount, err := s.queue.PrepareFolder(r.Context(), body.Code, body.Root)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	log.Printf("PUSH PREPARE %s | OK | %dms (cid=%s existing=%d)", strings.TrimSpace(body.Code), time.Since(started).Milliseconds(), cid, existingCount)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"code":          strings.TrimSpace(body.Code),
		"targetCid":     cid,
		"existingCount": existingCount,
	})
}

func (s *Server) handlePushEnqueue(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code      string `json:"code"`
		Magnet    string `json:"magnet"`
		Root      string `json:"root"`
		MinSizeMB *int64 `json:"minSizeMb"`
		AutoPlay  bool   `json:"autoPlay"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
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
	job, deduped, err := s.queue.Enqueue(body.Code, body.Magnet, root, minSizeMB, body.AutoPlay)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	base := s.baseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"deduped": deduped,
		"rev":     s.queue.Rev(),
		"job":     s.decorateJob(base, job),
	})
}

func (s *Server) handleJobsList(w http.ResponseWriter, r *http.Request) {
	base := s.baseURL(r)
	waitFlag := strings.TrimSpace(r.URL.Query().Get("wait"))
	if waitFlag == "1" || strings.EqualFold(waitFlag, "true") {
		since, _ := strconv.ParseUint(strings.TrimSpace(r.URL.Query().Get("since")), 10, 64)
		timeoutSec, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("timeout")))
		if timeoutSec <= 0 {
			timeoutSec = 15
		}
		if timeoutSec > 25 {
			timeoutSec = 25
		}
		waitCtx, waitCancel := context.WithCancel(r.Context())
		defer waitCancel()
		go func() {
			select {
			case <-s.shutdownCtx.Done():
				waitCancel()
			case <-waitCtx.Done():
			}
		}()
		rev, jobs := s.queue.WaitJobs(waitCtx, since, time.Duration(timeoutSec)*time.Second)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":   true,
			"rev":  rev,
			"jobs": s.decorateJobs(base, jobs),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"rev":  s.queue.Rev(),
		"jobs": s.decorateJobs(base, s.queue.ListJobs()),
	})
}

func (s *Server) handleJobsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ch, unsub := s.queue.Subscribe()
	if ch == nil {
		http.Error(w, "too many stream clients", http.StatusServiceUnavailable)
		return
	}
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	rc := http.NewResponseController(w)
	writeSSE := func(payload string) error {
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, err := fmt.Fprint(w, payload)
		if err == nil {
			flusher.Flush()
		}
		_ = rc.SetWriteDeadline(time.Time{})
		return err
	}

	base := s.baseURL(r)
	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.shutdownCtx.Done():
			return
		case <-keepalive.C:
			if err := writeSSE(": ping\n\n"); err != nil {
				return
			}
		case ev, ok := <-ch:
			if !ok {
				return
			}
			wire := map[string]any{"type": ev.Type, "rev": s.queue.Rev()}
			if ev.Job != nil {
				wire["job"] = s.decorateJob(base, ev.Job)
			}
			if ev.Jobs != nil {
				wire["jobs"] = s.decorateJobs(base, ev.Jobs)
			}
			if ev.ID != "" {
				wire["id"] = ev.ID
			}
			b, err := json.Marshal(wire)
			if err != nil {
				continue
			}
			if err := writeSSE(fmt.Sprintf("event: %s\ndata: %s\n\n", ev.Type, b)); err != nil {
				return
			}
		}
	}
}

func (s *Server) handlePollSuspended(w http.ResponseWriter, r *http.Request) {
	resumed, err := s.queue.PollSuspendedOnce(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	base := s.baseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"resumed": resumed,
		"rev":     s.queue.Rev(),
		"jobs":    s.decorateJobs(base, s.queue.ListJobs()),
	})
}

func (s *Server) handleJobRetry(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Magnet string `json:"magnet"`
	}
	_ = readJSONBody(r, &body)
	job, err := s.queue.RetryJob(id, body.Magnet)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	base := s.baseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":  true,
		"rev": s.queue.Rev(),
		"job": s.decorateJob(base, job),
	})
}

func (s *Server) handleJobReportError(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code         string `json:"code"`
		Magnet       string `json:"magnet"`
		ErrorMessage string `json:"errorMessage"`
		Note         string `json:"note"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	job, err := s.queue.RecordExternalError(body.Code, body.Magnet, body.ErrorMessage, body.Note)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	base := s.baseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":  true,
		"rev": s.queue.Rev(),
		"job": s.decorateJob(base, job),
	})
}

func (s *Server) handleJobDelete(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if err := s.queue.DeleteJob(id); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rev": s.queue.Rev(), "id": id})
}
