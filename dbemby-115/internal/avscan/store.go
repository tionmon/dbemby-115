package avscan

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const avscanSchemaSQL = `
CREATE TABLE IF NOT EXISTS avscan_history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	image_sha256 TEXT NOT NULL,
	filename TEXT NOT NULL,
	top_code TEXT NOT NULL DEFAULT '',
	best_similarity REAL NOT NULL DEFAULT 0,
	result_count INTEGER NOT NULL DEFAULT 0,
	results_json TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_avscan_history_created ON avscan_history(created_at DESC, id DESC);
`

// OpenSQLite opens a dual-pool WAL SQLite database following dbemby-115 conventions.
// For ":memory:" databases, readDB reuses writeDB so all queries share the single in-memory instance.
func OpenSQLite(dbPath string) (writeDB *sql.DB, readDB *sql.DB, err error) {
	isMem := dbPath == ":memory:" || strings.HasPrefix(dbPath, "file::memory:")
	if !isMem {
		if mkErr := os.MkdirAll(filepath.Dir(dbPath), 0o700); mkErr != nil {
			return nil, nil, fmt.Errorf("avscan sqlite mkdir: %w", mkErr)
		}
	}

	writeDSN := dbPath
	if !isMem {
		writeDSN = fmt.Sprintf(
			"file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)",
			filepath.ToSlash(dbPath),
		)
	}
	wdb, err := sql.Open("sqlite", writeDSN)
	if err != nil {
		return nil, nil, fmt.Errorf("avscan sqlite open write: %w", err)
	}
	wdb.SetMaxOpenConns(1)
	if err := wdb.Ping(); err != nil {
		_ = wdb.Close()
		return nil, nil, fmt.Errorf("avscan sqlite ping write: %w", err)
	}

	if isMem {
		return wdb, wdb, nil
	}

	readDSN := fmt.Sprintf(
		"file:%s?_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)&_pragma=query_only(ON)",
		filepath.ToSlash(dbPath),
	)
	rdb, err := sql.Open("sqlite", readDSN)
	if err != nil {
		_ = wdb.Close()
		return nil, nil, fmt.Errorf("avscan sqlite open read: %w", err)
	}
	rdb.SetMaxOpenConns(6)
	rdb.SetMaxIdleConns(4)
	if err := rdb.Ping(); err != nil {
		_ = rdb.Close()
		_ = wdb.Close()
		return nil, nil, fmt.Errorf("avscan sqlite ping read: %w", err)
	}

	return wdb, rdb, nil
}

// InitSchema initializes the avscan_history table and index on db.
func InitSchema(db *sql.DB) error {
	if db == nil {
		return errors.New("avscan: nil sqlite db")
	}
	if _, err := db.Exec(avscanSchemaSQL); err != nil {
		return fmt.Errorf("avscan init schema: %w", err)
	}
	return nil
}

// HistoryStore provides serialized SQLite persistence for avscan search history.
type HistoryStore struct {
	writeDB *sql.DB
	readDB  *sql.DB
	writeMu sync.Mutex
}

// NewHistoryStore wraps dual write/read SQLite pools (readDB defaults to writeDB if nil).
func NewHistoryStore(writeDB, readDB *sql.DB) *HistoryStore {
	if writeDB == nil {
		return nil
	}
	if readDB == nil {
		readDB = writeDB
	}
	return &HistoryStore{
		writeDB: writeDB,
		readDB:  readDB,
	}
}

// SaveHistory inserts a search history record and prunes oldest entries beyond limit (>0).
func (h *HistoryStore) SaveHistory(rec HistoryRecord, limit int) (int64, error) {
	if h == nil || h.writeDB == nil {
		return 0, nil
	}
	results := rec.Results
	if results == nil {
		results = []WorkResult{}
	}
	resultsBytes, err := json.Marshal(results)
	if err != nil {
		return 0, fmt.Errorf("avscan marshal history results: %w", err)
	}
	topCode := strings.TrimSpace(rec.TopCode)
	bestSim := rec.BestSimilarity
	resultCount := rec.ResultCount
	if resultCount == 0 && len(results) > 0 {
		resultCount = len(results)
	}
	if topCode == "" && len(results) > 0 {
		if results[0].NormalizedCode != "" {
			topCode = results[0].NormalizedCode
		} else {
			topCode = results[0].VideoCode
		}
	}
	if bestSim == 0 && len(results) > 0 {
		bestSim = results[0].BestSimilarity
	}
	createdAt := rec.CreatedAt
	if createdAt <= 0 {
		createdAt = time.Now().UnixMilli()
	}

	h.writeMu.Lock()
	defer h.writeMu.Unlock()

	tx, err := h.writeDB.Begin()
	if err != nil {
		return 0, fmt.Errorf("avscan begin history tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	res, err := tx.Exec(
		`INSERT INTO avscan_history (image_sha256, filename, top_code, best_similarity, result_count, results_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		rec.ImageSHA256, rec.Filename, topCode, bestSim, resultCount, string(resultsBytes), createdAt,
	)
	if err != nil {
		return 0, fmt.Errorf("avscan insert history: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("avscan history last insert id: %w", err)
	}

	if limit > 0 {
		if _, err := tx.Exec(
			`DELETE FROM avscan_history
			 WHERE id NOT IN (
				SELECT id FROM avscan_history ORDER BY created_at DESC, id DESC LIMIT ?
			 )`,
			limit,
		); err != nil {
			return 0, fmt.Errorf("avscan prune history: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("avscan commit history tx: %w", err)
	}
	committed = true
	return id, nil
}

// ListHistoryPaged returns paginated search history filtered optionally by q.
func (h *HistoryStore) ListHistoryPaged(q string, page, pageSize int) (PagedHistory, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	} else if pageSize > 100 {
		pageSize = 100
	}
	out := PagedHistory{
		Items:    []HistoryRecord{},
		Total:    0,
		Page:     page,
		PageSize: pageSize,
	}
	if h == nil || h.readDB == nil {
		return out, nil
	}

	q = strings.TrimSpace(q)
	whereClause := ""
	var args []any
	if q != "" {
		pat := "%" + escapeSQLLike(strings.ToLower(q)) + "%"
		whereClause = ` WHERE LOWER(top_code) LIKE ? ESCAPE '\' OR LOWER(filename) LIKE ? ESCAPE '\' OR LOWER(image_sha256) LIKE ? ESCAPE '\' OR LOWER(results_json) LIKE ? ESCAPE '\'`
		args = append(args, pat, pat, pat, pat)
	}

	var total int
	if err := h.readDB.QueryRow(`SELECT COUNT(*) FROM avscan_history`+whereClause, args...).Scan(&total); err != nil {
		return out, fmt.Errorf("avscan count history: %w", err)
	}
	out.Total = total
	if total == 0 {
		return out, nil
	}

	offset := (page - 1) * pageSize
	queryArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := h.readDB.Query(
		`SELECT id, image_sha256, filename, top_code, best_similarity, result_count, results_json, created_at
		 FROM avscan_history`+whereClause+`
		 ORDER BY created_at DESC, id DESC
		 LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return out, fmt.Errorf("avscan query history: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var rec HistoryRecord
		var resultsJSON string
		if err := rows.Scan(
			&rec.ID,
			&rec.ImageSHA256,
			&rec.Filename,
			&rec.TopCode,
			&rec.BestSimilarity,
			&rec.ResultCount,
			&resultsJSON,
			&rec.CreatedAt,
		); err != nil {
			return out, fmt.Errorf("avscan scan history: %w", err)
		}
		rec.Results = []WorkResult{}
		if strings.TrimSpace(resultsJSON) != "" {
			_ = json.Unmarshal([]byte(resultsJSON), &rec.Results)
		}
		out.Items = append(out.Items, rec)
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("avscan iterate history: %w", err)
	}
	return out, nil
}

// DeleteHistory removes a single history row by ID and reports whether a row was deleted.
func (h *HistoryStore) DeleteHistory(id int64) (bool, error) {
	if h == nil || h.writeDB == nil {
		return false, nil
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()

	res, err := h.writeDB.Exec(`DELETE FROM avscan_history WHERE id = ?`, id)
	if err != nil {
		return false, fmt.Errorf("avscan delete history: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ClearHistory removes all history rows and returns the count deleted.
func (h *HistoryStore) ClearHistory() (int64, error) {
	if h == nil || h.writeDB == nil {
		return 0, nil
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()

	res, err := h.writeDB.Exec(`DELETE FROM avscan_history`)
	if err != nil {
		return 0, fmt.Errorf("avscan clear history: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func escapeSQLLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// LoadConfigFromMeta reads persisted avscan settings from MetaStore on top of defaults.
func LoadConfigFromMeta(store MetaStore, defaults Config) Config {
	base := SanitizeConfig(defaults)
	if store == nil {
		return base
	}
	raw := strings.TrimSpace(store.GetMeta(MetaKeySettings, ""))
	if raw == "" {
		return base
	}
	loaded := base
	if err := json.Unmarshal([]byte(raw), &loaded); err != nil {
		return base
	}
	return SanitizeConfig(loaded)
}

// SaveConfigToMeta serializes cfg into MetaStore under MetaKeySettings.
func SaveConfigToMeta(store MetaStore, cfg Config) error {
	if store == nil {
		return nil
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("avscan marshal config: %w", err)
	}
	if err := store.SetMeta(MetaKeySettings, string(data)); err != nil {
		return fmt.Errorf("avscan persist config: %w", err)
	}
	return nil
}
