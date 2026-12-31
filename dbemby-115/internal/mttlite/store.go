package mttlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const LatestSchemaVersion = 1

const runtimeSettingsKey = "runtime_settings_v1"

var (
	reValidTablePrefix = regexp.MustCompile(`^[a-zA-Z0-9_]*$`)
	reSafeBackupTag    = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
)

// EventLog represents a single structured audit/event entry stored in SQLite.
type EventLog struct {
	ID        int64     `json:"id"`
	Module    string    `json:"module"`
	Level     string    `json:"level"`
	Message   string    `json:"message"`
	MetaJSON  string    `json:"meta_json"`
	CreatedAt time.Time `json:"created_at"`
}

// Store manages the 4 Lite SQLite tables (schema_migrations, settings,
// translation_cache, event_logs) in either standalone dedicated DB mode
// or shared external *sql.DB mode with an optional table prefix.
type Store struct {
	path        string
	backupDir   string
	tablePrefix string
	ownsDB      bool
	writeDB     *sql.DB
	readDB      *sql.DB
	writeMu     sync.Mutex
}

// OpenStore opens a standalone WAL-mode SQLite database with separate write
// (MaxOpenConns=1) and query_only=ON read pools. Uses the exact 4 original
// mtt-lite table names so it is 100% compatible with existing mtt.db files.
func OpenStore(dbPath, backupDir string) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, errors.New("dbPath is required")
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	if backupDir != "" {
		if err := os.MkdirAll(backupDir, 0o755); err != nil {
			return nil, err
		}
	}

	writeDSN := buildSQLiteDSN(dbPath, false)
	wdb, err := sql.Open("sqlite", writeDSN)
	if err != nil {
		return nil, err
	}
	wdb.SetMaxOpenConns(1)
	wdb.SetMaxIdleConns(1)

	// Initialize WAL mode on writer BEFORE opening query_only reader pool so
	// brand-new database files already have WAL headers on disk.
	for _, p := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=10000;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA synchronous=NORMAL;",
	} {
		if _, err := wdb.Exec(p); err != nil {
			_ = wdb.Close()
			return nil, err
		}
	}

	readDSN := buildSQLiteDSN(dbPath, true)
	rdb, err := sql.Open("sqlite", readDSN)
	if err != nil {
		_ = wdb.Close()
		return nil, err
	}
	rdb.SetMaxOpenConns(8)
	rdb.SetMaxIdleConns(4)

	s := &Store{
		path:        dbPath,
		backupDir:   backupDir,
		tablePrefix: "",
		ownsDB:      true,
		writeDB:     wdb,
		readDB:      rdb,
	}
	if err := s.migrate(); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

// NewStoreFromDB attaches Store to an existing external *sql.DB (e.g., dbemby-115's media.db)
// using tablePrefix (e.g. "mtt_") to namespace the 4 Lite tables cleanly.
// Close() does NOT close the injected database handles.
func NewStoreFromDB(writeDB, readDB *sql.DB, backupDir, tablePrefix string) (*Store, error) {
	if writeDB == nil {
		return nil, errors.New("writeDB is required")
	}
	if !reValidTablePrefix.MatchString(tablePrefix) {
		return nil, fmt.Errorf("invalid SQLite tablePrefix %q", tablePrefix)
	}
	if readDB == nil {
		readDB = writeDB
	}
	if backupDir != "" {
		if err := os.MkdirAll(backupDir, 0o755); err != nil {
			return nil, err
		}
	}
	s := &Store{
		backupDir:   backupDir,
		tablePrefix: tablePrefix,
		ownsDB:      false,
		writeDB:     writeDB,
		readDB:      readDB,
	}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

func buildSQLiteDSN(dbPath string, readOnly bool) string {
	slashed := filepath.ToSlash(dbPath)
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "foreign_keys(ON)")
	if readOnly {
		q.Add("_pragma", "query_only(ON)")
	} else {
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(NORMAL)")
	}
	return "file:" + slashed + "?" + q.Encode()
}

func (s *Store) tbl(name string) string {
	return s.tablePrefix + name
}

func (s *Store) OwnsDB() bool { return s.ownsDB }

func (s *Store) CheckpointWAL() error {
	if !s.ownsDB || s.writeDB == nil {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.writeDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	return err
}

func (s *Store) Close() error {
	if !s.ownsDB {
		return nil
	}
	var err1, err2 error
	if s.readDB != nil {
		err1 = s.readDB.Close()
	}
	if s.writeDB != nil {
		s.writeMu.Lock()
		_, _ = s.writeDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
		s.writeMu.Unlock()
		err2 = s.writeDB.Close()
	}
	if err1 != nil {
		return err1
	}
	return err2
}

func (s *Store) DBPath() string { return s.path }

func (s *Store) DBFileSizes() (mainBytes int64, walBytes int64) {
	if s.path == "" {
		return 0, 0
	}
	if fi, err := os.Stat(s.path); err == nil {
		mainBytes = fi.Size()
	}
	if fi, err := os.Stat(s.path + "-wal"); err == nil {
		walBytes = fi.Size()
	}
	return mainBytes, walBytes
}

func (s *Store) migrate() error {
	migTable := s.tbl("schema_migrations")
	var exists int
	err := s.writeDB.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name=?`, migTable).Scan(&exists)
	if err != nil {
		return err
	}
	currentVersion := 0
	if exists > 0 {
		_ = s.writeDB.QueryRow(fmt.Sprintf(`SELECT COALESCE(MAX(version), 0) FROM %s`, migTable)).Scan(&currentVersion)
	}
	if currentVersion > LatestSchemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d", currentVersion, LatestSchemaVersion)
	}
	if currentVersion >= LatestSchemaVersion {
		_, _ = s.writeDB.Exec(fmt.Sprintf(
			`CREATE INDEX IF NOT EXISTS idx_%str_to_text ON %s(to_lang, translated_text)`,
			s.tablePrefix, s.tbl("translation_cache"),
		))
		_, _ = s.writeDB.Exec(fmt.Sprintf(
			`CREATE INDEX IF NOT EXISTS idx_%str_to_text_ci ON %s(LOWER(to_lang), translated_text)`,
			s.tablePrefix, s.tbl("translation_cache"),
		))
		return nil
	}

	// Pre-migration VACUUM INTO backup if upgrading an existing database.
	if currentVersion > 0 && s.backupDir != "" {
		preFile := filepath.Join(s.backupDir, fmt.Sprintf("mtt-pre-migrate-v%d-%s.db", currentVersion, time.Now().Format("20060102-150405")))
		if _, err := s.BackupTo(context.Background(), preFile); err != nil {
			return fmt.Errorf("pre-migration backup failed: %w", err)
		}
	}

	schemaSQL := fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS %s (
	version INTEGER PRIMARY KEY,
	name TEXT NOT NULL,
	applied_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS %s (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS %s (
	cache_key TEXT PRIMARY KEY,
	engine TEXT NOT NULL,
	from_lang TEXT NOT NULL,
	to_lang TEXT NOT NULL,
	source_text TEXT NOT NULL,
	translated_text TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS %s (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	module TEXT NOT NULL,
	level TEXT NOT NULL,
	message TEXT NOT NULL,
	meta_json TEXT NOT NULL DEFAULT '{}',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_%slogs_created ON %s(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_%str_to_text ON %s(to_lang, translated_text);
CREATE INDEX IF NOT EXISTS idx_%str_to_text_ci ON %s(LOWER(to_lang), translated_text);
`,
		s.tbl("schema_migrations"),
		s.tbl("settings"),
		s.tbl("translation_cache"),
		s.tbl("event_logs"),
		s.tablePrefix,
		s.tbl("event_logs"),
		s.tablePrefix,
		s.tbl("translation_cache"),
		s.tablePrefix,
		s.tbl("translation_cache"),
	)

	tx, err := s.writeDB.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(schemaSQL); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("mttlite schema migration v1 failed: %w", err)
	}
	if _, err := tx.Exec(fmt.Sprintf(`INSERT OR REPLACE INTO %s(version, name) VALUES(?, ?)`, migTable), LatestSchemaVersion, "initial_lite_schema"); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// ---------- Backups ----------

// BackupTo creates a consistent WAL-safe snapshot using SQLite VACUUM INTO.
func (s *Store) BackupTo(ctx context.Context, dstPath string) (string, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if dstPath == "" {
		if s.backupDir == "" {
			return "", errors.New("backup directory is not configured")
		}
		dstPath = filepath.Join(s.backupDir, fmt.Sprintf("mtt-backup-%s.db", time.Now().Format("20060102-150405")))
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return "", err
	}
	if _, err := os.Stat(dstPath); err == nil {
		ext := filepath.Ext(dstPath)
		base := strings.TrimSuffix(dstPath, ext)
		dstPath = fmt.Sprintf("%s-%d%s", base, time.Now().UnixNano()%100000, ext)
	}
	if _, err := s.writeDB.ExecContext(ctx, `VACUUM INTO ?`, filepath.ToSlash(dstPath)); err != nil {
		return "", err
	}
	return dstPath, nil
}

// BackupNow creates a tagged VACUUM INTO snapshot in backupDir and prunes older backups.
func (s *Store) BackupNow(tag string, keepCount int) (string, error) {
	return s.BackupNowContext(context.Background(), tag, keepCount)
}

// BackupNowContext creates a tagged VACUUM INTO snapshot bound to parentCtx so shutdown cancels immediately.
func (s *Store) BackupNowContext(parentCtx context.Context, tag string, keepCount int) (string, error) {
	if s.backupDir == "" {
		return "", errors.New("backup directory is not configured")
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	tag = reSafeBackupTag.ReplaceAllString(strings.TrimSpace(tag), "")
	if tag == "" {
		tag = "backup"
	}
	dst := filepath.Join(s.backupDir, fmt.Sprintf("mtt-%s-%s.db", tag, time.Now().Format("20060102-150405")))
	ctx, cancel := context.WithTimeout(parentCtx, 60*time.Second)
	defer cancel()
	out, err := s.BackupTo(ctx, dst)
	if err != nil {
		return "", err
	}
	s.PruneBackups(keepCount)
	return out, nil
}

// PruneBackups retains the newest keepCount .db backup files in backupDir.
func (s *Store) PruneBackups(keepCount int) int {
	if keepCount <= 0 || s.backupDir == "" {
		return 0
	}
	entries, err := os.ReadDir(s.backupDir)
	if err != nil {
		return 0
	}
	type item struct {
		path string
		mod  time.Time
	}
	var list []item
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".db") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, item{path: filepath.Join(s.backupDir, e.Name()), mod: fi.ModTime()})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
	removed := 0
	for i := keepCount; i < len(list); i++ {
		if os.Remove(list[i].path) == nil {
			removed++
		}
	}
	return removed
}

// ---------- Settings ----------

func (s *Store) LoadRuntimeSettings(bootstrap *Bootstrap) (*RuntimeSettings, error) {
	defaults := DefaultRuntimeSettings(bootstrap)
	raw, ok, err := s.GetSetting(runtimeSettingsKey)
	if err != nil {
		return defaults, err
	}
	if !ok {
		if saveErr := s.SaveRuntimeSettings(defaults); saveErr != nil {
			return defaults, saveErr
		}
		return defaults, nil
	}
	merged := defaults.Clone()
	if err := json.Unmarshal([]byte(raw), merged); err != nil {
		return defaults, err
	}
	merged.NormalizeDefaults(defaults)
	return merged, nil
}

func (s *Store) SaveRuntimeSettings(cfg *RuntimeSettings) error {
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.SetSetting(runtimeSettingsKey, string(b))
}

func (s *Store) GetSetting(key string) (string, bool, error) {
	var raw string
	err := s.readDB.QueryRow(fmt.Sprintf(`SELECT value FROM %s WHERE key = ?`, s.tbl("settings")), key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return raw, true, nil
}

func (s *Store) SetSetting(key, value string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.writeDB.Exec(fmt.Sprintf(`
INSERT INTO %s(key, value, updated_at) VALUES(?, ?, CURRENT_TIMESTAMP)
ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=CURRENT_TIMESTAMP
`, s.tbl("settings")), key, value)
	return err
}

// ---------- Translation Cache ----------

func TranslationCacheKey(engine, from, to, text string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(engine) + "|" + strings.ToLower(from) + "|" + strings.ToLower(to) + "|" + text))
	return hex.EncodeToString(sum[:])
}

func (s *Store) GetTranslationCache(key string) (string, bool) {
	var out string
	err := s.readDB.QueryRow(fmt.Sprintf(`SELECT translated_text FROM %s WHERE cache_key = ?`, s.tbl("translation_cache")), key).Scan(&out)
	if err != nil || strings.TrimSpace(out) == "" {
		return "", false
	}
	return out, true
}

func (s *Store) SetTranslationCache(key, engine, from, to, src, translated string) error {
	if strings.TrimSpace(translated) == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.writeDB.Exec(fmt.Sprintf(`
INSERT INTO %s(cache_key, engine, from_lang, to_lang, source_text, translated_text)
VALUES(?, ?, ?, ?, ?, ?)
ON CONFLICT(cache_key) DO UPDATE SET translated_text=excluded.translated_text, created_at=CURRENT_TIMESTAMP
`, s.tbl("translation_cache")), key, engine, from, to, src, translated)
	return err
}

func (s *Store) CountTranslationCache() int64 {
	var n int64
	_ = s.readDB.QueryRow(fmt.Sprintf(`SELECT COUNT(1) FROM %s`, s.tbl("translation_cache"))).Scan(&n)
	return n
}

func (s *Store) ClearTranslationCache() (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.writeDB.Exec(fmt.Sprintf(`DELETE FROM %s`, s.tbl("translation_cache")))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// HasTranslatedText reports whether text already exists as a cached translation output for toLang.
func (s *Store) HasTranslatedText(toLang, text string) bool {
	if s == nil {
		return false
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	var one int
	err := s.readDB.QueryRow(
		fmt.Sprintf(`SELECT 1 FROM %s WHERE LOWER(to_lang) = LOWER(?) AND translated_text = ? LIMIT 1`, s.tbl("translation_cache")),
		strings.TrimSpace(toLang), text,
	).Scan(&one)
	return err == nil && one == 1
}

// PruneTranslationCache retains the newest keep rows and deletes older rows.
func (s *Store) PruneTranslationCache(keep int) (int64, error) {
	if keep <= 0 {
		keep = 50000
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	t := s.tbl("translation_cache")
	res, err := s.writeDB.Exec(
		fmt.Sprintf(`DELETE FROM %s WHERE cache_key NOT IN (SELECT cache_key FROM %s ORDER BY created_at DESC, rowid DESC LIMIT ?)`, t, t),
		keep,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---------- Event Logs ----------

func (s *Store) AddEventLog(module, level, message string, meta any) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	metaJSON := "{}"
	if meta != nil {
		if b, err := json.Marshal(meta); err == nil {
			metaJSON = string(b)
		}
	}
	_, _ = s.writeDB.Exec(fmt.Sprintf(`INSERT INTO %s(module, level, message, meta_json) VALUES(?, ?, ?, ?)`, s.tbl("event_logs")), module, level, message, metaJSON)
}

func (s *Store) ListEventLogs(module string, limit int) ([]EventLog, error) {
	if limit <= 0 || limit > 2000 {
		limit = 200
	}
	q := fmt.Sprintf(`SELECT id, module, level, message, meta_json, created_at FROM %s`, s.tbl("event_logs"))
	var args []any
	if module != "" && module != "all" {
		q += ` WHERE module = ?`
		args = append(args, module)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.readDB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EventLog
	for rows.Next() {
		var l EventLog
		if err := rows.Scan(&l.ID, &l.Module, &l.Level, &l.Message, &l.MetaJSON, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// PruneEventLogs retains the newest keep rows and deletes older rows.
func (s *Store) PruneEventLogs(keep int) (int64, error) {
	if keep <= 0 {
		keep = 5000
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	t := s.tbl("event_logs")
	res, err := s.writeDB.Exec(fmt.Sprintf(`DELETE FROM %s WHERE id NOT IN (SELECT id FROM %s ORDER BY id DESC LIMIT ?)`, t, t), keep)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountEventLogsSince returns how many log entries a module recorded since the given timestamp.
func (s *Store) CountEventLogsSince(module string, since time.Time) int64 {
	var n int64
	_ = s.readDB.QueryRow(
		fmt.Sprintf(`SELECT COUNT(1) FROM %s WHERE module = ? AND created_at >= ?`, s.tbl("event_logs")),
		module, since.UTC().Format("2006-01-02 15:04:05"),
	).Scan(&n)
	return n
}
