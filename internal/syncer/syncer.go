package syncer

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"strings"
	"time"

	"mwatch/internal/db"
	"mwatch/internal/jellyfin"
	"mwatch/internal/seerr"
)

type Engine struct {
	store    *db.Store
	jellyfin *jellyfin.Client
	seerr    *seerr.Client
}

type GroupSyncResult struct {
	GroupID      int64 `json:"group_id"`
	CatalogCount int   `json:"catalog_count"`
	AutoImported int   `json:"auto_imported"`
	AutoRemoved  int   `json:"auto_removed"`
}

type groupMember struct {
	UserID         int64
	JellyfinUserID string
	SeerrUserID    sql.NullInt64
	Username       string
}

func NewEngine(store *db.Store, jf *jellyfin.Client, sr *seerr.Client) *Engine {
	return &Engine{
		store:    store,
		jellyfin: jf,
		seerr:    sr,
	}
}

func (e *Engine) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := e.SyncAll(ctx); err != nil {
					log.Printf("sync error: %v", err)
				}
			}
		}
	}()
}

func (e *Engine) SyncAll(ctx context.Context) error {
	count, err := e.SyncCatalog(ctx)
	if err != nil {
		return err
	}
	rows, err := e.store.DB.QueryContext(ctx, `SELECT id FROM groups`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()

	for _, id := range ids {
		res, err := e.SyncGroup(ctx, id)
		if err != nil {
			log.Printf("group %d sync error: %v", id, err)
			continue
		}
		res.CatalogCount = count
	}
	return nil
}

func (e *Engine) SyncCatalog(ctx context.Context) (int, error) {
	movies, err := e.jellyfin.ListMovies(ctx)
	if err != nil {
		return 0, err
	}

	tx, err := e.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `UPDATE media_cache SET in_catalog = 0 WHERE media_type = 'movie'`); err != nil {
		return 0, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	for _, m := range movies {
		genresJSON, _ := json.Marshal(m.Genres)
		_, err := tx.ExecContext(ctx, `
			INSERT INTO media_cache (
				tmdb_id, media_type, title, original_title, year, overview,
				runtime_minutes, genres_json, jellyfin_item_id, in_catalog, updated_at
			) VALUES (?, 'movie', ?, ?, ?, ?, ?, ?, ?, 1, ?)
			ON CONFLICT(tmdb_id, media_type) DO UPDATE SET
				title = excluded.title,
				original_title = excluded.original_title,
				year = excluded.year,
				overview = excluded.overview,
				runtime_minutes = excluded.runtime_minutes,
				genres_json = excluded.genres_json,
				jellyfin_item_id = excluded.jellyfin_item_id,
				in_catalog = 1,
				updated_at = excluded.updated_at
		`, m.TmdbID, m.Title, m.OriginalTitle, m.Year, m.Overview, m.RuntimeMinutes, string(genresJSON), m.JellyfinItemID, now)
		if err != nil {
			return 0, err
		}
	}

	// Promote shared_watchlist items that are now in Jellyfin catalog.
	if _, err := tx.ExecContext(ctx, `
		UPDATE shared_watchlist
		SET status = 'available'
		WHERE media_type = 'movie'
		  AND status IN ('active', 'requested')
		  AND EXISTS (
			SELECT 1 FROM media_cache mc
			WHERE mc.tmdb_id = shared_watchlist.tmdb_id
			  AND mc.media_type = 'movie'
			  AND mc.in_catalog = 1
		  )
	`); err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(movies), nil
}

func (e *Engine) EnsureSeerrUserLinks(ctx context.Context, members []groupMember) ([]groupMember, error) {
	needLink := false
	for _, m := range members {
		if !m.SeerrUserID.Valid {
			needLink = true
			break
		}
	}
	if !needLink {
		return members, nil
	}

	seerrUsers, err := e.seerr.ListUsers(ctx)
	if err != nil {
		return members, err
	}

	for i := range members {
		if members[i].SeerrUserID.Valid {
			continue
		}
		for _, su := range seerrUsers {
			matchID := su.JellyfinUserID != "" && strings.EqualFold(su.JellyfinUserID, members[i].JellyfinUserID)
			matchName := strings.EqualFold(su.JellyfinUsername, members[i].Username) || strings.EqualFold(su.DisplayName, members[i].Username)
			if matchID || matchName {
				_, err := e.store.DB.ExecContext(ctx, `UPDATE users SET seerr_user_id = ? WHERE id = ?`, su.ID, members[i].UserID)
				if err == nil {
					members[i].SeerrUserID = sql.NullInt64{Int64: su.ID, Valid: true}
				}
				break
			}
		}
	}
	return members, nil
}

func (e *Engine) SyncGroup(ctx context.Context, groupID int64) (GroupSyncResult, error) {
	res := GroupSyncResult{GroupID: groupID}

	members, err := e.loadGroupMembers(ctx, groupID)
	if err != nil {
		return res, err
	}
	if len(members) == 0 {
		return res, nil
	}

	members, err = e.EnsureSeerrUserLinks(ctx, members)
	if err != nil {
		return res, err
	}

	now := time.Now().UTC().Format(time.RFC3339)

	// 1. Auto-import movies present in ALL group members' personal Seerr watchlists (only for groups of 2+).
	if len(members) >= 2 {
		allLinked := true
		counts := make(map[int]int)
		for _, m := range members {
			if !m.SeerrUserID.Valid {
				allLinked = false
				break
			}
			wl, err := e.seerr.GetUserWatchlist(ctx, m.SeerrUserID.Int64)
			if err != nil {
				return res, err
			}
			seen := make(map[int]bool, len(wl))
			for _, item := range wl {
				if !seen[item.TmdbID] {
					seen[item.TmdbID] = true
					counts[item.TmdbID]++
				}
			}
		}

		if allLinked {
			for tmdbID, c := range counts {
				if c != len(members) {
					continue
				}
				if err := e.ensureMediaCache(ctx, tmdbID); err != nil {
					log.Printf("metadata fetch failed for tmdb=%d: %v", tmdbID, err)
				}
				r, err := e.store.DB.ExecContext(ctx, `
					INSERT OR IGNORE INTO shared_watchlist (group_id, tmdb_id, media_type, source, status, added_at)
					VALUES (?, ?, 'movie', 'auto_all', 'active', ?)
				`, groupID, tmdbID, now)
				if err == nil {
					if aff, _ := r.RowsAffected(); aff > 0 {
						res.AutoImported++
					}
				}
			}
		}
	}

	// 2. Auto-remove shared_watchlist items watched by ALL group members on Jellyfin.
	watchedSets := make([]map[int]bool, 0, len(members))
	for _, m := range members {
		w, err := e.jellyfin.ListWatchedTmdbIDs(ctx, m.JellyfinUserID)
		if err != nil {
			return res, err
		}
		watchedSets = append(watchedSets, w)
	}

	rows, err := e.store.DB.QueryContext(ctx, `
		SELECT tmdb_id FROM shared_watchlist
		WHERE group_id = ? AND media_type = 'movie' AND status IN ('active', 'requested', 'available')
	`, groupID)
	if err != nil {
		return res, err
	}
	var activeIDs []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return res, err
		}
		activeIDs = append(activeIDs, id)
	}
	rows.Close()

	for _, tmdbID := range activeIDs {
		allWatched := true
		for _, ws := range watchedSets {
			if !ws[tmdbID] {
				allWatched = false
				break
			}
		}
		if allWatched {
			_, err := e.store.DB.ExecContext(ctx, `
				UPDATE shared_watchlist
				SET status = 'watched', removed_at = ?
				WHERE group_id = ? AND tmdb_id = ? AND media_type = 'movie'
			`, now, groupID, tmdbID)
			if err == nil {
				res.AutoRemoved++
			}
		}
	}

	return res, nil
}

func (e *Engine) ensureMediaCache(ctx context.Context, tmdbID int) error {
	var exists int
	if err := e.store.DB.QueryRowContext(ctx, `SELECT 1 FROM media_cache WHERE tmdb_id = ? AND media_type = 'movie'`, tmdbID).Scan(&exists); err == nil {
		return nil
	}
	details, err := e.seerr.GetMovie(ctx, tmdbID)
	if err != nil {
		return err
	}
	genresJSON, _ := json.Marshal(details.Genres)
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = e.store.DB.ExecContext(ctx, `
		INSERT INTO media_cache (
			tmdb_id, media_type, title, original_title, year, overview,
			poster_path, runtime_minutes, genres_json, in_catalog, updated_at
		) VALUES (?, 'movie', ?, ?, ?, ?, ?, ?, ?, 0, ?)
		ON CONFLICT(tmdb_id, media_type) DO UPDATE SET
			title = excluded.title,
			original_title = excluded.original_title,
			year = excluded.year,
			overview = excluded.overview,
			poster_path = excluded.poster_path,
			runtime_minutes = excluded.runtime_minutes,
			genres_json = excluded.genres_json,
			updated_at = excluded.updated_at
	`, details.TmdbID, details.Title, details.OriginalTitle, details.Year, details.Overview, details.PosterPath, details.RuntimeMinutes, string(genresJSON), now)
	return err
}

func (e *Engine) loadGroupMembers(ctx context.Context, groupID int64) ([]groupMember, error) {
	rows, err := e.store.DB.QueryContext(ctx, `
		SELECT u.id, u.jellyfin_user_id, u.seerr_user_id, u.username
		FROM group_members gm
		JOIN users u ON u.id = gm.user_id
		WHERE gm.group_id = ?
		ORDER BY u.id
	`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var members []groupMember
	for rows.Next() {
		var m groupMember
		if err := rows.Scan(&m.UserID, &m.JellyfinUserID, &m.SeerrUserID, &m.Username); err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	return members, rows.Err()
}
