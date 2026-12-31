package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"mwatch/internal/arr"
	"mwatch/internal/auth"
	"mwatch/internal/config"
	"mwatch/internal/db"
	"mwatch/internal/httpapi"
	"mwatch/internal/jellyfin"
	"mwatch/internal/seerr"
	"mwatch/internal/streamingsync"
	"mwatch/internal/syncer"
	"mwatch/internal/tmdb"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	store, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("db error: %v", err)
	}
	defer store.Close()

	sessions := auth.NewManager(cfg.SessionSecret, cfg.CookieSecure)
	jfClient := jellyfin.NewClient(cfg.JellyfinURL, cfg.JellyfinAPIKey)
	srClient := seerr.NewClient(cfg.SeerrURL, cfg.SeerrAPIKey)
	arrClient := arr.NewClient(cfg.RadarrURL, cfg.RadarrAPIKey, cfg.SonarrURL, cfg.SonarrAPIKey)
	tmdbClient := tmdb.NewClient(cfg.TMDBAPIKey)
	syncEngine := syncer.NewEngine(store, jfClient, srClient)
	streamingEngine := streamingsync.NewEngine(store, arrClient, tmdbClient)
	api := httpapi.NewServer(store, sessions, jfClient, srClient, syncEngine, streamingEngine, cfg.JellyfinPublicURL)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           api.Router(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	_, _ = streamingEngine.EnsureSettings(ctx, cfg.StreamingRegion)
	if cfg.JellyfinAPIKey != "" && cfg.SeerrAPIKey != "" {
		syncEngine.Start(ctx, cfg.SyncInterval)
	} else {
		log.Printf("syncer disabled: JELLYFIN_API_KEY or SEERR_API_KEY not set")
	}
	if cfg.TMDBAPIKey != "" && (cfg.RadarrAPIKey != "" || cfg.SonarrAPIKey != "") {
		streamingEngine.Start(ctx, cfg.StreamingSyncInterval)
	} else {
		log.Printf("streaming sync scheduler disabled: TMDB_API_KEY or RADARR_API_KEY/SONARR_API_KEY not set")
	}

	go func() {
		log.Printf("mwatch listening on :%s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}
