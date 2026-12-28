package httpapi

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

func (s *Server) handlePoster(w http.ResponseWriter, r *http.Request) {
	tmdbID, ok := parseIDParam(w, r, "tmdb_id")
	if !ok {
		return
	}

	var posterPath, jfItemID string
	err := s.store.DB.QueryRowContext(r.Context(), `
		SELECT COALESCE(poster_path, ''), COALESCE(jellyfin_item_id, '')
		FROM media_cache WHERE tmdb_id = ? AND media_type = 'movie'
	`, tmdbID).Scan(&posterPath, &jfItemID)
	if err != nil && err != sql.ErrNoRows {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	// 1. Prefer Jellyfin Primary image for catalog movies.
	if jfItemID != "" && s.jellyfin != nil {
		resp, err := s.jellyfin.FetchPoster(r.Context(), jfItemID)
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				if ct := resp.Header.Get("Content-Type"); ct != "" {
					w.Header().Set("Content-Type", ct)
				} else {
					w.Header().Set("Content-Type", "image/jpeg")
				}
				w.Header().Set("Cache-Control", "public, max-age=86400")
				_, _ = io.Copy(w, resp.Body)
				return
			}
		}
	}

	// 2. Fall back to cached TMDB poster_path.
	if posterPath != "" {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		http.Redirect(w, r, "https://image.tmdb.org/t/p/w500"+posterPath, http.StatusFound)
		return
	}

	// 3. Lazy-fetch from Seerr and cache in media_cache.
	if s.seerr != nil {
		if details, err := s.seerr.GetMovie(r.Context(), int(tmdbID)); err == nil && details.PosterPath != "" {
			genresJSON, _ := json.Marshal(details.Genres)
			now := time.Now().UTC().Format(time.RFC3339)
			_, _ = s.store.DB.ExecContext(r.Context(), `
				INSERT INTO media_cache (tmdb_id, media_type, title, original_title, year, overview, poster_path, runtime_minutes, genres_json, in_catalog, updated_at)
				VALUES (?, 'movie', ?, ?, ?, ?, ?, ?, ?, 0, ?)
				ON CONFLICT(tmdb_id, media_type) DO UPDATE SET
					poster_path = excluded.poster_path,
					overview = CASE WHEN COALESCE(media_cache.overview, '') = '' THEN excluded.overview ELSE media_cache.overview END,
					updated_at = excluded.updated_at
			`, details.TmdbID, details.Title, details.OriginalTitle, details.Year, details.Overview, details.PosterPath, details.RuntimeMinutes, string(genresJSON), now)
			w.Header().Set("Cache-Control", "public, max-age=86400")
			http.Redirect(w, r, "https://image.tmdb.org/t/p/w500"+details.PosterPath, http.StatusFound)
			return
		}
	}

	w.WriteHeader(http.StatusNotFound)
}

func (s *Server) handleTrailer(w http.ResponseWriter, r *http.Request) {
	tmdbID, ok := parseIDParam(w, r, "tmdb_id")
	if !ok {
		return
	}
	if s.seerr == nil {
		writeJSON(w, http.StatusOK, map[string]string{"key": ""})
		return
	}
	info, err := s.seerr.GetMovieTrailer(r.Context(), int(tmdbID))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"key": ""})
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	writeJSON(w, http.StatusOK, info)
}
