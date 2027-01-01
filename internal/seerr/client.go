package seerr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type User struct {
	ID               int64  `json:"id"`
	Email            string `json:"email"`
	JellyfinUsername string `json:"jellyfinUsername"`
	JellyfinUserID   string `json:"jellyfinUserId"`
	DisplayName      string `json:"displayName"`
}

type WatchlistItem struct {
	TmdbID    int
	MediaType string
	Title     string
}

type MovieDetails struct {
	TmdbID         int
	Title          string
	OriginalTitle  string
	Year           int
	Overview       string
	PosterPath     string
	RuntimeMinutes int
	Genres         []string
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

func (c *Client) ListUsers(ctx context.Context) ([]User, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/v1/user?take=100", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Api-Key", c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("seerr list users: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("seerr list users returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		Results []User `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode seerr users: %w", err)
	}
	return parsed.Results, nil
}

func (c *Client) GetUserWatchlist(ctx context.Context, seerrUserID int64) ([]WatchlistItem, error) {
	var all []WatchlistItem
	for page := 1; page <= 20; page++ {
		url := fmt.Sprintf("%s/api/v1/user/%d/watchlist?page=%d", c.baseURL, seerrUserID, page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("X-Api-Key", c.apiKey)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("seerr user watchlist: %w", err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			resp.Body.Close()
			return nil, fmt.Errorf("seerr user watchlist returned HTTP %d", resp.StatusCode)
		}

		var parsed struct {
			TotalPages int `json:"totalPages"`
			Results    []struct {
				TmdbID    int    `json:"tmdbId"`
				MediaType string `json:"mediaType"`
				Title     string `json:"title"`
			} `json:"results"`
		}
		err = json.NewDecoder(resp.Body).Decode(&parsed)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("decode seerr watchlist: %w", err)
		}

		for _, it := range parsed.Results {
			if it.MediaType != "movie" || it.TmdbID <= 0 {
				continue
			}
			all = append(all, WatchlistItem{
				TmdbID:    it.TmdbID,
				MediaType: it.MediaType,
				Title:     it.Title,
			})
		}

		if page >= parsed.TotalPages || len(parsed.Results) == 0 {
			break
		}
	}
	return all, nil
}

func (c *Client) GetMovie(ctx context.Context, tmdbID int) (MovieDetails, error) {
	url := fmt.Sprintf("%s/api/v1/movie/%d", c.baseURL, tmdbID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return MovieDetails{}, err
	}
	req.Header.Set("X-Api-Key", c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return MovieDetails{}, fmt.Errorf("seerr get movie: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return MovieDetails{}, fmt.Errorf("seerr get movie returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		ID            int    `json:"id"`
		Title         string `json:"title"`
		OriginalTitle string `json:"originalTitle"`
		ReleaseDate   string `json:"releaseDate"`
		Overview      string `json:"overview"`
		PosterPath    string `json:"posterPath"`
		Runtime       int    `json:"runtime"`
		Genres        []struct {
			Name string `json:"name"`
		} `json:"genres"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return MovieDetails{}, fmt.Errorf("decode seerr movie: %w", err)
	}

	year := 0
	if len(parsed.ReleaseDate) >= 4 {
		year, _ = strconv.Atoi(parsed.ReleaseDate[:4])
	}
	genres := make([]string, 0, len(parsed.Genres))
	for _, g := range parsed.Genres {
		genres = append(genres, g.Name)
	}

	return MovieDetails{
		TmdbID:         parsed.ID,
		Title:          parsed.Title,
		OriginalTitle:  parsed.OriginalTitle,
		Year:           year,
		Overview:       parsed.Overview,
		PosterPath:     parsed.PosterPath,
		RuntimeMinutes: parsed.Runtime,
		Genres:         genres,
	}, nil
}

func (c *Client) RequestMovie(ctx context.Context, tmdbID int) error {
	body, err := json.Marshal(map[string]any{
		"mediaType": "movie",
		"mediaId":   tmdbID,
	})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/request", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("seerr request movie: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("seerr request movie returned HTTP %d", resp.StatusCode)
	}
	return nil
}

type TrailerInfo struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Lang string `json:"lang"`
}

func (c *Client) GetMovieTrailer(ctx context.Context, tmdbID int) (TrailerInfo, error) {
	// 1. Default Seerr locale (it)
	if info, err := c.fetchTrailerForLang(ctx, tmdbID, "it", ""); err == nil && info.Key != "" {
		return info, nil
	}
	// 2. Fallback to English
	if info, err := c.fetchTrailerForLang(ctx, tmdbID, "en", "?language=en"); err == nil && info.Key != "" {
		return info, nil
	}
	return TrailerInfo{}, nil
}

func (c *Client) fetchTrailerForLang(ctx context.Context, tmdbID int, lang, query string) (TrailerInfo, error) {
	url := fmt.Sprintf("%s/api/v1/movie/%d%s", c.baseURL, tmdbID, query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return TrailerInfo{}, err
	}
	req.Header.Set("X-Api-Key", c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return TrailerInfo{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return TrailerInfo{}, fmt.Errorf("seerr trailer returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		RelatedVideos []struct {
			Site string `json:"site"`
			Key  string `json:"key"`
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"relatedVideos"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return TrailerInfo{}, err
	}

	var best TrailerInfo
	bestScore := -1
	for _, v := range parsed.RelatedVideos {
		if !strings.EqualFold(v.Site, "YouTube") || v.Key == "" {
			continue
		}
		score := 0
		if strings.EqualFold(v.Type, "Trailer") {
			score += 10
		} else if strings.EqualFold(v.Type, "Teaser") {
			score += 5
		} else {
			continue
		}
		low := strings.ToLower(v.Name)
		if lang == "it" && (strings.Contains(low, "italiano") || strings.Contains(low, " ita")) {
			score += 5
		}
		if score > bestScore {
			bestScore = score
			best = TrailerInfo{Key: v.Key, Name: v.Name, Lang: lang}
		}
	}
	return best, nil
}

func (c *Client) ApproveRequest(ctx context.Context, requestID int64) error {
	return c.postRequestAction(ctx, requestID, "approve")
}

func (c *Client) DeclineRequest(ctx context.Context, requestID int64) error {
	return c.postRequestAction(ctx, requestID, "decline")
}

func (c *Client) postRequestAction(ctx context.Context, requestID int64, action string) error {
	url := fmt.Sprintf("%s/api/v1/request/%d/%s", c.baseURL, requestID, action)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", c.apiKey)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("seerr %s request %d: %w", action, requestID, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("seerr %s request %d returned HTTP %d", action, requestID, resp.StatusCode)
	}
	return nil
}
