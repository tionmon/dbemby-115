package server

import (
	"net/http"
	"strings"
)

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	st := s.client.AuthStatus(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"auth": st,
	})
}

func (s *Server) handleQRStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		App string `json:"app"`
	}
	_ = readJSONBody(r, &body)
	if strings.TrimSpace(body.App) == "" {
		body.App = "tv"
	}
	state, err := s.client.StartQRCode(r.Context(), body.App)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"session": state,
	})
}

func (s *Server) handleQRPoll(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if sid == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing sessionId"})
		return
	}
	state, authSt, err := s.client.PollQRCode(r.Context(), sid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if authSt != nil && authSt.LoggedIn && s.resolver != nil {
		s.resolver.ClearCache()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"session": state,
		"auth":    authSt,
	})
}

func (s *Server) handleSetCookie(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cookie string `json:"cookie"`
		UID    string `json:"uid"`
		CID    string `json:"cid"`
		SEID   string `json:"seid"`
		KID    string `json:"kid"`
		App    string `json:"app"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	raw := strings.TrimSpace(body.Cookie)
	if raw == "" && (body.UID != "" || body.CID != "" || body.SEID != "") {
		parts := []string{}
		if v := strings.TrimSpace(body.UID); v != "" {
			parts = append(parts, "UID="+v)
		}
		if v := strings.TrimSpace(body.CID); v != "" {
			parts = append(parts, "CID="+v)
		}
		if v := strings.TrimSpace(body.SEID); v != "" {
			parts = append(parts, "SEID="+v)
		}
		if v := strings.TrimSpace(body.KID); v != "" {
			parts = append(parts, "KID="+v)
		}
		raw = strings.Join(parts, "; ")
	}
	authSt, err := s.client.SetCookie(r.Context(), raw, body.App)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if s.resolver != nil {
		s.resolver.ClearCache()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"auth": authSt,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if err := s.client.Logout(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if s.resolver != nil {
		s.resolver.ClearCache()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
