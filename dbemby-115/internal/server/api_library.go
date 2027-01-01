package server

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"dbemby-115/internal/actor"
	"dbemby-115/internal/media"
)

type libraryFacetItem struct {
	Name     string `json:"name"`
	Count    int    `json:"count"`
	Favorite bool   `json:"favorite,omitempty"`
}

type libraryActorSummary struct {
	Name         string `json:"name"`
	Favorite     bool   `json:"favorite,omitempty"`
	Blocked      bool   `json:"blocked,omitempty"`
	Avatar       string `json:"avatar,omitempty"`
	Age          int    `json:"age,omitempty"`
	Height       string `json:"height,omitempty"`
	Measurements string `json:"measurements,omitempty"`
}

type libraryCardView struct {
	Code           string                `json:"code"`
	Year           string                `json:"year,omitempty"`
	PartCount      int                   `json:"partCount"`
	IsVR           bool                  `json:"isVr"`
	TotalSize      int64                 `json:"totalSize"`
	UpdatedAt      int64                 `json:"updatedAt"`
	ShortURL       string                `json:"shortUrl"`
	M3UURL         string                `json:"m3uUrl,omitempty"`
	Items          []apiItemView         `json:"items"`
	Meta           media.WorkMetadata    `json:"meta"`
	Groups         []media.MediaGroup    `json:"groups"`
	ActorTags      []libraryActorSummary `json:"actorTags"`
	FavoriteActors []string              `json:"favoriteActors,omitempty"`
}

func extractReleaseYear(releaseDate string) string {
	s := strings.TrimSpace(releaseDate)
	if len(s) >= 4 && s[0] >= '1' && s[0] <= '2' && s[1] >= '0' && s[1] <= '9' && s[2] >= '0' && s[2] <= '9' && s[3] >= '0' && s[3] <= '9' {
		return s[:4]
	}
	return ""
}

func (s *Server) handleLibraryCards(w http.ResponseWriter, r *http.Request) {
	// All 5 calls below hit O(1) RAM caches — zero SQLite table scans and zero json.Unmarshal!
	codeGroups := s.store.ListCodeGroups()
	metaMap := s.store.ListAllWorkMetadata()
	actorsList := s.store.ListActors()
	allGroups := s.store.ListGroups()
	groupMemberships := s.store.ListAllGroupMemberships()

	favSet := make(map[string]bool, len(actorsList))
	blkSet := make(map[string]bool, len(actorsList))
	for _, a := range actorsList {
		if a.Kind == "blocked" {
			blkSet[a.Name] = true
		} else {
			favSet[a.Name] = true
		}
	}

	type workGroup struct {
		code      string
		items     []media.Item
		isVR      bool
		totalSize int64
		updatedAt int64
		meta      media.WorkMetadata
		year      string
		groups    []media.MediaGroup
		favHits   []string
	}

	actorCounts := make(map[string]int)
	tagCounts := make(map[string]int)
	seriesCounts := make(map[string]int)
	yearCounts := make(map[string]int)
	metaWithCover := 0

	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	terms := strings.Fields(q)
	actorFilter := strings.TrimSpace(r.URL.Query().Get("actor"))
	tagFilter := strings.TrimSpace(r.URL.Query().Get("tag"))
	seriesFilter := strings.TrimSpace(r.URL.Query().Get("series"))
	yearFilter := strings.TrimSpace(r.URL.Query().Get("year"))
	groupFilter, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("groupId")), 10, 64)
	filter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("filter")))
	sortBy := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("sort")))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
	if pageSize <= 0 {
		pageSize = 24
	}
	if pageSize > 96 {
		pageSize = 96
	}

	matched := make([]workGroup, 0, len(codeGroups))
	for code, items := range codeGroups {
		if code == "" || len(items) == 0 {
			continue
		}
		var totalSize int64
		var updatedAt int64
		isVR := false
		for _, it := range items {
			if it.IsVR {
				isVR = true
			}
			totalSize += it.FileSize
			if it.UpdatedAt > updatedAt {
				updatedAt = it.UpdatedAt
			}
		}

		m, hasMeta := metaMap[code]
		if !hasMeta || m.Code == "" {
			m.Code = code
		}
		if m.Actors == nil {
			m.Actors = []string{}
		}
		if m.Tags == nil {
			m.Tags = []string{}
		}
		if hasMeta && m.CoverURL != "" {
			metaWithCover++
		}
		if hasMeta && m.IsVR {
			isVR = true
		}
		yr := extractReleaseYear(m.ReleaseDate)
		if yr != "" {
			yearCounts[yr]++
		}
		var favHits []string
		for _, a := range m.Actors {
			if a != "" {
				actorCounts[a]++
				if favSet[a] {
					favHits = append(favHits, a)
				}
			}
		}
		for _, t := range m.Tags {
			if t != "" {
				tagCounts[t]++
			}
		}
		if ser := strings.TrimSpace(m.Series); ser != "" {
			seriesCounts[ser]++
		}

		cardGroups := groupMemberships[code]
		if cardGroups == nil {
			cardGroups = []media.MediaGroup{}
		}

		switch filter {
		case "vr":
			if !isVR {
				continue
			}
		case "multipart":
			if len(items) <= 1 {
				continue
			}
		case "fav_actor":
			if len(favHits) == 0 {
				continue
			}
		case "missing_meta":
			if m.CoverURL != "" && len(m.Tags) > 0 {
				continue
			}
		}

		if yearFilter != "" && yr != yearFilter {
			continue
		}
		if groupFilter > 0 {
			inGrp := false
			for _, cg := range cardGroups {
				if cg.ID == groupFilter {
					inGrp = true
					break
				}
			}
			if !inGrp {
				continue
			}
		}
		if actorFilter != "" {
			foundActor := false
			for _, a := range m.Actors {
				if strings.EqualFold(a, actorFilter) {
					foundActor = true
					break
				}
			}
			if !foundActor {
				continue
			}
		}
		if tagFilter != "" {
			foundTag := false
			for _, t := range m.Tags {
				if strings.EqualFold(t, tagFilter) {
					foundTag = true
					break
				}
			}
			if !foundTag && m.Series != "" && strings.EqualFold(strings.TrimSpace(m.Series), tagFilter) {
				foundTag = true
			}
			if !foundTag {
				continue
			}
		}
		if seriesFilter != "" && !strings.EqualFold(strings.TrimSpace(m.Series), seriesFilter) {
			continue
		}
		if len(terms) > 0 {
			var sb strings.Builder
			sb.WriteString(code)
			sb.WriteByte(' ')
			sb.WriteString(yr)
			sb.WriteByte(' ')
			sb.WriteString(m.ReleaseDate)
			sb.WriteByte(' ')
			sb.WriteString(m.Title)
			sb.WriteByte(' ')
			sb.WriteString(m.TitleZh)
			sb.WriteByte(' ')
			sb.WriteString(m.Maker)
			sb.WriteByte(' ')
			sb.WriteString(m.Series)
			for _, cg := range cardGroups {
				sb.WriteByte(' ')
				sb.WriteString(cg.Name)
			}
			for _, a := range m.Actors {
				sb.WriteByte(' ')
				sb.WriteString(a)
			}
			for _, t := range m.Tags {
				sb.WriteByte(' ')
				sb.WriteString(t)
			}
			for _, t := range m.DMMTags {
				sb.WriteByte(' ')
				sb.WriteString(t)
			}
			for _, t := range m.JavDBTags {
				sb.WriteByte(' ')
				sb.WriteString(t)
			}
			haystack := strings.ToLower(sb.String())
			allOK := true
			for _, term := range terms {
				if !strings.Contains(haystack, term) {
					allOK = false
					break
				}
			}
			if !allOK {
				continue
			}
		}

		matched = append(matched, workGroup{
			code:      code,
			items:     items,
			isVR:      isVR,
			totalSize: totalSize,
			updatedAt: updatedAt,
			meta:      m,
			year:      yr,
			groups:    cardGroups,
			favHits:   favHits,
		})
	}

	topActors := make([]libraryFacetItem, 0, len(actorCounts))
	for name, cnt := range actorCounts {
		topActors = append(topActors, libraryFacetItem{Name: name, Count: cnt, Favorite: favSet[name]})
	}
	sort.Slice(topActors, func(i, j int) bool {
		if topActors[i].Favorite != topActors[j].Favorite {
			return topActors[i].Favorite
		}
		if topActors[i].Count != topActors[j].Count {
			return topActors[i].Count > topActors[j].Count
		}
		return topActors[i].Name < topActors[j].Name
	})
	if len(topActors) > 40 {
		topActors = topActors[:40]
	}

	topTags := make([]libraryFacetItem, 0, len(tagCounts))
	for name, cnt := range tagCounts {
		topTags = append(topTags, libraryFacetItem{Name: name, Count: cnt})
	}
	sort.Slice(topTags, func(i, j int) bool {
		if topTags[i].Count != topTags[j].Count {
			return topTags[i].Count > topTags[j].Count
		}
		return topTags[i].Name < topTags[j].Name
	})
	if len(topTags) > 48 {
		topTags = topTags[:48]
	}

	topSeries := make([]libraryFacetItem, 0, len(seriesCounts))
	for name, cnt := range seriesCounts {
		topSeries = append(topSeries, libraryFacetItem{Name: name, Count: cnt})
	}
	sort.Slice(topSeries, func(i, j int) bool {
		if topSeries[i].Count != topSeries[j].Count {
			return topSeries[i].Count > topSeries[j].Count
		}
		return topSeries[i].Name < topSeries[j].Name
	})
	if len(topSeries) > 40 {
		topSeries = topSeries[:40]
	}

	years := make([]libraryFacetItem, 0, len(yearCounts))
	for yr, cnt := range yearCounts {
		years = append(years, libraryFacetItem{Name: yr, Count: cnt})
	}
	sort.Slice(years, func(i, j int) bool {
		return years[i].Name > years[j].Name
	})

	sort.Slice(matched, func(i, j int) bool {
		switch sortBy {
		case "release":
			if matched[i].meta.ReleaseDate != matched[j].meta.ReleaseDate {
				return matched[i].meta.ReleaseDate > matched[j].meta.ReleaseDate
			}
			return matched[i].updatedAt > matched[j].updatedAt
		case "code":
			return matched[i].code < matched[j].code
		case "size":
			if matched[i].totalSize != matched[j].totalSize {
				return matched[i].totalSize > matched[j].totalSize
			}
			return matched[i].code < matched[j].code
		default:
			if matched[i].updatedAt != matched[j].updatedAt {
				return matched[i].updatedAt > matched[j].updatedAt
			}
			return matched[i].code < matched[j].code
		}
	})

	filtered := len(matched)
	totalPages := (filtered + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * pageSize
	end := start + pageSize
	if start > filtered {
		start = filtered
	}
	if end > filtered {
		end = filtered
	}
	pageSlice := matched[start:end]

	// Batch-fetch fallback DMM covers ONLY for the visible page's coverless cards in 1 SQL query.
	var missingCoverCodes []string
	for i := range pageSlice {
		if pageSlice[i].meta.CoverURL == "" {
			missingCoverCodes = append(missingCoverCodes, pageSlice[i].code)
		}
	}
	fallbackTrailers := s.store.GetTrailerItemsBatch(missingCoverCodes)

	// Build apiItemView, URLs, and deduplicated actor profile summaries ONLY for the visible page (<=96 items).
	base := s.baseURL(r)
	pageCards := make([]libraryCardView, len(pageSlice))
	profMemo := make(map[string]actor.Profile)
	for i, wg := range pageSlice {
		views := make([]apiItemView, len(wg.items))
		for k, it := range wg.items {
			views[k] = s.itemView(base, it)
		}
		m3uURL := ""
		if len(views) > 1 {
			m3uURL = fmt.Sprintf("%s/m3u/%s.m3u", base, url.PathEscape(wg.code))
		}
		meta := wg.meta
		if meta.CoverURL == "" {
			if trItem, ok := fallbackTrailers[wg.code]; ok && trItem.ContentID != "" {
				meta.ContentID = trItem.ContentID
				meta.CoverURL = fmt.Sprintf("https://pics.dmm.co.jp/digital/video/%s/%spl.jpg", trItem.ContentID, trItem.ContentID)
			}
		}
		summaries := make([]libraryActorSummary, 0, len(meta.Actors))
		for _, name := range meta.Actors {
			sum := libraryActorSummary{
				Name:     name,
				Favorite: favSet[name],
				Blocked:  blkSet[name],
			}
			p, seen := profMemo[name]
			if !seen && s.actors != nil {
				if cached, ok := s.actors.GetCachedProfile(name); ok {
					p = cached
				}
				profMemo[name] = p
			}
			if p.Found {
				sum.Avatar = p.Avatar
				sum.Height = p.Height
				sum.Measurements = p.Measurements
				if p.Age > 0 {
					sum.Age = p.Age
				} else if p.Birthday != "" {
					sum.Age = actor.CalculateAge(p.Birthday, time.Time{})
				}
			}
			summaries = append(summaries, sum)
		}
		pageCards[i] = libraryCardView{
			Code:           wg.code,
			Year:           wg.year,
			PartCount:      len(views),
			IsVR:           wg.isVR,
			TotalSize:      wg.totalSize,
			UpdatedAt:      wg.updatedAt,
			ShortURL:       views[0].ShortURL,
			M3UURL:         m3uURL,
			Items:          views,
			Meta:           meta,
			Groups:         wg.groups,
			ActorTags:      summaries,
			FavoriteActors: wg.favHits,
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"total":        len(codeGroups),
		"filtered":     filtered,
		"page":         page,
		"pageSize":     pageSize,
		"totalPages":   totalPages,
		"metaCoverage": metaWithCover,
		"refresh":      s.meta.Status(),
		"facets": map[string]any{
			"topActors": topActors,
			"topTags":   topTags,
			"topSeries": topSeries,
			"years":     years,
			"groups":    allGroups,
		},
		"items": pageCards,
	})
}

func (s *Server) handleLibraryMetaRefresh(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code        string `json:"code"`
		DMMURL      string `json:"dmmUrl"`
		ContentID   string `json:"contentId"`
		OnlyMissing bool   `json:"onlyMissing"`
	}
	if err := readJSONBody(r, &body); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}

	manualDMM := strings.TrimSpace(body.DMMURL)
	if manualDMM == "" {
		manualDMM = strings.TrimSpace(body.ContentID)
	}
	if strings.TrimSpace(body.Code) != "" && manualDMM != "" {
		meta, err := s.meta.FetchByDMMURL(r.Context(), body.Code, manualDMM)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		log.Printf("META MANUAL DMM %s (%s) -> cover=%v actors=%d tags=%d", meta.Code, meta.ContentID, meta.CoverURL != "", len(meta.Actors), len(meta.Tags))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": meta})
		return
	}

	if strings.TrimSpace(body.Code) != "" {
		meta, err := s.meta.FetchOne(r.Context(), body.Code)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		log.Printf("META REFRESH %s -> cover=%v actors=%d tags=%d", meta.Code, meta.CoverURL != "", len(meta.Actors), len(meta.Tags))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": meta})
		return
	}

	prog, started := s.meta.StartRefreshAll(body.OnlyMissing)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"started": started,
		"refresh": prog,
	})
}

func (s *Server) handleLibraryMetaStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"refresh": s.meta.Status(),
	})
}

func (s *Server) handleLibraryMetaMerge(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code        string   `json:"code"`
		JavDBID     string   `json:"javdbId"`
		Title       string   `json:"title"`
		TitleZh     string   `json:"titleZh"`
		CoverURL    string   `json:"coverUrl"`
		ReleaseDate string   `json:"releaseDate"`
		Maker       string   `json:"maker"`
		Series      string   `json:"series"`
		Actors      []string `json:"actors"`
		Tags        []string `json:"tags"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	code := media.NormalizeCode(body.Code)
	if code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing or invalid code"})
		return
	}
	saved, err := s.meta.MergeJavDB(media.WorkMetadataPatch{
		Code:        code,
		JavDBID:     body.JavDBID,
		Title:       body.Title,
		TitleZh:     body.TitleZh,
		CoverURL:    body.CoverURL,
		ReleaseDate: body.ReleaseDate,
		Maker:       body.Maker,
		Series:      body.Series,
		Actors:      body.Actors,
		Tags:        body.Tags,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": saved})
}

func (s *Server) handleLibraryGroupsList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"groups": s.store.ListGroups(),
	})
}

func (s *Server) handleLibraryGroupCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	g, err := s.store.CreateGroup(body.Name)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "group": g, "groups": s.store.ListGroups()})
}

func (s *Server) handleLibraryGroupDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid group id"})
		return
	}
	deleted, err := s.store.DeleteGroup(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted, "groups": s.store.ListGroups()})
}

func (s *Server) handleLibraryGroupItemUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code     string  `json:"code"`
		GroupID  int64   `json:"groupId"`
		Action   string  `json:"action"` // add | remove
		GroupIDs []int64 `json:"groupIds"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	if body.GroupID > 0 && (body.Action == "add" || body.Action == "remove") {
		if err := s.store.ToggleWorkGroup(body.Code, body.GroupID, body.Action == "add"); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	} else {
		if err := s.store.SetWorkGroups(body.Code, body.GroupIDs); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "groups": s.store.ListGroups()})
}
