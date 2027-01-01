package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"path"
	"strings"
	"time"

	"dbemby-115/internal/emby"
	"dbemby-115/internal/media"
)

// isUnderArchiveRoot strictly checks that a normalized WebDAV file path is located inside
// the configured archive root (e.g. "/nsfw/dbemby/...") so 115 deletion can NEVER cross outside.
func isUnderArchiveRoot(webdavPath, archiveRoot string) bool {
	root := strings.Trim(strings.ReplaceAll(strings.TrimSpace(archiveRoot), `\`, "/"), "/")
	if root == "" {
		return false
	}
	clean := media.NormalizeWebDAVPath(webdavPath)
	if clean == "" || strings.Contains(clean, "..") {
		return false
	}
	prefix := "/" + strings.ToLower(root) + "/"
	low := strings.ToLower(clean)
	return strings.HasPrefix(low, prefix) && len(clean) > len(prefix)
}

// isExactWorkSubfolder verifies folderPath is strictly `<archiveRoot>/<FirstLetter>/<CODE>`
// (2 levels below archiveRoot) before allowing empty-folder cleanup on 115.
func isExactWorkSubfolder(folderPath, archiveRoot, normCode string) bool {
	root := strings.Trim(strings.ReplaceAll(strings.TrimSpace(archiveRoot), `\`, "/"), "/")
	code := media.NormalizeCode(normCode)
	if root == "" || code == "" {
		return false
	}
	want := strings.ToLower(root + "/" + media.FirstLetterForCode(code) + "/" + code)
	got := strings.ToLower(strings.Trim(strings.ReplaceAll(strings.TrimSpace(folderPath), `\`, "/"), "/"))
	return got == want
}

func (s *Server) handleWorkDelete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code        string `json:"code"`
		PickCode    string `json:"pickCode"`
		DeleteLocal bool   `json:"deleteLocal"`
		DeleteEmby  bool   `json:"deleteEmby"`
		Delete115   bool   `json:"delete115"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	pickCode := strings.TrimSpace(body.PickCode)
	code := media.NormalizeCode(body.Code)
	if pickCode == "" && code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "必须指定番号 (code) 或 pickCode"})
		return
	}
	if !body.DeleteLocal && !body.DeleteEmby && !body.Delete115 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请至少勾选一项删除目标"})
		return
	}

	// Resolve target media items
	var targetItems []media.Item
	if pickCode != "" {
		if it, ok := s.store.GetByPickCode(pickCode); ok {
			if code != "" && media.CanonicalCodeKey(code) != media.CanonicalCodeKey(it.Code) {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"ok":    false,
					"error": fmt.Sprintf("pickCode 属于 %s，与请求番号 %s 不一致，已拒绝删除", it.Code, code),
				})
				return
			}
			targetItems = []media.Item{it}
			code = it.Code
		}
	} else if code != "" {
		targetItems = s.store.LookupByCode(code)
	}

	allCodeItems := []media.Item(nil)
	if code != "" {
		allCodeItems = s.store.LookupByCode(code)
	}
	deletingWholeWork := pickCode == "" || (len(allCodeItems) > 0 && len(targetItems) >= len(allCodeItems))

	deleted115Files := 0
	deleted115Folder := false

	// Step 1: Delete from 115 cloud (moves to 115 Recycle Bin) FIRST so any failure aborts safely without desyncing local state!
	if body.Delete115 && len(targetItems) > 0 {
		if s.client == nil || !s.client.IsLoggedIn() {
			writeJSON(w, http.StatusPreconditionRequired, map[string]any{
				"ok":    false,
				"error": "115 尚未登录，无法删除网盘文件",
			})
			return
		}
		curRoot := s.settings.Get().Root
		fileIDs := make([]string, 0, len(targetItems))
		seenFID := make(map[string]struct{}, len(targetItems))
		var candidateFolders []string
		seenFolder := make(map[string]struct{})

		for _, it := range targetItems {
			if !isUnderArchiveRoot(it.WebDAVPath, curRoot) {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"ok":    false,
					"error": fmt.Sprintf("安全拦截：文件 %s 不在归档根目录 /%s 下，拒绝删除 115 原文件", it.WebDAVPath, strings.Trim(curRoot, "/")),
				})
				return
			}
			fid := strings.TrimSpace(it.FileID)
			if fid == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"ok":    false,
					"error": fmt.Sprintf("缺少 115 file_id（%s），请先执行一次全库同步 115 后再删除", it.FileName),
				})
				return
			}
			if _, dup := seenFID[fid]; !dup {
				seenFID[fid] = struct{}{}
				fileIDs = append(fileIDs, fid)
			}
			if deletingWholeWork && code != "" {
				dir := strings.Trim(path.Dir(media.NormalizeWebDAVPath(it.WebDAVPath)), "/")
				if isExactWorkSubfolder(dir, curRoot, code) {
					if _, dup := seenFolder[dir]; !dup {
						seenFolder[dir] = struct{}{}
						candidateFolders = append(candidateFolders, dir)
					}
				}
			}
		}

		delCtx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		if err := s.client.DeleteFiles(delCtx, fileIDs, ""); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"ok":    false,
				"error": "删除 115 网盘文件失败：" + err.Error(),
			})
			return
		}
		deleted115Files = len(fileIDs)
		log.Printf("DELETE 115 %s | moved %d file(s) to 115 recycle bin", code, deleted115Files)

		// Best-effort cleanup of the exact empty work folder `<root>/<Letter>/<CODE>` when deleting whole work.
		for _, folderPath := range candidateFolders {
			cid, fErr := s.client.FindFolderByPath(delCtx, folderPath)
			if fErr != nil || cid == "" || cid == "0" {
				continue
			}
			rem, lErr := s.client.ListFiles(delCtx, cid)
			if lErr != nil || len(rem) > 0 {
				continue
			}
			if rmErr := s.client.DeleteFiles(delCtx, []string{cid}, ""); rmErr == nil {
				deleted115Folder = true
				log.Printf("DELETE 115 %s | removed empty work folder /%s (cid=%s)", code, folderPath, cid)
			}
		}
	}

	// Step 2: Delete local index + 302 cache (always remove when deleteLocal OR delete115 succeeded)
	deletedLocal := 0
	if body.DeleteLocal || body.Delete115 {
		if len(targetItems) > 0 {
			for _, it := range targetItems {
				if ok, err := s.store.DeletePickCode(it.PickCode); err == nil && ok {
					deletedLocal++
				}
				if s.resolver != nil {
					s.resolver.InvalidatePickCode(it.PickCode)
				}
			}
		} else if pickCode != "" {
			if ok, err := s.store.DeletePickCode(pickCode); err == nil && ok {
				deletedLocal++
			}
			if s.resolver != nil {
				s.resolver.InvalidatePickCode(pickCode)
			}
		}
	}

	// Step 3: Delete Emby STRM + notify Emby Server (or rewrite remaining STRMs if a single part of multi-part work was deleted)
	deletedEmby := false
	removedEmbyFiles := false
	notifiedEmby := false
	embyErrMsg := ""
	if body.DeleteEmby && s.emby != nil && code != "" {
		remaining := s.store.LookupByCode(code)
		if deletingWholeWork || len(remaining) == 0 {
			rmFiles, notified, eErr := s.emby.DeleteItem(r.Context(), code, true)
			if eErr != nil {
				embyErrMsg = eErr.Error()
			} else {
				deletedEmby = true
				removedEmbyFiles = rmFiles
				notifiedEmby = notified
			}
		} else if len(remaining) > 0 {
			cfg := s.emby.Config()
			playBase := strings.TrimRight(strings.TrimSpace(cfg.PlayBaseURL), "/")
			if playBase == "" {
				playBase = s.baseURL(r)
			}
			if cfg.StrmLocalDir != "" {
				if _, written, wErr := emby.WriteSTRMFiles(cfg.StrmLocalDir, code, remaining, playBase); wErr == nil && len(written) > 0 {
					embyDir := emby.EmbyWorkDir(cfg.StrmEmbyPath, code)
					_ = s.emby.Store().Upsert(emby.ItemRecord{
						Code:      code,
						StrmDir:   embyDir,
						StrmFiles: written,
						Status:    "ready",
					})
					if cfg.IsReady() {
						paths := make([]string, 0, len(written)+1)
						paths = append(paths, embyDir)
						for _, fn := range written {
							paths = append(paths, path.Join(embyDir, fn))
						}
						nCtx, nCancel := context.WithTimeout(r.Context(), 8*time.Second)
						if s.emby.Client().NotifyPathUpdated(nCtx, cfg.ServerURL, cfg.APIKey, paths) == nil {
							notifiedEmby = true
						}
						nCancel()
					}
					removedEmbyFiles = true
				}
			}
		}
	}

	if embyErrMsg != "" && !body.DeleteLocal && !body.Delete115 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok":        false,
			"code":      code,
			"embyError": embyErrMsg,
			"error":     "Emby 移除失败：" + embyErrMsg,
		})
		return
	}

	parts := make([]string, 0, 4)
	if deleted115Files > 0 {
		if deleted115Folder {
			parts = append(parts, fmt.Sprintf("115 已移入回收站（%d 文件 + 空目录）", deleted115Files))
		} else {
			parts = append(parts, fmt.Sprintf("115 已移入回收站（%d 文件）", deleted115Files))
		}
	}
	if deletedLocal > 0 {
		parts = append(parts, fmt.Sprintf("本地索引已移出（%d 条）", deletedLocal))
	}
	if deletedEmby {
		if notifiedEmby {
			parts = append(parts, "Emby STRM 已删并通知扫库移出")
		} else if removedEmbyFiles {
			parts = append(parts, "Emby 记录与本地 STRM 已移除")
		} else {
			parts = append(parts, "Emby 记录已移除")
		}
	}
	if embyErrMsg != "" {
		parts = append(parts, "Emby 移除异常："+embyErrMsg)
	}
	msg := strings.Join(parts, " · ")
	if msg == "" {
		msg = "未找到需要删除的记录"
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"code":             code,
		"pickCode":         pickCode,
		"deletedLocal":     deletedLocal,
		"deleted115Files":  deleted115Files,
		"deleted115Folder": deleted115Folder,
		"deletedEmby":      deletedEmby,
		"removedEmbyFiles": removedEmbyFiles,
		"notifiedEmby":     notifiedEmby,
		"message":          msg,
	})
}
