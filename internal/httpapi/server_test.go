package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"mwatch/internal/auth"
	"mwatch/internal/db"
	"mwatch/internal/jellyfin"
)

func TestHealthAndAuthFlow(t *testing.T) {
	jfMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/Users/AuthenticateByName" {
			http.NotFound(w, r)
			return
		}
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["Username"] == "simo" && req["Pw"] == "secret" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"User":        map[string]string{"Id": "jf-123", "Name": "Simo"},
				"AccessToken": "tok-xyz",
			})
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer jfMock.Close()

	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	srv := NewServer(store, auth.NewManager("test-secret", false), jellyfin.NewClient(jfMock.URL, ""), nil, nil, nil, "https://stream.simogatti.it")
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	// 1. /healthz
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %v %v", resp, err)
	}
	resp.Body.Close()

	// 1b. GET / serves PWA index.html with 200 (no 301 redirect loop)
	noRedir := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err = noRedir.Get(ts.URL + "/")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /, got %v %v", resp.StatusCode, err)
	}
	resp.Body.Close()

	// 2. /api/auth/me without cookie -> 401
	resp, err = http.Get(ts.URL + "/api/auth/me")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/auth/me, got %v %v", resp, err)
	}
	resp.Body.Close()

	// 3. Invalid login -> 401
	badBody, _ := json.Marshal(map[string]string{"username": "simo", "password": "wrong"})
	resp, err = http.Post(ts.URL+"/api/auth/login", "application/json", bytes.NewReader(badBody))
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad login, got %v %v", resp, err)
	}
	resp.Body.Close()

	// 4. Valid login -> 200 + session cookie
	okBody, _ := json.Marshal(map[string]string{"username": "simo", "password": "secret"})
	resp, err = http.Post(ts.URL+"/api/auth/login", "application/json", bytes.NewReader(okBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on login, got %v %v", resp, err)
	}
	cookies := resp.Cookies()
	resp.Body.Close()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie")
	}

	// 5. /api/auth/me with cookie -> 200
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/auth/me", nil)
	req.AddCookie(cookies[0])
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /api/auth/me with cookie, got %v %v", resp, err)
	}
	var me map[string]map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&me)
	resp.Body.Close()
	if me["user"]["username"] != "simo" {
		t.Fatalf("unexpected username: %v", me["user"]["username"])
	}

	// 6. Logout -> clears cookie
	resp, err = http.Post(ts.URL+"/api/auth/logout", "application/json", nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on logout, got %v %v", resp, err)
	}
	resp.Body.Close()
}
