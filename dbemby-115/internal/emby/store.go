package emby

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"dbemby-115/internal/media"
)

// ItemRecord tracks a work's STRM & Emby library synchronization state.
type ItemRecord struct {
	Code          string   `json:"code"`
	EmbyItemID    string   `json:"embyItemId,omitempty"`
	ServerID      string   `json:"serverId,omitempty"`
	StrmDir       string   `json:"strmDir,omitempty"`
	StrmFiles     []string `json:"strmFiles,omitempty"`
	TrailerURL    string   `json:"trailerUrl,omitempty"`
	Title         string   `json:"title,omitempty"`
	ScrapedSource string   `json:"scrapedSource,omitempty"`
	MediaInfo     string   `json:"mediaInfo,omitempty"`
	Status        string   `json:"status"` // scraping | scraped | pending_115 | scanning | ready | error
	ErrorMessage  string   `json:"errorMessage,omitempty"`
	LastElapsedMs int64    `json:"lastElapsedMs,omitempty"`
	UpdatedAt     int64    `json:"updatedAt"`
}

// ItemStatusView is a lightweight status badge payload returned in batch lookups.
type ItemStatusView struct {
	InEmby     bool   `json:"inEmby"`
	Status     string `json:"status,omitempty"`
	EmbyItemID string `json:"embyItemId,omitempty"`
	ServerID   string `json:"serverId,omitempty"`
	EmbyURL    string `json:"embyUrl,omitempty"`
	Title      string `json:"title,omitempty"`
	UpdatedAt  int64  `json:"updatedAt,omitempty"`
}

// StoreStats summarizes Emby index coverage.
type StoreStats struct {
	Total   int `json:"total"`
	Ready   int `json:"ready"`
	Pending int `json:"pending"`
	Errors  int `json:"errors"`
}

// Store manages the emby_items SQLite table with an O(1) RAM mirror.
type Store struct {
	db      *sql.DB
	readDB  *sql.DB
	writeMu sync.Mutex

	mu      sync.RWMutex
	byCanon map[string]ItemRecord
}

func NewStore(writeDB, readDB *sql.DB) (*Store, error) {
	if readDB == nil {
		readDB = writeDB
	}
	s := &Store{
		db:      writeDB,
		readDB:  readDB,
		byCanon: make(map[string]ItemRecord),
	}
	if writeDB != nil {
		schema := `
		CREATE TABLE IF NOT EXISTS emby_items (
			code            TEXT PRIMARY KEY,
			emby_item_id    TEXT NOT NULL DEFAULT '',
			server_id       TEXT NOT NULL DEFAULT '',
			strm_dir        TEXT NOT NULL DEFAULT '',
			strm_files_json TEXT NOT NULL DEFAULT '[]',
			trailer_url     TEXT NOT NULL DEFAULT '',
			title           TEXT NOT NULL DEFAULT '',
			scraped_source  TEXT NOT NULL DEFAULT '',
			media_info      TEXT NOT NULL DEFAULT '',
			status          TEXT NOT NULL DEFAULT 'ready',
			error_msg       TEXT NOT NULL DEFAULT '',
			last_elapsed_ms INTEGER NOT NULL DEFAULT 0,
			updated_at      INTEGER NOT NULL DEFAULT 0
		);
		CREATE INDEX IF NOT EXISTS idx_emby_items_status ON emby_items(status);
		CREATE INDEX IF NOT EXISTS idx_emby_items_updated ON emby_items(updated_at DESC);
		`
		if _, err := writeDB.Exec(schema); err != nil {
			return nil, err
		}
		_, _ = writeDB.Exec(`ALTER TABLE emby_items ADD COLUMN media_info TEXT NOT NULL DEFAULT ''`)
		if err := s.reload(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) reload() error {
	if s.readDB == nil {
		return nil
	}
	rows, err := s.readDB.Query(`SELECT code, emby_item_id, server_id, strm_dir, strm_files_json, trailer_url, title, scraped_source, media_info, status, error_msg, last_elapsed_ms, updated_at FROM emby_items`)
	if err != nil {
		return err
	}
	defer rows.Close()

	next := make(map[string]ItemRecord)
	for rows.Next() {
		var rec ItemRecord
		var filesJSON string
		if err := rows.Scan(
			&rec.Code, &rec.EmbyItemID, &rec.ServerID, &rec.StrmDir,
			&filesJSON, &rec.TrailerURL, &rec.Title, &rec.ScrapedSource, &rec.MediaInfo,
			&rec.Status, &rec.ErrorMessage, &rec.LastElapsedMs, &rec.UpdatedAt,
		); err != nil {
			continue
		}
		_ = json.Unmarshal([]byte(filesJSON), &rec.StrmFiles)
		canon := media.CanonicalCodeKey(rec.Code)
		if canon != "" {
			next[canon] = rec
		}
	}
	s.mu.Lock()
	s.byCanon = next
	s.mu.Unlock()
	return rows.Err()
}

func (s *Store) Get(rawCode string) (ItemRecord, bool) {
	norm := media.NormalizeCode(rawCode)
	canon := media.CanonicalCodeKey(norm)
	if canon == "" {
		return ItemRecord{}, false
	}
	s.mu.RLock()
	rec, ok := s.byCanon[canon]
	s.mu.RUnlock()
	if !ok {
		return ItemRecord{}, false
	}
	if len(rec.StrmFiles) > 0 {
		rec.StrmFiles = append([]string(nil), rec.StrmFiles...)
	}
	return rec, true
}

func (s *Store) LookupBatch(codes []string) map[string]ItemRecord {
	out := make(map[string]ItemRecord, len(codes))
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, raw := range codes {
		norm := media.NormalizeCode(raw)
		canon := media.CanonicalCodeKey(norm)
		if canon == "" {
			continue
		}
		if rec, ok := s.byCanon[canon]; ok {
			if len(rec.StrmFiles) > 0 {
				rec.StrmFiles = append([]string(nil), rec.StrmFiles...)
			}
			out[norm] = rec
		}
	}
	return out
}

func (s *Store) Upsert(rec ItemRecord) error {
	norm := media.NormalizeCode(rec.Code)
	if norm == "" {
		return nil
	}
	rec.Code = norm
	if rec.UpdatedAt == 0 {
		rec.UpdatedAt = time.Now().UnixMilli()
	}
	if rec.Status == "" {
		rec.Status = "ready"
	}
	filesJSON, _ := json.Marshal(rec.StrmFiles)
	if len(filesJSON) == 0 {
		filesJSON = []byte("[]")
	}

	if s.db != nil {
		s.writeMu.Lock()
		_, err := s.db.Exec(`
			INSERT INTO emby_items (code, emby_item_id, server_id, strm_dir, strm_files_json, trailer_url, title, scraped_source, media_info, status, error_msg, last_elapsed_ms, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(code) DO UPDATE SET
				emby_item_id = CASE WHEN excluded.emby_item_id <> '' THEN excluded.emby_item_id ELSE emby_items.emby_item_id END,
				server_id = CASE WHEN excluded.server_id <> '' THEN excluded.server_id ELSE emby_items.server_id END,
				strm_dir = CASE WHEN excluded.strm_dir <> '' THEN excluded.strm_dir ELSE emby_items.strm_dir END,
				strm_files_json = CASE WHEN excluded.strm_files_json <> '[]' THEN excluded.strm_files_json ELSE emby_items.strm_files_json END,
				trailer_url = CASE WHEN excluded.trailer_url <> '' THEN excluded.trailer_url ELSE emby_items.trailer_url END,
				title = CASE WHEN excluded.title <> '' THEN excluded.title ELSE emby_items.title END,
				scraped_source = CASE WHEN excluded.scraped_source <> '' THEN excluded.scraped_source ELSE emby_items.scraped_source END,
				media_info = CASE WHEN excluded.media_info <> '' THEN excluded.media_info ELSE emby_items.media_info END,
				status = excluded.status,
				error_msg = excluded.error_msg,
				last_elapsed_ms = CASE WHEN excluded.last_elapsed_ms > 0 THEN excluded.last_elapsed_ms ELSE emby_items.last_elapsed_ms END,
				updated_at = excluded.updated_at
		`, rec.Code, rec.EmbyItemID, rec.ServerID, rec.StrmDir, string(filesJSON), rec.TrailerURL, rec.Title, rec.ScrapedSource, rec.MediaInfo, rec.Status, rec.ErrorMessage, rec.LastElapsedMs, rec.UpdatedAt)
		s.writeMu.Unlock()
		if err != nil {
			return err
		}
	}

	canon := media.CanonicalCodeKey(norm)
	s.mu.Lock()
	if prev, ok := s.byCanon[canon]; ok {
		if rec.EmbyItemID == "" {
			rec.EmbyItemID = prev.EmbyItemID
		}
		if rec.ServerID == "" {
			rec.ServerID = prev.ServerID
		}
		if rec.StrmDir == "" {
			rec.StrmDir = prev.StrmDir
		}
		if len(rec.StrmFiles) == 0 {
			rec.StrmFiles = prev.StrmFiles
		}
		if rec.TrailerURL == "" {
			rec.TrailerURL = prev.TrailerURL
		}
		if rec.Title == "" {
			rec.Title = prev.Title
		}
		if rec.ScrapedSource == "" {
			rec.ScrapedSource = prev.ScrapedSource
		}
		if rec.MediaInfo == "" {
			rec.MediaInfo = prev.MediaInfo
		}
		if rec.LastElapsedMs == 0 {
			rec.LastElapsedMs = prev.LastElapsedMs
		}
	}
	s.byCanon[canon] = rec
	s.mu.Unlock()
	return nil
}

func (s *Store) Delete(rawCode string) error {
	norm := media.NormalizeCode(rawCode)
	canon := media.CanonicalCodeKey(norm)
	if canon == "" {
		return nil
	}
	s.mu.Lock()
	prev, ok := s.byCanon[canon]
	delete(s.byCanon, canon)
	s.mu.Unlock()
	if s.db != nil {
		delCode := norm
		if ok && prev.Code != "" {
			delCode = prev.Code
		}
		s.writeMu.Lock()
		_, err := s.db.Exec(`DELETE FROM emby_items WHERE code = ?`, delCode)
		s.writeMu.Unlock()
		return err
	}
	return nil
}

func (s *Store) List(query string, limit int) []ItemRecord {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := strings.ToLower(strings.TrimSpace(query))
	s.mu.RLock()
	out := make([]ItemRecord, 0, len(s.byCanon))
	for _, rec := range s.byCanon {
		if q != "" {
			if !strings.Contains(strings.ToLower(rec.Code), q) &&
				!strings.Contains(strings.ToLower(rec.Title), q) &&
				!strings.Contains(strings.ToLower(rec.Status), q) {
				continue
			}
		}
		if len(rec.StrmFiles) > 0 {
			rec.StrmFiles = append([]string(nil), rec.StrmFiles...)
		}
		out = append(out, rec)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].Code < out[j].Code
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *Store) Stats() StoreStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var st StoreStats
	st.Total = len(s.byCanon)
	for _, rec := range s.byCanon {
		switch rec.Status {
		case "ready":
			st.Ready++
		case "error":
			st.Errors++
		default:
			st.Pending++
		}
	}
	return st
}
