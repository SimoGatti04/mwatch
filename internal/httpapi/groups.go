package httpapi

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

type groupDTO struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	InviteCode string `json:"invite_code"`
	CreatedBy  int64  `json:"created_by"`
	CreatedAt  string `json:"created_at"`
}

type watchlistItemDTO struct {
	TmdbID         int      `json:"tmdb_id"`
	MediaType      string   `json:"media_type"`
	Title          string   `json:"title"`
	Year           int      `json:"year"`
	Overview       string   `json:"overview"`
	PosterPath     string   `json:"poster_path"`
	RuntimeMinutes int      `json:"runtime_minutes"`
	Genres         []string `json:"genres"`
	Source         string   `json:"source"`
	Status         string   `json:"status"`
	InCatalog      bool     `json:"in_catalog"`
	JellyfinURL    string   `json:"jellyfin_url,omitempty"`
}

func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	userID := currentUserID(r)
	rows, err := s.store.DB.QueryContext(r.Context(), `
		SELECT g.id, g.name, g.invite_code, g.created_by, g.created_at
		FROM groups g
		JOIN group_members gm ON gm.group_id = g.id
		WHERE gm.user_id = ?
		ORDER BY g.id DESC
	`, userID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to list groups"})
		return
	}
	defer rows.Close()

	groups := []groupDTO{}
	for rows.Next() {
		var g groupDTO
		if err := rows.Scan(&g.ID, &g.Name, &g.InviteCode, &g.CreatedBy, &g.CreatedAt); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to scan group"})
			return
		}
		groups = append(groups, g)
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	userID := currentUserID(r)
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}

	invite := randomInviteCode()
	now := time.Now().UTC().Format(time.RFC3339)

	tx, err := s.store.DB.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "db error"})
		return
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(r.Context(), `
		INSERT INTO groups (name, invite_code, created_by, created_at) VALUES (?, ?, ?, ?)
	`, body.Name, invite, userID, now)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create group"})
		return
	}
	groupID, _ := res.LastInsertId()
	if _, err := tx.ExecContext(r.Context(), `
		INSERT INTO group_members (group_id, user_id, joined_at) VALUES (?, ?, ?)
	`, groupID, userID, now); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to add creator"})
		return
	}
	if err := tx.Commit(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to commit group"})
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"group": groupDTO{ID: groupID, Name: body.Name, InviteCode: invite, CreatedBy: userID, CreatedAt: now},
	})
}

func (s *Server) handleJoinGroup(w http.ResponseWriter, r *http.Request) {
	userID := currentUserID(r)
	var body struct {
		InviteCode string `json:"invite_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	code := strings.ToUpper(strings.TrimSpace(body.InviteCode))
	if code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invite_code is required"})
		return
	}

	var g groupDTO
	err := s.store.DB.QueryRowContext(r.Context(), `
		SELECT id, name, invite_code, created_by, created_at FROM groups WHERE invite_code = ?
	`, code).Scan(&g.ID, &g.Name, &g.InviteCode, &g.CreatedBy, &g.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to lookup group"})
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.store.DB.ExecContext(r.Context(), `
		INSERT OR IGNORE INTO group_members (group_id, user_id, joined_at) VALUES (?, ?, ?)
	`, g.ID, userID, now)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to join group"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"group": g})
}

func (s *Server) handleGetGroup(w http.ResponseWriter, r *http.Request) {
	groupID, ok := parseIDParam(w, r, "id")
	if !ok {
		return
	}
	if !s.isGroupMember(r, groupID, currentUserID(r)) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	var g groupDTO
	if err := s.store.DB.QueryRowContext(r.Context(), `
		SELECT id, name, invite_code, created_by, created_at FROM groups WHERE id = ?
	`, groupID).Scan(&g.ID, &g.Name, &g.InviteCode, &g.CreatedBy, &g.CreatedAt); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
		return
	}

	rows, err := s.store.DB.QueryContext(r.Context(), `
		SELECT u.id, u.jellyfin_user_id, u.seerr_user_id, u.username, u.display_name
		FROM group_members gm JOIN users u ON u.id = gm.user_id
		WHERE gm.group_id = ? ORDER BY u.id
	`, groupID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load members"})
		return
	}
	defer rows.Close()

	members := []userDTO{}
	for rows.Next() {
		var u userDTO
		var seerrID sql.NullInt64
		if err := rows.Scan(&u.ID, &u.JellyfinUserID, &seerrID, &u.Username, &u.DisplayName); err == nil {
			if seerrID.Valid {
				v := seerrID.Int64
				u.SeerrUserID = &v
			}
			members = append(members, u)
		}
	}

	var activeSessionID sql.NullInt64
	_ = s.store.DB.QueryRowContext(r.Context(), `
		SELECT id FROM swipe_sessions WHERE group_id = ? AND status IN ('waiting', 'active') ORDER BY id DESC LIMIT 1
	`, groupID).Scan(&activeSessionID)
	var sid *int64
	var activeSess any
	if activeSessionID.Valid {
		v := activeSessionID.Int64
		sid = &v
		if sd, err := s.loadSessionDTO(r.Context(), v); err == nil {
			activeSess = sd
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"group":             g,
		"members":           members,
		"active_session_id": sid,
		"active_session":    activeSess,
	})
}

func (s *Server) handleGetWatchlist(w http.ResponseWriter, r *http.Request) {
	groupID, ok := parseIDParam(w, r, "id")
	if !ok {
		return
	}
	if !s.isGroupMember(r, groupID, currentUserID(r)) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	rows, err := s.store.DB.QueryContext(r.Context(), `
		SELECT sw.tmdb_id, sw.media_type, COALESCE(mc.title, 'TMDB ' || sw.tmdb_id),
		       COALESCE(mc.year, 0), COALESCE(mc.overview, ''), COALESCE(mc.poster_path, ''),
		       COALESCE(mc.runtime_minutes, 0), COALESCE(mc.genres_json, '[]'),
		       sw.source, sw.status, COALESCE(mc.in_catalog, 0), COALESCE(mc.jellyfin_item_id, '')
		FROM shared_watchlist sw
		LEFT JOIN media_cache mc ON mc.tmdb_id = sw.tmdb_id AND mc.media_type = sw.media_type
		WHERE sw.group_id = ? AND sw.status IN ('active', 'requested', 'available')
		ORDER BY sw.added_at DESC
	`, groupID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load watchlist"})
		return
	}
	defer rows.Close()

	items := []watchlistItemDTO{}
	for rows.Next() {
		var it watchlistItemDTO
		var genresJSON, jfItemID string
		var inCat int
		if err := rows.Scan(&it.TmdbID, &it.MediaType, &it.Title, &it.Year, &it.Overview,
			&it.PosterPath, &it.RuntimeMinutes, &genresJSON, &it.Source, &it.Status, &inCat, &jfItemID); err != nil {
			continue
		}
		_ = json.Unmarshal([]byte(genresJSON), &it.Genres)
		it.InCatalog = inCat == 1
		if it.InCatalog && jfItemID != "" {
			it.JellyfinURL = s.jellyfinItemURL(jfItemID)
		}
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handlePersonalWatchlists(w http.ResponseWriter, r *http.Request) {
	groupID, ok := parseIDParam(w, r, "id")
	if !ok {
		return
	}
	if !s.isGroupMember(r, groupID, currentUserID(r)) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	rows, err := s.store.DB.QueryContext(r.Context(), `
		SELECT u.id, u.display_name, u.seerr_user_id
		FROM group_members gm JOIN users u ON u.id = gm.user_id
		WHERE gm.group_id = ? ORDER BY u.id
	`, groupID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load members"})
		return
	}
	defer rows.Close()

	type memberWL struct {
		UserID      int64 `json:"user_id"`
		DisplayName string `json:"display_name"`
		Items       []any  `json:"items"`
	}
	out := []memberWL{}
	for rows.Next() {
		var uid int64
		var dname string
		var seerrID sql.NullInt64
		if err := rows.Scan(&uid, &dname, &seerrID); err != nil {
			continue
		}
		entry := memberWL{UserID: uid, DisplayName: dname, Items: []any{}}
		if seerrID.Valid && s.seerr != nil {
			if wl, err := s.seerr.GetUserWatchlist(r.Context(), seerrID.Int64); err == nil {
				for _, it := range wl {
					entry.Items = append(entry.Items, map[string]any{
						"tmdb_id":    it.TmdbID,
						"media_type": it.MediaType,
						"title":      it.Title,
					})
				}
			}
		}
		out = append(out, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"watchlists": out})
}

func (s *Server) handleImportWatchlistItem(w http.ResponseWriter, r *http.Request) {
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
		TmdbID int `json:"tmdb_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.TmdbID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid tmdb_id is required"})
		return
	}

	if s.seerr != nil {
		if details, err := s.seerr.GetMovie(r.Context(), body.TmdbID); err == nil {
			genresJSON, _ := json.Marshal(details.Genres)
			now := time.Now().UTC().Format(time.RFC3339)
			_, _ = s.store.DB.ExecContext(r.Context(), `
				INSERT INTO media_cache (tmdb_id, media_type, title, original_title, year, overview, poster_path, runtime_minutes, genres_json, in_catalog, updated_at)
				VALUES (?, 'movie', ?, ?, ?, ?, ?, ?, ?, 0, ?)
				ON CONFLICT(tmdb_id, media_type) DO UPDATE SET
					title = excluded.title,
					overview = excluded.overview,
					poster_path = excluded.poster_path,
					runtime_minutes = excluded.runtime_minutes,
					genres_json = excluded.genres_json,
					updated_at = excluded.updated_at
			`, details.TmdbID, details.Title, details.OriginalTitle, details.Year, details.Overview, details.PosterPath, details.RuntimeMinutes, string(genresJSON), now)
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.store.DB.ExecContext(r.Context(), `
		INSERT INTO shared_watchlist (group_id, tmdb_id, media_type, source, added_by, status, added_at)
		VALUES (?, ?, 'movie', 'manual_import', ?, 'active', ?)
		ON CONFLICT(group_id, tmdb_id, media_type) DO UPDATE SET
			status = CASE WHEN shared_watchlist.status = 'watched' THEN 'active' ELSE shared_watchlist.status END,
			removed_at = NULL
	`, groupID, body.TmdbID, userID, now)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to import movie"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "imported"})
}

func (s *Server) handleRemoveWatchlistItem(w http.ResponseWriter, r *http.Request) {
	groupID, ok := parseIDParam(w, r, "id")
	if !ok {
		return
	}
	if !s.isGroupMember(r, groupID, currentUserID(r)) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	tmdbID, ok := parseIDParam(w, r, "tmdb_id")
	if !ok {
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.store.DB.ExecContext(r.Context(), `
		UPDATE shared_watchlist SET status = 'watched', removed_at = ?
		WHERE group_id = ? AND tmdb_id = ? AND media_type = 'movie'
	`, now, groupID, tmdbID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to remove movie"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}

func (s *Server) handleSyncGroup(w http.ResponseWriter, r *http.Request) {
	groupID, ok := parseIDParam(w, r, "id")
	if !ok {
		return
	}
	if !s.isGroupMember(r, groupID, currentUserID(r)) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if s.syncer == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "syncer not configured"})
		return
	}
	catCount, err := s.syncer.SyncCatalog(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "catalog sync failed"})
		return
	}
	res, err := s.syncer.SyncGroup(r.Context(), groupID)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "group sync failed"})
		return
	}
	res.CatalogCount = catCount
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) isGroupMember(r *http.Request, groupID, userID int64) bool {
	var exists int
	err := s.store.DB.QueryRowContext(r.Context(), `
		SELECT 1 FROM group_members WHERE group_id = ? AND user_id = ?
	`, groupID, userID).Scan(&exists)
	return err == nil
}

func parseIDParam(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	raw := chi.URLParam(r, name)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid " + name})
		return 0, false
	}
	return id, true
}

func randomInviteCode() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return strings.ToUpper(hex.EncodeToString(b))
}
