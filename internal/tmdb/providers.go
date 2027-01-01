package tmdb

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

type ProviderInfo struct {
	Slug       string `json:"slug"`
	Name       string `json:"name"`
	TMDBIDs    []int  `json:"tmdb_ids"`
	Color      string `json:"color"`
}

// Catalog lists the supported flatrate streaming platforms for Italy (and EU).
var Catalog = []ProviderInfo{
	{Slug: "netflix", Name: "Netflix", TMDBIDs: []int{8}, Color: "#e50914"},
	{Slug: "prime", Name: "Prime Video", TMDBIDs: []int{119, 9}, Color: "#00a8e1"},
	{Slug: "disney", Name: "Disney+", TMDBIDs: []int{337}, Color: "#113ccf"},
	{Slug: "appletv", Name: "Apple TV+", TMDBIDs: []int{350}, Color: "#d1d5db"},
	{Slug: "now", Name: "NOW", TMDBIDs: []int{39}, Color: "#22c55e"},
	{Slug: "paramount", Name: "Paramount+", TMDBIDs: []int{531}, Color: "#3b82f6"},
	{Slug: "mubi", Name: "MUBI", TMDBIDs: []int{11}, Color: "#f59e0b"},
	{Slug: "crunchyroll", Name: "Crunchyroll", TMDBIDs: []int{283}, Color: "#f97316"},
}

var idToSlug = func() map[int]string {
	m := make(map[int]string)
	for _, p := range Catalog {
		for _, id := range p.TMDBIDs {
			m[id] = p.Slug
		}
	}
	return m
}()

var validSlugs = func() map[string]bool {
	m := make(map[string]bool)
	for _, p := range Catalog {
		m[p.Slug] = true
	}
	return m
}()

func IsValidSlug(slug string) bool {
	return validSlugs[slug]
}

type cacheEntry struct {
	slugs     []string
	expiresAt time.Time
}

type Client struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
	mu         sync.RWMutex
	cache      map[string]cacheEntry
}

func NewClient(apiKey string) *Client {
	return &Client{
		apiKey:     strings.TrimSpace(apiKey),
		baseURL:    "https://api.themoviedb.org/3",
		httpClient: &http.Client{Timeout: 15 * time.Second},
		cache:      make(map[string]cacheEntry),
	}
}

func (c *Client) Configured() bool {
	return c.apiKey != ""
}

func (c *Client) FetchFlatrateProviders(ctx context.Context, mediaType string, tmdbID int64, region string) ([]string, error) {
	if !c.Configured() || tmdbID <= 0 {
		return nil, nil
	}
	if region == "" {
		region = "IT"
	}
	region = strings.ToUpper(region)
	kind := "movie"
	if mediaType == "series" || mediaType == "tv" {
		kind = "tv"
	}
	cacheKey := fmt.Sprintf("%s:%d:%s", kind, tmdbID, region)
	c.mu.RLock()
	if e, ok := c.cache[cacheKey]; ok && time.Now().Before(e.expiresAt) {
		c.mu.RUnlock()
		return e.slugs, nil
	}
	c.mu.RUnlock()

	u := fmt.Sprintf("%s/%s/%d/watch/providers?api_key=%s", c.baseURL, kind, tmdbID, url.QueryEscape(c.apiKey))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("tmdb watch providers HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Results map[string]struct {
			Flatrate []struct {
				ProviderID int `json:"provider_id"`
			} `json:"flatrate"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	if r, ok := payload.Results[region]; ok {
		for _, fp := range r.Flatrate {
			if slug, ok := idToSlug[fp.ProviderID]; ok {
				seen[slug] = true
			}
		}
	}
	slugs := make([]string, 0, len(seen))
	for s := range seen {
		slugs = append(slugs, s)
	}
	sort.Strings(slugs)

	c.mu.Lock()
	c.cache[cacheKey] = cacheEntry{slugs: slugs, expiresAt: time.Now().Add(12 * time.Hour)}
	c.mu.Unlock()
	return slugs, nil
}

// FetchSeasonFlatrateProviders fetches regional flatrate providers for a specific TV season,
// falling back to show-level providers if the season endpoint returns 404 or no data.
func (c *Client) FetchSeasonFlatrateProviders(ctx context.Context, tmdbID int64, seasonNumber int, region string) ([]string, error) {
	if !c.Configured() || tmdbID <= 0 {
		return nil, nil
	}
	if seasonNumber <= 0 {
		return c.FetchFlatrateProviders(ctx, "tv", tmdbID, region)
	}
	if region == "" {
		region = "IT"
	}
	region = strings.ToUpper(region)
	cacheKey := fmt.Sprintf("tv:%d:s%d:%s", tmdbID, seasonNumber, region)
	c.mu.RLock()
	if e, ok := c.cache[cacheKey]; ok && time.Now().Before(e.expiresAt) {
		c.mu.RUnlock()
		return e.slugs, nil
	}
	c.mu.RUnlock()

	u := fmt.Sprintf("%s/tv/%d/season/%d/watch/providers?api_key=%s", c.baseURL, tmdbID, seasonNumber, url.QueryEscape(c.apiKey))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return c.FetchFlatrateProviders(ctx, "tv", tmdbID, region)
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("tmdb season watch providers HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Results map[string]struct {
			Flatrate []struct {
				ProviderID int `json:"provider_id"`
			} `json:"flatrate"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	r, ok := payload.Results[region]
	if !ok || len(r.Flatrate) == 0 {
		return c.FetchFlatrateProviders(ctx, "tv", tmdbID, region)
	}
	seen := make(map[string]bool)
	for _, fp := range r.Flatrate {
		if slug, ok := idToSlug[fp.ProviderID]; ok {
			seen[slug] = true
		}
	}
	slugs := make([]string, 0, len(seen))
	for s := range seen {
		slugs = append(slugs, s)
	}
	sort.Strings(slugs)

	c.mu.Lock()
	c.cache[cacheKey] = cacheEntry{slugs: slugs, expiresAt: time.Now().Add(12 * time.Hour)}
	c.mu.Unlock()
	return slugs, nil
}
