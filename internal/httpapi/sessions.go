package httpapi

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"mwatch/internal/sse"
)

type deckCardDTO struct {
	TmdbID         int      `json:"tmdb_id"`
	MediaType      string   `json:"media_type"`
	Title          string   `json:"title"`
	Year           int      `json:"year"`
	Overview       string   `json:"overview"`
	PosterPath     string   `json:"poster_path"`
	RuntimeMinutes int      `json:"runtime_minutes"`
	Genres         []string `json:"genres"`
	Origin         string   `json:"origin"`
	InCatalog      bool     `json:"in_catalog"`
	JellyfinURL    string   `json:"jellyfin_url,omitempty"`
}

type matchDTO struct {
	ID          int64  `json:"id"`
	SessionID   int64  `json:"session_id"`
	GroupID     int64  `json:"group_id"`
	TmdbID      int    `json:"tmdb_id"`
	Title       string `json:"title"`
	Year        int    `json:"year"`
	PosterPath  string `json:"poster_path"`
	Origin      string `json:"origin"`
	ActionTaken string `json:"action_taken"`
	InCatalog   bool   `json:"in_catalog"`
	JellyfinURL string `json:"jellyfin_url,omitempty"`
	MatchedAt   string `json:"matched_at"`
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	groupID, ok := parseIDParam(w, r, "id")
	if !ok {
		return
	}
	userID := currentUserID(r)
	if !s.isGroupMember(r, groupID, userID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if body.Mode != "instant" && body.Mode != "programmed" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "mode must be 'instant' or 'programmed'"})
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.store.DB.ExecContext(r.Context(), `
		INSERT INTO swipe_sessions (group_id, mode, status, created_by, created_at)
		VALUES (?, ?, 'active', ?, ?)
	`, groupID, body.Mode, userID, now)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create session"})
		return
	}
	sid, _ := res.LastInsertId()
	writeJSON(w, http.StatusCreated, map[string]any{
		"session": map[string]any{
			"id":         sid,
			"group_id":   groupID,
			"mode":       body.Mode,
			"status":     "active",
			"created_by": userID,
			"created_at": now,
		},
	})
}

func (s *Server) handleGetDeck(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := parseIDParam(w, r, "id")
	if !ok {
		return
	}
	userID := currentUserID(r)
	groupID, mode, ok := s.loadSessionForMember(w, r, sessionID, userID)
	if !ok {
		return
	}

	voted := map[int]bool{}
	vrows, err := s.store.DB.QueryContext(r.Context(), `
		SELECT tmdb_id FROM swipes WHERE session_id = ? AND user_id = ? AND media_type = 'movie'
	`, sessionID, userID)
	if err == nil {
		for vrows.Next() {
			var id int
			if vrows.Scan(&id) == nil {
				voted[id] = true
			}
		}
		vrows.Close()
	}

	originByID := map[int]string{}
	// 1. Always load catalog movies (priority #1: catalog wins over download).
	catalogRows, err := s.store.DB.QueryContext(r.Context(), `
		SELECT tmdb_id, title, COALESCE(year, 0), COALESCE(overview, ''), COALESCE(poster_path, ''),
		       COALESCE(runtime_minutes, 0), COALESCE(genres_json, '[]'), COALESCE(jellyfin_item_id, '')
		FROM media_cache WHERE media_type = 'movie' AND in_catalog = 1
	`)
	cardsByID := map[int]deckCardDTO{}
	if err == nil {
		for catalogRows.Next() {
			var c deckCardDTO
			var genresJSON, jfID string
			if catalogRows.Scan(&c.TmdbID, &c.Title, &c.Year, &c.Overview, &c.PosterPath, &c.RuntimeMinutes, &genresJSON, &jfID) != nil {
				continue
			}
			_ = json.Unmarshal([]byte(genresJSON), &c.Genres)
			c.MediaType = "movie"
			c.InCatalog = true
			c.Origin = "catalog"
			if jfID != "" {
				c.JellyfinURL = s.jellyfinItemURL(jfID)
			}
			cardsByID[c.TmdbID] = c
			originByID[c.TmdbID] = "catalog"
		}
		catalogRows.Close()
	}

	if mode == "programmed" {
		// 2. Shared watchlist items.
		swRows, err := s.store.DB.QueryContext(r.Context(), `
			SELECT sw.tmdb_id, COALESCE(mc.title, 'TMDB ' || sw.tmdb_id), COALESCE(mc.year, 0),
			       COALESCE(mc.overview, ''), COALESCE(mc.poster_path, ''),
			       COALESCE(mc.runtime_minutes, 0), COALESCE(mc.genres_json, '[]'),
			       COALESCE(mc.in_catalog, 0), COALESCE(mc.jellyfin_item_id, '')
			FROM shared_watchlist sw
			LEFT JOIN media_cache mc ON mc.tmdb_id = sw.tmdb_id AND mc.media_type = 'movie'
			WHERE sw.group_id = ? AND sw.status IN ('active', 'requested', 'available')
		`, groupID)
		if err == nil {
			for swRows.Next() {
				var c deckCardDTO
				var genresJSON, jfID string
				var inCat int
				if swRows.Scan(&c.TmdbID, &c.Title, &c.Year, &c.Overview, &c.PosterPath, &c.RuntimeMinutes, &genresJSON, &inCat, &jfID) != nil {
					continue
				}
				if originByID[c.TmdbID] == "catalog" {
					continue
				}
				_ = json.Unmarshal([]byte(genresJSON), &c.Genres)
				c.MediaType = "movie"
				c.InCatalog = inCat == 1
				c.Origin = "shared"
				if c.InCatalog && jfID != "" {
					c.Origin = "catalog"
					c.JellyfinURL = s.jellyfinItemURL(jfID)
				}
				cardsByID[c.TmdbID] = c
				originByID[c.TmdbID] = c.Origin
			}
			swRows.Close()
		}

		// 3. Personal Seerr watchlists of all members (only if not already catalog/shared).
		if s.seerr != nil {
			mrows, err := s.store.DB.QueryContext(r.Context(), `
				SELECT u.seerr_user_id FROM group_members gm
				JOIN users u ON u.id = gm.user_id
				WHERE gm.group_id = ? AND u.seerr_user_id IS NOT NULL
			`, groupID)
			if err == nil {
				var sids []int64
				for mrows.Next() {
					var sid int64
					if mrows.Scan(&sid) == nil {
						sids = append(sids, sid)
					}
				}
				mrows.Close()
				for _, sid := range sids {
					wl, err := s.seerr.GetUserWatchlist(r.Context(), sid)
					if err != nil {
						continue
					}
					for _, it := range wl {
						if _, exists := cardsByID[it.TmdbID]; exists {
							continue
						}
						cardsByID[it.TmdbID] = deckCardDTO{
							TmdbID:    it.TmdbID,
							MediaType: "movie",
							Title:     it.Title,
							Origin:    "personal",
							InCatalog: false,
						}
					}
				}
			}
		}
	}

	deck := make([]deckCardDTO, 0, len(cardsByID))
	for id, c := range cardsByID {
		if !voted[id] {
			deck = append(deck, c)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"mode": mode, "cards": deck})
}

func (s *Server) handleSwipe(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := parseIDParam(w, r, "id")
	if !ok {
		return
	}
	userID := currentUserID(r)
	groupID, _, ok := s.loadSessionForMember(w, r, sessionID, userID)
	if !ok {
		return
	}

	var body struct {
		TmdbID int    `json:"tmdb_id"`
		Vote   string `json:"vote"`
		Origin string `json:"origin"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if body.TmdbID <= 0 || (body.Vote != "like" && body.Vote != "pass") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid tmdb_id and vote ('like'|'pass') required"})
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.store.DB.ExecContext(r.Context(), `
		INSERT INTO swipes (session_id, user_id, tmdb_id, media_type, vote, voted_at)
		VALUES (?, ?, ?, 'movie', ?, ?)
		ON CONFLICT(session_id, user_id, tmdb_id, media_type) DO UPDATE SET
			vote = excluded.vote,
			voted_at = excluded.voted_at
	`, sessionID, userID, body.TmdbID, body.Vote, now)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save swipe"})
		return
	}

	if body.Vote != "like" {
		writeJSON(w, http.StatusOK, map[string]any{"matched": false})
		return
	}

	var memberCount, likeCount int
	_ = s.store.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM group_members WHERE group_id = ?`, groupID).Scan(&memberCount)
	_ = s.store.DB.QueryRowContext(r.Context(), `
		SELECT count(*) FROM swipes
		WHERE session_id = ? AND tmdb_id = ? AND media_type = 'movie' AND vote = 'like'
	`, sessionID, body.TmdbID).Scan(&likeCount)

	if memberCount == 0 || likeCount < memberCount {
		writeJSON(w, http.StatusOK, map[string]any{"matched": false})
		return
	}

	// Determine canonical origin: catalog always wins.
	origin := s.resolveOrigin(r, groupID, body.TmdbID, body.Origin)
	action := "pending"
	if origin == "catalog" {
		action = "play"
	}

	_, err = s.store.DB.ExecContext(r.Context(), `
		INSERT OR IGNORE INTO matches (session_id, group_id, tmdb_id, media_type, origin, action_taken, matched_at)
		VALUES (?, ?, ?, 'movie', ?, ?, ?)
	`, sessionID, groupID, body.TmdbID, origin, action, now)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save match"})
		return
	}

	match, err := s.loadMatchBySessionTmdb(r, sessionID, body.TmdbID)
	if err == nil {
		s.hub.Publish(sessionID, "match", match)
	}
	writeJSON(w, http.StatusOK, map[string]any{"matched": true, "match": match})
}

func (s *Server) handleGetMatches(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := parseIDParam(w, r, "id")
	if !ok {
		return
	}
	if _, _, ok := s.loadSessionForMember(w, r, sessionID, currentUserID(r)); !ok {
		return
	}

	rows, err := s.store.DB.QueryContext(r.Context(), `
		SELECT m.id, m.session_id, m.group_id, m.tmdb_id,
		       COALESCE(mc.title, 'TMDB ' || m.tmdb_id), COALESCE(mc.year, 0),
		       COALESCE(mc.poster_path, ''), m.origin, m.action_taken,
		       COALESCE(mc.in_catalog, 0), COALESCE(mc.jellyfin_item_id, ''), m.matched_at
		FROM matches m
		LEFT JOIN media_cache mc ON mc.tmdb_id = m.tmdb_id AND mc.media_type = 'movie'
		WHERE m.session_id = ?
		ORDER BY m.matched_at DESC
	`, sessionID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load matches"})
		return
	}
	defer rows.Close()

	matches := []matchDTO{}
	for rows.Next() {
		var m matchDTO
		var inCat int
		var jfID string
		if rows.Scan(&m.ID, &m.SessionID, &m.GroupID, &m.TmdbID, &m.Title, &m.Year,
			&m.PosterPath, &m.Origin, &m.ActionTaken, &inCat, &jfID, &m.MatchedAt) != nil {
			continue
		}
		m.InCatalog = inCat == 1
		if m.InCatalog && jfID != "" {
			m.JellyfinURL = s.jellyfinItemURL(jfID)
		}
		matches = append(matches, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"matches": matches})
}

func (s *Server) handleRequestMatchDownload(w http.ResponseWriter, r *http.Request) {
	matchID, ok := parseIDParam(w, r, "id")
	if !ok {
		return
	}
	userID := currentUserID(r)

	var sessionID, groupID int64
	var tmdbID int
	var origin string
	err := s.store.DB.QueryRowContext(r.Context(), `
		SELECT session_id, group_id, tmdb_id, origin FROM matches WHERE id = ?
	`, matchID).Scan(&sessionID, &groupID, &tmdbID, &origin)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "match not found"})
		return
	}
	if !s.isGroupMember(r, groupID, userID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if s.seerr == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "seerr not configured"})
		return
	}

	if err := s.seerr.RequestMovie(r.Context(), tmdbID); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to request movie on seerr"})
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	if origin == "personal" {
		_, _ = s.store.DB.ExecContext(r.Context(), `
			INSERT INTO shared_watchlist (group_id, tmdb_id, media_type, source, added_by, status, added_at)
			VALUES (?, ?, 'movie', 'match_personal', ?, 'requested', ?)
			ON CONFLICT(group_id, tmdb_id, media_type) DO UPDATE SET status = 'requested', removed_at = NULL
		`, groupID, tmdbID, userID, now)
	} else {
		_, _ = s.store.DB.ExecContext(r.Context(), `
			UPDATE shared_watchlist SET status = 'requested' WHERE group_id = ? AND tmdb_id = ? AND media_type = 'movie'
		`, groupID, tmdbID)
	}

	_, _ = s.store.DB.ExecContext(r.Context(), `UPDATE matches SET action_taken = 'download_requested' WHERE id = ?`, matchID)
	match, _ := s.loadMatchBySessionTmdb(r, sessionID, tmdbID)
	s.hub.Publish(sessionID, "download_requested", match)
	writeJSON(w, http.StatusOK, map[string]any{"status": "download_requested", "match": match})
}

func (s *Server) handleSessionEvents(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := parseIDParam(w, r, "id")
	if !ok {
		return
	}
	if _, _, ok := s.loadSessionForMember(w, r, sessionID, currentUserID(r)); !ok {
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, cancel := s.hub.Subscribe(sessionID)
	defer cancel()

	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			_, _ = fmt.Fprint(w, sse.FormatSSE(ev))
			flusher.Flush()
		case <-heartbeat.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) loadSessionForMember(w http.ResponseWriter, r *http.Request, sessionID, userID int64) (int64, string, bool) {
	var groupID int64
	var mode string
	err := s.store.DB.QueryRowContext(r.Context(), `
		SELECT group_id, mode FROM swipe_sessions WHERE id = ?
	`, sessionID).Scan(&groupID, &mode)
	if err != nil {
		if err == sql.ErrNoRows {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
			return 0, "", false
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load session"})
		return 0, "", false
	}
	if !s.isGroupMember(r, groupID, userID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return 0, "", false
	}
	return groupID, mode, true
}

func (s *Server) resolveOrigin(r *http.Request, groupID int64, tmdbID int, hint string) string {
	var inCatalog int
	if err := s.store.DB.QueryRowContext(r.Context(), `SELECT in_catalog FROM media_cache WHERE tmdb_id = ? AND media_type = 'movie'`, tmdbID).Scan(&inCatalog); err == nil && inCatalog == 1 {
		return "catalog"
	}
	var exists int
	if err := s.store.DB.QueryRowContext(r.Context(), `
		SELECT 1 FROM shared_watchlist WHERE group_id = ? AND tmdb_id = ? AND media_type = 'movie' AND status IN ('active', 'requested', 'available')
	`, groupID, tmdbID).Scan(&exists); err == nil {
		return "shared"
	}
	if hint == "shared" || hint == "catalog" {
		return hint
	}
	return "personal"
}

func (s *Server) loadMatchBySessionTmdb(r *http.Request, sessionID int64, tmdbID int) (matchDTO, error) {
	var m matchDTO
	var inCat int
	var jfID string
	err := s.store.DB.QueryRowContext(r.Context(), `
		SELECT m.id, m.session_id, m.group_id, m.tmdb_id,
		       COALESCE(mc.title, 'TMDB ' || m.tmdb_id), COALESCE(mc.year, 0),
		       COALESCE(mc.poster_path, ''), m.origin, m.action_taken,
		       COALESCE(mc.in_catalog, 0), COALESCE(mc.jellyfin_item_id, ''), m.matched_at
		FROM matches m
		LEFT JOIN media_cache mc ON mc.tmdb_id = m.tmdb_id AND mc.media_type = 'movie'
		WHERE m.session_id = ? AND m.tmdb_id = ? AND m.media_type = 'movie'
	`, sessionID, tmdbID).Scan(&m.ID, &m.SessionID, &m.GroupID, &m.TmdbID, &m.Title, &m.Year,
		&m.PosterPath, &m.Origin, &m.ActionTaken, &inCat, &jfID, &m.MatchedAt)
	m.InCatalog = inCat == 1
	if m.InCatalog && jfID != "" {
		m.JellyfinURL = s.jellyfinItemURL(jfID)
	}
	return m, err
}
