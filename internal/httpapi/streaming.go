package httpapi

import (
	"encoding/json"
	"net/http"

	"mwatch/internal/tmdb"
)

func (s *Server) handleStreamingProviders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"providers": tmdb.Catalog})
}

func (s *Server) handleGetStreamingPrefs(w http.ResponseWriter, r *http.Request) {
	userID := currentUserID(r)
	users, err := s.streaming.ListUserPrefs(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load preferences"})
		return
	}
	for _, u := range users {
		if u.UserID == userID {
			writeJSON(w, http.StatusOK, map[string]any{
				"configured": u.Configured,
				"providers":  u.Providers,
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"configured": false, "providers": []string{}})
}

func (s *Server) handleSetStreamingPrefs(w http.ResponseWriter, r *http.Request) {
	userID := currentUserID(r)
	var body struct {
		Providers []string `json:"providers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if err := s.streaming.SetUserPrefs(r.Context(), userID, body.Providers); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save preferences"})
		return
	}
	s.handleStreamingStatus(w, r)
}

func (s *Server) handleStreamingStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	settings, err := s.streaming.EnsureSettings(ctx, "IT")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load settings"})
		return
	}
	users, err := s.streaming.ListUserPrefs(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load users"})
		return
	}
	pending, err := s.streaming.ListItems(ctx, "pending_action != 'none' AND COALESCE(excluded, 0) = 0")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load pending items"})
		return
	}
	managed, err := s.streaming.ListItems(ctx, "managed_by_sync = 1")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load managed items"})
		return
	}
	excluded, err := s.streaming.ListItems(ctx, "COALESCE(excluded, 0) = 1")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load excluded items"})
		return
	}
	events, err := s.streaming.ListEvents(ctx, 25)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load events"})
		return
	}

	// Recompute intersection cleanly using the same pure helper.
	writeJSON(w, http.StatusOK, map[string]any{
		"integrations":   s.streaming.Integrations(),
		"settings":       settings,
		"providers":      tmdb.Catalog,
		"users":          users,
		"intersection":   computeIntersectionForResponse(users),
		"pending_items":  pending,
		"managed_items":  managed,
		"excluded_items": excluded,
		"events":         events,
	})
}

func (s *Server) handleUpdateStreamingSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode   string `json:"mode"`
		Region string `json:"region"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if _, err := s.streaming.UpdateSettings(r.Context(), body.Mode, body.Region); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.handleStreamingStatus(w, r)
}

func (s *Server) handleStreamingScan(w http.ResponseWriter, r *http.Request) {
	summary, err := s.streaming.Scan(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"summary": summary})
}

func (s *Server) handleStreamingApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MediaType    string `json:"media_type"`
		ArrID        int64  `json:"arr_id"`
		SeasonNumber int    `json:"season_number"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if _, err := s.streaming.ApplyItemAsync(r.Context(), body.MediaType, body.ArrID, body.SeasonNumber); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.handleStreamingStatus(w, r)
}

func (s *Server) handleStreamingRelease(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MediaType    string `json:"media_type"`
		ArrID        int64  `json:"arr_id"`
		SeasonNumber int    `json:"season_number"`
		Exclude      bool   `json:"exclude"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if err := s.streaming.ReleaseFromSync(r.Context(), body.MediaType, body.ArrID, body.SeasonNumber, body.Exclude); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.handleStreamingStatus(w, r)
}

func (s *Server) handleStreamingApplyAll(w http.ResponseWriter, r *http.Request) {
	applied, failed, err := s.streaming.ApplyAll(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"applied": applied, "failed": failed})
}

func (s *Server) handleStreamingExclude(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MediaType    string `json:"media_type"`
		ArrID        int64  `json:"arr_id"`
		SeasonNumber int    `json:"season_number"`
		Excluded     bool   `json:"excluded"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if err := s.streaming.SetExcluded(r.Context(), body.MediaType, body.ArrID, body.SeasonNumber, body.Excluded); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.handleStreamingStatus(w, r)
}
