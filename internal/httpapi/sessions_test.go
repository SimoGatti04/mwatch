package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"mwatch/internal/auth"
	"mwatch/internal/db"
	"mwatch/internal/seerr"
)

func doAuthJSON(t *testing.T, ts *httptest.Server, mgr *auth.Manager, uid int64, uname, method, path string, body any) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, ts.URL+path, &buf)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	_ = mgr.SetCookie(rr, uid, uname)
	for _, c := range rr.Result().Cookies() {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, path, err)
	}
	return resp
}

func TestGroupsSwipeMatchAndDownloadConfirm(t *testing.T) {
	requestedTmdb := 0
	seerrMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/request" {
			var p struct {
				MediaID int `json:"mediaId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			requestedTmdb = p.MediaID
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
			return
		}
		http.NotFound(w, r)
	}))
	defer seerrMock.Close()

	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	_, _ = store.DB.Exec(`INSERT INTO users (id, jellyfin_user_id, username, display_name, created_at, last_login_at) VALUES (1, 'jf-1', 'simo', 'Simo', 't', 't'), (2, 'jf-2', 'fabio', 'fabio', 't', 't')`)
	_, _ = store.DB.Exec(`INSERT INTO media_cache (tmdb_id, media_type, title, year, jellyfin_item_id, in_catalog, updated_at) VALUES (999, 'movie', 'In Catalog Movie', 2024, 'jf-item-999', 1, 't')`)

	mgr := auth.NewManager("test-secret", false)
	srv := NewServer(store, mgr, nil, seerr.NewClient(seerrMock.URL, "sr-key"), nil, "https://stream.simogatti.it")
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	// Create group
	resp := doAuthJSON(t, ts, mgr, 1, "simo", http.MethodPost, "/api/groups", map[string]string{"name": "Simo+Fabio"})
	var created struct {
		Group groupDTO `json:"group"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || created.Group.InviteCode == "" {
		t.Fatalf("create group failed: status=%d", resp.StatusCode)
	}

	// Join group as fabio
	resp = doAuthJSON(t, ts, mgr, 2, "fabio", http.MethodPost, "/api/groups/join", map[string]string{"invite_code": created.Group.InviteCode})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join group failed: %d", resp.StatusCode)
	}

	// Start programmed session
	resp = doAuthJSON(t, ts, mgr, 1, "simo", http.MethodPost, "/api/groups/1/sessions", map[string]string{"mode": "programmed"})
	var sess struct {
		Session struct {
			ID int64 `json:"id"`
		} `json:"session"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&sess)
	resp.Body.Close()
	sid := sess.Session.ID

	// Both swipe like on personal movie 555 -> match pending
	resp = doAuthJSON(t, ts, mgr, 1, "simo", http.MethodPost, "/api/sessions/1/swipe", map[string]any{"tmdb_id": 555, "vote": "like", "origin": "personal"})
	resp.Body.Close()
	resp = doAuthJSON(t, ts, mgr, 2, "fabio", http.MethodPost, "/api/sessions/1/swipe", map[string]any{"tmdb_id": 555, "vote": "like", "origin": "personal"})
	var swipeRes struct {
		Matched bool     `json:"matched"`
		Match   matchDTO `json:"match"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&swipeRes)
	resp.Body.Close()
	if !swipeRes.Matched || swipeRes.Match.Origin != "personal" || swipeRes.Match.ActionTaken != "pending" {
		t.Fatalf("unexpected match result: %+v", swipeRes)
	}

	// Explicit download confirmation -> adds to shared_watchlist & calls Seerr
	resp = doAuthJSON(t, ts, mgr, 1, "simo", http.MethodPost, "/api/matches/1/request-download", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || requestedTmdb != 555 {
		t.Fatalf("expected Seerr request for 555, got status=%d tmdb=%d", resp.StatusCode, requestedTmdb)
	}

	// Catalog movie 999 match -> origin=catalog, action_taken=play + deep link
	_ = sid
	resp = doAuthJSON(t, ts, mgr, 1, "simo", http.MethodPost, "/api/sessions/1/swipe", map[string]any{"tmdb_id": 999, "vote": "like"})
	resp.Body.Close()
	resp = doAuthJSON(t, ts, mgr, 2, "fabio", http.MethodPost, "/api/sessions/1/swipe", map[string]any{"tmdb_id": 999, "vote": "like"})
	var catRes struct {
		Matched bool     `json:"matched"`
		Match   matchDTO `json:"match"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&catRes)
	resp.Body.Close()
	if !catRes.Matched || catRes.Match.Origin != "catalog" || catRes.Match.ActionTaken != "play" || catRes.Match.JellyfinURL == "" {
		t.Fatalf("unexpected catalog match: %+v", catRes)
	}
}
