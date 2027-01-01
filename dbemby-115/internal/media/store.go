package media

import (
	"database/sql"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Item represents an indexed playable video stored in SQLite (100% compatible with javdb-play).
type Item struct {
	PickCode   string `json:"pickCode"`
	Code       string `json:"code"`
	FileID     string `json:"fileId"`
	FileName   string `json:"fileName"`
	WebDAVPath string `json:"webdavPath"`
	FileSize   int64  `json:"fileSize"`
	PartIndex  int    `json:"partIndex"`
	IsVR       bool   `json:"isVr"`
	CreatedAt  int64  `json:"createdAt"`
	UpdatedAt  int64  `json:"updatedAt"`
}

// StoreStats summarizes index size.
type StoreStats struct {
	Count int `json:"count"`
	Codes int `json:"codes"`
}

var crlfReplacer = strings.NewReplacer("\r", "", "\n", "")

// Store is a SQLite (WAL) backed media index + kv metadata + job persistence store with O(1) RAM lookups.
// Architecture:
//   - db (MaxOpenConns=1) serializes writes cleanly with zero SQLITE_BUSY contention
//   - readDB (MaxOpenConns=6, query_only=ON) serves concurrent SQLite reads under WAL
//   - mu protects ONLY pure in-memory maps/caches (never held across SQLite I/O or WAL checkpoints!)
//   - dbWriteMu serializes multi-statement read-modify-write SQLite mutations
type Store struct {
	db        *sql.DB
	readDB    *sql.DB
	dbWriteMu sync.Mutex

	mu               sync.RWMutex
	byPickCode       map[string]Item
	byCode           map[string][]Item
	byCanon          map[string][]Item
	metaCache        map[string]WorkMetadata
	actorsCache      []ActorRecord
	groupsCache      []MediaGroup
	groupMemberCache map[string][]MediaGroup
}

// OpenStore opens (or creates) the SQLite database in WAL mode and loads the hot in-memory index.
func OpenStore(dbPath string) (*Store, error) {
	isMem := dbPath == ":memory:" || strings.HasPrefix(dbPath, "file::memory:")
	if !isMem {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			return nil, fmt.Errorf("create data dir: %w", err)
		}
	}
	var writeDSN string
	if isMem {
		writeDSN = dbPath
	} else {
		writeDSN = fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-32000)", filepath.ToSlash(dbPath))
	}
	db, err := sql.Open("sqlite", writeDSN)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1) // SQLite WAL serialized writer; eliminates SQLITE_BUSY write contention.

	readDB := db
	if !isMem {
		readDSN := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)&_pragma=query_only(ON)", filepath.ToSlash(dbPath))
		if rdb, rErr := sql.Open("sqlite", readDSN); rErr == nil {
			rdb.SetMaxOpenConns(6)
			rdb.SetMaxIdleConns(4)
			readDB = rdb
		}
	}

	schema := `
	CREATE TABLE IF NOT EXISTS media_items (
		pick_code   TEXT PRIMARY KEY,
		code        TEXT NOT NULL,
		file_id     TEXT NOT NULL DEFAULT '',
		file_name   TEXT NOT NULL,
		webdav_path TEXT NOT NULL,
		file_size   INTEGER NOT NULL DEFAULT 0,
		part_index  INTEGER NOT NULL DEFAULT 0,
		is_vr       INTEGER NOT NULL DEFAULT 0,
		created_at  INTEGER NOT NULL,
		updated_at  INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_media_code ON media_items(code);
	CREATE INDEX IF NOT EXISTS idx_media_file_id ON media_items(file_id);
	CREATE TABLE IF NOT EXISTS kv_meta (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS push_jobs (
		id         TEXT PRIMARY KEY,
		code       TEXT NOT NULL,
		status     TEXT NOT NULL,
		payload    TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_push_jobs_status ON push_jobs(status);
	CREATE TABLE IF NOT EXISTS trailer_prefixes (
		series     TEXT PRIMARY KEY,
		prefix     TEXT NOT NULL DEFAULT '',
		pad        INTEGER NOT NULL DEFAULT 5,
		source     TEXT NOT NULL DEFAULT 'builtin',
		updated_at INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS trailer_items (
		code           TEXT PRIMARY KEY,
		content_id     TEXT NOT NULL,
		content_type   TEXT NOT NULL DEFAULT '',
		is_vr          INTEGER NOT NULL DEFAULT 0,
		video_url      TEXT NOT NULL DEFAULT '',
		url_expires_at INTEGER NOT NULL DEFAULT 0,
		updated_at     INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_trailer_cid ON trailer_items(content_id);
	CREATE TABLE IF NOT EXISTS title_translations (
		cache_key       TEXT PRIMARY KEY,
		provider        TEXT NOT NULL DEFAULT 'google',
		target_lang     TEXT NOT NULL DEFAULT 'zh-CN',
		source_text     TEXT NOT NULL,
		translated_text TEXT NOT NULL,
		updated_at      INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS actors (
		name       TEXT PRIMARY KEY,
		javdb_id   TEXT NOT NULL DEFAULT '',
		kind       TEXT NOT NULL DEFAULT 'favorite',
		avatar     TEXT NOT NULL DEFAULT '',
		note       TEXT NOT NULL DEFAULT '',
		updated_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_actors_kind ON actors(kind);
	CREATE TABLE IF NOT EXISTS actor_profiles (
		name         TEXT PRIMARY KEY,
		profile_json TEXT NOT NULL,
		updated_at   INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS work_metadata (
		code            TEXT PRIMARY KEY,
		content_id      TEXT NOT NULL DEFAULT '',
		title           TEXT NOT NULL DEFAULT '',
		title_zh        TEXT NOT NULL DEFAULT '',
		cover_url       TEXT NOT NULL DEFAULT '',
		thumb_url       TEXT NOT NULL DEFAULT '',
		release_date    TEXT NOT NULL DEFAULT '',
		duration_sec    INTEGER NOT NULL DEFAULT 0,
		maker           TEXT NOT NULL DEFAULT '',
		series          TEXT NOT NULL DEFAULT '',
		actors_json     TEXT NOT NULL DEFAULT '[]',
		dmm_tags_json   TEXT NOT NULL DEFAULT '[]',
		javdb_tags_json TEXT NOT NULL DEFAULT '[]',
		tags_json       TEXT NOT NULL DEFAULT '[]',
		javdb_id        TEXT NOT NULL DEFAULT '',
		is_vr           INTEGER NOT NULL DEFAULT 0,
		sources         TEXT NOT NULL DEFAULT '',
		updated_at      INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_work_metadata_release ON work_metadata(release_date DESC);
	CREATE TABLE IF NOT EXISTS media_groups (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		name       TEXT UNIQUE NOT NULL,
		sort_order INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS media_group_items (
		group_id INTEGER NOT NULL,
		code     TEXT NOT NULL,
		added_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(group_id, code)
	);
	CREATE INDEX IF NOT EXISTS idx_group_items_code ON media_group_items(code);
	CREATE TABLE IF NOT EXISTS seen_events (
		event_id   TEXT PRIMARY KEY,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_seen_events_created ON seen_events(created_at);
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
	CREATE INDEX IF NOT EXISTS idx_progress_pick_code ON play_progress(pick_code);
	CREATE INDEX IF NOT EXISTS idx_progress_status_updated ON play_progress(status, updated_at DESC);
	`
	if _, err := db.Exec(schema); err != nil {
		if readDB != nil && readDB != db {
			_ = readDB.Close()
		}
		_ = db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}

	s := &Store{
		db:               db,
		readDB:           readDB,
		byPickCode:       make(map[string]Item),
		byCode:           make(map[string][]Item),
		byCanon:          make(map[string][]Item),
		metaCache:        make(map[string]WorkMetadata),
		groupMemberCache: make(map[string][]MediaGroup),
	}
	if err := s.reloadMemoryLocked(); err != nil {
		if readDB != nil && readDB != db {
			_ = readDB.Close()
		}
		_ = db.Close()
		return nil, err
	}
	s.repairVRFlagsLocked()
	s.reloadSecondaryCaches()
	return s, nil
}

// CheckpointWAL flushes and truncates the SQLite WAL journal without blocking pure-memory O(1) readers.
func (s *Store) CheckpointWAL() error {
	if s.db == nil {
		return nil
	}
	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()
	_, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// Close flushes WAL and closes both SQLite pools cleanly.
func (s *Store) Close() error {
	if s.readDB != nil && s.readDB != s.db {
		_ = s.readDB.Close()
	}
	if s.db == nil {
		return nil
	}
	_ = s.CheckpointWAL()
	return s.db.Close()
}

// ReadDB returns the concurrent WAL read pool (falls back to primary DB for in-memory stores).
func (s *Store) ReadDB() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
}

// repairVRFlagsLocked fixes any historically indexed VRKM/VRTM items whose is_vr was 0 before prefix-VR detection.
func (s *Store) repairVRFlagsLocked() {
	var toFix []string
	for pc, it := range s.byPickCode {
		if !it.IsVR && DetectIsVR(it.Code, it.FileName) {
			toFix = append(toFix, pc)
		}
	}
	if len(toFix) == 0 {
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	stmt, err := tx.Prepare(`UPDATE media_items SET is_vr = 1 WHERE pick_code = ?`)
	if err != nil {
		_ = tx.Rollback()
		return
	}
	for _, pc := range toFix {
		_, _ = stmt.Exec(pc)
	}
	_ = stmt.Close()
	if err := tx.Commit(); err == nil {
		_ = s.reloadMemoryLocked()
	}
}

func sortCodeBucket(items []Item) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].PartIndex != items[j].PartIndex {
			return items[i].PartIndex < items[j].PartIndex
		}
		if items[i].FileSize != items[j].FileSize {
			return items[i].FileSize > items[j].FileSize
		}
		return items[i].FileName < items[j].FileName
	})
}

func removePickCodeFromBucket(m map[string][]Item, key, pickCode string) {
	list := m[key]
	if len(list) == 0 {
		return
	}
	out := list[:0]
	for _, it := range list {
		if it.PickCode != pickCode {
			out = append(out, it)
		}
	}
	if len(out) == 0 {
		delete(m, key)
	} else {
		m[key] = out
	}
}

func upsertItemIntoBucket(m map[string][]Item, key string, item Item) {
	list := m[key]
	replaced := false
	for i := range list {
		if list[i].PickCode == item.PickCode {
			list[i] = item
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, item)
	}
	sortCodeBucket(list)
	m[key] = list
}

func (s *Store) upsertMemoryLocked(items []Item) {
	for _, it := range items {
		if prev, existed := s.byPickCode[it.PickCode]; existed {
			if prev.Code != it.Code {
				removePickCodeFromBucket(s.byCode, prev.Code, prev.PickCode)
				removePickCodeFromBucket(s.byCanon, CanonicalCodeKey(prev.Code), prev.PickCode)
			}
			if it.FileID == "" {
				it.FileID = prev.FileID
			}
			if it.FileSize == 0 {
				it.FileSize = prev.FileSize
			}
			if it.CreatedAt == 0 {
				it.CreatedAt = prev.CreatedAt
			}
		}
		s.byPickCode[it.PickCode] = it
		upsertItemIntoBucket(s.byCode, it.Code, it)
		upsertItemIntoBucket(s.byCanon, CanonicalCodeKey(it.Code), it)
	}
}

func (s *Store) deleteMemoryLocked(pickCodes ...string) {
	for _, pc := range pickCodes {
		prev, ok := s.byPickCode[pc]
		if !ok {
			continue
		}
		delete(s.byPickCode, pc)
		removePickCodeFromBucket(s.byCode, prev.Code, pc)
		removePickCodeFromBucket(s.byCanon, CanonicalCodeKey(prev.Code), pc)
	}
}

func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) reloadMemoryLocked() error {
	rows, err := s.db.Query(`
		SELECT pick_code, code, file_id, file_name, webdav_path, file_size, part_index, is_vr, created_at, updated_at
		FROM media_items
		ORDER BY code ASC, part_index ASC, file_size DESC, file_name ASC
	`)
	if err != nil {
		return fmt.Errorf("reload media_items: %w", err)
	}
	defer rows.Close()

	byPC := make(map[string]Item)
	byCode := make(map[string][]Item)
	byCanon := make(map[string][]Item)

	for rows.Next() {
		var it Item
		var isVR int
		if err := rows.Scan(&it.PickCode, &it.Code, &it.FileID, &it.FileName, &it.WebDAVPath, &it.FileSize, &it.PartIndex, &isVR, &it.CreatedAt, &it.UpdatedAt); err != nil {
			return err
		}
		it.IsVR = isVR != 0
		byPC[it.PickCode] = it
		byCode[it.Code] = append(byCode[it.Code], it)
		ck := CanonicalCodeKey(it.Code)
		byCanon[ck] = append(byCanon[ck], it)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	s.byPickCode = byPC
	s.byCode = byCode
	s.byCanon = byCanon
	return nil
}

// GetMeta reads a kv_meta value or returns def.
func (s *Store) GetMeta(key, def string) string {
	var val string
	err := s.ReadDB().QueryRow(`SELECT value FROM kv_meta WHERE key = ?`, key).Scan(&val)
	if err != nil {
		return def
	}
	return val
}

// SetMeta upserts a kv_meta key-value pair.
func (s *Store) SetMeta(key, value string) error {
	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO kv_meta(key, value) VALUES(?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, key, value)
	return err
}

// Stats returns total indexed items and distinct codes.
func (s *Store) Stats() StoreStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return StoreStats{
		Count: len(s.byPickCode),
		Codes: len(s.byCode),
	}
}

// GetByPickCode looks up a single item by pickCode in O(1).
func (s *Store) GetByPickCode(pickCode string) (Item, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	it, ok := s.byPickCode[strings.TrimSpace(pickCode)]
	return it, ok
}

// LookupByCode returns all indexed items matching code (merging exact and canonical zero-padded keys).
func (s *Store) LookupByCode(rawCode string) []Item {
	norm := NormalizeCode(rawCode)
	if norm == "" {
		return nil
	}
	canon := CanonicalCodeKey(norm)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if items, ok := s.byCanon[canon]; ok && len(items) > 0 {
		out := make([]Item, len(items))
		copy(out, items)
		return out
	}
	if items, ok := s.byCode[norm]; ok && len(items) > 0 {
		out := make([]Item, len(items))
		copy(out, items)
		return out
	}
	return nil
}

// LookupBatch resolves a slice of normalized codes under a SINGLE RLock (eliminating N lock/unlock cycles and repeat regexes).
func (s *Store) LookupBatch(normCodes []string) map[string][]Item {
	out := make(map[string][]Item, len(normCodes))
	if len(normCodes) == 0 {
		return out
	}
	canons := make([]string, len(normCodes))
	for i, c := range normCodes {
		canons[i] = CanonicalCodeKey(c)
	}
	s.mu.RLock()
	for i, norm := range normCodes {
		if norm == "" {
			continue
		}
		if items, ok := s.byCanon[canons[i]]; ok && len(items) > 0 {
			cp := make([]Item, len(items))
			copy(cp, items)
			out[norm] = cp
			continue
		}
		if items, ok := s.byCode[norm]; ok && len(items) > 0 {
			cp := make([]Item, len(items))
			copy(cp, items)
			out[norm] = cp
		}
	}
	s.mu.RUnlock()
	return out
}

// ListCodeGroups returns a snapshot of all indexed items already grouped by normalized code and sorted by part_index.
func (s *Store) ListCodeGroups() map[string][]Item {
	s.mu.RLock()
	out := make(map[string][]Item, len(s.byCode))
	for code, items := range s.byCode {
		cp := make([]Item, len(items))
		copy(cp, items)
		out[code] = cp
	}
	s.mu.RUnlock()
	return out
}

// ListItems returns all indexed items ordered by most recently updated.
func (s *Store) ListItems(limit int) []Item {
	s.mu.RLock()
	out := make([]Item, 0, len(s.byPickCode))
	for _, it := range s.byPickCode {
		out = append(out, it)
	}
	s.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].Code < out[j].Code
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// UpsertItems atomically inserts or updates media items and refreshes the RAM index without holding s.mu across SQLite I/O.
func (s *Store) UpsertItems(items []Item) ([]Item, error) {
	now := time.Now().Unix()

	// Prepare normalized rows lock-free first.
	prepared := make([]Item, 0, len(items))
	for _, raw := range items {
		pc := strings.TrimSpace(raw.PickCode)
		if pc == "" {
			continue
		}
		fn := crlfReplacer.Replace(strings.TrimSpace(raw.FileName))
		wp := crlfReplacer.Replace(strings.TrimSpace(raw.WebDAVPath))
		if fn == "" && wp != "" {
			fn = path.Base(NormalizeWebDAVPath(wp))
		}
		if fn == "/" || fn == "." {
			fn = ""
		}
		code := NormalizeCode(raw.Code)
		if code == "" {
			code = ExtractCode(fn)
		}
		if code == "" || fn == "" {
			continue
		}
		if wp != "" {
			wp = NormalizeWebDAVPath(wp)
		} else {
			wp = "/" + fn
		}
		partIdx := raw.PartIndex
		if partIdx == 0 {
			partIdx = ExtractPartIndex(fn)
		}
		isVR := raw.IsVR || DetectIsVR(code, fn)
		raw.PickCode = pc
		raw.Code = code
		raw.FileID = strings.TrimSpace(raw.FileID)
		raw.FileName = fn
		raw.WebDAVPath = wp
		raw.PartIndex = partIdx
		raw.IsVR = isVR
		raw.UpdatedAt = now
		prepared = append(prepared, raw)
	}
	if len(prepared) == 0 {
		return nil, nil
	}

	s.dbWriteMu.Lock()
	tx, err := s.db.Begin()
	if err != nil {
		s.dbWriteMu.Unlock()
		return nil, err
	}
	stmt, err := tx.Prepare(`
		INSERT INTO media_items (pick_code, code, file_id, file_name, webdav_path, file_size, part_index, is_vr, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(pick_code) DO UPDATE SET
			code        = excluded.code,
			file_id     = CASE WHEN excluded.file_id != '' THEN excluded.file_id ELSE media_items.file_id END,
			file_name   = excluded.file_name,
			webdav_path = excluded.webdav_path,
			file_size   = CASE WHEN excluded.file_size > 0 THEN excluded.file_size ELSE media_items.file_size END,
			part_index  = excluded.part_index,
			is_vr       = excluded.is_vr,
			updated_at  = excluded.updated_at
	`)
	if err != nil {
		_ = tx.Rollback()
		s.dbWriteMu.Unlock()
		return nil, err
	}
	for _, item := range prepared {
		vrInt := 0
		if item.IsVR {
			vrInt = 1
		}
		if _, err := stmt.Exec(item.PickCode, item.Code, item.FileID, item.FileName, item.WebDAVPath, item.FileSize, item.PartIndex, vrInt, now, now); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			s.dbWriteMu.Unlock()
			return nil, err
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		s.dbWriteMu.Unlock()
		return nil, err
	}

	// Keep dbWriteMu held over the brief RAM mirror update so DB commit order & RAM stay strictly linearizable.
	s.mu.Lock()
	for i := range prepared {
		if prev, ok := s.byPickCode[prepared[i].PickCode]; ok && prev.CreatedAt > 0 {
			prepared[i].CreatedAt = prev.CreatedAt
		} else if prepared[i].CreatedAt == 0 {
			prepared[i].CreatedAt = now
		}
	}
	s.upsertMemoryLocked(prepared)
	s.mu.Unlock()
	s.dbWriteMu.Unlock()
	return prepared, nil
}

// DeletePickCode deletes a single item from the index.
func (s *Store) DeletePickCode(pickCode string) (bool, error) {
	clean := strings.TrimSpace(pickCode)
	s.dbWriteMu.Lock()
	res, err := s.db.Exec(`DELETE FROM media_items WHERE pick_code = ?`, clean)
	if err != nil {
		s.dbWriteMu.Unlock()
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.mu.Lock()
		s.deleteMemoryLocked(clean)
		s.mu.Unlock()
		s.dbWriteMu.Unlock()
		return true, nil
	}
	s.dbWriteMu.Unlock()
	return false, nil
}

// PruneUnderPrefix removes items under a synced folder prefix that are no longer in validPickCodes.
func (s *Store) PruneUnderPrefix(prefix string, validPickCodes map[string]struct{}) (int, error) {
	return s.PruneUnderPrefixBefore(prefix, validPickCodes, 0)
}

// PruneUnderPrefixBefore removes items under a synced folder prefix that are no longer in validPickCodes,
// skipping any items updated at or after cutoffSec (when cutoffSec > 0) so concurrent pushes during a sync
// are never accidentally pruned.
func (s *Store) PruneUnderPrefixBefore(prefix string, validPickCodes map[string]struct{}, cutoffSec int64) (int, error) {
	normPrefix := strings.TrimRight(NormalizeWebDAVPath(prefix), "/") + "/"

	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()

	s.mu.RLock()
	var stale []string
	for pc, it := range s.byPickCode {
		if strings.HasPrefix(it.WebDAVPath, normPrefix) {
			if _, keep := validPickCodes[pc]; !keep {
				if cutoffSec > 0 && it.UpdatedAt >= cutoffSec {
					continue
				}
				stale = append(stale, pc)
			}
		}
	}
	s.mu.RUnlock()
	if len(stale) == 0 {
		return 0, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	stmt, err := tx.Prepare(`DELETE FROM media_items WHERE pick_code = ?`)
	if err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	for _, pc := range stale {
		if _, err := stmt.Exec(pc); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return 0, err
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		return 0, err
	}

	s.mu.Lock()
	s.deleteMemoryLocked(stale...)
	s.mu.Unlock()
	return len(stale), nil
}

// SavePushJob persists a serialized push job payload into SQLite.
func (s *Store) SavePushJob(id, code, status, payloadJSON string, createdAt, updatedAt int64) error {
	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO push_jobs(id, code, status, payload, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			code       = excluded.code,
			status     = excluded.status,
			payload    = excluded.payload,
			updated_at = excluded.updated_at
	`, id, code, status, payloadJSON, createdAt, updatedAt)
	return err
}

// DeletePushJob removes a persisted push job row.
func (s *Store) DeletePushJob(id string) error {
	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()
	_, err := s.db.Exec(`DELETE FROM push_jobs WHERE id = ?`, id)
	return err
}

// LoadPushJobs returns all persisted push job JSON payloads ordered chronologically.
func (s *Store) LoadPushJobs() ([]string, error) {
	rows, err := s.ReadDB().Query(`SELECT payload FROM push_jobs ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err == nil {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

// TrailerPrefix maps a JAV series prefix (e.g. STARS, GVG) to its FANZA numeric/h_xxx prefix & zero-pad width.
type TrailerPrefix struct {
	Series    string `json:"series"`
	Prefix    string `json:"prefix"`
	Pad       int    `json:"pad"`
	Source    string `json:"source"` // builtin | learned
	UpdatedAt int64  `json:"updatedAt"`
}

// TrailerItem caches permanent code -> FANZA content_id mapping plus short-lived signed preview video URL.
type TrailerItem struct {
	Code         string `json:"code"`
	ContentID    string `json:"contentId"`
	ContentType  string `json:"contentType"`
	IsVR         bool   `json:"isVr"`
	VideoURL     string `json:"videoUrl"`
	URLExpiresAt int64  `json:"urlExpiresAt"`
	UpdatedAt    int64  `json:"updatedAt"`
}

// TrailerStats summarizes persistent trailer knowledge in SQLite.
type TrailerStats struct {
	Items           int `json:"items"`
	WarmURLs        int `json:"warmUrls"`
	NoSamples       int `json:"noSamples"`
	Prefixes        int `json:"prefixes"`
	LearnedPrefixes int `json:"learnedPrefixes"`
}

// SeedTrailerPrefixes inserts built-in verified studio prefixes using INSERT OR IGNORE
// so learned/customized entries are never overwritten.
func (s *Store) SeedTrailerPrefixes(entries []TrailerPrefix) error {
	if len(entries) == 0 {
		return nil
	}
	now := time.Now().Unix()
	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`
		INSERT OR IGNORE INTO trailer_prefixes(series, prefix, pad, source, updated_at)
		VALUES(?, ?, ?, ?, ?)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range entries {
		series := strings.ToUpper(strings.TrimSpace(e.Series))
		if series == "" {
			continue
		}
		pad := e.Pad
		if pad <= 0 {
			pad = 5
		}
		src := strings.TrimSpace(e.Source)
		if src == "" {
			src = "builtin"
		}
		if _, err := stmt.Exec(series, strings.TrimSpace(e.Prefix), pad, src, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetTrailerPrefix looks up a known or learned FANZA prefix rule by uppercase series name.
func (s *Store) GetTrailerPrefix(series string) (TrailerPrefix, bool) {
	key := strings.ToUpper(strings.TrimSpace(series))
	if key == "" {
		return TrailerPrefix{}, false
	}
	var p TrailerPrefix
	err := s.ReadDB().QueryRow(`
		SELECT series, prefix, pad, source, updated_at
		FROM trailer_prefixes WHERE series = ?
	`, key).Scan(&p.Series, &p.Prefix, &p.Pad, &p.Source, &p.UpdatedAt)
	if err != nil {
		return TrailerPrefix{}, false
	}
	return p, true
}

// UpsertTrailerPrefix persists a newly learned FANZA prefix rule.
func (s *Store) UpsertTrailerPrefix(p TrailerPrefix) error {
	series := strings.ToUpper(strings.TrimSpace(p.Series))
	if series == "" {
		return nil
	}
	pad := p.Pad
	if pad <= 0 {
		pad = 5
	}
	src := strings.TrimSpace(p.Source)
	if src == "" {
		src = "learned"
	}
	now := time.Now().Unix()
	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO trailer_prefixes(series, prefix, pad, source, updated_at)
		VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(series) DO UPDATE SET
			prefix     = excluded.prefix,
			pad        = excluded.pad,
			source     = CASE WHEN trailer_prefixes.source = 'builtin' AND excluded.prefix = trailer_prefixes.prefix AND excluded.pad = trailer_prefixes.pad THEN 'builtin' ELSE excluded.source END,
			updated_at = excluded.updated_at
	`, series, strings.TrimSpace(p.Prefix), pad, src, now)
	return err
}

// GetTrailerItem returns the persisted trailer record for a normalized JAV code.
func (s *Store) GetTrailerItem(rawCode string) (TrailerItem, bool) {
	code := NormalizeCode(rawCode)
	if code == "" {
		return TrailerItem{}, false
	}
	var it TrailerItem
	var isVR int
	err := s.ReadDB().QueryRow(`
		SELECT code, content_id, content_type, is_vr, video_url, url_expires_at, updated_at
		FROM trailer_items WHERE code = ?
	`, code).Scan(&it.Code, &it.ContentID, &it.ContentType, &isVR, &it.VideoURL, &it.URLExpiresAt, &it.UpdatedAt)
	if err != nil {
		return TrailerItem{}, false
	}
	it.IsVR = isVR != 0
	return it, true
}

// GetTrailerItemsBatch loads persisted trailer records for multiple normalized codes in a single SQL query.
func (s *Store) GetTrailerItemsBatch(normCodes []string) map[string]TrailerItem {
	out := make(map[string]TrailerItem, len(normCodes))
	if len(normCodes) == 0 {
		return out
	}
	args := make([]any, 0, len(normCodes))
	holders := make([]string, 0, len(normCodes))
	seen := make(map[string]struct{}, len(normCodes))
	for _, c := range normCodes {
		if c == "" {
			continue
		}
		if _, dup := seen[c]; dup {
			continue
		}
		seen[c] = struct{}{}
		args = append(args, c)
		holders = append(holders, "?")
	}
	if len(args) == 0 {
		return out
	}
	q := `SELECT code, content_id, content_type, is_vr, video_url, url_expires_at, updated_at FROM trailer_items WHERE code IN (` + strings.Join(holders, ",") + `)`
	rows, err := s.ReadDB().Query(q, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var it TrailerItem
		var isVR int
		if err := rows.Scan(&it.Code, &it.ContentID, &it.ContentType, &isVR, &it.VideoURL, &it.URLExpiresAt, &it.UpdatedAt); err == nil {
			it.IsVR = isVR != 0
			out[it.Code] = it
		}
	}
	return out
}

// UpsertTrailerItem saves a resolved FANZA contentId & hot video URL into SQLite.
func (s *Store) UpsertTrailerItem(it TrailerItem) error {
	code := NormalizeCode(it.Code)
	cid := strings.ToLower(strings.TrimSpace(it.ContentID))
	if code == "" || cid == "" {
		return nil
	}
	now := time.Now().Unix()
	vrInt := 0
	if it.IsVR {
		vrInt = 1
	}
	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO trailer_items(code, content_id, content_type, is_vr, video_url, url_expires_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(code) DO UPDATE SET
			content_id     = excluded.content_id,
			content_type   = excluded.content_type,
			is_vr          = excluded.is_vr,
			video_url      = excluded.video_url,
			url_expires_at = excluded.url_expires_at,
			updated_at     = excluded.updated_at
	`, code, cid, strings.TrimSpace(it.ContentType), vrInt, strings.TrimSpace(it.VideoURL), it.URLExpiresAt, now)
	return err
}

// ClearTrailerCache invalidates hot signed video URLs (or wipes all learned entries when full=true).
func (s *Store) ClearTrailerCache(full bool) (int64, error) {
	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()
	if !full {
		res, err := s.db.Exec(`UPDATE trailer_items SET video_url = '', url_expires_at = 0 WHERE video_url != ''`)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		return n, nil
	}
	res1, err := s.db.Exec(`DELETE FROM trailer_items`)
	if err != nil {
		return 0, err
	}
	res2, err := s.db.Exec(`DELETE FROM trailer_prefixes WHERE source != 'builtin'`)
	if err != nil {
		return 0, err
	}
	n1, _ := res1.RowsAffected()
	n2, _ := res2.RowsAffected()
	return n1 + n2, nil
}

// TrailerStats returns counts using 2 conditional aggregate queries on the concurrent read pool.
func (s *Store) TrailerStats() TrailerStats {
	now := time.Now().Unix()
	var st TrailerStats
	_ = s.ReadDB().QueryRow(`
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN video_url != '' AND video_url != '__NO_SAMPLE__' AND url_expires_at > ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN video_url = '__NO_SAMPLE__' AND url_expires_at > ? THEN 1 ELSE 0 END), 0)
		FROM trailer_items
	`, now, now).Scan(&st.Items, &st.WarmURLs, &st.NoSamples)
	_ = s.ReadDB().QueryRow(`
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN source = 'learned' THEN 1 ELSE 0 END), 0)
		FROM trailer_prefixes
	`).Scan(&st.Prefixes, &st.LearnedPrefixes)
	return st
}

// GetTranslation looks up a cached title translation by cacheKey.
func (s *Store) GetTranslation(cacheKey string) (string, bool) {
	var out string
	if err := s.ReadDB().QueryRow(`SELECT translated_text FROM title_translations WHERE cache_key = ?`, cacheKey).Scan(&out); err != nil {
		return "", false
	}
	return out, out != ""
}

// SaveTranslation persists a translated title in SQLite.
func (s *Store) SaveTranslation(cacheKey, provider, targetLang, source, translated string) error {
	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO title_translations(cache_key, provider, target_lang, source_text, translated_text, updated_at)
		VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT(cache_key) DO UPDATE SET
			provider        = excluded.provider,
			target_lang     = excluded.target_lang,
			translated_text = excluded.translated_text,
			updated_at      = excluded.updated_at
	`, cacheKey, provider, targetLang, source, translated, time.Now().Unix())
	return err
}

// ClearTranslations deletes all cached title translations.
func (s *Store) ClearTranslations() (int64, error) {
	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()
	res, err := s.db.Exec(`DELETE FROM title_translations`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// TranslationCount returns the number of cached title translations.
func (s *Store) TranslationCount() int {
	var n int
	_ = s.ReadDB().QueryRow(`SELECT COUNT(*) FROM title_translations`).Scan(&n)
	return n
}

// ActorRecord represents a user-favorited or blocked actress persisted in SQLite.
type ActorRecord struct {
	Name      string `json:"name"`
	JavDBID   string `json:"javdbId,omitempty"`
	Kind      string `json:"kind"` // "favorite" | "blocked"
	Avatar    string `json:"avatar,omitempty"`
	Note      string `json:"note,omitempty"`
	UpdatedAt int64  `json:"updatedAt"`
}

func (s *Store) reloadSecondaryCaches() {
	s.refreshMetadataCacheFromDB()
	s.refreshActorsCacheFromDB()
	s.refreshGroupsCacheFromDB()
}

func (s *Store) refreshActorsCacheFromDB() {
	rows, err := s.ReadDB().Query(`SELECT name, javdb_id, kind, avatar, note, updated_at FROM actors ORDER BY updated_at DESC, name ASC`)
	if err != nil {
		return
	}
	defer rows.Close()
	out := make([]ActorRecord, 0, 32)
	for rows.Next() {
		var r ActorRecord
		if err := rows.Scan(&r.Name, &r.JavDBID, &r.Kind, &r.Avatar, &r.Note, &r.UpdatedAt); err == nil {
			out = append(out, r)
		}
	}
	s.mu.Lock()
	s.actorsCache = out
	s.mu.Unlock()
}

// ListActors returns all favorited and blocked actors from RAM cache in O(1) with zero SQLite queries.
func (s *Store) ListActors() []ActorRecord {
	s.mu.RLock()
	out := make([]ActorRecord, len(s.actorsCache))
	copy(out, s.actorsCache)
	s.mu.RUnlock()
	return out
}

// UpsertActor saves or updates a favorite/blocked actor.
func (s *Store) UpsertActor(rec ActorRecord) (ActorRecord, error) {
	name := strings.TrimSpace(rec.Name)
	if name == "" {
		return ActorRecord{}, fmt.Errorf("actor name is required")
	}
	kind := strings.ToLower(strings.TrimSpace(rec.Kind))
	if kind != "blocked" {
		kind = "favorite"
	}
	now := time.Now().Unix()
	rec.Name = name
	rec.Kind = kind
	rec.JavDBID = strings.TrimSpace(rec.JavDBID)
	rec.Avatar = strings.TrimSpace(rec.Avatar)
	rec.Note = strings.TrimSpace(rec.Note)
	rec.UpdatedAt = now

	s.dbWriteMu.Lock()
	_, err := s.db.Exec(`
		INSERT INTO actors(name, javdb_id, kind, avatar, note, updated_at)
		VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			javdb_id   = CASE WHEN excluded.javdb_id != '' THEN excluded.javdb_id ELSE actors.javdb_id END,
			kind       = excluded.kind,
			avatar     = CASE WHEN excluded.avatar != '' THEN excluded.avatar ELSE actors.avatar END,
			note       = excluded.note,
			updated_at = excluded.updated_at
	`, rec.Name, rec.JavDBID, rec.Kind, rec.Avatar, rec.Note, rec.UpdatedAt)
	if err == nil {
		s.refreshActorsCacheFromDB()
	}
	s.dbWriteMu.Unlock()
	if err != nil {
		return ActorRecord{}, err
	}
	return rec, nil
}

// DeleteActor removes an actor from favorites/blocked list.
func (s *Store) DeleteActor(name string) (bool, error) {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return false, nil
	}
	s.dbWriteMu.Lock()
	res, err := s.db.Exec(`DELETE FROM actors WHERE name = ?`, clean)
	var n int64
	if err == nil {
		n, _ = res.RowsAffected()
		if n > 0 {
			s.refreshActorsCacheFromDB()
		}
	}
	s.dbWriteMu.Unlock()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// GetActorProfile reads a cached actor encyclopedia profile JSON and its update timestamp.
func (s *Store) GetActorProfile(name string) (string, int64, bool) {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return "", 0, false
	}
	var payload string
	var updated int64
	if err := s.ReadDB().QueryRow(`SELECT profile_json, updated_at FROM actor_profiles WHERE name = ?`, clean).Scan(&payload, &updated); err != nil {
		return "", 0, false
	}
	return payload, updated, payload != ""
}

// SaveActorProfile persists an actor encyclopedia profile JSON in SQLite.
func (s *Store) SaveActorProfile(name, profileJSON string) error {
	clean := strings.TrimSpace(name)
	if clean == "" || profileJSON == "" {
		return nil
	}
	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO actor_profiles(name, profile_json, updated_at)
		VALUES(?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			profile_json = excluded.profile_json,
			updated_at   = excluded.updated_at
	`, clean, profileJSON, time.Now().Unix())
	return err
}
