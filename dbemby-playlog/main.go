package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

const version = "0.2.0-standalone"

type hub struct {
	mu   sync.Mutex
	subs map[chan struct{}]struct{}
}

func newHub() *hub {
	return &hub{subs: make(map[chan struct{}]struct{})}
}

func (h *hub) Subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 2)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

func (h *hub) Notify() {
	h.mu.Lock()
	for ch := range h.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	h.mu.Unlock()
}

// PlayEvent represents one player lifecycle telemetry event (start / heartbeat / seek / pause / close).
type PlayEvent struct {
	EventID     string  `json:"eventId"`
	SessionID   string  `json:"sessionId"`
	Seq         int64   `json:"seq"`
	Event       string  `json:"event"` // start | heartbeat | seek | pause | close
	Code        string  `json:"code"`
	PickCode    string  `json:"pickCode"`
	FileName    string  `json:"fileName"`
	SourceURL   string  `json:"sourceUrl"`
	Player      string  `json:"player"` // mpv | potplayer | vlc
	PositionSec float64 `json:"positionSec"`
	DurationSec float64 `json:"durationSec"`
	MaxPosSec   float64 `json:"maxPosSec"`
	WatchedSec  float64 `json:"watchedSec"`
	SeekCount   int     `json:"seekCount"`
	ClientTSMs  int64   `json:"clientTsMs"`
}

// ProgressRecord summarizes the latest aligned playback state for one work (code + pickCode).
type ProgressRecord struct {
	WorkKey        string  `json:"workKey"`
	Code           string  `json:"code"`
	PickCode       string  `json:"pickCode"`
	FileName       string  `json:"fileName"`
	SourceURL      string  `json:"sourceUrl"`
	Player         string  `json:"player"`
	PositionSec    float64 `json:"positionSec"`
	DurationSec    float64 `json:"durationSec"`
	ProgressPct    float64 `json:"progressPct"`
	TotalWatched   float64 `json:"totalWatchedSec"`
	LastWatchedSec float64 `json:"lastWatchedSec"`
	LastSeekCount  int     `json:"lastSeekCount"`
	PlayCount      int     `json:"playCount"`
	Status         string  `json:"status"` // in_progress | completed | quick_preview
	LastEvent      string  `json:"lastEvent"`
	LastSessionID  string  `json:"lastSessionId"`
	LastSeq        int64   `json:"lastSeq"`
	LastClientTS   int64   `json:"lastClientTsMs"`
	UpdatedAt      int64   `json:"updatedAt"`
}

// SessionRecord captures one individual viewing session (including quick-seek-and-close runs).
type SessionRecord struct {
	SessionID   string  `json:"sessionId"`
	WorkKey     string  `json:"workKey"`
	Code        string  `json:"code"`
	PickCode    string  `json:"pickCode"`
	FileName    string  `json:"fileName"`
	Player      string  `json:"player"`
	PositionSec float64 `json:"positionSec"`
	DurationSec float64 `json:"durationSec"`
	MaxPosSec   float64 `json:"maxPosSec"`
	WatchedSec  float64 `json:"watchedSec"`
	SeekCount   int     `json:"seekCount"`
	Status      string  `json:"status"`
	LastEvent   string  `json:"lastEvent"`
	LastSeq     int64   `json:"lastSeq"`
	StartedAt   int64   `json:"startedAt"`
	UpdatedAt   int64   `json:"updatedAt"`
}

type Store struct {
	db *sql.DB
	mu sync.Mutex
}

func openStore(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)", filepath.ToSlash(dbPath))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	schema := `
	CREATE TABLE IF NOT EXISTS seen_events (
		event_id   TEXT PRIMARY KEY,
		created_at INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS play_sessions (
		session_id   TEXT PRIMARY KEY,
		work_key     TEXT NOT NULL,
		code         TEXT NOT NULL,
		pick_code    TEXT NOT NULL DEFAULT '',
		file_name    TEXT NOT NULL DEFAULT '',
		player       TEXT NOT NULL DEFAULT 'mpv',
		position_sec REAL NOT NULL DEFAULT 0,
		duration_sec REAL NOT NULL DEFAULT 0,
		max_pos_sec  REAL NOT NULL DEFAULT 0,
		watched_sec  REAL NOT NULL DEFAULT 0,
		seek_count   INTEGER NOT NULL DEFAULT 0,
		status       TEXT NOT NULL DEFAULT 'quick_preview',
		last_event   TEXT NOT NULL DEFAULT '',
		last_seq     INTEGER NOT NULL DEFAULT 0,
		last_ts_ms   INTEGER NOT NULL DEFAULT 0,
		started_at   INTEGER NOT NULL,
		updated_at   INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_sessions_updated ON play_sessions(updated_at DESC);
	CREATE INDEX IF NOT EXISTS idx_sessions_work ON play_sessions(work_key);

	CREATE TABLE IF NOT EXISTS play_progress (
		work_key         TEXT PRIMARY KEY,
		code             TEXT NOT NULL,
		pick_code        TEXT NOT NULL DEFAULT '',
		file_name        TEXT NOT NULL DEFAULT '',
		source_url       TEXT NOT NULL DEFAULT '',
		player           TEXT NOT NULL DEFAULT 'mpv',
		position_sec     REAL NOT NULL DEFAULT 0,
		duration_sec     REAL NOT NULL DEFAULT 0,
		progress_pct     REAL NOT NULL DEFAULT 0,
		total_watched    REAL NOT NULL DEFAULT 0,
		last_watched_sec REAL NOT NULL DEFAULT 0,
		last_seek_count  INTEGER NOT NULL DEFAULT 0,
		play_count       INTEGER NOT NULL DEFAULT 0,
		status           TEXT NOT NULL DEFAULT 'quick_preview',
		last_event       TEXT NOT NULL DEFAULT '',
		last_session_id  TEXT NOT NULL DEFAULT '',
		last_seq         INTEGER NOT NULL DEFAULT 0,
		last_ts_ms       INTEGER NOT NULL DEFAULT 0,
		updated_at       INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_progress_updated ON play_progress(updated_at DESC);
	CREATE INDEX IF NOT EXISTS idx_progress_code ON play_progress(code);
	`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return s.db.Close()
}

var reCodeExtract = regexp.MustCompile(`(?i)\b([A-Z]{2,6}[-_]\d{2,6}|FC2[-_]?PPV[-_]?\d{5,8})\b`)

func normalizeWorkCode(rawCode, fileName, sourceURL string) string {
	for _, cand := range []string{rawCode, fileName, sourceURL} {
		s := strings.TrimSpace(cand)
		if s == "" {
			continue
		}
		if m := reCodeExtract.FindStringSubmatch(s); len(m) >= 2 {
			return strings.ToUpper(strings.ReplaceAll(m[1], "_", "-"))
		}
	}
	clean := strings.ToUpper(strings.TrimSpace(rawCode))
	if clean != "" {
		return clean
	}
	return strings.TrimSpace(fileName)
}

func classifyStatus(posSec, durSec, watchedSec float64) (string, float64) {
	pct := 0.0
	if durSec > 1 {
		pct = (posSec / durSec) * 100
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		pct = math.Round(pct*10) / 10
	}
	if durSec > 30 && watchedSec >= 20 && (pct >= 88.0 || (durSec-posSec) <= 90) {
		return "completed", pct
	}
	if watchedSec < 12.0 {
		return "quick_preview", pct
	}
	return "in_progress", pct
}

// IngestEvent records one player event with idempotent deduplication and strict out-of-order protection.
// Returns (applied, duplicate, error).
func (s *Store) IngestEvent(ev PlayEvent) (bool, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UnixMilli()
	if ev.ClientTSMs <= 0 {
		ev.ClientTSMs = now
	}
	if strings.TrimSpace(ev.Player) == "" {
		ev.Player = "mpv"
	}
	ev.PickCode = strings.TrimSpace(ev.PickCode)
	ev.FileName = strings.TrimSpace(ev.FileName)
	ev.SourceURL = strings.TrimSpace(ev.SourceURL)
	ev.Code = normalizeWorkCode(ev.Code, ev.FileName, ev.SourceURL)
	if ev.Code == "" && ev.PickCode == "" {
		return false, false, fmt.Errorf("code or pickCode is required")
	}
	workKey := ev.Code
	if workKey == "" {
		workKey = ev.PickCode
	}
	if strings.TrimSpace(ev.SessionID) == "" {
		ev.SessionID = fmt.Sprintf("auto_%s_%d", workKey, ev.ClientTSMs)
	}
	if ev.PositionSec < 0 {
		ev.PositionSec = 0
	}
	if ev.DurationSec < 0 {
		ev.DurationSec = 0
	}
	if ev.WatchedSec < 0 {
		ev.WatchedSec = 0
	}
	if ev.MaxPosSec < ev.PositionSec {
		ev.MaxPosSec = ev.PositionSec
	}

	tx, err := s.db.Begin()
	if err != nil {
		return false, false, err
	}
	defer func() { _ = tx.Rollback() }()

	// 1. Idempotent event_id deduplication (so detached close + startup spool flush never double-count!)
	if eid := strings.TrimSpace(ev.EventID); eid != "" {
		res, err := tx.Exec(`INSERT OR IGNORE INTO seen_events(event_id, created_at) VALUES(?, ?)`, eid, now)
		if err != nil {
			return false, false, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return false, true, nil
		}
	}

	// 2. Session-level out-of-order protection: ignore older seq/ts within the same session
	var (
		prevSessSeq     int64
		prevSessTS      int64
		prevSessWatched float64
		prevSessMaxPos  float64
		prevSessSeeks   int
		sessExists      bool
	)
	err = tx.QueryRow(`SELECT last_seq, last_ts_ms, watched_sec, max_pos_sec, seek_count FROM play_sessions WHERE session_id = ?`, ev.SessionID).
		Scan(&prevSessSeq, &prevSessTS, &prevSessWatched, &prevSessMaxPos, &prevSessSeeks)
	if err == nil {
		sessExists = true
		if ev.Seq < prevSessSeq || (ev.Seq == prevSessSeq && ev.ClientTSMs < prevSessTS) {
			_ = tx.Commit()
			return false, false, nil
		}
	}

	effWatched := math.Max(ev.WatchedSec, prevSessWatched)
	effMaxPos := math.Max(ev.MaxPosSec, prevSessMaxPos)
	effSeeks := ev.SeekCount
	if prevSessSeeks > effSeeks {
		effSeeks = prevSessSeeks
	}
	sessStatus, pct := classifyStatus(ev.PositionSec, ev.DurationSec, effWatched)

	if sessExists {
		_, err = tx.Exec(`
			UPDATE play_sessions SET
				position_sec = ?, duration_sec = CASE WHEN ? > 0 THEN ? ELSE duration_sec END,
				max_pos_sec = ?, watched_sec = ?, seek_count = ?,
				status = ?, last_event = ?, last_seq = ?, last_ts_ms = ?, updated_at = ?
			WHERE session_id = ?
		`, ev.PositionSec, ev.DurationSec, ev.DurationSec, effMaxPos, effWatched, effSeeks,
			sessStatus, ev.Event, ev.Seq, ev.ClientTSMs, now, ev.SessionID)
	} else {
		_, err = tx.Exec(`
			INSERT INTO play_sessions(
				session_id, work_key, code, pick_code, file_name, player,
				position_sec, duration_sec, max_pos_sec, watched_sec, seek_count,
				status, last_event, last_seq, last_ts_ms, started_at, updated_at
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, ev.SessionID, workKey, ev.Code, ev.PickCode, ev.FileName, ev.Player,
			ev.PositionSec, ev.DurationSec, effMaxPos, effWatched, effSeeks,
			sessStatus, ev.Event, ev.Seq, ev.ClientTSMs, ev.ClientTSMs, now)
	}
	if err != nil {
		return false, false, err
	}

	// 3. Upsert work-level aligned progress (never let stale older session or start(pos=0) clobber real progress!)
	var (
		curLastSess   string
		curLastSeq    int64
		curLastTS     int64
		curTotalWatch float64
		curPlayCount  int
		curDuration   float64
		curPos        float64
		progExists    bool
	)
	err = tx.QueryRow(`SELECT last_session_id, last_seq, last_ts_ms, total_watched, play_count, duration_sec, position_sec FROM play_progress WHERE work_key = ?`, workKey).
		Scan(&curLastSess, &curLastSeq, &curLastTS, &curTotalWatch, &curPlayCount, &curDuration, &curPos)
	if err == nil {
		progExists = true
	}

	deltaWatch := effWatched - prevSessWatched
	if deltaWatch < 0 {
		deltaWatch = 0
	}
	newTotalWatch := curTotalWatch + deltaWatch
	newPlayCount := curPlayCount
	if !sessExists {
		newPlayCount++
	}

	if progExists {
		isOlderSession := ev.SessionID != curLastSess && ev.ClientTSMs < curLastTS
		isOlderSeq := ev.SessionID == curLastSess && ev.Seq < curLastSeq
		if isOlderSession || isOlderSeq {
			_, err = tx.Exec(`UPDATE play_progress SET total_watched = ?, play_count = ?, updated_at = ? WHERE work_key = ?`,
				newTotalWatch, newPlayCount, now, workKey)
			if err != nil {
				return false, false, err
			}
			return true, false, tx.Commit()
		}
		// Never let an initial start(pos=0) or instant zero-pos close before decoder ready wipe existing saved progress!
		preservePos := (ev.Event == "start" || (ev.Event == "close" && effSeeks == 0 && effWatched < 2)) && ev.PositionSec < 2 && curPos >= 15
		if preservePos {
			_, err = tx.Exec(`
				UPDATE play_progress SET
					play_count = ?, last_event = ?, last_session_id = ?, last_seq = ?, last_ts_ms = ?, updated_at = ?
				WHERE work_key = ?
			`, newPlayCount, ev.Event, ev.SessionID, ev.Seq, ev.ClientTSMs, now, workKey)
			if err != nil {
				return false, false, err
			}
			return true, false, tx.Commit()
		}
		effDur := ev.DurationSec
		if effDur <= 0 {
			effDur = curDuration
		}
		workStatus, workPct := classifyStatus(ev.PositionSec, effDur, math.Max(effWatched, newTotalWatch))
		_, err = tx.Exec(`
			UPDATE play_progress SET
				pick_code        = CASE WHEN ? != '' THEN ? ELSE pick_code END,
				file_name        = CASE WHEN ? != '' THEN ? ELSE file_name END,
				source_url       = CASE WHEN ? != '' THEN ? ELSE source_url END,
				player           = ?,
				position_sec     = ?,
				duration_sec     = ?,
				progress_pct     = ?,
				total_watched    = ?,
				last_watched_sec = ?,
				last_seek_count  = ?,
				play_count       = ?,
				status           = ?,
				last_event       = ?,
				last_session_id  = ?,
				last_seq         = ?,
				last_ts_ms       = ?,
				updated_at       = ?
			WHERE work_key = ?
		`, ev.PickCode, ev.PickCode, ev.FileName, ev.FileName, ev.SourceURL, ev.SourceURL,
			ev.Player, ev.PositionSec, effDur, workPct, newTotalWatch, effWatched, effSeeks,
			newPlayCount, workStatus, ev.Event, ev.SessionID, ev.Seq, ev.ClientTSMs, now, workKey)
	} else {
		_, err = tx.Exec(`
			INSERT INTO play_progress(
				work_key, code, pick_code, file_name, source_url, player,
				position_sec, duration_sec, progress_pct, total_watched, last_watched_sec,
				last_seek_count, play_count, status, last_event, last_session_id, last_seq, last_ts_ms, updated_at
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, workKey, ev.Code, ev.PickCode, ev.FileName, ev.SourceURL, ev.Player,
			ev.PositionSec, ev.DurationSec, pct, effWatched, effWatched,
			effSeeks, 1, sessStatus, ev.Event, ev.SessionID, ev.Seq, ev.ClientTSMs, now)
	}
	if err != nil {
		return false, false, err
	}

	// Periodic pruning of seen_events older than 30 days
	_, _ = tx.Exec(`DELETE FROM seen_events WHERE created_at < ?`, now-30*24*3600*1000)

	return true, false, tx.Commit()
}

func (s *Store) ListProgress(statusFilter, query string, limit int) []ProgressRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.db.Query(`
		SELECT work_key, code, pick_code, file_name, source_url, player,
		       position_sec, duration_sec, progress_pct, total_watched, last_watched_sec,
		       last_seek_count, play_count, status, last_event, last_session_id, last_seq, last_ts_ms, updated_at
		FROM play_progress ORDER BY updated_at DESC LIMIT ?
	`, limit)
	if err != nil {
		return []ProgressRecord{}
	}
	defer rows.Close()
	q := strings.ToLower(strings.TrimSpace(query))
	f := strings.ToLower(strings.TrimSpace(statusFilter))
	out := make([]ProgressRecord, 0, 32)
	for rows.Next() {
		var r ProgressRecord
		if err := rows.Scan(
			&r.WorkKey, &r.Code, &r.PickCode, &r.FileName, &r.SourceURL, &r.Player,
			&r.PositionSec, &r.DurationSec, &r.ProgressPct, &r.TotalWatched, &r.LastWatchedSec,
			&r.LastSeekCount, &r.PlayCount, &r.Status, &r.LastEvent, &r.LastSessionID, &r.LastSeq, &r.LastClientTS, &r.UpdatedAt,
		); err != nil {
			continue
		}
		if f != "" && f != "all" {
			if f == "meaningful" && r.Status == "quick_preview" {
				continue
			} else if f != "meaningful" && r.Status != f {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(r.Code+" "+r.FileName+" "+r.PickCode), q) {
			continue
		}
		out = append(out, r)
	}
	return out
}

func (s *Store) ListSessions(workKey string, limit int) []SessionRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(workKey) != "" {
		rows, err = s.db.Query(`
			SELECT session_id, work_key, code, pick_code, file_name, player,
			       position_sec, duration_sec, max_pos_sec, watched_sec, seek_count,
			       status, last_event, last_seq, started_at, updated_at
			FROM play_sessions WHERE work_key = ? ORDER BY updated_at DESC LIMIT ?
		`, strings.ToUpper(strings.TrimSpace(workKey)), limit)
	} else {
		rows, err = s.db.Query(`
			SELECT session_id, work_key, code, pick_code, file_name, player,
			       position_sec, duration_sec, max_pos_sec, watched_sec, seek_count,
			       status, last_event, last_seq, started_at, updated_at
			FROM play_sessions ORDER BY updated_at DESC LIMIT ?
		`, limit)
	}
	if err != nil {
		return []SessionRecord{}
	}
	defer rows.Close()
	out := make([]SessionRecord, 0, 20)
	for rows.Next() {
		var r SessionRecord
		if err := rows.Scan(
			&r.SessionID, &r.WorkKey, &r.Code, &r.PickCode, &r.FileName, &r.Player,
			&r.PositionSec, &r.DurationSec, &r.MaxPosSec, &r.WatchedSec, &r.SeekCount,
			&r.Status, &r.LastEvent, &r.LastSeq, &r.StartedAt, &r.UpdatedAt,
		); err == nil {
			out = append(out, r)
		}
	}
	return out
}

func (s *Store) GetResume(code, pickCode string) (*ProgressRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := normalizeWorkCode(code, "", "")
	pc := strings.TrimSpace(pickCode)
	var row *sql.Row
	if c != "" {
		row = s.db.QueryRow(`
			SELECT work_key, code, pick_code, file_name, source_url, player,
			       position_sec, duration_sec, progress_pct, total_watched, last_watched_sec,
			       last_seek_count, play_count, status, last_event, last_session_id, last_seq, last_ts_ms, updated_at
			FROM play_progress WHERE work_key = ? OR (pick_code != '' AND pick_code = ?)
			ORDER BY updated_at DESC LIMIT 1
		`, c, pc)
	} else if pc != "" {
		row = s.db.QueryRow(`
			SELECT work_key, code, pick_code, file_name, source_url, player,
			       position_sec, duration_sec, progress_pct, total_watched, last_watched_sec,
			       last_seek_count, play_count, status, last_event, last_session_id, last_seq, last_ts_ms, updated_at
			FROM play_progress WHERE pick_code = ? ORDER BY updated_at DESC LIMIT 1
		`, pc)
	} else {
		return nil, false
	}
	var r ProgressRecord
	if err := row.Scan(
		&r.WorkKey, &r.Code, &r.PickCode, &r.FileName, &r.SourceURL, &r.Player,
		&r.PositionSec, &r.DurationSec, &r.ProgressPct, &r.TotalWatched, &r.LastWatchedSec,
		&r.LastSeekCount, &r.PlayCount, &r.Status, &r.LastEvent, &r.LastSessionID, &r.LastSeq, &r.LastClientTS, &r.UpdatedAt,
	); err != nil {
		return nil, false
	}
	return &r, true
}

func (s *Store) DeleteWork(workKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := strings.ToUpper(strings.TrimSpace(workKey))
	_, err := s.db.Exec(`DELETE FROM play_progress WHERE work_key = ?`, k)
	if err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM play_sessions WHERE work_key = ?`, k)
	return nil
}

func (s *Store) ClearQuickPreviews() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM play_progress WHERE status = 'quick_preview'`)
	if err != nil {
		return 0, err
	}
	_, _ = s.db.Exec(`DELETE FROM play_sessions WHERE status = 'quick_preview'`)
	return res.RowsAffected()
}

func (s *Store) Stats() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := map[string]int{"total": 0, "inProgress": 0, "completed": 0, "quickPreview": 0, "sessions": 0}
	rows, err := s.db.Query(`SELECT status, COUNT(*) FROM play_progress GROUP BY status`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var k string
			var n int
			if rows.Scan(&k, &n) == nil {
				st["total"] += n
				switch k {
				case "in_progress":
					st["inProgress"] = n
				case "completed":
					st["completed"] = n
				case "quick_preview":
					st["quickPreview"] = n
				}
			}
		}
	}
	var sc int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM play_sessions`).Scan(&sc)
	st["sessions"] = sc
	return st
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	b, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write(b)
}

func newHandler(store *Store) http.Handler {
	mux := http.NewServeMux()
	evHub := newHub()

	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /api/playlog/stream", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		_, _ = io.WriteString(w, "event: connected\ndata: {\"ok\":true}\n\n")
		flusher.Flush()

		ch, unsub := evHub.Subscribe()
		defer unsub()
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ch:
				_, _ = io.WriteString(w, "event: update\ndata: {\"ts\":"+strconv.FormatInt(time.Now().UnixMilli(), 10)+"}\n\n")
				flusher.Flush()
			case <-ticker.C:
				_, _ = io.WriteString(w, ": ping\n\n")
				flusher.Flush()
			}
		}
	})

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, standaloneUIHTML)
	})

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"service": "dbemby-playlog",
			"version": version,
			"stats":   store.Stats(),
			"allocMB": fmt.Sprintf("%.1f", float64(mem.Alloc)/(1024*1024)),
		})
	})

	mux.HandleFunc("POST /api/playlog/report", func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var ev PlayEvent
		if err := json.NewDecoder(io.LimitReader(r.Body, 512*1024)).Decode(&ev); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
			return
		}
		applied, dup, err := store.IngestEvent(ev)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if ev.Event == "close" || ev.Event == "start" {
			log.Printf("PLAYLOG %-5s %s | pos=%.0fs/%.0fs watched=%.0fs seeks=%d (applied=%v dup=%v)",
				strings.ToUpper(ev.Event), normalizeWorkCode(ev.Code, ev.FileName, ev.SourceURL),
				ev.PositionSec, ev.DurationSec, ev.WatchedSec, ev.SeekCount, applied, dup)
		}
		if applied {
			evHub.Notify()
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "applied": applied, "duplicate": dup})
	})

	mux.HandleFunc("POST /api/playlog/batch", func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var body struct {
			Events []PlayEvent `json:"events"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
			return
		}
		// Sort by ClientTSMs + Seq so out-of-order batches always converge cleanly
		sort.SliceStable(body.Events, func(i, j int) bool {
			if body.Events[i].ClientTSMs != body.Events[j].ClientTSMs {
				return body.Events[i].ClientTSMs < body.Events[j].ClientTSMs
			}
			return body.Events[i].Seq < body.Events[j].Seq
		})
		appliedCount := 0
		dupCount := 0
		for _, ev := range body.Events {
			applied, dup, err := store.IngestEvent(ev)
			if err == nil {
				if applied {
					appliedCount++
				}
				if dup {
					dupCount++
				}
			}
		}
		if appliedCount > 0 {
			log.Printf("PLAYLOG BATCH received=%d applied=%d dup=%d", len(body.Events), appliedCount, dupCount)
			evHub.Notify()
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "received": len(body.Events), "applied": appliedCount, "duplicates": dupCount})
	})

	mux.HandleFunc("GET /api/playlog/resume", func(w http.ResponseWriter, r *http.Request) {
		code := r.URL.Query().Get("code")
		pc := r.URL.Query().Get("pickcode")
		if pc == "" {
			pc = r.URL.Query().Get("pickCode")
		}
		rec, ok := store.GetResume(code, pc)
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
	})

	mux.HandleFunc("GET /api/playlog/history", func(w http.ResponseWriter, r *http.Request) {
		status := r.URL.Query().Get("status")
		q := r.URL.Query().Get("q")
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		items := store.ListProgress(status, q, limit)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"stats": store.Stats(),
			"items": items,
		})
	})

	mux.HandleFunc("GET /api/playlog/sessions", func(w http.ResponseWriter, r *http.Request) {
		code := r.URL.Query().Get("code")
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"sessions": store.ListSessions(code, limit),
		})
	})

	mux.HandleFunc("DELETE /api/playlog/history/{key}", func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.PathValue("key"))
		if key == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing key"})
			return
		}
		if err := store.DeleteWork(key); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		evHub.Notify()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /api/playlog/clear-quick", func(w http.ResponseWriter, r *http.Request) {
		n, err := store.ClearQuickPreviews()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		evHub.Notify()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": n})
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func main() {
	host := flag.String("host", "0.0.0.0", "listen host")
	port := flag.Int("port", 11514, "listen port (independent from dbemby-115)")
	dbPath := flag.String("db", "/opt/dbemby-playlog/data/playlog.db", "SQLite DB path")
	flag.Parse()

	store, err := openStore(*dbPath)
	if err != nil {
		log.Fatalf("open playlog db: %v", err)
	}
	defer store.Close()

	srv := &http.Server{
		Addr:              fmt.Sprintf("%s:%d", *host, *port),
		Handler:           newHandler(store),
		ReadHeaderTimeout: 10 * time.Second,
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		log.Printf("dbemby-playlog %s listening on http://%s:%d (db=%s)", version, *host, *port, *dbPath)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen: %v", err)
		}
	}()
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

const standaloneUIHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>dbemby-playlog · 独立播放记录试验台</title>
<style>
  :root {
    --bg: #fafafa; --card: #ffffff; --surface: #f5f5f5; --border: #e5e5e5;
    --fg: #262626; --fg-strong: #171717; --muted: #737373; --primary: #171717; --primary-fg: #fff;
    --ok-bg: #ecfdf5; --ok-fg: #047857; --ok-bd: #a7f3d0;
    --info-bg: #eff6ff; --info-fg: #1d4ed8; --info-bd: #bfdbfe;
    --warn-bg: #fffbeb; --warn-fg: #b45309; --warn-bd: #fde68a;
    --mono: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    --sans: -apple-system, BlinkMacSystemFont, "PingFang SC", "Microsoft YaHei", sans-serif;
  }
  * { box-sizing: border-box; }
  body { margin: 0; background: var(--bg); color: var(--fg); font: 14px/1.5 var(--sans); }
  .wrap { max-width: 1120px; margin: 0 auto; padding: 24px 20px 60px; display: flex; flex-direction: column; gap: 16px; }
  .head { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 12px; }
  .title { font-size: 18px; font-weight: 700; color: var(--fg-strong); display: flex; align-items: center; gap: 10px; }
  .badge { font: 500 11.5px/1 var(--mono); padding: 4px 8px; border-radius: 999px; background: var(--surface); border: 1px solid var(--border); color: var(--muted); }
  .kpis { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 12px; }
  @media (max-width: 720px) { .kpis { grid-template-columns: repeat(2, 1fr); } }
  .kpi { background: var(--card); border: 1px solid var(--border); border-radius: 12px; padding: 14px 16px; }
  .kpi-l { font-size: 12px; color: var(--muted); }
  .kpi-v { font: 700 22px/1.25 var(--mono); color: var(--fg-strong); margin-top: 4px; }
  .card { background: var(--card); border: 1px solid var(--border); border-radius: 12px; padding: 16px; display: flex; flex-direction: column; gap: 12px; }
  .toolbar { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 10px; }
  .row { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
  input { height: 34px; padding: 0 11px; border-radius: 8px; border: 1px solid var(--border); background: #fff; font: 13px var(--sans); min-width: 220px; }
  .tabs { display: inline-flex; background: var(--surface); border: 1px solid var(--border); border-radius: 8px; padding: 2px; gap: 2px; }
  .tab { border: 0; background: transparent; padding: 5px 11px; border-radius: 6px; font: 500 12.5px var(--sans); color: var(--muted); cursor: pointer; }
  .tab.active { background: #fff; color: var(--fg-strong); box-shadow: 0 1px 2px rgba(0,0,0,.06); }
  .btn { height: 32px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--border); background: #fff; color: var(--fg); font: 500 12.5px var(--sans); cursor: pointer; text-decoration: none; display: inline-flex; align-items: center; gap: 5px; }
  .btn:hover { background: var(--surface); }
  .btn-primary { background: var(--primary); color: var(--primary-fg); border-color: var(--primary); }
  .list { display: flex; flex-direction: column; gap: 10px; }
  .item { border: 1px solid var(--border); border-radius: 10px; padding: 12px 14px; display: flex; flex-direction: column; gap: 8px; }
  .item-top { display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap; }
  .code { font: 700 14px/1 var(--mono); color: var(--fg-strong); }
  .pill { font-size: 11.5px; font-weight: 500; padding: 2px 8px; border-radius: 999px; border: 1px solid var(--border); }
  .pill.in_progress { background: var(--info-bg); color: var(--info-fg); border-color: var(--info-bd); }
  .pill.completed { background: var(--ok-bg); color: var(--ok-fg); border-color: var(--ok-bd); }
  .pill.quick_preview { background: var(--warn-bg); color: var(--warn-fg); border-color: var(--warn-bd); }
  .meta { font-size: 12px; color: var(--muted); display: flex; flex-wrap: wrap; gap: 10px; }
  .bar-bg { height: 6px; border-radius: 999px; background: var(--surface); overflow: hidden; }
  .bar-fg { height: 100%; background: var(--primary); border-radius: 999px; }
  .bar-fg.completed { background: #10b981; }
  .bar-fg.quick_preview { background: #f59e0b; }
  .empty { text-align: center; padding: 28px 12px; color: var(--muted); font-size: 13px; }
</style>
</head>
<body>
<div class="wrap">
  <div class="head">
    <div class="title">播放记录试验台 <span class="badge">dbemby-playlog · 独立模块 :11514</span> <span id="ssePill" class="pill in_progress">● 连接中</span></div>
    <div class="row">
      <a class="btn" href="http://192.168.1.164:11513/admin#gallery" target="_blank">返回主服务媒体库</a>
      <button id="refreshBtn" class="btn">刷新</button>
    </div>
  </div>
  <div class="kpis">
    <div class="kpi"><div class="kpi-l">累计记录作品</div><div id="kTotal" class="kpi-v">-</div></div>
    <div class="kpi"><div class="kpi-l">观看中（支持续播）</div><div id="kProg" class="kpi-v">-</div></div>
    <div class="kpi"><div class="kpi-l">已看完 (≥88%)</div><div id="kDone" class="kpi-v">-</div></div>
    <div class="kpi"><div class="kpi-l">快览 / 瞬关 (&lt;12s)</div><div id="kQuick" class="kpi-v">-</div></div>
  </div>
  <div class="card">
    <div class="toolbar">
      <div class="row">
        <input id="qInput" placeholder="搜索番号 / 文件名…" />
        <div class="tabs" id="statusTabs">
          <button class="tab active" data-st="all">全部</button>
          <button class="tab" data-st="in_progress">继续观看</button>
          <button class="tab" data-st="completed">已看完</button>
          <button class="tab" data-st="quick_preview">快览 / 瞬关</button>
        </div>
      </div>
      <div class="row">
        <button id="clearQuickBtn" class="btn">一键清理快览记录</button>
      </div>
    </div>
    <div id="list" class="list"><div class="empty">加载中…</div></div>
  </div>
</div>
<script>
const $ = id => document.getElementById(id);
let curStatus = "all";
const STATUS_LABEL = { in_progress: "观看中", completed: "已看完", quick_preview: "快览 / 瞬关" };
function fmtSec(s) {
  s = Math.max(0, Math.floor(s || 0));
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = s % 60;
  const p = n => String(n).padStart(2, "0");
  return h > 0 ? (h + ":" + p(m) + ":" + p(sec)) : (p(m) + ":" + p(sec));
}
function fmtTime(ms) {
  if (!ms) return "-";
  return new Date(ms).toLocaleString("zh-CN", { hour12: false });
}
async function load() {
  const qs = new URLSearchParams({ status: curStatus, q: $("qInput").value.trim(), limit: "200" });
  const res = await fetch("/api/playlog/history?" + qs).then(r => r.json());
  const st = res.stats || {};
  $("kTotal").textContent = st.total ?? 0;
  $("kProg").textContent = st.inProgress ?? 0;
  $("kDone").textContent = st.completed ?? 0;
  $("kQuick").textContent = st.quickPreview ?? 0;
  const list = $("list");
  list.innerHTML = "";
  const items = res.items || [];
  if (!items.length) {
    list.innerHTML = '<div class="empty">暂无播放记录。用本机 MPV 播放任意 115 影片（即使快进跳转后瞬间关闭）即会自动实时同步到这里。</div>';
    return;
  }
  for (const it of items) {
    const row = document.createElement("div");
    row.className = "item";
    const top = document.createElement("div");
    top.className = "item-top";
    const left = document.createElement("div");
    left.className = "row";
    const code = document.createElement("span");
    code.className = "code";
    code.textContent = it.code || it.workKey;
    const pill = document.createElement("span");
    pill.className = "pill " + it.status;
    pill.textContent = STATUS_LABEL[it.status] || it.status;
    const fn = document.createElement("span");
    fn.style.color = "#737373"; fn.style.fontSize = "12.5px";
    fn.textContent = it.fileName || "";
    left.append(code, pill, fn);

    const right = document.createElement("div");
    right.className = "row";
    if (it.sourceUrl) {
      const a = document.createElement("a");
      a.className = "btn btn-primary";
      a.href = "mpv://" + it.sourceUrl + "#dbemby_mode=new";
      a.textContent = "▶ MPV 续播 (" + fmtSec(it.positionSec) + ")";
      right.append(a);
    }
    const del = document.createElement("button");
    del.className = "btn";
    del.textContent = "删除";
    del.onclick = async () => {
      await fetch("/api/playlog/history/" + encodeURIComponent(it.workKey), { method: "DELETE" });
      load();
    };
    right.append(del);
    top.append(left, right);

    const barBg = document.createElement("div");
    barBg.className = "bar-bg";
    const barFg = document.createElement("div");
    barFg.className = "bar-fg " + it.status;
    barFg.style.width = Math.min(100, Math.max(2, it.progressPct || 0)) + "%";
    barBg.append(barFg);

    const meta = document.createElement("div");
    meta.className = "meta";
    meta.textContent =
      "定位进度: " + fmtSec(it.positionSec) + " / " + fmtSec(it.durationSec) + " (" + (it.progressPct || 0) + "%)" +
      "  ·  实看时长: " + fmtSec(it.lastWatchedSec) + " (累计 " + fmtSec(it.totalWatchedSec) + ")" +
      "  ·  跳转: " + (it.lastSeekCount || 0) + " 次" +
      "  ·  播放次数: " + (it.playCount || 1) +
      "  ·  末事件: " + (it.lastEvent || "-") +
      "  ·  更新: " + fmtTime(it.updatedAt);

    row.append(top, barBg, meta);
    list.append(row);
  }
}
document.querySelectorAll("#statusTabs .tab").forEach(b => b.onclick = () => {
  curStatus = b.dataset.st;
  document.querySelectorAll("#statusTabs .tab").forEach(x => x.classList.toggle("active", x === b));
  load();
});
$("qInput").oninput = () => { clearTimeout(window._t); window._t = setTimeout(load, 200); };
$("refreshBtn").onclick = load;
$("clearQuickBtn").onclick = async () => {
  await fetch("/api/playlog/clear-quick", { method: "POST" });
  load();
};
load();
function connectSSE() {
  const pill = $("ssePill");
  try {
    const es = new EventSource("/api/playlog/stream");
    es.addEventListener("connected", () => { pill.className = "pill completed"; pill.textContent = "● 实时同步中"; });
    es.addEventListener("update", () => { load(); });
    es.onerror = () => { pill.className = "pill quick_preview"; pill.textContent = "● 重连中"; };
  } catch (_) {}
}
connectSSE();
setInterval(load, 20000);
</script>
</body>
</html>`
