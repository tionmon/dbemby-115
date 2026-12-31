package server

import (
	"log"
	"net/http"
	"strings"
)

func (s *Server) handleMagnetSearch(w http.ResponseWriter, r *http.Request) {
	keyword := strings.TrimSpace(r.URL.Query().Get("code"))
	if keyword == "" {
		keyword = strings.TrimSpace(r.URL.Query().Get("q"))
	}
	if keyword == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing code or q"})
		return
	}
	force := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
	var only []string
	if rawEng := strings.TrimSpace(r.URL.Query().Get("engines")); rawEng != "" {
		for _, part := range strings.Split(rawEng, ",") {
			if p := strings.TrimSpace(part); p != "" {
				only = append(only, p)
			}
		}
	}
	res := s.magnets.Search(r.Context(), keyword, force, only)
	if !res.Cached {
		log.Printf("MAGNET %s -> %d unique (%d raw, %d/%d sites, %dms)", res.Keyword, res.Stats.UniqueTotal, res.Stats.RawTotal, res.Stats.AnsweredSites, res.Stats.TotalSites, res.ElapsedMs)
	}
	writeJSON(w, http.StatusOK, res)
}
