package arr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	radarrURL    string
	radarrAPIKey string
	sonarrURL    string
	sonarrAPIKey string
	httpClient   *http.Client
}

type MediaItem struct {
	MediaType    string `json:"media_type"` // "movie" | "series"
	ArrID        int64  `json:"arr_id"`
	SeasonNumber int    `json:"season_number"` // 0 for movies, >=1 for TV seasons
	TMDBID       int64  `json:"tmdb_id"`
	Title        string `json:"title"`
	Year         int    `json:"year"`
	HasFile      bool   `json:"has_file"`
	Monitored    bool   `json:"monitored"`
}

func NewClient(radarrURL, radarrAPIKey, sonarrURL, sonarrAPIKey string) *Client {
	return &Client{
		radarrURL:    strings.TrimRight(radarrURL, "/"),
		radarrAPIKey: strings.TrimSpace(radarrAPIKey),
		sonarrURL:    strings.TrimRight(sonarrURL, "/"),
		sonarrAPIKey: strings.TrimSpace(sonarrAPIKey),
		httpClient:   &http.Client{Timeout: 90 * time.Second},
	}
}

func (c *Client) RadarrConfigured() bool { return c.radarrURL != "" && c.radarrAPIKey != "" }
func (c *Client) SonarrConfigured() bool { return c.sonarrURL != "" && c.sonarrAPIKey != "" }

func (c *Client) doJSON(ctx context.Context, method, fullURL, apiKey string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, reader)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s %s returned HTTP %d: %s", method, fullURL, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (c *Client) ListMovies(ctx context.Context) ([]MediaItem, error) {
	if !c.RadarrConfigured() {
		return nil, nil
	}
	var raw []struct {
		ID        int64  `json:"id"`
		TMDBID    int64  `json:"tmdbId"`
		Title     string `json:"title"`
		Year      int    `json:"year"`
		HasFile   bool   `json:"hasFile"`
		Monitored bool   `json:"monitored"`
	}
	if err := c.doJSON(ctx, http.MethodGet, c.radarrURL+"/api/v3/movie", c.radarrAPIKey, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]MediaItem, 0, len(raw))
	for _, m := range raw {
		if m.TMDBID <= 0 {
			continue
		}
		out = append(out, MediaItem{
			MediaType:    "movie",
			ArrID:        m.ID,
			SeasonNumber: 0,
			TMDBID:       m.TMDBID,
			Title:        m.Title,
			Year:         m.Year,
			HasFile:      m.HasFile,
			Monitored:    m.Monitored,
		})
	}
	return out, nil
}

// DeleteMovieFilesAndUnmonitor removes the on-disk movie file while keeping the movie entry saved as unmonitored.
func (c *Client) DeleteMovieFilesAndUnmonitor(ctx context.Context, movieID int64) error {
	var movie map[string]any
	url := fmt.Sprintf("%s/api/v3/movie/%d", c.radarrURL, movieID)
	if err := c.doJSON(ctx, http.MethodGet, url, c.radarrAPIKey, nil, &movie); err != nil {
		return err
	}
	if mf, ok := movie["movieFile"].(map[string]any); ok {
		if fid, ok := mf["id"].(float64); ok && fid > 0 {
			delURL := fmt.Sprintf("%s/api/v3/moviefile/%d", c.radarrURL, int64(fid))
			if err := c.doJSON(ctx, http.MethodDelete, delURL, c.radarrAPIKey, nil, nil); err != nil {
				return err
			}
		}
	}
	movie["monitored"] = false
	return c.doJSON(ctx, http.MethodPut, url, c.radarrAPIKey, movie, nil)
}

func (c *Client) ReaddMovie(ctx context.Context, movieID int64) error {
	var movie map[string]any
	url := fmt.Sprintf("%s/api/v3/movie/%d", c.radarrURL, movieID)
	if err := c.doJSON(ctx, http.MethodGet, url, c.radarrAPIKey, nil, &movie); err != nil {
		return err
	}
	movie["monitored"] = true
	if err := c.doJSON(ctx, http.MethodPut, url, c.radarrAPIKey, movie, nil); err != nil {
		return err
	}
	cmd := map[string]any{"name": "MoviesSearch", "movieIds": []int64{movieID}}
	return c.doJSON(ctx, http.MethodPost, c.radarrURL+"/api/v3/command", c.radarrAPIKey, cmd, nil)
}

// ListSeries returns one MediaItem per season (seasonNumber >= 1) so streaming checks work per season.
func (c *Client) ListSeries(ctx context.Context) ([]MediaItem, error) {
	if !c.SonarrConfigured() {
		return nil, nil
	}
	var raw []struct {
		ID        int64  `json:"id"`
		TMDBID    int64  `json:"tmdbId"`
		Title     string `json:"title"`
		Year      int    `json:"year"`
		Monitored bool   `json:"monitored"`
		Seasons   []struct {
			SeasonNumber int  `json:"seasonNumber"`
			Monitored    bool `json:"monitored"`
			Statistics   struct {
				EpisodeFileCount int `json:"episodeFileCount"`
				EpisodeCount     int `json:"episodeCount"`
			} `json:"statistics"`
		} `json:"seasons"`
	}
	if err := c.doJSON(ctx, http.MethodGet, c.sonarrURL+"/api/v3/series", c.sonarrAPIKey, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]MediaItem, 0, len(raw))
	for _, s := range raw {
		if s.TMDBID <= 0 {
			continue
		}
		for _, se := range s.Seasons {
			if se.SeasonNumber <= 0 {
				continue
			}
			// Skip empty unmonitored seasons unless they have files on disk.
			if se.Statistics.EpisodeFileCount == 0 && !se.Monitored {
				continue
			}
			out = append(out, MediaItem{
				MediaType:    "series",
				ArrID:        s.ID,
				SeasonNumber: se.SeasonNumber,
				TMDBID:       s.TMDBID,
				Title:        s.Title,
				Year:         s.Year,
				HasFile:      se.Statistics.EpisodeFileCount > 0,
				Monitored:    se.Monitored,
			})
		}
	}
	return out, nil
}

// DeleteSeriesFilesAndUnmonitor deletes episode files (using Sonarr bulk delete) for a specific season (or whole series if seasonNumber==0) and marks it unmonitored.
func (c *Client) DeleteSeriesFilesAndUnmonitor(ctx context.Context, seriesID int64, seasonNumber int) error {
	var files []struct {
		ID           int64 `json:"id"`
		SeasonNumber int   `json:"seasonNumber"`
	}
	listURL := fmt.Sprintf("%s/api/v3/episodefile?seriesId=%d", c.sonarrURL, seriesID)
	if err := c.doJSON(ctx, http.MethodGet, listURL, c.sonarrAPIKey, nil, &files); err != nil {
		return err
	}
	ids := make([]int64, 0, len(files))
	for _, f := range files {
		if f.ID <= 0 {
			continue
		}
		if seasonNumber > 0 && f.SeasonNumber != seasonNumber {
			continue
		}
		ids = append(ids, f.ID)
	}
	if len(ids) > 0 {
		bulkURL := c.sonarrURL + "/api/v3/episodefile/bulk"
		payload := map[string]any{"episodeFileIds": ids}
		if err := c.doJSON(ctx, http.MethodDelete, bulkURL, c.sonarrAPIKey, payload, nil); err != nil {
			return err
		}
	}
	var series map[string]any
	url := fmt.Sprintf("%s/api/v3/series/%d", c.sonarrURL, seriesID)
	if err := c.doJSON(ctx, http.MethodGet, url, c.sonarrAPIKey, nil, &series); err != nil {
		return err
	}
	if seasonNumber > 0 {
		if seasons, ok := series["seasons"].([]any); ok {
			for _, raw := range seasons {
				if sm, ok := raw.(map[string]any); ok {
					if sn, ok := sm["seasonNumber"].(float64); ok && int(sn) == seasonNumber {
						sm["monitored"] = false
					}
				}
			}
		}
	} else {
		series["monitored"] = false
	}
	return c.doJSON(ctx, http.MethodPut, url, c.sonarrAPIKey, series, nil)
}

func (c *Client) ReaddSeries(ctx context.Context, seriesID int64, seasonNumber int) error {
	var series map[string]any
	url := fmt.Sprintf("%s/api/v3/series/%d", c.sonarrURL, seriesID)
	if err := c.doJSON(ctx, http.MethodGet, url, c.sonarrAPIKey, nil, &series); err != nil {
		return err
	}
	if seasonNumber > 0 {
		series["monitored"] = true
		if seasons, ok := series["seasons"].([]any); ok {
			for _, raw := range seasons {
				if sm, ok := raw.(map[string]any); ok {
					if sn, ok := sm["seasonNumber"].(float64); ok && int(sn) == seasonNumber {
						sm["monitored"] = true
					}
				}
			}
		}
		if err := c.doJSON(ctx, http.MethodPut, url, c.sonarrAPIKey, series, nil); err != nil {
			return err
		}
		cmd := map[string]any{"name": "SeasonSearch", "seriesId": seriesID, "seasonNumber": seasonNumber}
		return c.doJSON(ctx, http.MethodPost, c.sonarrURL+"/api/v3/command", c.sonarrAPIKey, cmd, nil)
	}
	series["monitored"] = true
	if err := c.doJSON(ctx, http.MethodPut, url, c.sonarrAPIKey, series, nil); err != nil {
		return err
	}
	cmd := map[string]any{"name": "SeriesSearch", "seriesId": seriesID}
	return c.doJSON(ctx, http.MethodPost, c.sonarrURL+"/api/v3/command", c.sonarrAPIKey, cmd, nil)
}

func (c *Client) UnmonitorMovie(ctx context.Context, movieID int64) error {
	var movie map[string]any
	url := fmt.Sprintf("%s/api/v3/movie/%d", c.radarrURL, movieID)
	if err := c.doJSON(ctx, http.MethodGet, url, c.radarrAPIKey, nil, &movie); err != nil {
		return err
	}
	movie["monitored"] = false
	return c.doJSON(ctx, http.MethodPut, url, c.radarrAPIKey, movie, nil)
}

func (c *Client) UnmonitorSeries(ctx context.Context, seriesID int64, seasonNumber int) error {
	var series map[string]any
	url := fmt.Sprintf("%s/api/v3/series/%d", c.sonarrURL, seriesID)
	if err := c.doJSON(ctx, http.MethodGet, url, c.sonarrAPIKey, nil, &series); err != nil {
		return err
	}
	if seasonNumber > 0 {
		if seasons, ok := series["seasons"].([]any); ok {
			for _, raw := range seasons {
				if sm, ok := raw.(map[string]any); ok {
					if sn, ok := sm["seasonNumber"].(float64); ok && int(sn) == seasonNumber {
						sm["monitored"] = false
					}
				}
			}
		}
	} else {
		series["monitored"] = false
	}
	return c.doJSON(ctx, http.MethodPut, url, c.sonarrAPIKey, series, nil)
}
