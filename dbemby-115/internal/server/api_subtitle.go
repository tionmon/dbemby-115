package server

import (
	"log"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"dbemby-115/internal/drive"
	"dbemby-115/internal/media"
	"dbemby-115/internal/subtitle"
)

var (
	reBadFileChars = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]+`)
	reSafeLangTag  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,12}$`)
)

func isVideoFileName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".mkv", ".avi", ".wmv", ".mov", ".m4v", ".ts", ".m2ts", ".flv", ".webm", ".iso":
		return true
	default:
		return false
	}
}

func isSubtitleFileName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".srt", ".ass", ".ssa", ".vtt", ".sub":
		return true
	default:
		return false
	}
}

func stemOf(fileName string) string {
	base := filepath.Base(strings.TrimSpace(fileName))
	ext := filepath.Ext(base)
	return strings.TrimSuffix(base, ext)
}

func sanitizeSubtitleFileName(raw, fallbackExt string) string {
	clean := strings.TrimSpace(raw)
	clean = reBadFileChars.ReplaceAllString(clean, "_")
	clean = strings.Trim(clean, ". ")
	if clean == "" {
		return ""
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(clean), "."))
	if ext != "srt" && ext != "ass" && ext != "ssa" && ext != "vtt" {
		if fallbackExt == "" {
			fallbackExt = "srt"
		}
		clean += "." + fallbackExt
	}
	return clean
}

func (s *Server) resolveCodeRelDir(code string, libItems []media.Item) string {
	if len(libItems) > 0 {
		wp := strings.Trim(strings.TrimSpace(libItems[0].WebDAVPath), "/")
		if wp != "" {
			dir := path.Dir(wp)
			if dir != "" && dir != "." && dir != "/" {
				return strings.Trim(dir, "/")
			}
		}
	}
	root := strings.Trim(strings.TrimSpace(s.settings.Get().Root), "/")
	if root == "" {
		root = "nsfw/dbemby"
	}
	first := media.FirstLetterForCode(code)
	return root + "/" + first + "/" + code
}

func (s *Server) handleSubtitleSearch(w http.ResponseWriter, r *http.Request) {
	rawCode := strings.TrimSpace(r.URL.Query().Get("code"))
	code := media.NormalizeCode(rawCode)
	if code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing or invalid code"})
		return
	}
	force := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
	res := s.subtitles.Search(r.Context(), code, force)

	libItems := s.store.LookupByCode(code)
	relDir := s.resolveCodeRelDir(code, libItems)
	suggestedStem := code
	if len(libItems) > 0 && strings.TrimSpace(libItems[0].FileName) != "" {
		if st := stemOf(libItems[0].FileName); st != "" {
			suggestedStem = st
		}
	}

	if !res.Cached {
		log.Printf("SUBTITLE %s -> %d items (%dms)", res.Code, len(res.Items), res.ElapsedMs)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"code":          res.Code,
		"items":         res.Items,
		"elapsedMs":     res.ElapsedMs,
		"cached":        res.Cached,
		"inLibrary":     len(libItems) > 0,
		"targetDir":     "/" + relDir,
		"suggestedStem": suggestedStem,
	})
}

func (s *Server) handleSubtitlePreview(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if rawURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing url"})
		return
	}
	data, ext, err := s.subtitles.FetchContent(r.Context(), rawURL)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"ext":     ext,
		"size":    len(data),
		"preview": subtitle.DecodeTextPreview(data, 180),
	})
}

func (s *Server) handleSubtitleUpload(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code     string `json:"code"`
		URL      string `json:"url"`
		FileName string `json:"fileName"`
		LangTag  string `json:"langTag"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	code := media.NormalizeCode(body.Code)
	if code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "无效番号"})
		return
	}
	if strings.TrimSpace(body.URL) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少字幕下载地址"})
		return
	}
	if !s.client.IsLoggedIn() {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "115 网盘未登录，请先在管理后台登录"})
		return
	}

	ctx := r.Context()
	data, ext, err := s.subtitles.FetchContent(ctx, body.URL)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if ext != "srt" && ext != "ass" && ext != "ssa" && ext != "vtt" {
		ext = "srt"
	}

	libItems := s.store.LookupByCode(code)
	relDir := s.resolveCodeRelDir(code, libItems)
	dirID, err := s.client.CreateFolderPath(ctx, "0", relDir)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "定位 115 目标目录失败: " + err.Error()})
		return
	}

	existing, _ := s.client.ListFiles(ctx, dirID)

	targetName := sanitizeSubtitleFileName(body.FileName, ext)
	if targetName == "" {
		stem := code
		// Prefer matching the actual main video filename in the 115 folder so Emby/MPV/PotPlayer auto-load it.
		var bestVideo *drive.FileItem
		for i := range existing {
			it := &existing[i]
			if !it.IsDirectory && isVideoFileName(it.Name) {
				if bestVideo == nil || it.Size > bestVideo.Size {
					bestVideo = it
				}
			}
		}
		if bestVideo != nil {
			if st := stemOf(bestVideo.Name); st != "" {
				stem = st
			}
		} else if len(libItems) > 0 && strings.TrimSpace(libItems[0].FileName) != "" {
			if st := stemOf(libItems[0].FileName); st != "" {
				stem = st
			}
		}
		langTag := strings.TrimSpace(body.LangTag)
		if !reSafeLangTag.MatchString(langTag) {
			langTag = "zh"
		}
		targetName = sanitizeSubtitleFileName(stem+"."+langTag+"."+ext, ext)
	}

	// Replace any existing same-named subtitle file so 115 won't keep duplicate "(1)" copies.
	var oldIDs []string
	for _, it := range existing {
		if !it.IsDirectory && strings.EqualFold(it.Name, targetName) && isSubtitleFileName(it.Name) {
			oldIDs = append(oldIDs, it.ID)
		}
	}
	replaced := false
	if len(oldIDs) > 0 {
		if err := s.client.DeleteFiles(ctx, oldIDs, dirID); err == nil {
			replaced = true
		} else {
			log.Printf("SUBTITLE replace delete warning (%s): %v", targetName, err)
		}
	}

	if err := s.client.UploadFile(ctx, dirID, targetName, data); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "上传字幕到 115 失败: " + err.Error()})
		return
	}

	log.Printf("SUBTITLE UPLOAD %s -> /%s/%s (%d bytes, replaced=%v)", code, relDir, targetName, len(data), replaced)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"code":     code,
		"dirId":    dirID,
		"dirPath":  "/" + relDir,
		"fileName": targetName,
		"size":     len(data),
		"replaced": replaced,
	})
}
