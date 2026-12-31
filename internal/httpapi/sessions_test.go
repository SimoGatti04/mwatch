package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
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

func TestGroupsSimultaneousLobbyShuffleMatchAndDownload(t *testing.T) {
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
	_, _ = store.DB.Exec(`INSERT INTO media_cache (tmdb_id, media_type, title, year, jellyfin_item_id, in_catalog, updated_at) VALUES
		(101, 'movie', 'Movie A', 2020, 'jf-101', 1, 't'),
		(102, 'movie', 'Movie B', 2021, 'jf-102', 1, 't'),
		(103, 'movie', 'Movie C', 2022, 'jf-103', 1, 't'),
		(999, 'movie', 'In Catalog Movie', 2024, 'jf-999', 1, 't')`)

	mgr := auth.NewManager("test-secret", false)
	srv := NewServer(store, mgr, nil, seerr.NewClient(seerrMock.URL, "sr-key"), nil, nil, "https://stream.simogatti.it")
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	// Create and join group
	resp := doAuthJSON(t, ts, mgr, 1, "simo", http.MethodPost, "/api/groups", map[string]string{"name": "Simo+Fabio"})
	var created struct {
		Group groupDTO `json:"group"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	resp = doAuthJSON(t, ts, mgr, 2, "fabio", http.MethodPost, "/api/groups/join", map[string]string{"invite_code": created.Group.InviteCode})
	resp.Body.Close()

	// Create programmed session -> starts in 'waiting' lobby!
	resp = doAuthJSON(t, ts, mgr, 1, "simo", http.MethodPost, "/api/groups/1/sessions", map[string]string{"mode": "programmed"})
	var sess struct {
		Session sessionDTO `json:"session"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&sess)
	resp.Body.Close()
	if sess.Session.Status != "waiting" {
		t.Fatalf("expected waiting lobby, got %s", sess.Session.Status)
	}

	// Swipe while waiting -> 409 Conflict
	resp = doAuthJSON(t, ts, mgr, 1, "simo", http.MethodPost, "/api/sessions/1/swipe", map[string]any{"tmdb_id": 999, "vote": "like"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 while waiting, got %d", resp.StatusCode)
	}

	// Fabio joins -> transitions automatically to 'active'
	resp = doAuthJSON(t, ts, mgr, 2, "fabio", http.MethodPost, "/api/sessions/1/join", nil)
	var joined struct {
		Session sessionDTO `json:"session"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&joined)
	resp.Body.Close()
	if joined.Session.Status != "active" {
		t.Fatalf("expected active after both join, got %s", joined.Session.Status)
	}

	// Both users MUST receive the exact same shuffled deck order!
	getIDs := func(uid int64, uname string) []int {
		r := doAuthJSON(t, ts, mgr, uid, uname, http.MethodGet, "/api/sessions/1/deck", nil)
		defer r.Body.Close()
		var d struct {
			Cards []deckCardDTO `json:"cards"`
		}
		_ = json.NewDecoder(r.Body).Decode(&d)
		ids := make([]int, len(d.Cards))
		for i, c := range d.Cards {
			ids[i] = c.TmdbID
		}
		return ids
	}
	order1 := getIDs(1, "simo")
	order2 := getIDs(2, "fabio")
	if !reflect.DeepEqual(order1, order2) || len(order1) != 4 {
		t.Fatalf("deck orders differ: user1=%v user2=%v", order1, order2)
	}

	// Match on personal movie 555 -> pending -> confirm download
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

	resp = doAuthJSON(t, ts, mgr, 1, "simo", http.MethodPost, "/api/matches/1/request-download", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || requestedTmdb != 555 {
		t.Fatalf("expected Seerr request for 555, got status=%d tmdb=%d", resp.StatusCode, requestedTmdb)
	}

	// Catalog movie 999 match -> play + deep link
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
