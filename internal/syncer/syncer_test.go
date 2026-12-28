package syncer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"mwatch/internal/db"
	"mwatch/internal/jellyfin"
	"mwatch/internal/seerr"
)

func TestSyncCatalogAutoImportAndAutoRemove(t *testing.T) {
	jfMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Items":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{
						"Id":             "jf-movie-1",
						"Name":           "Blade Runner 2049",
						"ProductionYear": 2017,
						"RunTimeTicks":   int64(164) * 600_000_000,
						"Genres":         []string{"Sci-Fi"},
						"ProviderIds":    map[string]string{"Tmdb": "335984"},
					},
				},
			})
		case "/Users/jf-simo/Items":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{"ProviderIds": map[string]string{"Tmdb": "100"}},
					{"ProviderIds": map[string]string{"Tmdb": "200"}},
				},
			})
		case "/Users/jf-fabio/Items":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{"ProviderIds": map[string]string{"Tmdb": "100"}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer jfMock.Close()

	seerrMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/user":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{
					{"id": 1, "jellyfinUserId": "jf-simo", "jellyfinUsername": "Simo"},
					{"id": 2, "jellyfinUserId": "jf-fabio", "jellyfinUsername": "fabio"},
				},
			})
		case "/api/v1/user/1/watchlist":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"totalPages": 1,
				"results": []map[string]any{
					{"tmdbId": 100, "mediaType": "movie", "title": "Shared Watched"},
					{"tmdbId": 200, "mediaType": "movie", "title": "Only Simo Watched"},
					{"tmdbId": 300, "mediaType": "movie", "title": "Only Simo Wants"},
				},
			})
		case "/api/v1/user/2/watchlist":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"totalPages": 1,
				"results": []map[string]any{
					{"tmdbId": 100, "mediaType": "movie", "title": "Shared Watched"},
					{"tmdbId": 200, "mediaType": "movie", "title": "Only Simo Watched"},
					{"tmdbId": 400, "mediaType": "movie", "title": "Only Fabio Wants"},
				},
			})
		case "/api/v1/movie/100":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 100, "title": "Shared Watched", "releaseDate": "2024-01-01", "runtime": 120})
		case "/api/v1/movie/200":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 200, "title": "Only Simo Watched", "releaseDate": "2023-01-01", "runtime": 110})
		default:
			http.NotFound(w, r)
		}
	}))
	defer seerrMock.Close()

	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	// Seed 2 users and 1 group.
	_, _ = store.DB.Exec(`INSERT INTO users (id, jellyfin_user_id, username, display_name, created_at, last_login_at) VALUES (1, 'jf-simo', 'simo', 'Simo', 't', 't'), (2, 'jf-fabio', 'fabio', 'fabio', 't', 't')`)
	_, _ = store.DB.Exec(`INSERT INTO groups (id, name, invite_code, created_by, created_at) VALUES (1, 'Simo+Fabio', 'INV1', 1, 't')`)
	_, _ = store.DB.Exec(`INSERT INTO group_members (group_id, user_id, joined_at) VALUES (1, 1, 't'), (1, 2, 't')`)

	eng := NewEngine(store, jellyfin.NewClient(jfMock.URL, "jf-key"), seerr.NewClient(seerrMock.URL, "sr-key"))
	ctx := context.Background()

	catCount, err := eng.SyncCatalog(ctx)
	if err != nil || catCount != 1 {
		t.Fatalf("SyncCatalog expected 1 movie, got %d err=%v", catCount, err)
	}

	res, err := eng.SyncGroup(ctx, 1)
	if err != nil {
		t.Fatalf("SyncGroup error: %v", err)
	}
	if res.AutoImported != 2 {
		t.Fatalf("expected 2 auto-imported (100, 200), got %d", res.AutoImported)
	}
	if res.AutoRemoved != 1 {
		t.Fatalf("expected 1 auto-removed (100 watched by both), got %d", res.AutoRemoved)
	}

	var status100, status200 string
	_ = store.DB.QueryRow(`SELECT status FROM shared_watchlist WHERE group_id=1 AND tmdb_id=100`).Scan(&status100)
	_ = store.DB.QueryRow(`SELECT status FROM shared_watchlist WHERE group_id=1 AND tmdb_id=200`).Scan(&status200)
	if status100 != "watched" || status200 != "active" {
		t.Fatalf("unexpected statuses: 100=%s (want watched), 200=%s (want active)", status100, status200)
	}
}
