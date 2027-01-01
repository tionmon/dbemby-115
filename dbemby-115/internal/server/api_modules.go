package server

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dbemby-115/internal/avscan"
	"dbemby-115/internal/config"
	"dbemby-115/internal/emby"
	"dbemby-115/internal/media"
	"dbemby-115/internal/mttlite"
	"dbemby-115/internal/playlog"
)

type avscanLibraryAdapter struct {
	store *media.Store
}

func (a avscanLibraryAdapter) LookupBatch(normCodes []string) map[string][]avscan.LibraryItem {
	if a.store == nil {
		return nil
	}
	raw := a.store.LookupBatch(normCodes)
	out := make(map[string][]avscan.LibraryItem, len(raw))
	for code, items := range raw {
		list := make([]avscan.LibraryItem, 0, len(items))
		for _, it := range items {
			list = append(list, avscan.LibraryItem{
				PickCode: it.PickCode,
				FileName: it.FileName,
				Size:     it.FileSize,
				Path:     it.WebDAVPath,
			})
		}
		out[code] = list
	}
	return out
}

type avscanMetadataAdapter struct {
	store *media.Store
}

func (a avscanMetadataAdapter) GetSummary(normCode string) (avscan.WorkSummary, bool) {
	if a.store == nil {
		return avscan.WorkSummary{}, false
	}
	wm, ok := a.store.GetWorkMetadata(normCode)
	if !ok {
		return avscan.WorkSummary{}, false
	}
	return avscan.WorkSummary{
		Title:       wm.Title,
		TitleZh:     wm.TitleZh,
		CoverURL:    wm.CoverURL,
		ReleaseDate: wm.ReleaseDate,
		Actors:      wm.Actors,
	}, true
}

func initAVScan(store *media.Store) *avscan.Service {
	opts := avscan.ServiceOptions{
		Config:         avscan.DefaultConfig(),
		CodeNormalizer: media.NormalizeCode,
	}
	if store != nil {
		opts.MetaStore = store
		opts.WriteDB = store.DB()
		opts.ReadDB = store.ReadDB()
		opts.LibraryLookup = avscanLibraryAdapter{store: store}
		opts.MetadataLookup = avscanMetadataAdapter{store: store}
	}
	svc, err := avscan.NewService(opts)
	if err != nil {
		log.Printf("WARN init avscan failed: %v", err)
		return nil
	}
	return svc
}

func parseEnvBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func initMTTLite(cfg config.Config, store *media.Store, tokenGetter func() string) (*mttlite.Module, string) {
	boot := mttlite.DefaultBootstrap()

	if v := strings.TrimSpace(cfg.MTTListen); v != "" {
		boot.ListenAddr = v
	} else if v := strings.TrimSpace(os.Getenv("MTT_LISTEN")); v != "" {
		boot.ListenAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_WEBUI_LISTEN")); v != "" {
		boot.WebUIListenAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_SERVER_URL")); v != "" {
		boot.MetaTubeURL = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(os.Getenv("MTT_SERVER_TOKEN")); v != "" {
		boot.MetaTubeToken = v
	}
	if v := strings.TrimSpace(os.Getenv("HTTP_PROXY")); v != "" {
		boot.HTTPProxy = v
	}
	if v := strings.TrimSpace(os.Getenv("HTTPS_PROXY")); v != "" {
		boot.HTTPSProxy = v
	}
	if parseEnvBool("MTT_DEV_MOCK_METATUBE") {
		boot.DevMockMetaTube = true
	}

	useSharedDB := false
	createdTempDir := ""
	if v := strings.TrimSpace(os.Getenv("MTT_DATA_DIR")); v != "" {
		boot.DataDir = v
	} else {
		switch {
		case strings.TrimSpace(cfg.DataDir) != "":
			boot.DataDir = filepath.Join(cfg.DataDir, "mtt")
		case strings.TrimSpace(cfg.DBPath) != "" && cfg.DBPath != ":memory:":
			boot.DataDir = filepath.Join(filepath.Dir(cfg.DBPath), "mtt")
		default:
			if tmpDir, err := os.MkdirTemp("", "dbemby-mttlite-mem-*"); err == nil {
				boot.DataDir = tmpDir
				createdTempDir = tmpDir
			} else {
				boot.DataDir = filepath.Join(os.TempDir(), "dbemby-mttlite-mem")
			}
			useSharedDB = store != nil
		}
	}

	if v := strings.TrimSpace(os.Getenv("MTT_PUBLIC_BASE_URL")); v != "" {
		boot.PublicBaseURL = strings.TrimRight(v, "/")
	} else {
		port := cfg.Port
		if port <= 0 {
			port = 11513
		}
		if strings.TrimSpace(cfg.MTTListen) != "" {
			listen := strings.TrimSpace(cfg.MTTListen)
			host, listenPort, splitErr := net.SplitHostPort(listen)
			if splitErr == nil {
				if host == "" || host == "0.0.0.0" || host == "::" {
					host = "127.0.0.1"
				}
				boot.PublicBaseURL = "http://" + net.JoinHostPort(host, listenPort)
			} else if strings.HasPrefix(listen, ":") {
				boot.PublicBaseURL = "http://127.0.0.1" + listen
			} else {
				boot.PublicBaseURL = "http://" + listen
			}
		} else {
			boot.PublicBaseURL = fmt.Sprintf("http://127.0.0.1:%d/mtt", port)
		}
	}

	initialToken := ""
	if tokenGetter != nil {
		initialToken = strings.TrimSpace(tokenGetter())
	} else {
		boot.AuthDisabled = true
	}

	var extraSecrets []string
	if initialToken != "" {
		extraSecrets = append(extraSecrets, initialToken)
	}

	opts := mttlite.Options{
		Bootstrap:          boot,
		ExtraRedactSecrets: extraSecrets,
		ExternalAuth: func(r *http.Request) bool {
			if tokenGetter == nil {
				return true
			}
			curToken := strings.TrimSpace(tokenGetter())
			if curToken == "" {
				return true
			}
			candidates := []string{
				strings.TrimSpace(r.Header.Get("X-API-Key")),
				strings.TrimSpace(r.URL.Query().Get("api_key")),
				extractToken(r),
			}
			for _, provided := range candidates {
				if provided != "" && subtle.ConstantTimeCompare([]byte(provided), []byte(curToken)) == 1 {
					return true
				}
			}
			return false
		},
	}
	if useSharedDB && store != nil {
		opts.WriteDB = store.DB()
		opts.ReadDB = store.ReadDB()
		opts.TablePrefix = "mtt_"
	}

	mod, err := mttlite.New(opts)
	if err != nil {
		log.Printf("WARN init mttlite failed: %v", err)
		if createdTempDir != "" {
			_ = os.RemoveAll(createdTempDir)
		}
		return nil, ""
	}
	return mod, createdTempDir
}

func (s *Server) registerModuleRoutes() {
	if s.avscan != nil {
		s.avscan.RegisterRoutes(s.mux, s.requireAuth)
	}
	if s.mttlite != nil {
		s.mttlite.RegisterAdminRoutes(s.mux, "/api/mtt", s.requireAuth)
		gw := http.StripPrefix("/mtt", s.mttlite.GatewayHandler())
		s.mux.Handle("GET /mtt/", gw)
		s.mux.Handle("HEAD /mtt/", gw)
		s.mux.Handle("POST /mtt/", gw)
		s.mux.Handle("GET /mtt", gw)
		s.mux.Handle("HEAD /mtt", gw)
		// Emby/Jellyfin MetaTube plugin builds paths via C# new Uri(server, "/v1/..."),
		// which strips any "/mtt" subpath; exposing /v1/* directly fixes plugin compatibility cleanly.
		s.mux.Handle("GET /v1/", s.mttlite.GatewayHandler())
		s.mux.Handle("HEAD /v1/", s.mttlite.GatewayHandler())
	}
	s.registerEmbyRoutes()
	s.mux.HandleFunc("POST /api/work/status/batch", s.requireAuth(s.handleWorkStatusBatch))
	s.mux.HandleFunc("GET /api/work/preview", s.requireAuth(s.handleWorkPreview))
}

type workPlaylogBrief struct {
	Found       bool    `json:"found"`
	Status      string  `json:"status,omitempty"`
	ProgressPct float64 `json:"progressPct,omitempty"`
	PositionSec float64 `json:"positionSec,omitempty"`
	DurationSec float64 `json:"durationSec,omitempty"`
}

type workStatusEntry struct {
	Code       string               `json:"code"`
	InLibrary  bool                 `json:"inLibrary"`
	IsVR       bool                 `json:"isVr,omitempty"`
	PlayRecord *playRecordView      `json:"playRecord,omitempty"`
	Playlog    workPlaylogBrief     `json:"playlog"`
	Emby       *emby.ItemStatusView `json:"emby,omitempty"`
}

type workPreviewMeta struct {
	Title       string   `json:"title,omitempty"`
	TitleZh     string   `json:"titleZh,omitempty"`
	CoverURL    string   `json:"coverUrl,omitempty"`
	ReleaseDate string   `json:"releaseDate,omitempty"`
	Maker       string   `json:"maker,omitempty"`
	Actors      []string `json:"actors,omitempty"`
	Genres      []string `json:"genres,omitempty"`
	Source      string   `json:"source,omitempty"`
}

func (s *Server) buildWorkStatus(base, normCode string, items []media.Item, playlogRec *playlog.ProgressRecord, embySt *emby.ItemStatusView) workStatusEntry {
	entry := workStatusEntry{Code: normCode}
	if len(items) > 0 {
		views := make([]apiItemView, len(items))
		isVR := false
		for i, it := range items {
			views[i] = s.itemView(base, it)
			if it.IsVR {
				isVR = true
			}
		}
		m3uURL := ""
		if len(views) > 1 {
			m3uURL = fmt.Sprintf("%s/m3u/%s.m3u", base, url.PathEscape(items[0].Code))
		}
		entry.InLibrary = true
		entry.IsVR = isVR
		entry.PlayRecord = &playRecordView{
			Code:        items[0].Code,
			Count:       len(views),
			IsMultiPart: len(views) > 1,
			ShortURL:    views[0].ShortURL,
			M3UURL:      m3uURL,
			Items:       views,
		}
	}
	if playlogRec != nil {
		entry.Playlog = workPlaylogBrief{
			Found:       true,
			Status:      playlogRec.Status,
			ProgressPct: playlogRec.ProgressPct,
			PositionSec: playlogRec.PositionSec,
			DurationSec: playlogRec.DurationSec,
		}
	}
	if embySt != nil && (embySt.InEmby || embySt.Status != "") {
		cp := *embySt
		entry.Emby = &cp
	}
	return entry
}

func (s *Server) buildWorkStatusSingle(base, normCode string, items []media.Item) workStatusEntry {
	var plRec *playlog.ProgressRecord
	if s.playlog != nil {
		pc := ""
		if len(items) > 0 {
			pc = items[0].PickCode
		}
		if rec, ok := s.playlog.GetResume(normCode, pc); ok {
			plRec = rec
		}
	}
	var emSt *emby.ItemStatusView
	if s.emby != nil {
		st := s.emby.StatusFor(normCode)
		if st.InEmby || st.Status != "" {
			emSt = &st
		}
	}
	return s.buildWorkStatus(base, normCode, items, plRec, emSt)
}

// handleWorkStatusBatch returns combined O(1) 115 library status + playback URLs + batched playlog & Emby status for up to 100 codes.
func (s *Server) handleWorkStatusBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Codes []string `json:"codes"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	limit := len(body.Codes)
	if limit > 100 {
		limit = 100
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

	var batchHits map[string][]media.Item
	if s.store != nil && len(normCodes) > 0 {
		batchHits = s.store.LookupBatch(normCodes)
	}
	var playlogMap map[string]*playlog.ProgressRecord
	if s.playlog != nil && len(normCodes) > 0 {
		pcs := make(map[string]string, len(batchHits))
		for c, its := range batchHits {
			if len(its) > 0 && its[0].PickCode != "" {
				pcs[c] = its[0].PickCode
			}
		}
		playlogMap = s.playlog.GetResumeBatch(normCodes, pcs)
	}
	var embyMap map[string]emby.ItemStatusView
	if s.emby != nil && len(normCodes) > 0 {
		embyMap = s.emby.StatusBatch(normCodes)
	}

	base := s.baseURL(r)
	out := make(map[string]workStatusEntry, len(normCodes))
	for _, code := range normCodes {
		var plRec *playlog.ProgressRecord
		if playlogMap != nil {
			plRec = playlogMap[code]
		}
		var emSt *emby.ItemStatusView
		if embyMap != nil {
			if st, ok := embyMap[code]; ok {
				emSt = &st
			}
		}
		out[code] = s.buildWorkStatus(base, code, batchHits[code], plRec, emSt)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"items": out,
	})
}

// handleWorkPreview resolves rich preview metadata (cover, title, actors, release date, 115 library & playlog status)
// for any code (including non-library hot codes or AVScan hits), checking local metadata -> MTT-Lite -> DMM GraphQL.
func (s *Server) handleWorkPreview(w http.ResponseWriter, r *http.Request) {
	rawCode := strings.TrimSpace(r.URL.Query().Get("code"))
	norm := media.NormalizeCode(rawCode)
	if norm == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "无效番号"})
		return
	}

	var items []media.Item
	if s.store != nil {
		items = s.store.LookupByCode(norm)
	}
	base := s.baseURL(r)
	status := s.buildWorkStatusSingle(base, norm, items)

	var meta workPreviewMeta
	// 1. Fast local work_metadata cache
	if s.store != nil {
		if wm, ok := s.store.GetWorkMetadata(norm); ok {
			meta.Title = strings.TrimSpace(wm.Title)
			meta.TitleZh = strings.TrimSpace(wm.TitleZh)
			meta.CoverURL = strings.TrimSpace(wm.CoverURL)
			if meta.CoverURL == "" {
				meta.CoverURL = strings.TrimSpace(wm.ThumbURL)
			}
			meta.ReleaseDate = strings.TrimSpace(wm.ReleaseDate)
			meta.Maker = strings.TrimSpace(wm.Maker)
			meta.Actors = append([]string(nil), wm.Actors...)
			meta.Genres = append([]string(nil), wm.Tags...)
			meta.Source = "local"
		}
	}

	needFetch := meta.Title == "" || meta.CoverURL == ""
	if needFetch {
		// 2. MTT upstream MetaTube (isolated 4s budget so unreachable MetaTube never starves DMM fallback)
		if s.mttlite != nil && s.mttlite.MetaTube() != nil && !s.mttlite.MetaTube().IsCircuitOpen() {
			mtCtx, mtCancel := context.WithTimeout(r.Context(), 4*time.Second)
			rt := s.mttlite.Settings()
			parsed := mttlite.ParsePath(norm, mttlite.CleanerConfig{
				Words:   rt.CleanerWords,
				Regexes: rt.CleanerRegexes,
			})
			if hits, err := s.mttlite.MetaTube().SearchMovieWithFallbackFiltered(mtCtx, parsed, "", "", "", rt.DisabledProviders); err == nil && len(hits) > 0 {
				hits = mttlite.FilterAndSortSearchHits(hits, rt)
				if len(hits) > 0 {
					top := hits[0]
					if info, iErr := s.mttlite.MetaTube().GetMovieInfo(mtCtx, top.Provider, top.ID, true); iErr == nil && info != nil {
						rawActors := mttlite.CleanActors(info.Actors)
						title := mttlite.CleanTitle(info.Title, norm, rawActors)
						if meta.Title == "" {
							meta.Title = title
						}
						if meta.CoverURL == "" && top.Provider != "" && top.ID != "" {
							meta.CoverURL = "/mtt" + s.mttlite.SignImagePath("primary", top.Provider, top.ID)
						}
						if meta.ReleaseDate == "" {
							meta.ReleaseDate = strings.TrimSpace(info.ReleaseDate)
						}
						if meta.Maker == "" {
							meta.Maker = strings.TrimSpace(info.Maker)
						}
						if len(meta.Actors) == 0 {
							meta.Actors = rawActors
						}
						if len(meta.Genres) == 0 {
							meta.Genres = append([]string(nil), info.Genres...)
						}
						meta.Source = "mtt:" + top.Provider
						needFetch = false
					}
				}
			}
			mtCancel()
		}

		// 3. Fallback to dbemby-115 built-in FANZA/DMM GraphQL metadata with its own fresh 8s budget
		if needFetch && s.trailer != nil {
			dmmCtx, dmmCancel := context.WithTimeout(r.Context(), 8*time.Second)
			if dmm, err := s.trailer.FetchDMMMetadata(dmmCtx, norm); err == nil && dmm != nil {
				if meta.Title == "" {
					meta.Title = strings.TrimSpace(dmm.Title)
				}
				if meta.CoverURL == "" {
					if strings.TrimSpace(dmm.CoverURL) != "" {
						meta.CoverURL = strings.TrimSpace(dmm.CoverURL)
					} else {
						meta.CoverURL = strings.TrimSpace(dmm.ThumbURL)
					}
				}
				if meta.ReleaseDate == "" {
					meta.ReleaseDate = strings.TrimSpace(dmm.ReleaseDate)
				}
				if meta.Maker == "" {
					meta.Maker = strings.TrimSpace(dmm.Maker)
				}
				if len(meta.Actors) == 0 {
					meta.Actors = append([]string(nil), dmm.Actors...)
				}
				if len(meta.Genres) == 0 {
					meta.Genres = append([]string(nil), dmm.Genres...)
				}
				meta.Source = "dmm"
			}
			dmmCancel()
		}
	}

	if len(meta.ReleaseDate) >= 10 && strings.Contains(meta.ReleaseDate, "T") {
		meta.ReleaseDate = meta.ReleaseDate[:10]
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"code":       status.Code,
		"inLibrary":  status.InLibrary,
		"isVr":       status.IsVR,
		"playRecord": status.PlayRecord,
		"playlog":    status.Playlog,
		"work":       meta,
	})
}
