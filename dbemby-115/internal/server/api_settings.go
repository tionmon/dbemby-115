package server

import (
	"net/http"

	"dbemby-115/internal/config"
)

func (s *Server) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"settings":       s.settings.Get().PublicView(),
		"trailerStats":   s.trailer.Stats(),
		"translateStats": s.translator.Stats(),
	})
}

func (s *Server) handleSettingsUpdate(w http.ResponseWriter, r *http.Request) {
	var patch config.RuntimeSettingsPatch
	if err := readJSONBody(r, &patch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	updated, err := s.settings.Update(patch)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"settings":       updated.PublicView(),
		"trailerStats":   s.trailer.Stats(),
		"translateStats": s.translator.Stats(),
	})
}
