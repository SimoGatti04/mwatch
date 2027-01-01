package streamingsync

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"time"

	"mwatch/internal/arr"
	"mwatch/internal/db"
	"mwatch/internal/tmdb"
)

type UserPref struct {
	UserID      int64    `json:"user_id"`
	Username    string   `json:"username"`
	DisplayName string   `json:"display_name"`
	Configured  bool     `json:"configured"`
	Providers   []string `json:"providers"`
}

type Settings struct {
	Mode      string  `json:"mode"`
	Region    string  `json:"region"`
	LastRunAt *string `json:"last_run_at"`
	UpdatedAt string  `json:"updated_at"`
}

type SyncItem struct {
	MediaType        string   `json:"media_type"`
	ArrID            int64    `json:"arr_id"`
	SeasonNumber     int      `json:"season_number"`
	TMDBID           int64    `json:"tmdb_id"`
	Title            string   `json:"title"`
	Year             int      `json:"year"`
	HasFile          bool     `json:"has_file"`
	Monitored        bool     `json:"monitored"`
	ManagedBySync    bool     `json:"managed_by_sync"`
	Excluded         bool     `json:"excluded"`
	MatchedProviders []string `json:"matched_providers"`
	PendingAction    string   `json:"pending_action"`
	LastCheckedAt    string   `json:"last_checked_at"`
}

type SyncEvent struct {
	ID        int64    `json:"id"`
	Action    string   `json:"action"`
	MediaType string   `json:"media_type"`
	ArrID     int64    `json:"arr_id"`
	TMDBID    int64    `json:"tmdb_id"`
	Title     string   `json:"title"`
	Providers []string `json:"providers"`
	Mode      string   `json:"mode"`
	Status    string   `json:"status"`
	Message   string   `json:"message"`
	CreatedAt string   `json:"created_at"`
}

type Engine struct {
	store *db.Store
	arr   *arr.Client
	tmdb  *tmdb.Client
}

func NewEngine(store *db.Store, arrClient *arr.Client, tmdbClient *tmdb.Client) *Engine {
	return &Engine{store: store, arr: arrClient, tmdb: tmdbClient}
}

func (e *Engine) Integrations() map[string]bool {
	return map[string]bool{
		"radarr": e.arr.RadarrConfigured(),
		"sonarr": e.arr.SonarrConfigured(),
		"tmdb":   e.tmdb.Configured(),
	}
}

// ComputeIntersection computes the common providers across users who explicitly configured their preferences.
// Users with Configured=false are ignored; Configured=true with empty Providers yields an empty intersection.
func ComputeIntersection(users []UserPref) []string {
	var inter map[string]bool
	anyConfigured := false
	for _, u := range users {
		if !u.Configured {
			continue
		}
		anyConfigured = true
		cur := make(map[string]bool, len(u.Providers))
		for _, p := range u.Providers {
			cur[p] = true
		}
		if inter == nil {
			inter = cur
		} else {
			for p := range inter {
				if !cur[p] {
					delete(inter, p)
				}
			}
		}
		if len(inter) == 0 {
			return []string{}
		}
	}
	if !anyConfigured || len(inter) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(inter))
	for p := range inter {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func intersectLists(a, b []string) []string {
	if len(a) == 0 || len(b) == 0 {
		return []string{}
	}
	set := make(map[string]bool, len(b))
	for _, x := range b {
		set[x] = true
	}
	out := []string{}
	for _, x := range a {
		if set[x] {
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

func (e *Engine) EnsureSettings(ctx context.Context, defaultRegion string) (Settings, error) {
	if defaultRegion == "" {
		defaultRegion = "IT"
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = e.store.DB.ExecContext(ctx, `
		INSERT OR IGNORE INTO streaming_sync_settings (id, mode, region, updated_at)
		VALUES (1, 'dry_run', ?, ?)
	`, defaultRegion, now)

	var s Settings
	var lastRun sql.NullString
	err := e.store.DB.QueryRowContext(ctx, `
		SELECT mode, region, last_run_at, updated_at FROM streaming_sync_settings WHERE id = 1
	`).Scan(&s.Mode, &s.Region, &lastRun, &s.UpdatedAt)
	if lastRun.Valid {
		v := lastRun.String
		s.LastRunAt = &v
	}
	return s, err
}

func (e *Engine) UpdateSettings(ctx context.Context, mode, region string) (Settings, error) {
	cur, err := e.EnsureSettings(ctx, "IT")
	if err != nil {
		return Settings{}, err
	}
	if mode != "dry_run" && mode != "manual" && mode != "auto" {
		return Settings{}, fmt.Errorf("invalid mode: %s", mode)
	}
	if region == "" {
		region = cur.Region
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := e.store.DB.ExecContext(ctx, `
		UPDATE streaming_sync_settings SET mode = ?, region = ?, updated_at = ? WHERE id = 1
	`, mode, region, now); err != nil {
		return Settings{}, err
	}
	e.logEvent(ctx, "mode_change", "", 0, 0, "", nil, mode, "ok", fmt.Sprintf("Modalità impostata su %s (%s)", mode, region))
	return e.EnsureSettings(ctx, region)
}

func (e *Engine) ListUserPrefs(ctx context.Context) ([]UserPref, error) {
	rows, err := e.store.DB.QueryContext(ctx, `
		SELECT u.id, u.username, u.display_name, COALESCE(p.configured, 0), COALESCE(p.providers_json, '[]')
		FROM users u
		LEFT JOIN user_streaming_prefs p ON p.user_id = u.id
		ORDER BY u.display_name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserPref
	for rows.Next() {
		var u UserPref
		var cfg int
		var raw string
		if err := rows.Scan(&u.UserID, &u.Username, &u.DisplayName, &cfg, &raw); err != nil {
			return nil, err
		}
		u.Configured = cfg == 1
		_ = json.Unmarshal([]byte(raw), &u.Providers)
		if u.Providers == nil {
			u.Providers = []string{}
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (e *Engine) SetUserPrefs(ctx context.Context, userID int64, providers []string) error {
	clean := make([]string, 0, len(providers))
	seen := make(map[string]bool)
	for _, p := range providers {
		if tmdb.IsValidSlug(p) && !seen[p] {
			seen[p] = true
			clean = append(clean, p)
		}
	}
	sort.Strings(clean)
	raw, _ := json.Marshal(clean)
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := e.store.DB.ExecContext(ctx, `
		INSERT INTO user_streaming_prefs (user_id, configured, providers_json, updated_at)
		VALUES (?, 1, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			configured = 1,
			providers_json = excluded.providers_json,
			updated_at = excluded.updated_at
	`, userID, string(raw), now)
	return err
}

func (e *Engine) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !e.tmdb.Configured() || (!e.arr.RadarrConfigured() && !e.arr.SonarrConfigured()) {
					continue
				}
				if _, err := e.Scan(ctx); err != nil {
					log.Printf("streaming sync scan error: %v", err)
				}
			}
		}
	}()
}

type ScanSummary struct {
	Scanned         int      `json:"scanned"`
	DeletePending   int      `json:"delete_pending"`
	ReaddPending    int      `json:"readd_pending"`
	Applied         int      `json:"applied"`
	Errors          int      `json:"errors"`
	Intersection    []string `json:"intersection"`
	Mode            string   `json:"mode"`
}

func (e *Engine) Scan(ctx context.Context) (ScanSummary, error) {
	settings, err := e.EnsureSettings(ctx, "IT")
	if err != nil {
		return ScanSummary{}, err
	}
	users, err := e.ListUserPrefs(ctx)
	if err != nil {
		return ScanSummary{}, err
	}
	inter := ComputeIntersection(users)
	summary := ScanSummary{Intersection: inter, Mode: settings.Mode}

	var all []arr.MediaItem
	if e.arr.RadarrConfigured() {
		movies, err := e.arr.ListMovies(ctx)
		if err != nil {
			return summary, fmt.Errorf("radarr list: %w", err)
		}
		all = append(all, movies...)
	}
	if e.arr.SonarrConfigured() {
		series, err := e.arr.ListSeries(ctx)
		if err != nil {
			return summary, fmt.Errorf("sonarr list: %w", err)
		}
		all = append(all, series...)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	for _, it := range all {
		summary.Scanned++
		var managedInt, excludedInt int
		_ = e.store.DB.QueryRowContext(ctx, `
			SELECT managed_by_sync, COALESCE(excluded, 0) FROM streaming_sync_items WHERE media_type = ? AND arr_id = ? AND season_number = ?
		`, it.MediaType, it.ArrID, it.SeasonNumber).Scan(&managedInt, &excludedInt)
		// Preserve series-level exclusion (season_number=0) for all seasons of that show.
		if excludedInt == 0 && it.MediaType == "series" && it.SeasonNumber > 0 {
			_ = e.store.DB.QueryRowContext(ctx, `
				SELECT COALESCE(excluded, 0) FROM streaming_sync_items WHERE media_type = 'series' AND arr_id = ? AND season_number = 0
			`, it.ArrID).Scan(&excludedInt)
		}
		managed := managedInt == 1
		excluded := excludedInt == 1

		var matched []string
		if len(inter) > 0 && e.tmdb.Configured() {
			var avail []string
			var err error
			if it.MediaType == "series" && it.SeasonNumber > 0 {
				avail, err = e.tmdb.FetchSeasonFlatrateProviders(ctx, it.TMDBID, it.SeasonNumber, settings.Region)
			} else {
				avail, err = e.tmdb.FetchFlatrateProviders(ctx, it.MediaType, it.TMDBID, settings.Region)
			}
			if err != nil {
				summary.Errors++
				e.logEvent(ctx, "scan", it.MediaType, it.ArrID, it.TMDBID, it.Title, nil, settings.Mode, "error", err.Error())
				continue
			}
			matched = intersectLists(avail, inter)
		} else {
			matched = []string{}
		}

		pending := "none"
		if !excluded {
			if it.HasFile && len(matched) > 0 {
				pending = "delete_unmonitor"
				summary.DeletePending++
			} else if managed && !it.HasFile && len(matched) == 0 {
				pending = "readd"
				summary.ReaddPending++
			}
		}

		displayTitle := it.Title
		if it.MediaType == "series" && it.SeasonNumber > 0 {
			displayTitle = fmt.Sprintf("%s · S%02d", it.Title, it.SeasonNumber)
		}

		matchedJSON, _ := json.Marshal(matched)
		hasFileInt, monInt := 0, 0
		if it.HasFile {
			hasFileInt = 1
		}
		if it.Monitored {
			monInt = 1
		}
		_, _ = e.store.DB.ExecContext(ctx, `
			INSERT INTO streaming_sync_items (media_type, arr_id, season_number, tmdb_id, title, year, has_file, monitored, managed_by_sync, excluded, matched_providers_json, pending_action, last_checked_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(media_type, arr_id, season_number) DO UPDATE SET
				tmdb_id = excluded.tmdb_id,
				title = excluded.title,
				year = excluded.year,
				has_file = excluded.has_file,
				monitored = excluded.monitored,
				matched_providers_json = excluded.matched_providers_json,
				pending_action = excluded.pending_action,
				last_checked_at = excluded.last_checked_at
		`, it.MediaType, it.ArrID, it.SeasonNumber, it.TMDBID, displayTitle, it.Year, hasFileInt, monInt, managedInt, excludedInt, string(matchedJSON), pending, now)

		if settings.Mode == "auto" && pending != "none" {
			if err := e.ApplyItem(ctx, it.MediaType, it.ArrID, it.SeasonNumber); err != nil {
				summary.Errors++
			} else {
				summary.Applied++
			}
		}
	}

	_, _ = e.store.DB.ExecContext(ctx, `UPDATE streaming_sync_settings SET last_run_at = ?, updated_at = ? WHERE id = 1`, now, now)
	status := "ok"
	if settings.Mode == "dry_run" {
		status = "dry_run"
	}
	e.logEvent(ctx, "scan", "", 0, 0, "", inter, settings.Mode, status,
		fmt.Sprintf("Scansionati %d titoli · %d delete-unmonitor · %d re-add · %d applicati",
			summary.Scanned, summary.DeletePending, summary.ReaddPending, summary.Applied))
	return summary, nil
}

// ReleaseFromSync removes an item from mwatch's managed tracking (managed_by_sync=0)
// without changing its state in Radarr/Sonarr. Optionally marks it excluded so future scans skip it.
func (e *Engine) ReleaseFromSync(ctx context.Context, mediaType string, arrID int64, seasonNumber int, alsoExclude bool) error {
	settings, err := e.EnsureSettings(ctx, "IT")
	if err != nil {
		return err
	}
	var title string
	var tmdbID int64
	err = e.store.DB.QueryRowContext(ctx, `
		SELECT title, tmdb_id FROM streaming_sync_items WHERE media_type = ? AND arr_id = ? AND season_number = ?
	`, mediaType, arrID, seasonNumber).Scan(&title, &tmdbID)
	if err != nil {
		return err
	}
	exc := 0
	msg := "Rimosso dal monitoraggio mwatch (stato *arr invariato)"
	if alsoExclude {
		exc = 1
		msg = "Rimosso da mwatch ed escluso dalle prossime scansioni"
	}
	_, err = e.store.DB.ExecContext(ctx, `
		UPDATE streaming_sync_items
		SET managed_by_sync = 0, excluded = CASE WHEN ? = 1 THEN 1 ELSE excluded END, pending_action = 'none'
		WHERE media_type = ? AND arr_id = ? AND season_number = ?
	`, exc, mediaType, arrID, seasonNumber)
	if err != nil {
		return err
	}
	e.logEvent(ctx, "release", mediaType, arrID, tmdbID, title, nil, settings.Mode, "ok", msg)
	return nil
}

// ApplyItemAsync runs delete_unmonitor for TV seasons in a background goroutine so large
// seasons on NFS never trigger HTTP 502 timeouts. It unmonitors the season immediately first.
func (e *Engine) ApplyItemAsync(ctx context.Context, mediaType string, arrID int64, seasonNumber int) (bool, error) {
	if mediaType != "series" {
		return false, e.ApplyItem(ctx, mediaType, arrID, seasonNumber)
	}
	settings, err := e.EnsureSettings(ctx, "IT")
	if err != nil {
		return false, err
	}
	var title string
	var tmdbID int64
	var excludedInt int
	var matchedRaw string
	err = e.store.DB.QueryRowContext(ctx, `
		SELECT title, tmdb_id, COALESCE(excluded, 0), matched_providers_json
		FROM streaming_sync_items WHERE media_type = ? AND arr_id = ? AND season_number = ? AND pending_action = 'delete_unmonitor'
	`, mediaType, arrID, seasonNumber).Scan(&title, &tmdbID, &excludedInt, &matchedRaw)
	if err != nil {
		// Fall back to synchronous handler (e.g. readd or no pending action).
		return false, e.ApplyItem(ctx, mediaType, arrID, seasonNumber)
	}
	if excludedInt == 1 {
		return false, nil
	}
	var matched []string
	_ = json.Unmarshal([]byte(matchedRaw), &matched)

	// Immediately unmonitor in Sonarr so nothing re-downloads while bulk deletion runs.
	if err := e.arr.UnmonitorSeries(ctx, arrID, seasonNumber); err != nil {
		e.logEvent(ctx, "delete_unmonitor", mediaType, arrID, tmdbID, title, matched, settings.Mode, "error", err.Error())
		return false, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = e.store.DB.ExecContext(ctx, `
		UPDATE streaming_sync_items SET monitored=0, managed_by_sync=1, pending_action='none', last_checked_at=?
		WHERE media_type=? AND arr_id=? AND season_number=?
	`, now, mediaType, arrID, seasonNumber)
	e.logEvent(ctx, "delete_unmonitor", mediaType, arrID, tmdbID, title, matched, settings.Mode, "ok", "Rimozione episodi avviata in background")

	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err := e.arr.DeleteSeriesFilesAndUnmonitor(bgCtx, arrID, seasonNumber); err != nil {
			e.logEvent(bgCtx, "delete_unmonitor", mediaType, arrID, tmdbID, title, matched, settings.Mode, "error", "Background delete error: "+err.Error())
			return
		}
		done := time.Now().UTC().Format(time.RFC3339)
		_, _ = e.store.DB.ExecContext(bgCtx, `
			UPDATE streaming_sync_items SET has_file=0, monitored=0, managed_by_sync=1, pending_action='none', last_checked_at=?
			WHERE media_type=? AND arr_id=? AND season_number=?
		`, done, mediaType, arrID, seasonNumber)
		e.logEvent(bgCtx, "delete_unmonitor", mediaType, arrID, tmdbID, title, matched, settings.Mode, "ok", "File episodi rimossi, mantenuto unmonitored")
	}()
	return true, nil
}

func (e *Engine) ApplyItem(ctx context.Context, mediaType string, arrID int64, seasonNumber int) error {
	settings, err := e.EnsureSettings(ctx, "IT")
	if err != nil {
		return err
	}
	var item SyncItem
	var hasFileInt, monInt, managedInt, excludedInt int
	var matchedRaw string
	err = e.store.DB.QueryRowContext(ctx, `
		SELECT media_type, arr_id, season_number, tmdb_id, title, COALESCE(year, 0), has_file, monitored, managed_by_sync, COALESCE(excluded, 0), matched_providers_json, pending_action, last_checked_at
		FROM streaming_sync_items WHERE media_type = ? AND arr_id = ? AND season_number = ?
	`, mediaType, arrID, seasonNumber).Scan(&item.MediaType, &item.ArrID, &item.SeasonNumber, &item.TMDBID, &item.Title, &item.Year, &hasFileInt, &monInt, &managedInt, &excludedInt, &matchedRaw, &item.PendingAction, &item.LastCheckedAt)
	if err != nil {
		return err
	}
	if excludedInt == 1 {
		return nil
	}
	_ = json.Unmarshal([]byte(matchedRaw), &item.MatchedProviders)
	if item.PendingAction == "none" {
		return nil
	}

	now := time.Now().UTC().Format(time.RFC3339)
	switch item.PendingAction {
	case "delete_unmonitor":
		var opErr error
		if mediaType == "movie" {
			opErr = e.arr.DeleteMovieFilesAndUnmonitor(ctx, arrID)
		} else {
			opErr = e.arr.DeleteSeriesFilesAndUnmonitor(ctx, arrID, seasonNumber)
		}
		if opErr != nil {
			e.logEvent(ctx, "delete_unmonitor", mediaType, arrID, item.TMDBID, item.Title, item.MatchedProviders, settings.Mode, "error", opErr.Error())
			return opErr
		}
		_, _ = e.store.DB.ExecContext(ctx, `
			UPDATE streaming_sync_items SET has_file=0, monitored=0, managed_by_sync=1, pending_action='none', last_checked_at=?
			WHERE media_type=? AND arr_id=? AND season_number=?
		`, now, mediaType, arrID, seasonNumber)
		e.logEvent(ctx, "delete_unmonitor", mediaType, arrID, item.TMDBID, item.Title, item.MatchedProviders, settings.Mode, "ok", "File rimossi, mantenuto unmonitored")
	case "readd":
		var opErr error
		if mediaType == "movie" {
			opErr = e.arr.ReaddMovie(ctx, arrID)
		} else {
			opErr = e.arr.ReaddSeries(ctx, arrID, seasonNumber)
		}
		if opErr != nil {
			e.logEvent(ctx, "readd", mediaType, arrID, item.TMDBID, item.Title, item.MatchedProviders, settings.Mode, "error", opErr.Error())
			return opErr
		}
		_, _ = e.store.DB.ExecContext(ctx, `
			UPDATE streaming_sync_items SET monitored=1, managed_by_sync=0, pending_action='none', last_checked_at=?
			WHERE media_type=? AND arr_id=? AND season_number=?
		`, now, mediaType, arrID, seasonNumber)
		e.logEvent(ctx, "readd", mediaType, arrID, item.TMDBID, item.Title, item.MatchedProviders, settings.Mode, "ok", "Rimesso monitored e ricerca avviata")
	}
	return nil
}

func (e *Engine) ApplyAll(ctx context.Context) (int, int, error) {
	items, err := e.ListItems(ctx, "pending_action != 'none' AND COALESCE(excluded, 0) = 0")
	if err != nil {
		return 0, 0, err
	}
	applied, failed := 0, 0
	for _, it := range items {
		if err := e.ApplyItem(ctx, it.MediaType, it.ArrID, it.SeasonNumber); err != nil {
			failed++
		} else {
			applied++
		}
	}
	return applied, failed, nil
}

func (e *Engine) SetExcluded(ctx context.Context, mediaType string, arrID int64, seasonNumber int, excluded bool) error {
	settings, err := e.EnsureSettings(ctx, "IT")
	if err != nil {
		return err
	}
	var title string
	var tmdbID int64
	err = e.store.DB.QueryRowContext(ctx, `
		SELECT title, tmdb_id FROM streaming_sync_items WHERE media_type = ? AND arr_id = ? AND season_number = ?
	`, mediaType, arrID, seasonNumber).Scan(&title, &tmdbID)
	if err != nil {
		return err
	}
	excInt := 0
	action := "unexclude"
	msg := "Esclusione rimossa"
	if excluded {
		excInt = 1
		action = "exclude"
		msg = "Titolo escluso dallo Streaming Sync"
		_, err = e.store.DB.ExecContext(ctx, `
			UPDATE streaming_sync_items SET excluded = 1, pending_action = 'none' WHERE media_type = ? AND arr_id = ? AND season_number = ?
		`, mediaType, arrID, seasonNumber)
	} else {
		_, err = e.store.DB.ExecContext(ctx, `
			UPDATE streaming_sync_items SET excluded = ? WHERE media_type = ? AND arr_id = ? AND season_number = ?
		`, excInt, mediaType, arrID, seasonNumber)
	}
	if err != nil {
		return err
	}
	e.logEvent(ctx, action, mediaType, arrID, tmdbID, title, nil, settings.Mode, "ok", msg)
	return nil
}

func (e *Engine) ListItems(ctx context.Context, where string) ([]SyncItem, error) {
	q := `
		SELECT media_type, arr_id, season_number, tmdb_id, title, COALESCE(year, 0), has_file, monitored, managed_by_sync, COALESCE(excluded, 0), matched_providers_json, pending_action, last_checked_at
		FROM streaming_sync_items`
	if where != "" {
		q += " WHERE " + where
	}
	q += " ORDER BY title ASC"
	rows, err := e.store.DB.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyncItem{}
	for rows.Next() {
		var it SyncItem
		var hf, mon, mbs, exc int
		var raw string
		if err := rows.Scan(&it.MediaType, &it.ArrID, &it.SeasonNumber, &it.TMDBID, &it.Title, &it.Year, &hf, &mon, &mbs, &exc, &raw, &it.PendingAction, &it.LastCheckedAt); err != nil {
			return nil, err
		}
		it.HasFile = hf == 1
		it.Monitored = mon == 1
		it.ManagedBySync = mbs == 1
		it.Excluded = exc == 1
		_ = json.Unmarshal([]byte(raw), &it.MatchedProviders)
		if it.MatchedProviders == nil {
			it.MatchedProviders = []string{}
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (e *Engine) ListEvents(ctx context.Context, limit int) ([]SyncEvent, error) {
	if limit <= 0 {
		limit = 30
	}
	rows, err := e.store.DB.QueryContext(ctx, `
		SELECT id, action, COALESCE(media_type, ''), COALESCE(arr_id, 0), COALESCE(tmdb_id, 0), COALESCE(title, ''), COALESCE(providers_json, '[]'), mode, status, COALESCE(message, ''), created_at
		FROM streaming_sync_events
		ORDER BY id DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyncEvent{}
	for rows.Next() {
		var ev SyncEvent
		var raw string
		if err := rows.Scan(&ev.ID, &ev.Action, &ev.MediaType, &ev.ArrID, &ev.TMDBID, &ev.Title, &raw, &ev.Mode, &ev.Status, &ev.Message, &ev.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(raw), &ev.Providers)
		if ev.Providers == nil {
			ev.Providers = []string{}
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (e *Engine) logEvent(ctx context.Context, action, mediaType string, arrID, tmdbID int64, title string, providers []string, mode, status, msg string) {
	raw, _ := json.Marshal(providers)
	_, _ = e.store.DB.ExecContext(ctx, `
		INSERT INTO streaming_sync_events (action, media_type, arr_id, tmdb_id, title, providers_json, mode, status, message, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, action, mediaType, arrID, tmdbID, title, string(raw), mode, status, msg, time.Now().UTC().Format(time.RFC3339))
}

type PreDownloadResult struct {
	Blocked          bool     `json:"blocked"`
	Mode             string   `json:"mode"`
	MatchedProviders []string `json:"matched_providers"`
	Reason           string   `json:"reason"`
}

// CheckPreDownload evaluates whether a requested/added title is already on the users' common streaming platforms.
// It honors per-title exclusions and the current operating mode (dry_run logs only without blocking).
func (e *Engine) CheckPreDownload(ctx context.Context, mediaType string, arrID int64, seasonNumber int, tmdbID int64, title string) (PreDownloadResult, error) {
	settings, err := e.EnsureSettings(ctx, "IT")
	if err != nil {
		return PreDownloadResult{}, err
	}
	res := PreDownloadResult{Mode: settings.Mode, MatchedProviders: []string{}}
	if tmdbID <= 0 || !e.tmdb.Configured() {
		return res, nil
	}
	users, err := e.ListUserPrefs(ctx)
	if err != nil {
		return res, err
	}
	inter := ComputeIntersection(users)
	if len(inter) == 0 {
		return res, nil
	}

	// Check exclusion (either exact season or whole-series season_number=0)
	var exc int
	if arrID > 0 {
		_ = e.store.DB.QueryRowContext(ctx, `
			SELECT COALESCE(excluded, 0) FROM streaming_sync_items WHERE media_type = ? AND arr_id = ? AND season_number IN (?, 0) ORDER BY season_number DESC LIMIT 1
		`, mediaType, arrID, seasonNumber).Scan(&exc)
	} else {
		_ = e.store.DB.QueryRowContext(ctx, `
			SELECT COALESCE(excluded, 0) FROM streaming_sync_items WHERE media_type = ? AND tmdb_id = ? AND season_number IN (?, 0) LIMIT 1
		`, mediaType, tmdbID, seasonNumber).Scan(&exc)
	}
	if exc == 1 {
		res.Reason = "excluded"
		return res, nil
	}

	var avail []string
	if mediaType == "series" && seasonNumber > 0 {
		avail, err = e.tmdb.FetchSeasonFlatrateProviders(ctx, tmdbID, seasonNumber, settings.Region)
	} else {
		avail, err = e.tmdb.FetchFlatrateProviders(ctx, mediaType, tmdbID, settings.Region)
	}
	if err != nil {
		return res, err
	}
	matched := intersectLists(avail, inter)
	if len(matched) == 0 {
		return res, nil
	}
	res.MatchedProviders = matched
	if settings.Mode == "dry_run" {
		res.Reason = "dry_run"
		e.logEvent(ctx, "precheck_skip", mediaType, arrID, tmdbID, title, matched, settings.Mode, "dry_run",
			fmt.Sprintf("Disponibile in intersezione (%v) — dry_run, non bloccato", matched))
		return res, nil
	}
	res.Blocked = true
	res.Reason = "available_in_intersection"
	return res, nil
}

func (e *Engine) RecordArrBlocked(ctx context.Context, mediaType string, arrID int64, seasonNumber int, tmdbID int64, title string, providers []string) error {
	settings, err := e.EnsureSettings(ctx, "IT")
	if err != nil {
		return err
	}
	if mediaType == "movie" {
		if err := e.arr.UnmonitorMovie(ctx, arrID); err != nil {
			e.logEvent(ctx, "webhook_block", mediaType, arrID, tmdbID, title, providers, settings.Mode, "error", err.Error())
			return err
		}
	} else {
		if err := e.arr.UnmonitorSeries(ctx, arrID, seasonNumber); err != nil {
			e.logEvent(ctx, "webhook_block", mediaType, arrID, tmdbID, title, providers, settings.Mode, "error", err.Error())
			return err
		}
	}
	raw, _ := json.Marshal(providers)
	now := time.Now().UTC().Format(time.RFC3339)
	displayTitle := title
	if mediaType == "series" && seasonNumber > 0 {
		displayTitle = fmt.Sprintf("%s · S%02d", title, seasonNumber)
	}
	_, _ = e.store.DB.ExecContext(ctx, `
		INSERT INTO streaming_sync_items (media_type, arr_id, season_number, tmdb_id, title, year, has_file, monitored, managed_by_sync, excluded, matched_providers_json, pending_action, last_checked_at)
		VALUES (?, ?, ?, ?, ?, 0, 0, 0, 1, 0, ?, 'none', ?)
		ON CONFLICT(media_type, arr_id, season_number) DO UPDATE SET
			monitored = 0,
			managed_by_sync = 1,
			matched_providers_json = excluded.matched_providers_json,
			pending_action = 'none',
			last_checked_at = excluded.last_checked_at
	`, mediaType, arrID, seasonNumber, tmdbID, displayTitle, string(raw), now)
	e.logEvent(ctx, "webhook_block", mediaType, arrID, tmdbID, displayTitle, providers, settings.Mode, "ok",
		fmt.Sprintf("Bloccato pre-download: disponibile su %v", providers))
	return nil
}

func (e *Engine) LogSeerrDecision(ctx context.Context, mediaType string, tmdbID int64, title string, providers []string, blocked bool, msg string) {
	settings, _ := e.EnsureSettings(ctx, "IT")
	action := "seerr_approve"
	status := "ok"
	if blocked {
		action = "seerr_decline"
	}
	e.logEvent(ctx, action, mediaType, 0, tmdbID, title, providers, settings.Mode, status, msg)
}
