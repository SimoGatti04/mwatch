CREATE TABLE IF NOT EXISTS users (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    jellyfin_user_id  TEXT NOT NULL UNIQUE,
    seerr_user_id     INTEGER,
    username          TEXT NOT NULL UNIQUE,
    display_name      TEXT NOT NULL,
    created_at        TEXT NOT NULL,
    last_login_at     TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS groups (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT NOT NULL,
    invite_code   TEXT NOT NULL UNIQUE,
    created_by    INTEGER NOT NULL REFERENCES users(id),
    created_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS group_members (
    group_id   INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    joined_at  TEXT NOT NULL,
    PRIMARY KEY (group_id, user_id)
);

CREATE TABLE IF NOT EXISTS media_cache (
    tmdb_id           INTEGER NOT NULL,
    media_type        TEXT NOT NULL DEFAULT 'movie',
    title             TEXT NOT NULL,
    original_title    TEXT,
    year              INTEGER,
    overview          TEXT,
    poster_path       TEXT,
    runtime_minutes   INTEGER,
    genres_json       TEXT,
    jellyfin_item_id  TEXT,
    in_catalog        INTEGER NOT NULL DEFAULT 0,
    updated_at        TEXT NOT NULL,
    PRIMARY KEY (tmdb_id, media_type)
);

CREATE TABLE IF NOT EXISTS shared_watchlist (
    group_id    INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    tmdb_id     INTEGER NOT NULL,
    media_type  TEXT NOT NULL DEFAULT 'movie',
    source      TEXT NOT NULL CHECK (source IN ('auto_all', 'manual_import', 'match_personal', 'manual')),
    added_by    INTEGER REFERENCES users(id),
    status      TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'requested', 'available', 'watched')),
    added_at    TEXT NOT NULL,
    removed_at  TEXT,
    PRIMARY KEY (group_id, tmdb_id, media_type)
);

CREATE TABLE IF NOT EXISTS swipe_sessions (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    group_id    INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    mode        TEXT NOT NULL CHECK (mode IN ('instant', 'programmed')),
    status      TEXT NOT NULL DEFAULT 'waiting',
    seed        INTEGER NOT NULL DEFAULT 0,
    created_by  INTEGER NOT NULL REFERENCES users(id),
    created_at  TEXT NOT NULL,
    closed_at   TEXT
);

CREATE TABLE IF NOT EXISTS session_participants (
    session_id  INTEGER NOT NULL REFERENCES swipe_sessions(id) ON DELETE CASCADE,
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    joined_at   TEXT NOT NULL,
    PRIMARY KEY (session_id, user_id)
);

CREATE TABLE IF NOT EXISTS swipes (
    session_id  INTEGER NOT NULL REFERENCES swipe_sessions(id) ON DELETE CASCADE,
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    tmdb_id     INTEGER NOT NULL,
    media_type  TEXT NOT NULL DEFAULT 'movie',
    vote        TEXT NOT NULL CHECK (vote IN ('like', 'pass')),
    voted_at    TEXT NOT NULL,
    PRIMARY KEY (session_id, user_id, tmdb_id, media_type)
);

CREATE TABLE IF NOT EXISTS matches (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id    INTEGER NOT NULL REFERENCES swipe_sessions(id) ON DELETE CASCADE,
    group_id      INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    tmdb_id       INTEGER NOT NULL,
    media_type    TEXT NOT NULL DEFAULT 'movie',
    origin        TEXT NOT NULL CHECK (origin IN ('catalog', 'shared', 'personal')),
    action_taken  TEXT NOT NULL DEFAULT 'pending' CHECK (action_taken IN ('pending', 'play', 'download_requested', 'dismissed')),
    matched_at    TEXT NOT NULL,
    UNIQUE (session_id, tmdb_id, media_type)
);

CREATE TABLE IF NOT EXISTS user_streaming_prefs (
    user_id         INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    configured      INTEGER NOT NULL DEFAULT 0,
    providers_json  TEXT NOT NULL DEFAULT '[]',
    updated_at      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS streaming_sync_settings (
    id           INTEGER PRIMARY KEY CHECK (id = 1),
    mode         TEXT NOT NULL DEFAULT 'dry_run' CHECK (mode IN ('dry_run', 'manual', 'auto')),
    region       TEXT NOT NULL DEFAULT 'IT',
    last_run_at  TEXT,
    updated_at   TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS streaming_sync_items (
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
);

CREATE TABLE IF NOT EXISTS streaming_sync_events (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    action          TEXT NOT NULL,
    media_type      TEXT,
    arr_id          INTEGER,
    tmdb_id         INTEGER,
    title           TEXT,
    providers_json  TEXT,
    mode            TEXT NOT NULL,
    status          TEXT NOT NULL CHECK (status IN ('ok', 'dry_run', 'error')),
    message         TEXT,
    created_at      TEXT NOT NULL
);
