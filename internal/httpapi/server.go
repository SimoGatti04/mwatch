package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"mwatch/internal/auth"
	"mwatch/internal/db"
	"mwatch/internal/jellyfin"
	"mwatch/internal/seerr"
	"mwatch/internal/sse"
	"mwatch/internal/streamingsync"
	"mwatch/internal/syncer"
	"mwatch/web"
)

type ctxKey string

const claimsKey ctxKey = "claims"

type Server struct {
	store             *db.Store
	sessions          *auth.Manager
	jellyfin          *jellyfin.Client
	seerr             *seerr.Client
	syncer            *syncer.Engine
	streaming         *streamingsync.Engine
	hub               *sse.Hub
	jellyfinPublicURL string
}

type userDTO struct {
	ID             int64  `json:"id"`
	JellyfinUserID string `json:"jellyfin_user_id"`
	SeerrUserID    *int64 `json:"seerr_user_id"`
	Username       string `json:"username"`
	DisplayName    string `json:"display_name"`
}

func NewServer(
	store *db.Store,
	sessions *auth.Manager,
	jf *jellyfin.Client,
	sr *seerr.Client,
	syncEng *syncer.Engine,
	streamingEng *streamingsync.Engine,
	jellyfinPublicURL string,
) *Server {
	return &Server{
		store:             store,
		sessions:          sessions,
		jellyfin:          jf,
		seerr:             sr,
		syncer:            syncEng,
		streaming:         streamingEng,
		hub:               sse.NewHub(),
		jellyfinPublicURL: strings.TrimRight(jellyfinPublicURL, "/"),
	}
}

func computeIntersectionForResponse(users []streamingsync.UserPref) []string {
	return streamingsync.ComputeIntersection(users)
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(120 * time.Second))

	r.Get("/healthz", s.handleHealth)

	r.Route("/api", func(r chi.Router) {
		r.Post("/auth/login", s.handleLogin)
		r.Post("/auth/logout", s.handleLogout)

		// Internal cluster webhooks (Seerr / Radarr / Sonarr pre-download gatekeeper)
		r.Post("/webhooks/seerr", s.handleSeerrWebhook)
		r.Post("/webhooks/arr", s.handleArrWebhook)

		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth)
			r.Get("/auth/me", s.handleMe)

			// Groups & Watchlist
			r.Get("/groups", s.handleListGroups)
			r.Post("/groups", s.handleCreateGroup)
			r.Post("/groups/join", s.handleJoinGroup)
			r.Get("/groups/{id}", s.handleGetGroup)
			r.Get("/groups/{id}/watchlist", s.handleGetWatchlist)
			r.Get("/groups/{id}/personal-watchlists", s.handlePersonalWatchlists)
			r.Post("/groups/{id}/watchlist/import", s.handleImportWatchlistItem)
			r.Delete("/groups/{id}/watchlist/{tmdb_id}", s.handleRemoveWatchlistItem)
			r.Post("/groups/{id}/sync", s.handleSyncGroup)

			// Swipe sessions & matches
			r.Post("/groups/{id}/sessions", s.handleCreateSession)
			r.Post("/sessions/{id}/join", s.handleJoinSession)
			r.Post("/sessions/{id}/close", s.handleCloseSession)
			r.Get("/sessions/{id}", s.handleGetSession)
			r.Get("/sessions/{id}/deck", s.handleGetDeck)
			r.Post("/sessions/{id}/swipe", s.handleSwipe)
			r.Get("/sessions/{id}/matches", s.handleGetMatches)
			r.Get("/sessions/{id}/events", s.handleSessionEvents)
			r.Post("/matches/{id}/request-download", s.handleRequestMatchDownload)
			r.Get("/posters/{tmdb_id}", s.handlePoster)
			r.Get("/trailers/{tmdb_id}", s.handleTrailer)

			// Streaming Sync (Excludarr-style)
			r.Get("/streaming/providers", s.handleStreamingProviders)
			r.Get("/streaming/preferences", s.handleGetStreamingPrefs)
			r.Put("/streaming/preferences", s.handleSetStreamingPrefs)
			r.Get("/streaming/status", s.handleStreamingStatus)
			r.Put("/streaming/settings", s.handleUpdateStreamingSettings)
			r.Post("/streaming/scan", s.handleStreamingScan)
			r.Post("/streaming/apply", s.handleStreamingApply)
			r.Post("/streaming/apply-all", s.handleStreamingApplyAll)
			r.Post("/streaming/exclude", s.handleStreamingExclude)
			r.Post("/streaming/release", s.handleStreamingRelease)
		})
	})

	indexHTML, _ := fs.ReadFile(web.Assets, "index.html")
	fileServer := http.FileServer(http.FS(web.Assets))
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/api/") {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		clean := strings.TrimPrefix(path.Clean(req.URL.Path), "/")
		if clean == "" || clean == "." || clean == "index.html" {
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(indexHTML)
			return
		}
		if _, err := fs.Stat(web.Assets, clean); err != nil {
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(indexHTML)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		fileServer.ServeHTTP(w, req)
	})

	return r
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DB.PingContext(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "error", "error": "db unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Username == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "username is required"})
		return
	}

	jfUser, err := s.jellyfin.AuthenticateByName(r.Context(), body.Username, body.Password)
	if err != nil {
		if errors.Is(err, jellyfin.ErrUnauthorized) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "jellyfin auth failed"})
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.store.DB.ExecContext(r.Context(), `
		INSERT INTO users (jellyfin_user_id, username, display_name, created_at, last_login_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(jellyfin_user_id) DO UPDATE SET
			username = excluded.username,
			display_name = excluded.display_name,
			last_login_at = excluded.last_login_at
	`, jfUser.ID, strings.ToLower(jfUser.Name), jfUser.Name, now, now)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save user"})
		return
	}

	user, err := s.getUserByJellyfinID(r.Context(), jfUser.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load user"})
		return
	}

	if err := s.sessions.SetCookie(w, user.ID, user.Username); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create session"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.sessions.ClearCookie(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	userID := currentUserID(r)
	var u userDTO
	var seerrID sql.NullInt64
	err := s.store.DB.QueryRowContext(r.Context(), `
		SELECT id, jellyfin_user_id, seerr_user_id, username, display_name
		FROM users WHERE id = ?
	`, userID).Scan(&u.ID, &u.JellyfinUserID, &seerrID, &u.Username, &u.DisplayName)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			s.sessions.ClearCookie(w)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load user"})
		return
	}
	if seerrID.Valid {
		v := seerrID.Int64
		u.SeerrUserID = &v
	}

	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, err := s.sessions.ParseRequest(r)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		ctx := context.WithValue(r.Context(), claimsKey, claims)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func currentUserID(r *http.Request) int64 {
	claims, ok := r.Context().Value(claimsKey).(auth.Claims)
	if !ok {
		return 0
	}
	return claims.UserID
}

func (s *Server) jellyfinItemURL(itemID string) string {
	if s.jellyfinPublicURL == "" || itemID == "" {
		return ""
	}
	return s.jellyfinPublicURL + "/web/index.html#!/details?id=" + itemID
}

func (s *Server) getUserByJellyfinID(ctx context.Context, jfID string) (userDTO, error) {
	var u userDTO
	var seerrID sql.NullInt64
	err := s.store.DB.QueryRowContext(ctx, `
		SELECT id, jellyfin_user_id, seerr_user_id, username, display_name
		FROM users WHERE jellyfin_user_id = ?
	`, jfID).Scan(&u.ID, &u.JellyfinUserID, &seerrID, &u.Username, &u.DisplayName)
	if seerrID.Valid {
		v := seerrID.Int64
		u.SeerrUserID = &v
	}
	return u, err
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
