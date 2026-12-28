# mwatch — Design & Architecture

PWA self-hosted per gestire **watchlist condivise** tra utenti Jellyfin e scegliere cosa guardare con uno **swipe game** in tempo reale, integrata con **Jellyfin** e **Seerr** senza modificare né forkare nessuno dei due servizi.

## 1. Decisioni di prodotto confermate

| Tema | Decisione |
|---|---|
| Utenti e stanze | Gruppi generici **N utenti** (`groups` + `group_members`), perfetto per 2 persone e già pronto per 3+ |
| Media supportati (MVP) | Solo **film** (`media_type = "movie"`), colonna `media_type` già prevista per estensione serie TV |
| Auto-import watchlist | Film presenti nelle watchlist personali Seerr di **tutti** i membri del gruppo → inseriti automaticamente nella `watchlist condivisa`; import manuale disponibile per i film di un altro membro |
| Priorità catalogo | Se un film è sia in `watchlist condivisa` sia già nel catalogo Jellyfin, vince sempre **"Guarda ora su Jellyfin"** (zero download duplicati) |
| Azione su match (`programmed`) | Se non è ancora su Jellyfin → **conferma esplicita** dell'utente prima di inviare `POST /api/v1/request` a Seerr (`Best ITA`) |
| Azione su match (`instant`) | Suggerimento riproduzione immediata con deep link a `https://stream.simogatti.it` |
| Rimozione automatica | Un film esce dalla `watchlist condivisa` quando **tutti** i membri del gruppo risultano averlo visto su Jellyfin (`UserData.Played == true`) |
| Autenticazione | Stesse credenziali di **Jellyfin** (`POST /Users/AuthenticateByName`), nessun account separato |

## 2. Flusso aggiornato

```mermaid
flowchart TD
    S[Seerr API] -->|watchlist personali| M[mwatch backend Go]
    J[Jellyfin API] -->|login, catalogo, stato Played| M

    M --> SYNC[Sync: on-demand + job ogni 15m]
    SYNC -->|presente in tutti i membri| IA[Auto-import in watchlist condivisa]
    SYNC -->|visto da tutti i membri| RM[Auto-rimozione da watchlist condivisa]

    U[Utenti nel gruppo] -->|import manuale| IM[Importa da watchlist altrui]
    U -->|aggiungi/rimuovi| WC[Watchlist condivisa]
    IA --> WC
    IM --> WC

    WC --> MODE{Modalita swipe}
    MODE -->|programmed| AP[Pool: condivisa + personali + catalogo]
    MODE -->|instant| AI[Pool: solo catalogo Jellyfin]

    AP --> MTC{Match di gruppo}
    AI --> CTL[Match: Guarda ora su Jellyfin]

    MTC -->|gia in catalogo| CTL
    MTC -->|non scaricato - condivisa| CONF[Chiedi conferma download]
    MTC -->|non scaricato - personale| ADD[Aggiungi a condivisa] --> CONF
    CONF -->|confermato| REQ[POST /api/v1/request su Seerr]
```

## 3. Stack tecnico

- **Backend**: **Go** (`net/http` + `chi` + `modernc.org/sqlite` pure Go, **senza CGO**).
  - Unico binario statico (`~15–20 MB` immagine Docker, `~8–15 MB` RAM a runtime, avvio istantaneo).
  - Serve sia le API REST/SSE sia gli asset statici della PWA.
- **Database**: **SQLite** in modalita `WAL` (`/data/mwatch.db`).
- **Frontend**: **PWA mobile-first** (React + Vite + Tailwind CSS), installabile su smartphone/desktop.
- **Real-time**: **Server-Sent Events (SSE)** per notificare istantaneamente i match e gli aggiornamenti della stanza (più semplice e robusto di WebSocket dietro Cloudflare Tunnel/Traefik).

## 4. Schema database (SQLite)

```sql
CREATE TABLE users (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    jellyfin_user_id  TEXT NOT NULL UNIQUE,
    seerr_user_id     INTEGER,
    username          TEXT NOT NULL UNIQUE,
    display_name      TEXT NOT NULL,
    created_at        TEXT NOT NULL,
    last_login_at     TEXT NOT NULL
);

CREATE TABLE groups (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT NOT NULL,
    invite_code   TEXT NOT NULL UNIQUE,
    created_by    INTEGER NOT NULL REFERENCES users(id),
    created_at    TEXT NOT NULL
);

CREATE TABLE group_members (
    group_id   INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    joined_at  TEXT NOT NULL,
    PRIMARY KEY (group_id, user_id)
);

CREATE TABLE media_cache (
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

CREATE TABLE shared_watchlist (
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

CREATE TABLE swipe_sessions (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    group_id    INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    mode        TEXT NOT NULL CHECK (mode IN ('instant', 'programmed')),
    status      TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'closed')),
    created_by  INTEGER NOT NULL REFERENCES users(id),
    created_at  TEXT NOT NULL,
    closed_at   TEXT
);

CREATE TABLE swipes (
    session_id  INTEGER NOT NULL REFERENCES swipe_sessions(id) ON DELETE CASCADE,
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    tmdb_id     INTEGER NOT NULL,
    media_type  TEXT NOT NULL DEFAULT 'movie',
    vote        TEXT NOT NULL CHECK (vote IN ('like', 'pass')),
    voted_at    TEXT NOT NULL,
    PRIMARY KEY (session_id, user_id, tmdb_id, media_type)
);

CREATE TABLE matches (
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
```

## 5. API REST & SSE

### Auth
- `POST /api/auth/login` — verifica su Jellyfin `AuthenticateByName`, crea/aggiorna `users`, associa `seerr_user_id` tramite email/username, rilascia cookie `HttpOnly` + `SameSite=Lax` (`30d`).
- `POST /api/auth/logout`
- `GET /api/auth/me`

### Gruppi
- `GET /api/groups` — gruppi dell'utente corrente.
- `POST /api/groups` — crea gruppo (genera `invite_code`).
- `POST /api/groups/join` — entra tramite `invite_code`.
- `GET /api/groups/{id}` — membri, statistiche e sessione attiva.

### Watchlist & Sync
- `GET /api/groups/{id}/watchlist` — film attivi in `shared_watchlist` (arricchiti da `media_cache` + stato catalogo/richiesta).
- `GET /api/groups/{id}/personal-watchlists` — watchlist Seerr dei singoli membri (per import manuale).
- `POST /api/groups/{id}/watchlist/import` — importa manualmente un `tmdb_id` dalla watchlist di un altro membro.
- `DELETE /api/groups/{id}/watchlist/{tmdb_id}` — rimozione manuale.
- `POST /api/groups/{id}/sync` — forza sync immediato (Seerr watchlists + Jellyfin catalogo + stato `Played` + auto-import + auto-rimozione).

### Swipe & Match
- `POST /api/groups/{id}/sessions` — avvia sessione (`mode`: `instant` | `programmed`).
- `GET /api/sessions/{id}/deck` — restituisce le carte ancora non votate dall'utente corrente (mescolate in modo stabile per la sessione, con `origin` e `in_catalog`).
- `POST /api/sessions/{id}/swipe` — registra `{tmdb_id, vote}`; se tutti i membri hanno messo `like`, crea riga in `matches` e pubblica evento SSE `match`.
- `GET /api/sessions/{id}/matches` — storico match della sessione.
- `POST /api/matches/{id}/request-download` — chiamata esplicita (dopo conferma UI): aggiunge a `shared_watchlist` se `origin == 'personal'` e invia `POST /api/v1/request` a Seerr.
- `GET /api/sessions/{id}/events` — stream **SSE** per aggiornamenti real-time (`match`, `sync_complete`, `download_requested`).

### Media proxy (nessuna API key esposta al browser)
- `GET /api/posters/{tmdb_id}` — proxy/cache poster da Jellyfin o TMDB/Seerr.
- `GET /healthz` — health check K3s.

## 6. Integrazioni esterne (solo backend, DNS interno K3s)

| Servizio | Base URL interna | Uso |
|---|---|---|
| **Jellyfin** | `http://jellyfin.media.svc.cluster.local:8096` | Auth utenti, `/Items` (catalogo + `ProviderIds.Tmdb`), `/Users/{uid}/Items` (`UserData.Played`), deep link esterno `https://stream.simogatti.it/web/index.html#!/details?id={itemId}` |
| **Seerr** | `http://seerr.media.svc.cluster.local:5055` | `/api/v1/user` (mapping utenti), `/api/v1/user/{id}/watchlist`, `/api/v1/movie/{tmdbId}` (metadati in italiano), `/api/v1/request` (creazione richiesta con profilo `Best ITA`) |

## 7. Variabili d'ambiente & segreti (Infisical/ESO)

```text
PORT=8080
DB_PATH=/data/mwatch.db
JELLYFIN_URL=http://jellyfin.media.svc.cluster.local:8096
JELLYFIN_PUBLIC_URL=https://stream.simogatti.it
JELLYFIN_API_KEY=<secret>
SEERR_URL=http://seerr.media.svc.cluster.local:5055
SEERR_PUBLIC_URL=https://seerr.simogatti.it
SEERR_API_KEY=<secret>
SESSION_SECRET=<secret>
SYNC_INTERVAL=15m
```

## 8. Deploy K3s previsto (`infra`)

- Namespace: `media`
- Deployment: `replicas: 1`, **`strategy: type: Recreate`** (SQLite), immagine GHCR immutabile.
- Storage: `/srv/mwatch/data` (`hostPath`, `servergatti2`).
- Risorse: `requests: cpu 10m, memory 24Mi` / `limits: memory 128Mi`.
- Esposizione: `https://mwatch.simogatti.it` (wildcard K3s, accesso pubblico con login Jellyfin — senza Cloudflare Access, così è usabile direttamente da tutti i membri del gruppo).

## 9. Milestone MVP

1. **M1 — Skeleton Go + SQLite + Auth Jellyfin**: server Go, migrazioni DB, login/logout/me, `healthz`.
2. **M2 — Sync Engine (Seerr + Jellyfin)**: mapping utenti, fetch catalogo/Played, fetch watchlist, auto-import (`auto_all`) e auto-rimozione (`watched` da tutti).
3. **M3 — Gruppi, Watchlist & Swipe API + SSE**: creazione/join gruppo, deck `instant` / `programmed`, swipe, match real-time, conferma download su Seerr.
4. **M4 — Frontend PWA mobile-first**: login, schermata Watchlist condivisa + import manuale, card swipe con gesti touch, modale Match (*Guarda su Jellyfin* / *Conferma download*).
5. **M5 — Container GHCR + manifest K3s**: Dockerfile multi-stage, deploy su `media`, HTTPRoute `mwatch.simogatti.it`, aggiunta link in Media Hub (`media.simogatti.it`).
