package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Config struct {
	Port              string
	DBPath            string
	JellyfinURL       string
	JellyfinPublicURL string
	JellyfinAPIKey    string
	SeerrURL          string
	SeerrPublicURL    string
	SeerrAPIKey       string
	SessionSecret     string
	CookieSecure      bool
	SyncInterval      time.Duration
}

func Load() (Config, error) {
	syncInterval, err := time.ParseDuration(envOr("SYNC_INTERVAL", "15m"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid SYNC_INTERVAL: %w", err)
	}

	cookieSecure, err := strconv.ParseBool(envOr("COOKIE_SECURE", "true"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid COOKIE_SECURE: %w", err)
	}

	cfg := Config{
		Port:              envOr("PORT", "8080"),
		DBPath:            envOr("DB_PATH", "/data/mwatch.db"),
		JellyfinURL:       envOr("JELLYFIN_URL", "http://jellyfin.media.svc.cluster.local:8096"),
		JellyfinPublicURL: envOr("JELLYFIN_PUBLIC_URL", "https://stream.simogatti.it"),
		JellyfinAPIKey:    os.Getenv("JELLYFIN_API_KEY"),
		SeerrURL:          envOr("SEERR_URL", "http://seerr.media.svc.cluster.local:5055"),
		SeerrPublicURL:    envOr("SEERR_PUBLIC_URL", "https://seerr.simogatti.it"),
		SeerrAPIKey:       os.Getenv("SEERR_API_KEY"),
		SessionSecret:     os.Getenv("SESSION_SECRET"),
		CookieSecure:      cookieSecure,
		SyncInterval:      syncInterval,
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
