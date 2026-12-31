package server

import (
	"io"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"dbemby-115/internal/playlog"
)

// LAN-direct player telemetry & auto-resume endpoints (no token required so local MPV works seamlessly).
func (s *Server) handlePlaylogReport(w http.ResponseWriter, r *http.Request) {
	var ev playlog.PlayEvent
	if err := readJSONBody(r, &ev); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	applied, dup, err := s.playlog.IngestEvent(ev)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if applied {
		s.playlog.Notify()
		if ev.Event == "close" || ev.Event == "start" {
			log.Printf("PLAYLOG %-5s %s | pos=%.0fs/%.0fs watched=%.0fs seeks=%d",
				strings.ToUpper(ev.Event), ev.Code, ev.PositionSec, ev.DurationSec, ev.WatchedSec, ev.SeekCount)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "applied": applied, "duplicate": dup})
}

func (s *Server) handlePlaylogBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Events []playlog.PlayEvent `json:"events"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	if len(body.Events) > 200 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "too many events in batch (max 200)"})
		return
	}
	sort.SliceStable(body.Events, func(i, j int) bool {
		if body.Events[i].ClientTSMs != body.Events[j].ClientTSMs {
			return body.Events[i].ClientTSMs < body.Events[j].ClientTSMs
		}
		return body.Events[i].Seq < body.Events[j].Seq
	})
	appliedCount, dupCount, err := s.playlog.IngestBatch(body.Events)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if appliedCount > 0 {
		s.playlog.Notify()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"received":   len(body.Events),
		"applied":    appliedCount,
		"duplicates": dupCount,
	})
}

func (s *Server) handlePlaylogResume(w http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	pc := r.URL.Query().Get("pickcode")
	if pc == "" {
		pc = r.URL.Query().Get("pickCode")
	}
	rec, ok := s.playlog.GetResume(code, pc)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "found": false, "shouldResume": false})
		return
	}
	shouldResume := rec.Status != "completed" && rec.PositionSec >= 15 && (rec.DurationSec <= 0 || (rec.DurationSec-rec.PositionSec) > 30)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"found":        true,
		"shouldResume": shouldResume,
		"positionSec":  rec.PositionSec,
		"durationSec":  rec.DurationSec,
		"progressPct":  rec.ProgressPct,
		"status":       rec.Status,
		"record":       rec,
	})
}

// Auth-protected admin management & paginated history endpoints.
func (s *Server) handlePlaylogHistory(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	q := r.URL.Query().Get("q")
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
	res := s.playlog.ListProgressPaged(status, q, page, pageSize)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"total":      res.Total,
		"filtered":   res.Filtered,
		"page":       res.Page,
		"pageSize":   res.PageSize,
		"totalPages": res.TotalPages,
		"stats":      res.Stats,
		"items":      res.Items,
		"retention":  s.playlog.GetRetention(),
	})
}

func (s *Server) handlePlaylogStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	if _, err := io.WriteString(w, "event: connected\ndata: {\"ok\":true}\n\n"); err != nil {
		return
	}
	flusher.Flush()

	ch, unsub := s.playlog.Subscribe()
	defer unsub()
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.shutdownCtx.Done():
			return
		case <-ch:
			if _, err := io.WriteString(w, "event: update\ndata: {\"ts\":"+strconv.FormatInt(time.Now().UnixMilli(), 10)+"}\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handlePlaylogDeleteOrClear(w http.ResponseWriter, r *http.Request) {
	if key := strings.TrimSpace(r.URL.Query().Get("key")); key != "" {
		if err := s.playlog.DeleteWork(key); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	s.handlePlaylogClearAll(w, r)
}

func (s *Server) handlePlaylogDeleteOne(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		key = strings.TrimSpace(r.URL.Query().Get("key"))
	}
	if key == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing key"})
		return
	}
	if err := s.playlog.DeleteWork(key); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePlaylogClearAll(w http.ResponseWriter, r *http.Request) {
	n, err := s.playlog.ClearAll()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	log.Printf("PLAYLOG CLEAR ALL -> deleted %d records", n)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": n})
}

func (s *Server) handlePlaylogClearQuick(w http.ResponseWriter, r *http.Request) {
	n, err := s.playlog.ClearQuickPreviews()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": n})
}

func (s *Server) handlePlaylogRetentionGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"retention": s.playlog.GetRetention(),
	})
}

func (s *Server) handlePlaylogRetentionPut(w http.ResponseWriter, r *http.Request) {
	var body playlog.RetentionConfig
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	saved, err := s.playlog.UpdateRetention(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "retention": saved})
}

func (s *Server) handlePlaylogRetentionRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		KeepDays *int `json:"keepDays"`
	}
	_ = readJSONBody(r, &body)

	cfg := s.playlog.GetRetention()
	keepDays := cfg.KeepDays
	if body.KeepDays != nil {
		keepDays = *body.KeepDays
		if keepDays < 0 {
			keepDays = 0
		} else if keepDays > 3650 {
			keepDays = 3650
		}
		if keepDays != cfg.KeepDays {
			cfg.KeepDays = keepDays
			_, _ = s.playlog.UpdateRetention(cfg)
		}
	}
	n, err := s.playlog.CleanByKeepDays(keepDays)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"deleted":   n,
		"keepDays":  keepDays,
		"retention": s.playlog.GetRetention(),
	})
}
