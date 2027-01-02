package server

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"runtime/metrics"
	"strconv"
	"strings"
	"time"

	"dbemby-115/internal/media"
)

var reValidPickCode = regexp.MustCompile(`^[A-Za-z0-9_-]{4,64}$`)

type apiItemView struct {
	PickCode   string `json:"pickCode"`
	Code       string `json:"code"`
	FileID     string `json:"fileId"`
	FileName   string `json:"fileName"`
	WebDAVPath string `json:"webdavPath"`
	FileSize   int64  `json:"fileSize"`
	PartIndex  int    `json:"partIndex"`
	IsVR       bool   `json:"isVr"`
	ShortURL   string `json:"shortUrl"`
}

func (s *Server) itemView(base string, it media.Item) apiItemView {
	shortURL := fmt.Sprintf("%s/p/%s/%s", base, url.PathEscape(it.PickCode), url.PathEscape(it.FileName))
	return apiItemView{
		PickCode:   it.PickCode,
		Code:       it.Code,
		FileID:     it.FileID,
		FileName:   it.FileName,
		WebDAVPath: it.WebDAVPath,
		FileSize:   it.FileSize,
		PartIndex:  it.PartIndex,
		IsVR:       it.IsVR,
		ShortURL:   shortURL,
	}
}

// readHeapMetrics reads live heap & total Go runtime memory via runtime/metrics WITHOUT triggering a STW pause.
func readHeapMetrics() (allocMB, sysMB string) {
	samples := []metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/total:bytes"},
	}
	metrics.Read(samples)
	var allocBytes, totalBytes uint64
	if samples[0].Value.Kind() == metrics.KindUint64 {
		allocBytes = samples[0].Value.Uint64()
	}
	if samples[1].Value.Kind() == metrics.KindUint64 {
		totalBytes = samples[1].Value.Uint64()
	}
	return fmt.Sprintf("%.1f", float64(allocBytes)/(1024*1024)), fmt.Sprintf("%.1f", float64(totalBytes)/(1024*1024))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	st := s.store.Stats()
	cur := s.settings.Get()
	scriptVer := s.cachedUserscriptVersion()
	allocMB, sysMB := readHeapMetrics()
	embyEnabled := false
	embyPublicURL := ""
	embyAutoPlay := false
	var embyStats any
	if s.emby != nil {
		ec := s.emby.Config()
		embyEnabled = ec.IsReady()
		embyPublicURL = ec.EffectivePublicURL()
		embyAutoPlay = ec.AutoPlayOnIngest
		embyStats = s.emby.Store().Stats()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"service":             "dbemby-115",
		"version":             Version,
		"loggedIn":            s.client.IsLoggedIn(),
		"mode":                s.client.Mode(),
		"count":               st.Count,
		"codes":               st.Codes,
		"cacheSize":           s.resolver.CacheSize(),
		"observedPlayerUa":    s.resolver.PrimaryPlayerUA(),
		"observedPlayerUas":   s.resolver.ObservedPlayerUAs(),
		"allocMB":             allocMB,
		"sysMB":               sysMB,
		"authRequired":        s.apiToken != "",
		"root":                cur.Root,
		"minSizeMb":           cur.MinSizeMB,
		"adminPlayerScheme":   cur.AdminPlayerScheme,
		"adminVrPlayerScheme": cur.AdminVRPlayerScheme,
		"playerMultiWindow":   cur.PlayerMultiWindow,
		"magnetAutoSearch":    cur.MagnetAutoSearch,
		"magnetPriorityRules": cur.MagnetPriorityRules,
		"translateMode":       cur.TranslateMode,
		"translateProvider":   cur.TranslateProvider,
		"translateTargetLang": cur.TranslateTargetLang,
		"translateStats":      s.translator.Stats(),
		"trailerStats":        s.trailer.Stats(),
		"playlogStats":        s.playlog.Stats(),
		"embyEnabled":         embyEnabled,
		"embyPublicUrl":       embyPublicURL,
		"embyAutoPlay":        embyAutoPlay,
		"embyStats":           embyStats,
		"userscriptVersion":   scriptVer,
	})
}

func (s *Server) handleLookup(w http.ResponseWriter, r *http.Request) {
	rawCode := strings.TrimSpace(r.URL.Query().Get("code"))
	code := media.NormalizeCode(rawCode)
	if code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing code"})
		return
	}
	items := s.store.LookupByCode(code)
	var embySt any
	if s.emby != nil {
		embySt = s.emby.StatusFor(code)
	}
	if len(items) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"found": false,
			"code":  code,
			"items": []any{},
			"emby":  embySt,
		})
		return
	}
	if r.URL.Query().Get("prewarm") == "1" {
		s.resolver.PrewarmAsync(items, r.URL.Query().Get("ua"))
	}
	base := s.baseURL(r)
	views := make([]apiItemView, len(items))
	for i, it := range items {
		views[i] = s.itemView(base, it)
	}
	m3uURL := ""
	if len(views) > 1 {
		m3uURL = fmt.Sprintf("%s/m3u/%s.m3u", base, url.PathEscape(items[0].Code))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"found":       true,
		"code":        items[0].Code,
		"count":       len(views),
		"isMultiPart": len(views) > 1,
		"shortUrl":    views[0].ShortURL,
		"m3uUrl":      m3uURL,
		"items":       views,
		"emby":        embySt,
	})
}

func (s *Server) handleLookupBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Codes []string `json:"codes"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	base := s.baseURL(r)
	limit := len(body.Codes)
	if limit > 300 {
		limit = 300
	}
	normCodes := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)
	for _, raw := range body.Codes[:limit] {
		norm := media.NormalizeCode(raw)
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		normCodes = append(normCodes, norm)
	}
	batchHits := s.store.LookupBatch(normCodes)
	found := make(map[string]any, len(batchHits))
	for norm, items := range batchHits {
		if len(items) == 0 {
			continue
		}
		views := make([]apiItemView, len(items))
		for i, it := range items {
			views[i] = s.itemView(base, it)
		}
		m3uURL := ""
		if len(views) > 1 {
			m3uURL = fmt.Sprintf("%s/m3u/%s.m3u", base, url.PathEscape(items[0].Code))
		}
		found[norm] = map[string]any{
			"code":        items[0].Code,
			"count":       len(views),
			"isMultiPart": len(views) > 1,
			"shortUrl":    views[0].ShortURL,
			"m3uUrl":      m3uURL,
			"items":       views,
		}
	}
	var embyHits any
	if s.emby != nil {
		embyHits = s.emby.StatusBatch(normCodes)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"found": found,
		"emby":  embyHits,
	})
}

func (s *Server) handleUpsert(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code      string `json:"code"`
		Prewarm   *bool  `json:"prewarm"`
		PrewarmUA string `json:"prewarmUa"`
		Items     []struct {
			PickCode   string `json:"pickCode"`
			PickCodeSn string `json:"pick_code"`
			Code       string `json:"code"`
			FileID     string `json:"fileId"`
			FileIDSn   string `json:"file_id"`
			FileName   string `json:"fileName"`
			FileNameSn string `json:"file_name"`
			WebDAVPath string `json:"webdavPath"`
			WebDAVSn   string `json:"webdav_path"`
			FileSize   int64  `json:"fileSize"`
			FileSizeSn int64  `json:"file_size"`
			PartIndex  int    `json:"partIndex"`
			IsVR       bool   `json:"isVr"`
		} `json:"items"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	toSave := make([]media.Item, 0, len(body.Items))
	for _, raw := range body.Items {
		pc := firstNonEmpty(raw.PickCode, raw.PickCodeSn)
		if pc == "" {
			continue
		}
		code := firstNonEmpty(raw.Code, body.Code)
		fid := firstNonEmpty(raw.FileID, raw.FileIDSn)
		fn := firstNonEmpty(raw.FileName, raw.FileNameSn)
		wp := firstNonEmpty(raw.WebDAVPath, raw.WebDAVSn)
		sz := raw.FileSize
		if sz == 0 {
			sz = raw.FileSizeSn
		}
		toSave = append(toSave, media.Item{
			PickCode:   pc,
			Code:       code,
			FileID:     fid,
			FileName:   fn,
			WebDAVPath: wp,
			FileSize:   sz,
			PartIndex:  raw.PartIndex,
			IsVR:       raw.IsVR,
		})
	}
	if len(toSave) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "no valid items"})
		return
	}

	saved, err := s.store.UpsertItems(toSave)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if len(saved) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "no valid items (missing code or fileName)"})
		return
	}
	for _, it := range saved {
		s.resolver.InvalidatePickCode(it.PickCode)
	}
	doPrewarm := body.Prewarm == nil || *body.Prewarm
	if doPrewarm && len(saved) > 0 {
		s.resolver.PrewarmAsync(saved, body.PrewarmUA)
		s.meta.TriggerAsyncIfMissing(saved[0].Code)
	}

	base := s.baseURL(r)
	views := make([]apiItemView, len(saved))
	for i, it := range saved {
		views[i] = s.itemView(base, it)
	}
	primaryCode := saved[0].Code
	m3uURL := ""
	if len(views) > 1 {
		m3uURL = fmt.Sprintf("%s/m3u/%s.m3u", base, url.PathEscape(primaryCode))
	}
	log.Printf("Upserted %s (%d items, prewarm=%v)", primaryCode, len(saved), doPrewarm)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"code":        primaryCode,
		"saved":       len(views),
		"isMultiPart": len(views) > 1,
		"shortUrl":    views[0].ShortURL,
		"m3uUrl":      m3uURL,
		"items":       views,
	})
}

func isSafeRootPath(raw string) bool {
	if raw == "" {
		return true
	}
	if strings.ContainsAny(raw, "\\\r\n\x00") {
		return false
	}
	for _, seg := range strings.Split(strings.Trim(raw, "/"), "/") {
		if seg == ".." || seg == "." {
			return false
		}
	}
	return true
}

func isLikelyPlayerUA(ua string) bool {
	low := strings.ToLower(strings.TrimSpace(ua))
	if low == "" {
		return false
	}
	for _, kw := range []string{"libmpv", "mpv", "potplayer", "vlc", "lavf", "infuse", "kodi", "iina", "exoplayer", "nsplayer", "trident"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Root  string `json:"root"`
		Prune *bool  `json:"prune"`
	}
	if err := readJSONBody(r, &body); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	root := strings.TrimSpace(body.Root)
	if !isSafeRootPath(root) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid root path"})
		return
	}
	if root == "" {
		root = s.settings.Get().Root
	}
	if !s.syncRunning.CompareAndSwap(false, true) {
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "媒体库全量同步正在进行中，请稍候完成后再试"})
		return
	}
	defer s.syncRunning.Store(false)

	prune := body.Prune == nil || *body.Prune
	res, err := media.SyncLibrary(r.Context(), s.store, s.client, root, prune)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListItems(w http.ResponseWriter, r *http.Request) {
	pageSize := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("pageSize")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			pageSize = n
		}
	} else if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 500 {
			pageSize = n
		}
	}
	page := 1
	if raw := strings.TrimSpace(r.URL.Query().Get("page")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			page = n
		}
	}
	q := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("q")))
	filter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("filter")))

	allItems := s.store.ListItems(0)
	var codeCounts map[string]int
	if filter == "multipart" {
		codeCounts = make(map[string]int, len(allItems))
		for _, it := range allItems {
			codeCounts[media.CanonicalCodeKey(it.Code)]++
		}
	}

	matched := make([]media.Item, 0, minInt(len(allItems), pageSize))
	for _, it := range allItems {
		if filter == "vr" && !it.IsVR {
			continue
		}
		if filter == "2d" && it.IsVR {
			continue
		}
		if filter == "multipart" && codeCounts[media.CanonicalCodeKey(it.Code)] < 2 {
			continue
		}
		if q != "" &&
			!strings.Contains(strings.ToUpper(it.Code), q) &&
			!strings.Contains(strings.ToUpper(it.FileName), q) &&
			!strings.Contains(strings.ToUpper(it.PickCode), q) {
			continue
		}
		matched = append(matched, it)
	}

	filteredCount := len(matched)
	totalPages := (filteredCount + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}
	startIdx := (page - 1) * pageSize
	if startIdx < 0 {
		startIdx = 0
	}
	if startIdx > filteredCount {
		startIdx = filteredCount
	}
	endIdx := startIdx + pageSize
	if endIdx > filteredCount {
		endIdx = filteredCount
	}

	base := s.baseURL(r)
	pageSlice := matched[startIdx:endIdx]
	views := make([]apiItemView, len(pageSlice))
	for i, it := range pageSlice {
		views[i] = s.itemView(base, it)
	}
	st := s.store.Stats()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"total":      st.Count,
		"codes":      st.Codes,
		"filtered":   filteredCount,
		"page":       page,
		"pageSize":   pageSize,
		"totalPages": totalPages,
		"items":      views,
	})
}

func (s *Server) handleDeleteItem(w http.ResponseWriter, r *http.Request) {
	pc := strings.TrimSpace(r.PathValue("pickcode"))
	if pc == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing pickcode"})
		return
	}
	deleted, err := s.store.DeletePickCode(pc)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.resolver.InvalidatePickCode(pc)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}

func is115FileNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	// Never prune local media index on transient network, auth/session expiry (including 115 errno 990001), or WAF errors!
	for _, transient := range []string{
		"timeout", "deadline", "eof", "connection", "waf", "403", "401", "405", "429",
		"登录", "cookie", "rate", "限流", "990001", "not login", "kicked out", "session exited", "credential invalid",
	} {
		if strings.Contains(msg, transient) {
			return false
		}
	}
	for _, marker := range []string{"70005", "231011", "50003", "50015", "文件不存在", "已被删除", "not exist", "file not found", "pickcode invalid"} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func (s *Server) shouldLogHit(pickCode, ua string) (bool, int) {
	key := pickCode + "\x00" + ua
	now := time.Now()
	s.hitLogMu.Lock()
	defer s.hitLogMu.Unlock()
	if len(s.hitLogState) >= 512 {
		for k, v := range s.hitLogState {
			if now.Sub(v.lastAt) > 60*time.Second {
				delete(s.hitLogState, k)
			}
		}
		if len(s.hitLogState) >= 512 {
			evict := len(s.hitLogState) - 448
			for k := range s.hitLogState {
				delete(s.hitLogState, k)
				evict--
				if evict <= 0 {
					break
				}
			}
		}
	}
	st, ok := s.hitLogState[key]
	if !ok || now.Sub(st.lastAt) >= 10*time.Second {
		sup := st.suppressed
		s.hitLogState[key] = hitLogEntry{lastAt: now, suppressed: 0}
		return true, sup
	}
	st.suppressed++
	s.hitLogState[key] = st
	return false, 0
}

func (s *Server) handlePlayRedirect(w http.ResponseWriter, r *http.Request) {
	pc := strings.TrimSpace(r.PathValue("pickcode"))
	if !reValidPickCode.MatchString(pc) {
		http.NotFound(w, r)
		return
	}
	it, exists := s.store.GetByPickCode(pc)
	// Require pickcode to exist in the media index unless caller is authenticated (prevents arbitrary 115 private file access).
	if !exists && !s.isAuthenticated(r) {
		http.NotFound(w, r)
		return
	}
	fileName := strings.TrimSpace(r.PathValue("filename"))
	if exists && fileName == "" {
		fileName = it.FileName
	}

	var queryVals url.Values
	if r.URL.RawQuery != "" {
		queryVals = r.URL.Query()
		if queryVals.Get("refresh") == "1" && (exists || s.isAuthenticated(r)) {
			s.resolver.InvalidatePickCode(pc)
		}
	}
	ua := strings.TrimSpace(r.Header.Get("User-Agent"))
	recordUA := exists && isLikelyPlayerUA(ua)
	started := time.Now()
	res, hit, err := s.resolver.Resolve(r.Context(), pc, ua, recordUA)
	if err != nil {
		if exists && is115FileNotFoundErr(err) {
			s.resolver.InvalidatePickCode(pc)
			if deleted, dErr := s.store.DeletePickCode(pc); dErr == nil && deleted {
				log.Printf("PLAY PRUNE %s (%s): removed deleted file from SQLite index (%v)", pc, fileName, err)
			}
			http.Error(w, fmt.Sprintf("File no longer exists on 115 (removed from index): %v", err), http.StatusNotFound)
			return
		}
		log.Printf("PLAY ERROR %s (%s): %v", pc, ua, err)
		http.Error(w, fmt.Sprintf("Failed to resolve 115 direct URL: %v", err), http.StatusBadGateway)
		return
	}

	elapsedMs := time.Since(started).Milliseconds()
	forceProxy := queryVals != nil && queryVals.Get("proxy") == "1"
	if res.RequiresCookie || forceProxy {
		log.Printf("PLAY PROXY %s | cache=%v | %dms | UA=%s", pc, hit, elapsedMs, ua)
		status := media.StreamProxy(w, r, res, fileName)
		if status == http.StatusForbidden || status == http.StatusGone {
			s.resolver.InvalidatePickCode(pc)
		}
		return
	}

	cacheLabel := "MISS"
	if hit {
		cacheLabel = "HIT"
		if ok, sup := s.shouldLogHit(pc, ua); ok {
			if sup > 0 {
				log.Printf("PLAY 302 %s %s | HIT | %dms | UA=%s (+%d hits throttled)", pc, fileName, elapsedMs, ua, sup)
			} else {
				log.Printf("PLAY 302 %s %s | HIT | %dms | UA=%s", pc, fileName, elapsedMs, ua)
			}
		}
	} else {
		log.Printf("PLAY 302 %s %s | MISS | %dms | UA=%s", pc, fileName, elapsedMs, ua)
	}
	w.Header().Set("Location", res.URL)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-302-Cache", cacheLabel)
	w.Header().Set("X-302-Mode", "direct-pickcode")
	w.WriteHeader(http.StatusFound)
}

func (s *Server) handleM3U(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.PathValue("code"))
	raw = strings.TrimSuffix(strings.TrimSuffix(raw, ".m3u8"), ".m3u")
	code := media.NormalizeCode(raw)
	items := s.store.LookupByCode(code)
	if len(items) == 0 {
		http.NotFound(w, r)
		return
	}
	s.resolver.PrewarmAsync(items, r.Header.Get("User-Agent"))
	base := s.baseURL(r)
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for _, it := range items {
		safeName := strings.NewReplacer("\r", "", "\n", "").Replace(it.FileName)
		b.WriteString(fmt.Sprintf("#EXTINF:-1,%s\n", safeName))
		b.WriteString(fmt.Sprintf("%s/p/%s/%s\n", base, url.PathEscape(it.PickCode), url.PathEscape(safeName)))
	}
	w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
