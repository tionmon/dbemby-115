package avscan

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultThumbProxyRoute = "/api/avscan/thumb"
	maxSmallJSONBodyBytes  = 64 * 1024
	maxMultipartFieldBytes = 4096
)

type searchHTTPEnvelope struct {
	OK bool `json:"ok"`
	SearchResponse
}

type searchJSONRequest struct {
	ImageBase64       string `json:"imageBase64"`
	Filename          string `json:"filename"`
	ImageURL          string `json:"imageUrl"`
	Force             bool   `json:"force"`
	Compress          *bool  `json:"compress"`
	MaxVideos         int    `json:"maxVideos"`
	MaxFrames         int    `json:"maxFrames"`
	MaxFramesPerVideo int    `json:"maxFramesPerVideo"`
	SaveHistory       *bool  `json:"saveHistory"`
}

// RegisterRoutes mounts all avscan HTTP API endpoints onto mux.
// If requireAuth is nil, protected routes run without authentication middleware.
func (s *Service) RegisterRoutes(mux *http.ServeMux, requireAuth func(http.HandlerFunc) http.HandlerFunc) {
	auth := requireAuth
	if auth == nil {
		auth = func(h http.HandlerFunc) http.HandlerFunc { return h }
	}

	mux.HandleFunc("POST /api/avscan/search", auth(s.handleSearch))
	mux.HandleFunc("GET /api/avscan/thumb", s.makeThumbHandler(requireAuth))
	mux.HandleFunc("GET /api/avscan/stats", auth(s.handleStats))
	mux.HandleFunc("GET /api/avscan/history", auth(s.handleHistoryList))
	mux.HandleFunc("DELETE /api/avscan/history", auth(s.handleHistoryDelete))
	mux.HandleFunc("GET /api/avscan/settings", auth(s.handleSettingsGet))
	mux.HandleFunc("PUT /api/avscan/settings", auth(s.handleSettingsUpdate))
	mux.HandleFunc("POST /api/avscan/test", auth(s.handleTestConnection))
	mux.HandleFunc("DELETE /api/avscan/cache", auth(s.handleCacheClear))
}

func (s *Service) makeThumbHandler(requireAuth func(http.HandlerFunc) http.HandlerFunc) http.HandlerFunc {
	if requireAuth == nil {
		return s.handleThumb
	}
	authed := requireAuth(s.handleThumb)
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		rawExp := strings.TrimSpace(q.Get("exp"))
		sig := strings.TrimSpace(q.Get("sig"))
		if rawExp != "" || sig != "" {
			exp, err := strconv.ParseInt(rawExp, 10, 64)
			if err == nil && s.VerifyThumbSig(q.Get("path"), exp, sig) {
				s.handleThumb(w, r)
				return
			}
			writeJSONError(w, http.StatusForbidden, "invalid or expired thumbnail signature")
			return
		}
		authed(w, r)
	}
}

// Handler returns a standalone http.Handler with all avscan routes registered.
func (s *Service) Handler(requireAuth func(http.HandlerFunc) http.HandlerFunc) http.Handler {
	mux := http.NewServeMux()
	s.RegisterRoutes(mux, requireAuth)
	return mux
}

func (s *Service) handleSearch(w http.ResponseWriter, r *http.Request) {
	cfg := s.GetConfig()
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(time.Duration(cfg.TimeoutSec+30) * time.Second))

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))

	var (
		resp SearchResponse
		err  error
	)

	if strings.HasPrefix(ct, "multipart/form-data") {
		maxBody := cfg.MaxUploadBytes + 1024*1024
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)

		mr, mrErr := r.MultipartReader()
		if mrErr != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid multipart form")
			return
		}

		var (
			raw      []byte
			hasFile  bool
			filename string
		)
		fields := make(map[string]string, 6)

		for {
			part, partErr := mr.NextPart()
			if errors.Is(partErr, io.EOF) {
				break
			}
			if partErr != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid multipart form or payload too large")
				return
			}

			name := part.FormName()
			if name == "file" {
				if hasFile {
					_, _ = io.Copy(io.Discard, part)
					_ = part.Close()
					continue
				}
				hasFile = true
				filename = part.FileName()
				data, readErr := io.ReadAll(io.LimitReader(part, cfg.MaxUploadBytes+1))
				_ = part.Close()
				if readErr != nil {
					writeJSONError(w, http.StatusBadRequest, "failed to read uploaded file")
					return
				}
				if int64(len(data)) > cfg.MaxUploadBytes {
					writeJSONError(w, http.StatusBadRequest, "image exceeds max upload size")
					return
				}
				raw = data
				continue
			}

			switch name {
			case "force", "compress", "maxVideos", "maxFrames", "maxFramesPerVideo", "saveHistory":
				valBytes, readErr := io.ReadAll(io.LimitReader(part, maxMultipartFieldBytes))
				_ = part.Close()
				if readErr != nil {
					writeJSONError(w, http.StatusBadRequest, "invalid multipart form or payload too large")
					return
				}
				if _, exists := fields[name]; !exists {
					fields[name] = strings.TrimSpace(string(valBytes))
				}
			default:
				_, _ = io.Copy(io.Discard, part)
				_ = part.Close()
			}
		}

		if !hasFile {
			writeJSONError(w, http.StatusBadRequest, "missing multipart field 'file'")
			return
		}

		fieldOrQuery := func(key string) string {
			if v := strings.TrimSpace(fields[key]); v != "" {
				return v
			}
			return strings.TrimSpace(r.URL.Query().Get(key))
		}

		opts := SearchOptions{
			Force:          parseBoolParam(fieldOrQuery("force")),
			Compress:       parseOptBoolParam(fieldOrQuery("compress")),
			MaxVideos:      parseIntParam(fieldOrQuery("maxVideos"), 0),
			SaveHistory:    parseOptBoolParam(fieldOrQuery("saveHistory")),
			ThumbProxyBase: defaultThumbProxyRoute,
		}
		if mf := parseIntParam(fieldOrQuery("maxFrames"), 0); mf != 0 {
			opts.MaxFramesPerVideo = mf
		} else {
			opts.MaxFramesPerVideo = parseIntParam(fieldOrQuery("maxFramesPerVideo"), 0)
		}

		resp, err = s.Search(r.Context(), raw, filename, opts)
	} else {
		maxJSON := (cfg.MaxUploadBytes*4)/3 + 2*1024*1024
		r.Body = http.MaxBytesReader(w, r.Body, maxJSON)

		var req searchJSONRequest
		if decErr := json.NewDecoder(r.Body).Decode(&req); decErr != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON request body")
			return
		}

		maxFrames := req.MaxFrames
		if maxFrames == 0 {
			maxFrames = req.MaxFramesPerVideo
		}
		opts := SearchOptions{
			Force:             req.Force,
			Compress:          req.Compress,
			MaxVideos:         req.MaxVideos,
			MaxFramesPerVideo: maxFrames,
			SaveHistory:       req.SaveHistory,
			ThumbProxyBase:    defaultThumbProxyRoute,
		}

		b64 := strings.TrimSpace(req.ImageBase64)
		imgURL := strings.TrimSpace(req.ImageURL)
		switch {
		case b64 != "":
			raw, decErr := decodeBase64Image(b64)
			if decErr != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid imageBase64 encoding")
				return
			}
			resp, err = s.Search(r.Context(), raw, req.Filename, opts)
		case imgURL != "":
			resp, err = s.SearchByURL(r.Context(), imgURL, opts)
		default:
			writeJSONError(w, http.StatusBadRequest, "missing imageBase64 or imageUrl")
			return
		}
	}

	if err != nil {
		s.writeServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, searchHTTPEnvelope{
		OK:             true,
		SearchResponse: resp,
	})
}

func (s *Service) handleThumb(w http.ResponseWriter, r *http.Request) {
	thumbPath := r.URL.Query().Get("path")
	data, contentType, err := s.FetchThumb(r.Context(), thumbPath)
	if err != nil {
		var valErr *ValidationError
		if errors.As(err, &valErr) || errors.Is(err, ErrInvalidThumbPath) {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		var upErr *UpstreamError
		if errors.As(err, &upErr) {
			status := http.StatusBadGateway
			if upErr.StatusCode == http.StatusNotFound {
				status = http.StatusNotFound
			}
			writeJSONError(w, status, upErr.Error())
			return
		}
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Service) handleStats(w http.ResponseWriter, r *http.Request) {
	limit := parseIntParam(r.URL.Query().Get("limit"), 10)
	stats, err := s.GetStats(r.Context(), limit)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	payload := map[string]any{
		"ok":      true,
		"daily":   stats.Daily,
		"indexed": stats.Indexed,
		"hot":     stats.Hot,
	}
	if len(stats.Errors) > 0 {
		payload["errors"] = stats.Errors
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Service) handleHistoryList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	page := parseIntParam(r.URL.Query().Get("page"), 1)
	pageSize := parseIntParam(r.URL.Query().Get("pageSize"), 20)

	paged, err := s.ListHistory(q, page, pageSize)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"items":    paged.Items,
		"total":    paged.Total,
		"page":     paged.Page,
		"pageSize": paged.PageSize,
	})
}

func (s *Service) handleHistoryDelete(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSpace(r.URL.Query().Get("id"))
	if rawID != "" {
		id, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || id <= 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid history id")
			return
		}
		deleted, err := s.DeleteHistory(id)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"deleted": deleted,
		})
		return
	}

	cleared, err := s.ClearHistory()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"cleared": cleared,
	})
}

func (s *Service) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"settings": s.PublicConfig(),
	})
}

func (s *Service) handleSettingsUpdate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSmallJSONBodyBytes)
	var patch ConfigPatch
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON settings payload")
		return
	}
	updated, err := s.UpdateConfig(patch)
	if err != nil {
		var valErr *ValidationError
		if errors.As(err, &valErr) || errors.Is(err, ErrInvalidInput) {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"settings": updated.PublicView(),
	})
}

func (s *Service) handleTestConnection(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSmallJSONBodyBytes)
	var req struct {
		ProxyURL string `json:"proxyUrl"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	res, err := s.TestConnection(r.Context(), req.ProxyURL)
	if err != nil {
		var valErr *ValidationError
		if errors.As(err, &valErr) || errors.Is(err, ErrInvalidInput) {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusBadGateway, res)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Service) handleCacheClear(w http.ResponseWriter, r *http.Request) {
	s.ClearCache()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
	})
}

func (s *Service) writeServiceError(w http.ResponseWriter, err error) {
	var rlErr *RateLimitError
	if errors.As(err, &rlErr) {
		sec := int(math.Ceil(rlErr.RetryAfter.Seconds()))
		if sec < 1 {
			sec = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(sec))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"ok":            false,
			"error":         rlErr.Error(),
			"retryAfterSec": sec,
		})
		return
	}

	var valErr *ValidationError
	if errors.As(err, &valErr) || errors.Is(err, ErrInvalidInput) || errors.Is(err, ErrSSRFBlocked) {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	var upErr *UpstreamError
	if errors.As(err, &upErr) {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":             false,
			"error":          upErr.Error(),
			"upstreamStatus": upErr.StatusCode,
		})
		return
	}

	if errors.Is(err, context.DeadlineExceeded) {
		writeJSONError(w, http.StatusGatewayTimeout, "upstream request timed out")
		return
	}

	writeJSONError(w, http.StatusBadGateway, err.Error())
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{
		"ok":    false,
		"error": msg,
	})
}

func decodeBase64Image(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		idx := strings.IndexByte(s, ',')
		if idx < 0 {
			return nil, errors.New("malformed data URI")
		}
		s = s[idx+1:]
	}
	s = strings.NewReplacer("\r", "", "\n", "", " ", "", "\t", "").Replace(s)
	if s == "" {
		return nil, errors.New("empty base64 payload")
	}
	if data, err := base64.StdEncoding.DecodeString(s); err == nil {
		return data, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func parseBoolParam(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func parseOptBoolParam(v string) *bool {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "" {
		return nil
	}
	switch s {
	case "1", "true", "yes", "on":
		b := true
		return &b
	case "0", "false", "no", "off":
		b := false
		return &b
	default:
		return nil
	}
}

func parseIntParam(v string, def int) int {
	s := strings.TrimSpace(v)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}
