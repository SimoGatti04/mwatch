package jellyfin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var ErrUnauthorized = errors.New("invalid jellyfin credentials")

type UserInfo struct {
	ID   string `json:"Id"`
	Name string `json:"Name"`
}

type MovieItem struct {
	JellyfinItemID string
	TmdbID         int
	Title          string
	OriginalTitle  string
	Year           int
	Overview       string
	RuntimeMinutes int
	Genres         []string
}

type authResponse struct {
	User        UserInfo `json:"User"`
	AccessToken string   `json:"AccessToken"`
}

type itemsResponse struct {
	Items []struct {
		ID             string            `json:"Id"`
		Name           string            `json:"Name"`
		OriginalTitle  string            `json:"OriginalTitle"`
		ProductionYear int               `json:"ProductionYear"`
		Overview       string            `json:"Overview"`
		RunTimeTicks   int64             `json:"RunTimeTicks"`
		Genres         []string          `json:"Genres"`
		ProviderIDs    map[string]string `json:"ProviderIds"`
	} `json:"Items"`
}

type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

func NewClient(baseURL, apiKey string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		httpClient: &http.Client{
			Timeout: 20 * time.Second,
		},
	}
}

func (c *Client) authHeader() string {
	return `MediaBrowser Client="mwatch", Device="Server", DeviceId="mwatch-server", Version="0.1.0"`
}

func (c *Client) AuthenticateByName(ctx context.Context, username, password string) (UserInfo, error) {
	body, err := json.Marshal(map[string]string{
		"Username": username,
		"Pw":       password,
	})
	if err != nil {
		return UserInfo{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/Users/AuthenticateByName", bytes.NewReader(body))
	if err != nil {
		return UserInfo{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", c.authHeader())

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return UserInfo{}, fmt.Errorf("jellyfin auth request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return UserInfo{}, ErrUnauthorized
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return UserInfo{}, fmt.Errorf("jellyfin auth returned HTTP %d", resp.StatusCode)
	}

	var parsed authResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return UserInfo{}, fmt.Errorf("decode jellyfin auth response: %w", err)
	}
	if parsed.User.ID == "" {
		return UserInfo{}, fmt.Errorf("empty user id from jellyfin")
	}
	return parsed.User, nil
}

func (c *Client) ListMovies(ctx context.Context) ([]MovieItem, error) {
	url := c.baseURL + "/Items?IncludeItemTypes=Movie&Recursive=true&Fields=ProviderIds,OriginalTitle,Overview,Genres,RunTimeTicks"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", fmt.Sprintf(`%s, Token="%s"`, c.authHeader(), c.apiKey))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jellyfin list movies: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("jellyfin list movies returned HTTP %d", resp.StatusCode)
	}

	var parsed itemsResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode jellyfin movies: %w", err)
	}

	movies := make([]MovieItem, 0, len(parsed.Items))
	for _, it := range parsed.Items {
		tmdbStr := it.ProviderIDs["Tmdb"]
		if tmdbStr == "" {
			continue
		}
		tmdbID, err := strconv.Atoi(tmdbStr)
		if err != nil || tmdbID <= 0 {
			continue
		}
		runtimeMin := 0
		if it.RunTimeTicks > 0 {
			runtimeMin = int(it.RunTimeTicks / 600_000_000)
		}
		movies = append(movies, MovieItem{
			JellyfinItemID: it.ID,
			TmdbID:         tmdbID,
			Title:          it.Name,
			OriginalTitle:  it.OriginalTitle,
			Year:           it.ProductionYear,
			Overview:       it.Overview,
			RuntimeMinutes: runtimeMin,
			Genres:         it.Genres,
		})
	}
	return movies, nil
}

func (c *Client) ListWatchedTmdbIDs(ctx context.Context, jellyfinUserID string) (map[int]bool, error) {
	url := fmt.Sprintf("%s/Users/%s/Items?IncludeItemTypes=Movie&Recursive=true&Filters=IsPlayed&Fields=ProviderIds", c.baseURL, jellyfinUserID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", fmt.Sprintf(`%s, Token="%s"`, c.authHeader(), c.apiKey))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jellyfin watched items: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("jellyfin watched items returned HTTP %d", resp.StatusCode)
	}

	var parsed itemsResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode jellyfin watched items: %w", err)
	}

	watched := make(map[int]bool, len(parsed.Items))
	for _, it := range parsed.Items {
		if tmdbStr := it.ProviderIDs["Tmdb"]; tmdbStr != "" {
			if id, err := strconv.Atoi(tmdbStr); err == nil && id > 0 {
				watched[id] = true
			}
		}
	}
	return watched, nil
}

func (c *Client) FetchPoster(ctx context.Context, itemID string) (*http.Response, error) {
	url := fmt.Sprintf("%s/Items/%s/Images/Primary?maxWidth=600&quality=90", c.baseURL, itemID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", fmt.Sprintf(`%s, Token="%s"`, c.authHeader(), c.apiKey))
	return c.httpClient.Do(req)
}
