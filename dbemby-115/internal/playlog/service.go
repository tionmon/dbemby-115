package playlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"dbemby-115/internal/media"
)

const metaKeyRetention = "playlog_retention_v1"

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

// ProgressRecord summarizes the latest aligned playback state for one work.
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
	CoverURL       string  `json:"coverUrl,omitempty"`
	Title          string  `json:"title,omitempty"`
}

// RetentionConfig controls automatic scheduled deletion of playback logs (daily / weekly / monthly / 5-field cron).
type RetentionConfig struct {
	Enabled          bool   `json:"enabled"`
	Mode             string `json:"mode"`     // off | daily | weekly | monthly | cron
	CronExpr         string `json:"cronExpr"` // standard 5-field cron e.g. "0 4 * * *"
	KeepDays         int    `json:"keepDays"` // 0 = clear all on trigger; >0 = keep recent N days
	LastCleanAt      int64  `json:"lastCleanAt,omitempty"`
	LastCleanDeleted int64  `json:"lastCleanDeleted,omitempty"`
	NextRunAt        int64  `json:"nextRunAt,omitempty"`
	NextRunText      string `json:"nextRunText,omitempty"`
}

// PagedHistoryResult is returned by GET /api/playlog/history to prevent huge DOM renders.
type PagedHistoryResult struct {
	Total      int              `json:"total"`
	Filtered   int              `json:"filtered"`
	Page       int              `json:"page"`
	PageSize   int              `json:"pageSize"`
	TotalPages int              `json:"totalPages"`
	Stats      map[string]int   `json:"stats"`
	Items      []ProgressRecord `json:"items"`
}

// Service manages playback telemetry, instant-close alignment, pagination, SSE updates, and 5-field cron auto-cleanup.
type Service struct {
	store  *media.Store
	db     *sql.DB
	readDB *sql.DB
	mu     sync.Mutex

	subMu sync.Mutex
	subs  map[chan struct{}]struct{}

	retMu         sync.RWMutex
	retention     RetentionConfig
	sched         *CronSchedule
	lastMinuteKey string

	stopOnce sync.Once
	stopCh   chan struct{}
	wg       sync.WaitGroup
	lastPrune int64
}

// PresetCronForMode returns the default 5-field cron expression for a preset cleaning mode.
func PresetCronForMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "daily":
		return "0 4 * * *"
	case "weekly":
		return "0 4 * * 1"
	case "monthly":
		return "0 4 1 * *"
	default:
		return "0 4 * * *"
	}
}

// NewService constructs a Playlog service backed by the main SQLite store and starts the background cron scheduler.
func NewService(store *media.Store) *Service {
	var db, rdb *sql.DB
	if store != nil {
		db = store.DB()
		rdb = store.ReadDB()
	}
	if rdb == nil {
		rdb = db
	}
	s := &Service{
		store:  store,
		db:     db,
		readDB: rdb,
		subs:   make(map[chan struct{}]struct{}),
		stopCh: make(chan struct{}),
		retention: RetentionConfig{
			Enabled:  false,
			Mode:     "off",
			CronExpr: "0 4 * * *",
			KeepDays: 30,
		},
	}
	s.loadRetention()
	if s.db != nil {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.runScheduler()
		}()
	}
	return s
}

// Close stops the background cron scheduler and waits for any running cleanup to finish cleanly.
func (s *Service) Close() {
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()
}

const maxPlaylogSSESubscribers = 64

func (s *Service) Subscribe() (chan struct{}, func()) {
	s.subMu.Lock()
	if len(s.subs) >= maxPlaylogSSESubscribers {
		s.subMu.Unlock()
		return nil, func() {}
	}
	ch := make(chan struct{}, 2)
	s.subs[ch] = struct{}{}
	s.subMu.Unlock()
	return ch, func() {
		s.subMu.Lock()
		delete(s.subs, ch)
		s.subMu.Unlock()
	}
}

func (s *Service) Notify() {
	s.subMu.Lock()
	for ch := range s.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	s.subMu.Unlock()
}

func (s *Service) loadRetention() {
	if s.store == nil {
		return
	}
	raw := strings.TrimSpace(s.store.GetMeta(metaKeyRetention, ""))
	if raw == "" {
		return
	}
	var cfg RetentionConfig
	if json.Unmarshal([]byte(raw), &cfg) != nil {
		return
	}
	s.retMu.Lock()
	defer s.retMu.Unlock()
	s.applyRetentionLocked(cfg)
}

func (s *Service) applyRetentionLocked(cfg RetentionConfig) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	switch mode {
	case "daily", "weekly", "monthly", "cron":
	default:
		mode = "off"
	}
	cfg.Mode = mode
	if mode == "off" {
		cfg.Enabled = false
	}
	if cfg.KeepDays < 0 {
		cfg.KeepDays = 0
	} else if cfg.KeepDays > 3650 {
		cfg.KeepDays = 3650
	}
	expr := strings.TrimSpace(cfg.CronExpr)
	if mode != "cron" && mode != "off" {
		expr = PresetCronForMode(mode)
	}
	if expr == "" {
		expr = "0 4 * * *"
	}
	cfg.CronExpr = expr
	if sc, err := ParseCron5(expr); err == nil {
		s.sched = sc
	} else {
		s.sched = nil
		cfg.Enabled = false
	}
	s.retention = cfg
}

// GetRetention returns the active auto-cleanup schedule including computed next run time.
func (s *Service) GetRetention() RetentionConfig {
	s.retMu.RLock()
	cfg := s.retention
	sc := s.sched
	s.retMu.RUnlock()
	if cfg.Enabled && sc != nil {
		if next, ok := sc.Next(time.Now()); ok {
			cfg.NextRunAt = next.UnixMilli()
			cfg.NextRunText = next.Format("2006-01-02 15:04")
		}
	}
	return cfg
}

// UpdateRetention validates and persists automatic deletion settings.
func (s *Service) UpdateRetention(in RetentionConfig) (RetentionConfig, error) {
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	switch mode {
	case "off", "daily", "weekly", "monthly", "cron":
	default:
		return RetentionConfig{}, fmt.Errorf("无效的清理模式: %q", in.Mode)
	}
	expr := strings.TrimSpace(in.CronExpr)
	if mode == "daily" || mode == "weekly" || mode == "monthly" {
		expr = PresetCronForMode(mode)
	}
	if mode == "cron" || (in.Enabled && mode != "off") {
		if _, err := ParseCron5(expr); err != nil {
			return RetentionConfig{}, err
		}
	}
	if in.KeepDays < 0 {
		in.KeepDays = 0
	} else if in.KeepDays > 3650 {
		in.KeepDays = 3650
	}

	s.retMu.Lock()
	in.Mode = mode
	in.CronExpr = expr
	in.Enabled = mode != "off" && in.Enabled
	in.LastCleanAt = s.retention.LastCleanAt
	in.LastCleanDeleted = s.retention.LastCleanDeleted
	s.applyRetentionLocked(in)
	toSave := s.retention
	s.retMu.Unlock()

	if s.store != nil {
		if b, err := json.Marshal(toSave); err == nil {
			_ = s.store.SetMeta(metaKeyRetention, string(b))
		}
	}
	return s.GetRetention(), nil
}

func (s *Service) runScheduler() {
	s.retMu.Lock()
	if s.lastMinuteKey == "" && s.retention.LastCleanAt > 0 {
		s.lastMinuteKey = time.UnixMilli(s.retention.LastCleanAt).In(time.Local).Format("2006-01-02 15:04")
	}
	s.retMu.Unlock()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case now := <-ticker.C:
			minuteKey := now.In(time.Local).Format("2006-01-02 15:04")
			s.retMu.RLock()
			enabled := s.retention.Enabled
			sc := s.sched
			keepDays := s.retention.KeepDays
			lastMin := s.lastMinuteKey
			s.retMu.RUnlock()
			if !enabled || sc == nil || minuteKey == lastMin {
				continue
			}
			if sc.Matches(now) {
				s.retMu.Lock()
				s.lastMinuteKey = minuteKey
				s.retMu.Unlock()
				n, err := s.CleanByKeepDays(keepDays)
				if err != nil {
					log.Printf("PLAYLOG auto-clean error: %v", err)
				} else {
					log.Printf("PLAYLOG auto-clean triggered (cron=%q keepDays=%d) -> deleted=%d", sc.Expr, keepDays, n)
				}
			}
		}
	}
}

// CleanByKeepDays deletes playback records older than keepDays (or all records when keepDays <= 0).
func (s *Service) CleanByKeepDays(keepDays int) (int64, error) {
	var deleted int64
	var err error
	if keepDays <= 0 {
		deleted, err = s.ClearAll()
	} else {
		cutoffMs := time.Now().AddDate(0, 0, -keepDays).UnixMilli()
		s.mu.Lock()
		res, e := s.db.Exec(`DELETE FROM play_progress WHERE updated_at < ?`, cutoffMs)
		if e == nil {
			deleted, _ = res.RowsAffected()
			_, _ = s.db.Exec(`DELETE FROM play_sessions WHERE updated_at < ?`, cutoffMs)
		}
		err = e
		s.mu.Unlock()
		if err == nil && deleted > 0 {
			s.Notify()
		}
	}
	if err == nil {
		s.retMu.Lock()
		s.retention.LastCleanAt = time.Now().UnixMilli()
		s.retention.LastCleanDeleted = deleted
		snap := s.retention
		s.retMu.Unlock()
		if s.store != nil {
			if b, mErr := json.Marshal(snap); mErr == nil {
				_ = s.store.SetMeta(metaKeyRetention, string(b))
			}
		}
	}
	return deleted, err
}

var reCodeExtract = regexp.MustCompile(`(?i)(?:^|[^A-Z0-9])(FC2[-_]?PPV[-_]?\d{5,8}|[0-9]{0,3}[A-Z]{2,6}[-_]\d{2,6})(?:$|[^A-Z0-9])`)

func sanitizePlaySourceURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 2048 {
		return ""
	}
	if strings.ContainsAny(s, "\r\n\x00") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return ""
	}
	if u.Host == "" {
		return ""
	}
	return s
}

func normalizeWorkCode(rawCode, fileName, sourceURL string) string {
	// 1. Try genuine code extraction first across all candidates so raw filenames/URLs never masquerade as codes.
	for _, cand := range []string{rawCode, fileName, sourceURL} {
		s := strings.TrimSpace(cand)
		if s == "" {
			continue
		}
		if ext := media.ExtractCode(s); ext != "" {
			return ext
		}
		if m := reCodeExtract.FindStringSubmatch(s); len(m) >= 2 {
			return strings.ToUpper(strings.ReplaceAll(m[1], "_", "-"))
		}
	}
	// 2. Fall back to explicit rawCode (only if caller actually sent a code, never raw sourceURL).
	if clean := media.NormalizeCode(rawCode); clean != "" && len(clean) <= 64 {
		return clean
	}
	if clean := strings.ToUpper(strings.TrimSpace(rawCode)); clean != "" && len(clean) <= 64 {
		return clean
	}
	return ""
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
	if durSec > 30 && watchedSec >= 20 && (pct >= 88.0 || (durSec >= 600 && (durSec-posSec) <= 90)) {
		return "completed", pct
	}
	if watchedSec < 12.0 {
		return "quick_preview", pct
	}
	return "in_progress", pct
}

var playlogFileReplacer = strings.NewReplacer("\r", "", "\n", "")

func preparePlayEvent(ev PlayEvent, now int64) (PlayEvent, string, error) {
	if ev.ClientTSMs <= 0 {
		ev.ClientTSMs = now
	} else {
		const maxPastMs = int64(7 * 24 * time.Hour / time.Millisecond)
		const maxFutureMs = int64(5 * time.Minute / time.Millisecond)
		if ev.ClientTSMs < now-maxPastMs {
			ev.ClientTSMs = now - maxPastMs
		} else if ev.ClientTSMs > now+maxFutureMs {
			ev.ClientTSMs = now + maxFutureMs
		}
	}
	if strings.TrimSpace(ev.Player) == "" {
		ev.Player = "mpv"
	} else if len(ev.Player) > 32 {
		ev.Player = ev.Player[:32]
	}
	ev.PickCode = strings.TrimSpace(ev.PickCode)
	if len(ev.PickCode) > 64 {
		ev.PickCode = ev.PickCode[:64]
	}
	ev.FileName = playlogFileReplacer.Replace(strings.TrimSpace(ev.FileName))
	if len(ev.FileName) > 512 {
		ev.FileName = ev.FileName[:512]
	}
	ev.SourceURL = sanitizePlaySourceURL(ev.SourceURL)
	ev.Code = normalizeWorkCode(ev.Code, ev.FileName, ev.SourceURL)
	if ev.Code == "" && ev.PickCode == "" && ev.FileName == "" {
		return ev, "", fmt.Errorf("code or pickCode is required")
	}
	workKey := ev.Code
	if workKey == "" {
		workKey = ev.PickCode
	}
	if workKey == "" {
		workKey = ev.FileName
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
	return ev, workKey, nil
}

type playlogTxStmts struct {
	seenIns     *sql.Stmt
	sessSel     *sql.Stmt
	sessUpd     *sql.Stmt
	sessIns     *sql.Stmt
	progSel     *sql.Stmt
	progUpdOld  *sql.Stmt
	progUpdKeep *sql.Stmt
	progUpdFull *sql.Stmt
	progIns     *sql.Stmt
}

func preparePlaylogTxStmts(tx *sql.Tx) (*playlogTxStmts, error) {
	p := &playlogTxStmts{}
	var err error
	if p.seenIns, err = tx.Prepare(`INSERT OR IGNORE INTO seen_events(event_id, created_at) VALUES(?, ?)`); err != nil {
		p.Close()
		return nil, err
	}
	if p.sessSel, err = tx.Prepare(`SELECT last_seq, last_ts_ms, watched_sec, max_pos_sec, seek_count FROM play_sessions WHERE session_id = ?`); err != nil {
		p.Close()
		return nil, err
	}
	if p.sessUpd, err = tx.Prepare(`
		UPDATE play_sessions SET
			position_sec = ?, duration_sec = CASE WHEN ? > 0 THEN ? ELSE duration_sec END,
			max_pos_sec = ?, watched_sec = ?, seek_count = ?,
			status = ?, last_event = ?, last_seq = ?, last_ts_ms = ?, updated_at = ?
		WHERE session_id = ?
	`); err != nil {
		p.Close()
		return nil, err
	}
	if p.sessIns, err = tx.Prepare(`
		INSERT INTO play_sessions(
			session_id, work_key, code, pick_code, file_name, player,
			position_sec, duration_sec, max_pos_sec, watched_sec, seek_count,
			status, last_event, last_seq, last_ts_ms, started_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`); err != nil {
		p.Close()
		return nil, err
	}
	if p.progSel, err = tx.Prepare(`SELECT last_session_id, last_seq, last_ts_ms, total_watched, play_count, duration_sec, position_sec FROM play_progress WHERE work_key = ?`); err != nil {
		p.Close()
		return nil, err
	}
	if p.progUpdOld, err = tx.Prepare(`UPDATE play_progress SET total_watched = ?, play_count = ?, updated_at = ? WHERE work_key = ?`); err != nil {
		p.Close()
		return nil, err
	}
	if p.progUpdKeep, err = tx.Prepare(`
		UPDATE play_progress SET
			play_count = ?, last_event = ?, last_session_id = ?, last_seq = ?, last_ts_ms = ?, updated_at = ?
		WHERE work_key = ?
	`); err != nil {
		p.Close()
		return nil, err
	}
	if p.progUpdFull, err = tx.Prepare(`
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
	`); err != nil {
		p.Close()
		return nil, err
	}
	if p.progIns, err = tx.Prepare(`
		INSERT INTO play_progress(
			work_key, code, pick_code, file_name, source_url, player,
			position_sec, duration_sec, progress_pct, total_watched, last_watched_sec,
			last_seek_count, play_count, status, last_event, last_session_id, last_seq, last_ts_ms, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (p *playlogTxStmts) Close() {
	for _, st := range []*sql.Stmt{p.seenIns, p.sessSel, p.sessUpd, p.sessIns, p.progSel, p.progUpdOld, p.progUpdKeep, p.progUpdFull, p.progIns} {
		if st != nil {
			_ = st.Close()
		}
	}
}

func ingestPreparedEvent(st *playlogTxStmts, ev PlayEvent, workKey string, now int64) (bool, bool, error) {
	if eid := strings.TrimSpace(ev.EventID); eid != "" {
		res, err := st.seenIns.Exec(eid, now)
		if err != nil {
			return false, false, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return false, true, nil
		}
	}

	var (
		prevSessSeq     int64
		prevSessTS      int64
		prevSessWatched float64
		prevSessMaxPos  float64
		prevSessSeeks   int
		sessExists      bool
	)
	if err := st.sessSel.QueryRow(ev.SessionID).Scan(&prevSessSeq, &prevSessTS, &prevSessWatched, &prevSessMaxPos, &prevSessSeeks); err == nil {
		sessExists = true
		if ev.Seq < prevSessSeq || (ev.Seq == prevSessSeq && ev.ClientTSMs < prevSessTS) {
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

	var err error
	if sessExists {
		_, err = st.sessUpd.Exec(
			ev.PositionSec, ev.DurationSec, ev.DurationSec, effMaxPos, effWatched, effSeeks,
			sessStatus, ev.Event, ev.Seq, ev.ClientTSMs, now, ev.SessionID,
		)
	} else {
		_, err = st.sessIns.Exec(
			ev.SessionID, workKey, ev.Code, ev.PickCode, ev.FileName, ev.Player,
			ev.PositionSec, ev.DurationSec, effMaxPos, effWatched, effSeeks,
			sessStatus, ev.Event, ev.Seq, ev.ClientTSMs, ev.ClientTSMs, now,
		)
	}
	if err != nil {
		return false, false, err
	}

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
	if err := st.progSel.QueryRow(workKey).Scan(&curLastSess, &curLastSeq, &curLastTS, &curTotalWatch, &curPlayCount, &curDuration, &curPos); err == nil {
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
			_, err = st.progUpdOld.Exec(newTotalWatch, newPlayCount, now, workKey)
			return err == nil, false, err
		}
		// Preserve existing resume position (>=15s) when a fresh "start" event arrives before resume completes
		// (e.g. slow 1.5s resume lookup timeout at 2.5s), or on instant un-seeked close.
		preservePos := ((ev.Event == "start" && (ev.PositionSec < 2 || effWatched < 5)) || (ev.Event == "close" && effSeeks == 0 && effWatched < 2 && ev.PositionSec < 2)) && curPos >= 15
		if preservePos {
			_, err = st.progUpdKeep.Exec(newPlayCount, ev.Event, ev.SessionID, ev.Seq, ev.ClientTSMs, now, workKey)
			return err == nil, false, err
		}
		effDur := ev.DurationSec
		if effDur <= 0 {
			effDur = curDuration
		}
		workStatus, workPct := classifyStatus(ev.PositionSec, effDur, math.Max(effWatched, newTotalWatch))
		_, err = st.progUpdFull.Exec(
			ev.PickCode, ev.PickCode, ev.FileName, ev.FileName, ev.SourceURL, ev.SourceURL,
			ev.Player, ev.PositionSec, effDur, workPct, newTotalWatch, effWatched, effSeeks,
			newPlayCount, workStatus, ev.Event, ev.SessionID, ev.Seq, ev.ClientTSMs, now, workKey,
		)
	} else {
		_, err = st.progIns.Exec(
			workKey, ev.Code, ev.PickCode, ev.FileName, ev.SourceURL, ev.Player,
			ev.PositionSec, ev.DurationSec, pct, effWatched, effWatched,
			effSeeks, 1, sessStatus, ev.Event, ev.SessionID, ev.Seq, ev.ClientTSMs, now,
		)
	}
	if err != nil {
		return false, false, err
	}
	return true, false, nil
}

// IngestEvent records one player event with idempotent deduplication, seq out-of-order protection, and start(pos=0) preservation.
func (s *Service) IngestEvent(ev PlayEvent) (bool, bool, error) {
	if s.db == nil {
		return false, false, fmt.Errorf("playlog store unavailable")
	}
	now := time.Now().UnixMilli()
	prep, workKey, err := preparePlayEvent(ev, now)
	if err != nil {
		return false, false, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return false, false, err
	}
	defer func() { _ = tx.Rollback() }()

	stmts, err := preparePlaylogTxStmts(tx)
	if err != nil {
		return false, false, err
	}
	defer stmts.Close()

	applied, dup, err := ingestPreparedEvent(stmts, prep, workKey, now)
	if err != nil {
		return false, false, err
	}
	if now-s.lastPrune > 10*60*1000 {
		s.lastPrune = now
		_, _ = tx.Exec(`DELETE FROM seen_events WHERE created_at < ?`, now-30*24*3600*1000)
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return applied, dup, nil
}

// IngestBatch ingests up to 200 player events inside a SINGLE prepared SQLite transaction (20-50x faster than N separate commits).
func (s *Service) IngestBatch(events []PlayEvent) (int, int, error) {
	if s.db == nil {
		return 0, 0, fmt.Errorf("playlog store unavailable")
	}
	if len(events) == 0 {
		return 0, 0, nil
	}
	now := time.Now().UnixMilli()
	type readyEvent struct {
		ev      PlayEvent
		workKey string
	}
	ready := make([]readyEvent, 0, len(events))
	for _, raw := range events {
		if prep, wk, err := preparePlayEvent(raw, now); err == nil {
			ready = append(ready, readyEvent{ev: prep, workKey: wk})
		}
	}
	if len(ready) == 0 {
		return 0, 0, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	stmts, err := preparePlaylogTxStmts(tx)
	if err != nil {
		return 0, 0, err
	}
	defer stmts.Close()

	appliedCount := 0
	dupCount := 0
	for _, item := range ready {
		applied, dup, iErr := ingestPreparedEvent(stmts, item.ev, item.workKey, now)
		if iErr != nil {
			continue
		}
		if applied {
			appliedCount++
		}
		if dup {
			dupCount++
		}
	}
	if now-s.lastPrune > 10*60*1000 {
		s.lastPrune = now
		_, _ = tx.Exec(`DELETE FROM seen_events WHERE created_at < ?`, now-30*24*3600*1000)
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return appliedCount, dupCount, nil
}

// ListProgressPaged pushes status/search filtering and LIMIT/OFFSET directly into SQLite on the concurrent read pool.
func (s *Service) ListProgressPaged(statusFilter, query string, page, pageSize int) PagedHistoryResult {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	stats := s.Stats()
	if s.readDB == nil {
		return PagedHistoryResult{Total: stats["total"], Page: 1, PageSize: pageSize, TotalPages: 1, Stats: stats, Items: []ProgressRecord{}}
	}

	var where []string
	var args []any
	f := strings.ToLower(strings.TrimSpace(statusFilter))
	if f != "" && f != "all" {
		if f == "meaningful" {
			where = append(where, `status != 'quick_preview'`)
		} else {
			where = append(where, `status = ?`)
			args = append(args, f)
		}
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q != "" {
		like := "%" + q + "%"
		where = append(where, `(LOWER(code) LIKE ? OR LOWER(file_name) LIKE ? OR LOWER(pick_code) LIKE ?)`)
		args = append(args, like, like, like)
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	var filtered int
	_ = s.readDB.QueryRow(`SELECT COUNT(*) FROM play_progress`+whereSQL, args...).Scan(&filtered)

	totalPages := (filtered + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}
	offset := (page - 1) * pageSize

	pageArgs := append(append([]any(nil), args...), pageSize, offset)
	rows, err := s.readDB.Query(`
		SELECT work_key, code, pick_code, file_name, source_url, player,
		       position_sec, duration_sec, progress_pct, total_watched, last_watched_sec,
		       last_seek_count, play_count, status, last_event, last_session_id, last_seq, last_ts_ms, updated_at
		FROM play_progress`+whereSQL+` ORDER BY updated_at DESC LIMIT ? OFFSET ?`, pageArgs...)
	pageItems := make([]ProgressRecord, 0, pageSize)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var r ProgressRecord
			if scanErr := rows.Scan(
				&r.WorkKey, &r.Code, &r.PickCode, &r.FileName, &r.SourceURL, &r.Player,
				&r.PositionSec, &r.DurationSec, &r.ProgressPct, &r.TotalWatched, &r.LastWatchedSec,
				&r.LastSeekCount, &r.PlayCount, &r.Status, &r.LastEvent, &r.LastSessionID, &r.LastSeq, &r.LastClientTS, &r.UpdatedAt,
			); scanErr == nil {
				pageItems = append(pageItems, r)
			}
		}
	}

	// Hydrate cover direct URL & title from O(1) RAM work_metadata cache (zero SQLite roundtrips).
	if s.store != nil {
		for i := range pageItems {
			if m, ok := s.store.GetWorkMetadata(pageItems[i].Code); ok {
				pageItems[i].CoverURL = m.CoverURL
				if m.TitleZh != "" {
					pageItems[i].Title = m.TitleZh
				} else {
					pageItems[i].Title = m.Title
				}
			}
		}
	}

	return PagedHistoryResult{
		Total:      stats["total"],
		Filtered:   filtered,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
		Stats:      stats,
		Items:      pageItems,
	}
}

func scanProgressRow(row *sql.Row) (*ProgressRecord, bool) {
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

func scanProgressRows(rows *sql.Rows) (*ProgressRecord, bool) {
	var r ProgressRecord
	if err := rows.Scan(
		&r.WorkKey, &r.Code, &r.PickCode, &r.FileName, &r.SourceURL, &r.Player,
		&r.PositionSec, &r.DurationSec, &r.ProgressPct, &r.TotalWatched, &r.LastWatchedSec,
		&r.LastSeekCount, &r.PlayCount, &r.Status, &r.LastEvent, &r.LastSessionID, &r.LastSeq, &r.LastClientTS, &r.UpdatedAt,
	); err != nil {
		return nil, false
	}
	return &r, true
}

// GetResumeBatch resolves progress records for up to N codes (+ optional pickCodes) in at most 2 IN queries,
// eliminating the 100~200 query N+1 storm on POST /api/work/status/batch.
func (s *Service) GetResumeBatch(codes []string, pickCodesByCode map[string]string) map[string]*ProgressRecord {
	out := make(map[string]*ProgressRecord)
	if s.readDB == nil || len(codes) == 0 {
		return out
	}
	workKeys := make([]string, 0, len(codes))
	seenWK := make(map[string]struct{}, len(codes))
	wkToCodes := make(map[string][]string, len(codes))
	for _, raw := range codes {
		wk := normalizeWorkCode(raw, "", "")
		if wk == "" {
			continue
		}
		wkToCodes[wk] = append(wkToCodes[wk], raw)
		if _, dup := seenWK[wk]; !dup {
			seenWK[wk] = struct{}{}
			workKeys = append(workKeys, wk)
		}
	}
	if len(workKeys) > 0 {
		ph := strings.Repeat("?,", len(workKeys))
		ph = ph[:len(ph)-1]
		args := make([]any, len(workKeys))
		for i, wk := range workKeys {
			args[i] = wk
		}
		if rows, err := s.readDB.Query(`
			SELECT work_key, code, pick_code, file_name, source_url, player,
			       position_sec, duration_sec, progress_pct, total_watched, last_watched_sec,
			       last_seek_count, play_count, status, last_event, last_session_id, last_seq, last_ts_ms, updated_at
			FROM play_progress WHERE work_key IN (`+ph+`)
		`, args...); err == nil {
			for rows.Next() {
				if rec, ok := scanProgressRows(rows); ok {
					for _, origCode := range wkToCodes[rec.WorkKey] {
						out[origCode] = rec
					}
				}
			}
			_ = rows.Close()
		}
	}
	// Fallback batch lookup by pick_code ONLY for unmatched codes that have a pickCode.
	if len(pickCodesByCode) > 0 {
		pcs := make([]string, 0, len(pickCodesByCode))
		seenPC := make(map[string]struct{}, len(pickCodesByCode))
		pcToCodes := make(map[string][]string)
		for code, pc := range pickCodesByCode {
			if _, matched := out[code]; matched {
				continue
			}
			pc = strings.TrimSpace(pc)
			if pc == "" {
				continue
			}
			pcToCodes[pc] = append(pcToCodes[pc], code)
			if _, dup := seenPC[pc]; !dup {
				seenPC[pc] = struct{}{}
				pcs = append(pcs, pc)
			}
		}
		if len(pcs) > 0 {
			ph := strings.Repeat("?,", len(pcs))
			ph = ph[:len(ph)-1]
			args := make([]any, len(pcs))
			for i, pc := range pcs {
				args[i] = pc
			}
			if rows, err := s.readDB.Query(`
				SELECT work_key, code, pick_code, file_name, source_url, player,
				       position_sec, duration_sec, progress_pct, total_watched, last_watched_sec,
				       last_seek_count, play_count, status, last_event, last_session_id, last_seq, last_ts_ms, updated_at
				FROM play_progress WHERE pick_code IN (`+ph+`) ORDER BY updated_at DESC
			`, args...); err == nil {
				for rows.Next() {
					if rec, ok := scanProgressRows(rows); ok {
						for _, origCode := range pcToCodes[rec.PickCode] {
							if _, already := out[origCode]; !already {
								out[origCode] = rec
							}
						}
					}
				}
				_ = rows.Close()
			}
		}
	}
	return out
}

func (s *Service) GetResume(code, pickCode string) (*ProgressRecord, bool) {
	if s.readDB == nil {
		return nil, false
	}
	c := normalizeWorkCode(code, "", "")
	pc := strings.TrimSpace(pickCode)
	// Step 1: O(log N) primary-key lookup by work_key (avoids OR full-table scan).
	if c != "" {
		if rec, ok := scanProgressRow(s.readDB.QueryRow(`
			SELECT work_key, code, pick_code, file_name, source_url, player,
			       position_sec, duration_sec, progress_pct, total_watched, last_watched_sec,
			       last_seek_count, play_count, status, last_event, last_session_id, last_seq, last_ts_ms, updated_at
			FROM play_progress WHERE work_key = ? LIMIT 1
		`, c)); ok {
			return rec, true
		}
	}
	// Step 2: Indexed fallback lookup by pick_code (idx_progress_pick_code).
	if pc != "" {
		return scanProgressRow(s.readDB.QueryRow(`
			SELECT work_key, code, pick_code, file_name, source_url, player,
			       position_sec, duration_sec, progress_pct, total_watched, last_watched_sec,
			       last_seek_count, play_count, status, last_event, last_session_id, last_seq, last_ts_ms, updated_at
			FROM play_progress WHERE pick_code = ? ORDER BY updated_at DESC LIMIT 1
		`, pc))
	}
	return nil, false
}

func (s *Service) DeleteWork(workKey string) error {
	if s.db == nil {
		return nil
	}
	s.mu.Lock()
	raw := strings.TrimSpace(workKey)
	upper := strings.ToUpper(raw)
	_, err := s.db.Exec(`DELETE FROM play_progress WHERE work_key = ? OR work_key = ?`, raw, upper)
	if err == nil {
		_, _ = s.db.Exec(`DELETE FROM play_sessions WHERE work_key = ? OR work_key = ?`, raw, upper)
	}
	s.mu.Unlock()
	if err == nil {
		s.Notify()
	}
	return err
}

func (s *Service) ClearQuickPreviews() (int64, error) {
	s.mu.Lock()
	res, err := s.db.Exec(`DELETE FROM play_progress WHERE status = 'quick_preview'`)
	var n int64
	if err == nil {
		n, _ = res.RowsAffected()
		_, _ = s.db.Exec(`DELETE FROM play_sessions WHERE status = 'quick_preview'`)
	}
	s.mu.Unlock()
	if err == nil {
		s.Notify()
	}
	return n, err
}

// ClearAll deletes every playback history record and session (one-click wipe).
func (s *Service) ClearAll() (int64, error) {
	s.mu.Lock()
	res, err := s.db.Exec(`DELETE FROM play_progress`)
	var n int64
	if err == nil {
		n, _ = res.RowsAffected()
		_, _ = s.db.Exec(`DELETE FROM play_sessions`)
		_, _ = s.db.Exec(`DELETE FROM seen_events`)
	}
	s.mu.Unlock()
	if err == nil {
		s.Notify()
	}
	return n, err
}

func (s *Service) Stats() map[string]int {
	st := map[string]int{"total": 0, "inProgress": 0, "completed": 0, "quickPreview": 0, "sessions": 0}
	if s.readDB == nil {
		return st
	}
	rows, err := s.readDB.Query(`SELECT status, COUNT(*) FROM play_progress GROUP BY status`)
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
	_ = s.readDB.QueryRow(`SELECT COUNT(*) FROM play_sessions`).Scan(&sc)
	st["sessions"] = sc
	return st
}

// Ensure context import is reserved for future graceful cancellation hooks.
var _ context.Context
