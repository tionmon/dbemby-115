package server

import (
	"log"
	"net/http"
	"strings"

	"dbemby-115/internal/media"
)

func (s *Server) handleActorsList(w http.ResponseWriter, r *http.Request) {
	all := s.store.ListActors()
	favorites := make([]media.ActorRecord, 0, len(all))
	blocked := make([]media.ActorRecord, 0, len(all))
	for _, a := range all {
		if a.Kind == "blocked" {
			blocked = append(blocked, a)
		} else {
			favorites = append(favorites, a)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"actors":    all,
		"favorites": favorites,
		"blocked":   blocked,
		"count":     len(all),
	})
}

func (s *Server) handleActorUpsert(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name    string `json:"name"`
		JavDBID string `json:"javdbId"`
		Kind    string `json:"kind"`
		Avatar  string `json:"avatar"`
		Note    string `json:"note"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing actor name"})
		return
	}
	kind := strings.ToLower(strings.TrimSpace(body.Kind))
	if kind != "favorite" && kind != "blocked" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "kind must be favorite or blocked"})
		return
	}
	rec, err := s.store.UpsertActor(media.ActorRecord{
		Name:    name,
		JavDBID: body.JavDBID,
		Kind:    kind,
		Avatar:  body.Avatar,
		Note:    body.Note,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"actor": rec,
	})
}

func (s *Server) handleActorDelete(w http.ResponseWriter, r *http.Request) {
	// Go 1.22+ ServeMux PathValue & Query.Get are already URL-decoded once; avoid double PathUnescape.
	raw := strings.TrimSpace(r.URL.Query().Get("name"))
	if raw == "" {
		raw = strings.TrimSpace(r.PathValue("name"))
	}
	if raw == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing actor name"})
		return
	}
	deleted, err := s.store.DeleteActor(raw)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"name":    raw,
		"deleted": deleted,
	})
}

func (s *Server) handleActorProfile(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing name"})
		return
	}
	force := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
	prof := s.actors.Lookup(r.Context(), name, force)
	if !prof.Cached {
		log.Printf("ACTOR PROFILE %s -> found=%v", name, prof.Found)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"profile": prof,
	})
}

func (s *Server) handleActorProfilesBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Names []string `json:"names"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	profiles := s.actors.LookupBatch(r.Context(), body.Names)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"profiles": profiles,
	})
}
