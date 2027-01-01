package db

import (
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

type Store struct {
	DB *sql.DB
}

func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create db directory: %w", err)
		}
	}

	dsn := path
	if path != ":memory:" {
		dsn = path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	}

	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	conn.SetMaxOpenConns(1)

	if path == ":memory:" {
		if _, err := conn.Exec("PRAGMA foreign_keys = ON;"); err != nil {
			conn.Close()
			return nil, fmt.Errorf("enable foreign keys: %w", err)
		}
	}

	if _, err := conn.Exec(schemaSQL); err != nil {
		conn.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}

	// Lightweight additive migrations for existing DBs.
	_, _ = conn.Exec(`ALTER TABLE swipe_sessions ADD COLUMN seed INTEGER NOT NULL DEFAULT 0`)
	_, _ = conn.Exec(`ALTER TABLE streaming_sync_items ADD COLUMN excluded INTEGER NOT NULL DEFAULT 0`)
	if err := migrateStreamingSyncItemsSeasonPK(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("migrate streaming_sync_items: %w", err)
	}

	return &Store{DB: conn}, nil
}

func migrateStreamingSyncItemsSeasonPK(conn *sql.DB) error {
	rows, err := conn.Query(`PRAGMA table_info(streaming_sync_items)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	hasSeason := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == "season_number" {
			hasSeason = true
		}
	}
	if hasSeason {
		return nil
	}
	stmts := []string{
		`ALTER TABLE streaming_sync_items RENAME TO streaming_sync_items_old`,
		`CREATE TABLE streaming_sync_items (
			media_type              TEXT NOT NULL CHECK (media_type IN ('movie', 'series')),
			arr_id                  INTEGER NOT NULL,
			season_number           INTEGER NOT NULL DEFAULT 0,
			tmdb_id                 INTEGER NOT NULL,
			title                   TEXT NOT NULL,
			year                    INTEGER,
			has_file                INTEGER NOT NULL DEFAULT 0,
			monitored               INTEGER NOT NULL DEFAULT 0,
			managed_by_sync         INTEGER NOT NULL DEFAULT 0,
			excluded                INTEGER NOT NULL DEFAULT 0,
			matched_providers_json  TEXT NOT NULL DEFAULT '[]',
			pending_action          TEXT NOT NULL DEFAULT 'none' CHECK (pending_action IN ('none', 'delete_unmonitor', 'readd')),
			last_checked_at         TEXT NOT NULL,
			PRIMARY KEY (media_type, arr_id, season_number)
		)`,
		`INSERT INTO streaming_sync_items (media_type, arr_id, season_number, tmdb_id, title, year, has_file, monitored, managed_by_sync, excluded, matched_providers_json, pending_action, last_checked_at)
		 SELECT media_type, arr_id, 0, tmdb_id, title, year, has_file, monitored, managed_by_sync, COALESCE(excluded, 0), matched_providers_json, pending_action, last_checked_at
		 FROM streaming_sync_items_old`,
		`DROP TABLE streaming_sync_items_old`,
	}
	for _, st := range stmts {
		if _, err := conn.Exec(st); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Close() error {
	return s.DB.Close()
}
