package media

import (
	"fmt"
	"strings"
	"time"
)

// MediaGroup represents a user-defined collection/group in the Media Library.
type MediaGroup struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Count     int    `json:"count"`
	CreatedAt int64  `json:"createdAt,omitempty"`
}

func (s *Store) refreshGroupsCacheFromDB() {
	groups := make([]MediaGroup, 0, 12)
	if rows, err := s.ReadDB().Query(`
		SELECT g.id, g.name, g.created_at, COUNT(gi.code)
		FROM media_groups g
		LEFT JOIN media_group_items gi ON gi.group_id = g.id
		GROUP BY g.id
		ORDER BY g.sort_order ASC, g.id ASC
	`); err == nil {
		for rows.Next() {
			var g MediaGroup
			if err := rows.Scan(&g.ID, &g.Name, &g.CreatedAt, &g.Count); err == nil {
				groups = append(groups, g)
			}
		}
		_ = rows.Close()
	}

	members := make(map[string][]MediaGroup)
	if rows, err := s.ReadDB().Query(`
		SELECT gi.code, g.id, g.name
		FROM media_group_items gi
		INNER JOIN media_groups g ON g.id = gi.group_id
		ORDER BY g.sort_order ASC, g.id ASC
	`); err == nil {
		for rows.Next() {
			var code string
			var g MediaGroup
			if err := rows.Scan(&code, &g.ID, &g.Name); err == nil {
				members[code] = append(members[code], g)
			}
		}
		_ = rows.Close()
	}

	s.mu.Lock()
	s.groupsCache = groups
	s.groupMemberCache = members
	s.mu.Unlock()
}

// ListGroups returns all custom library groups from RAM cache (zero SQLite query).
func (s *Store) ListGroups() []MediaGroup {
	s.mu.RLock()
	out := make([]MediaGroup, len(s.groupsCache))
	copy(out, s.groupsCache)
	s.mu.RUnlock()
	return out
}

// CreateGroup creates (or returns existing) custom library group by trimmed name.
func (s *Store) CreateGroup(rawName string) (MediaGroup, error) {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return MediaGroup{}, fmt.Errorf("分组名称不能为空")
	}
	if len([]rune(name)) > 32 {
		return MediaGroup{}, fmt.Errorf("分组名称不能超过 32 个字")
	}
	now := time.Now().Unix()
	s.dbWriteMu.Lock()
	_, err := s.db.Exec(`INSERT OR IGNORE INTO media_groups(name, sort_order, created_at) VALUES(?, 0, ?)`, name, now)
	if err != nil {
		s.dbWriteMu.Unlock()
		return MediaGroup{}, err
	}
	var g MediaGroup
	err = s.db.QueryRow(`
		SELECT g.id, g.name, g.created_at, COUNT(gi.code)
		FROM media_groups g
		LEFT JOIN media_group_items gi ON gi.group_id = g.id
		WHERE g.name = ?
		GROUP BY g.id
	`, name).Scan(&g.ID, &g.Name, &g.CreatedAt, &g.Count)
	if err == nil {
		s.refreshGroupsCacheFromDB()
	}
	s.dbWriteMu.Unlock()
	return g, err
}

// DeleteGroup removes a custom group and all its work-code links (never deletes media files).
func (s *Store) DeleteGroup(id int64) (bool, error) {
	if id <= 0 {
		return false, nil
	}
	s.dbWriteMu.Lock()
	tx, err := s.db.Begin()
	if err != nil {
		s.dbWriteMu.Unlock()
		return false, err
	}
	_, _ = tx.Exec(`DELETE FROM media_group_items WHERE group_id = ?`, id)
	res, err := tx.Exec(`DELETE FROM media_groups WHERE id = ?`, id)
	if err != nil {
		_ = tx.Rollback()
		s.dbWriteMu.Unlock()
		return false, err
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		s.dbWriteMu.Unlock()
		return false, err
	}
	if n > 0 {
		s.refreshGroupsCacheFromDB()
	}
	s.dbWriteMu.Unlock()
	return n > 0, nil
}

// SetWorkGroups replaces the set of group IDs assigned to a single normalized work code.
func (s *Store) SetWorkGroups(rawCode string, groupIDs []int64) error {
	code := NormalizeCode(rawCode)
	if code == "" {
		return fmt.Errorf("无效番号")
	}
	now := time.Now().Unix()
	s.dbWriteMu.Lock()
	tx, err := s.db.Begin()
	if err != nil {
		s.dbWriteMu.Unlock()
		return err
	}
	if _, err := tx.Exec(`DELETE FROM media_group_items WHERE code = ?`, code); err != nil {
		_ = tx.Rollback()
		s.dbWriteMu.Unlock()
		return err
	}
	seen := make(map[int64]bool)
	for _, gid := range groupIDs {
		if gid <= 0 || seen[gid] {
			continue
		}
		seen[gid] = true
		if _, err := tx.Exec(`INSERT OR IGNORE INTO media_group_items(group_id, code, added_at) VALUES(?, ?, ?)`, gid, code, now); err != nil {
			_ = tx.Rollback()
			s.dbWriteMu.Unlock()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		s.dbWriteMu.Unlock()
		return err
	}
	s.refreshGroupsCacheFromDB()
	s.dbWriteMu.Unlock()
	return nil
}

// ToggleWorkGroup adds or removes one work code from one group.
func (s *Store) ToggleWorkGroup(rawCode string, groupID int64, add bool) error {
	code := NormalizeCode(rawCode)
	if code == "" || groupID <= 0 {
		return fmt.Errorf("无效番号或分组 ID")
	}
	s.dbWriteMu.Lock()
	var err error
	if add {
		_, err = s.db.Exec(`INSERT OR IGNORE INTO media_group_items(group_id, code, added_at) VALUES(?, ?, ?)`, groupID, code, time.Now().Unix())
	} else {
		_, err = s.db.Exec(`DELETE FROM media_group_items WHERE group_id = ? AND code = ?`, groupID, code)
	}
	if err == nil {
		s.refreshGroupsCacheFromDB()
	}
	s.dbWriteMu.Unlock()
	return err
}

// ListAllGroupMemberships returns code -> []MediaGroup from RAM cache (zero SQLite query).
func (s *Store) ListAllGroupMemberships() map[string][]MediaGroup {
	s.mu.RLock()
	out := make(map[string][]MediaGroup, len(s.groupMemberCache))
	for k, v := range s.groupMemberCache {
		cp := make([]MediaGroup, len(v))
		copy(cp, v)
		out[k] = cp
	}
	s.mu.RUnlock()
	return out
}
