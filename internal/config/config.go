package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Config struct {
	Port                  string
	DBPath                string
	JellyfinURL           string
	JellyfinPublicURL     string
	JellyfinAPIKey        string
	SeerrURL              string
	SeerrPublicURL        string
	SeerrAPIKey           string
	RadarrURL             string
	RadarrAPIKey          string
	SonarrURL             string
	SonarrAPIKey          string
	TMDBAPIKey            string
	StreamingRegion       string
	StreamingSyncInterval time.Duration
	SessionSecret         string
	CookieSecure          bool
	SyncInterval          time.Duration
}

func Load() (Config, error) {
	syncInterval, err := time.ParseDuration(envOr("SYNC_INTERVAL", "15m"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid SYNC_INTERVAL: %w", err)
	}

	streamingInterval, err := time.ParseDuration(envOr("STREAMING_SYNC_INTERVAL", "24h"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid STREAMING_SYNC_INTERVAL: %w", err)
	}

	cookieSecure, err := strconv.ParseBool(envOr("COOKIE_SECURE", "true"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid COOKIE_SECURE: %w", err)
	}

	cfg := Config{
		Port:                  envOr("PORT", "8080"),
		DBPath:                envOr("DB_PATH", "/data/mwatch.db"),
		JellyfinURL:           envOr("JELLYFIN_URL", "http://jellyfin.media.svc.cluster.local:8096"),
		JellyfinPublicURL:     envOr("JELLYFIN_PUBLIC_URL", "https://stream.simogatti.it"),
		JellyfinAPIKey:        os.Getenv("JELLYFIN_API_KEY"),
		SeerrURL:              envOr("SEERR_URL", "http://seerr.media.svc.cluster.local:5055"),
		SeerrPublicURL:        envOr("SEERR_PUBLIC_URL", "https://seerr.simogatti.it"),
		SeerrAPIKey:           os.Getenv("SEERR_API_KEY"),
		RadarrURL:             envOr("RADARR_URL", "http://radarr.media.svc.cluster.local:7878"),
		RadarrAPIKey:          os.Getenv("RADARR_API_KEY"),
		SonarrURL:             envOr("SONARR_URL", "http://sonarr.media.svc.cluster.local:8989"),
		SonarrAPIKey:          os.Getenv("SONARR_API_KEY"),
		TMDBAPIKey:            os.Getenv("TMDB_API_KEY"),
		StreamingRegion:       envOr("STREAMING_REGION", "IT"),
		StreamingSyncInterval: streamingInterval,
		SessionSecret:         os.Getenv("SESSION_SECRET"),
		CookieSecure:          cookieSecure,
		SyncInterval:          syncInterval,
	}

	if cfg.SessionSecret == "" {
		return Config{}, fmt.Errorf("SESSION_SECRET is required")
	}

	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
