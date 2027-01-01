(() => {
  const state = {
    user: null,
    section: "swipe", // "swipe" | "watchlist" | "matches" | "streaming"
    groups: [],
    group: null,
    members: [],
    session: null,
    deck: [],
    deckTotal: 0,
    deckVoted: 0,
    watchlist: [],
    personalWatchlists: [],
    showImport: false,
    matches: [],
    eventSource: null,
    streaming: null,
    myProvidersDraft: null,
    streamingBusy: false,
  };

  const $app = document.getElementById("app");
  const $modal = document.getElementById("modal-root");
  const $toast = document.getElementById("toast-root");

  function esc(str) {
    return String(str ?? "")
      .replaceAll("&", "&amp;")
      .replaceAll("<", "&lt;")
      .replaceAll(">", "&gt;")
      .replaceAll('"', "&quot;")
      .replaceAll("'", "&#39;");
  }

  function posterUrl(tmdbId) {
    return tmdbId ? `/api/posters/${tmdbId}` : "";
  }

  function providerName(slug) {
    const list = state.streaming?.providers || [];
    const found = list.find((p) => p.slug === slug);
    return found ? found.name : slug;
  }

  function toast(msg) {
    $toast.innerHTML = `<div class="toast">${esc(msg)}</div>`;
    clearTimeout(toast._t);
    toast._t = setTimeout(() => { $toast.innerHTML = ""; }, 2600);
  }

  async function api(path, opts = {}) {
    const res = await fetch(path, {
      credentials: "same-origin",
      headers: { "Content-Type": "application/json", ...(opts.headers || {}) },
      ...opts,
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    return data;
  }

  const trailerCache = new Map();
  async function loadTrailerForTopCard(tmdbId) {
    if (!tmdbId) return;
    let info = trailerCache.get(tmdbId);
    if (info === undefined) {
      try {
        info = await api(`/api/trailers/${tmdbId}`);
      } catch {
        info = { key: "" };
      }
      trailerCache.set(tmdbId, info);
    }
    if (!info || !info.key) return;
    const slot = document.querySelector(`.swipe-card.top[data-tmdb="${tmdbId}"] .trailer-slot`);
    if (!slot || slot.dataset.loaded === "1") return;
    slot.dataset.loaded = "1";
    slot.innerHTML = `<div class="swipe-trailer-wrap"><iframe class="swipe-trailer" src="https://www.youtube-nocookie.com/embed/${encodeURIComponent(info.key)}?rel=0&modestbranding=1&playsinline=1" allow="autoplay; encrypted-media; picture-in-picture" allowfullscreen></iframe></div>`;
  }

  let lobbyPoll = null;
  function stopLobbyPoll() {
    if (lobbyPoll) {
      clearInterval(lobbyPoll);
      lobbyPoll = null;
    }
  }
  function startLobbyPoll() {
    stopLobbyPoll();
    lobbyPoll = setInterval(async () => {
      if (!state.group || state.section !== "swipe" || $modal.innerHTML) return;
      try {
        const data = await api(`/api/groups/${state.group.id}`);
        const prev = state.session;
        const next = data.active_session || null;
        if (!prev && next) {
          state.session = next;
          connectSSE(next.id);
          if (next.status === "active") await loadDeck();
          render();
        } else if (prev && !next) {
          state.session = null;
          state.deck = [];
          closeSSE();
          render();
        } else if (prev && next && (prev.status !== next.status || prev.id !== next.id || (prev.participant_ids || []).length !== (next.participant_ids || []).length)) {
          state.session = next;
          if (next.status === "active") {
            stopLobbyPoll();
            await loadDeck();
          }
          render();
        }
      } catch {}
    }, 2500);
  }

  function closeSSE() {
    if (state.eventSource) {
      state.eventSource.close();
      state.eventSource = null;
    }
  }

  function connectSSE(sessionId) {
    closeSSE();
    if (!sessionId) return;
    const es = new EventSource(`/api/sessions/${sessionId}/events`);
    es.addEventListener("participant_joined", (ev) => {
      try { state.session = JSON.parse(ev.data); render(); } catch {}
    });
    es.addEventListener("session_started", async (ev) => {
      try { state.session = JSON.parse(ev.data); await loadDeck(); render(); } catch {}
    });
    es.addEventListener("session_closed", () => {
      state.session = null; state.deck = []; state.deckTotal = 0; state.deckVoted = 0;
      closeSSE(); render();
    });
    es.addEventListener("match", (ev) => {
      try { const m = JSON.parse(ev.data); loadMatches(); showMatchModal(m); } catch {}
    });
    es.addEventListener("download_requested", async () => {
      await Promise.all([loadMatches(), loadWatchlist()]);
      toast("Download richiesto su Seerr");
      render();
    });
    state.eventSource = es;
  }

  function mediaBadge(origin, inCatalog, status) {
    if (status === "requested") return `<span class="badge badge-purple">Richiesto</span>`;
    if (inCatalog || origin === "catalog") return `<span class="badge badge-ok">Catalogo</span>`;
    if (origin === "shared") return `<span class="badge badge-warn">Condivisa</span>`;
    return `<span class="badge badge-info">Personale</span>`;
  }

  async function init() {
    if ("serviceWorker" in navigator) navigator.serviceWorker.register("/sw.js").catch(() => {});
    document.addEventListener("keydown", (e) => {
      if (!state.group || state.section !== "swipe" || !state.session || state.session.status !== "active") return;
      if ($modal.innerHTML) return;
      if (e.key === "ArrowRight") doSwipe("like");
      if (e.key === "ArrowLeft") doSwipe("pass");
    });
    try {
      const me = await api("/api/auth/me");
      state.user = me.user;
      await Promise.all([loadGroups(), loadStreaming()]);
      if (state.groups.length === 1) await selectGroup(state.groups[0].id, false);
    } catch {
      state.user = null;
    }
    render();
  }

  async function loadGroups() {
    const data = await api("/api/groups");
    state.groups = data.groups || [];
    if (state.group && !state.groups.find((g) => g.id === state.group.id)) state.group = null;
  }

  async function loadStreaming() {
    try {
      const data = await api("/api/streaming/status");
      state.streaming = data;
      const me = (data.users || []).find((u) => u.user_id === state.user?.id);
      if (state.myProvidersDraft === null) {
        state.myProvidersDraft = new Set(me?.providers || []);
      }
    } catch {}
  }

  async function selectGroup(groupId, switchTab = true) {
    const data = await api(`/api/groups/${groupId}`);
    state.group = data.group;
    state.members = data.members || [];
    state.session = data.active_session || null;
    if (switchTab) state.section = "swipe";
    await Promise.all([loadWatchlist(), loadMatches()]);
    if (state.session) {
      connectSSE(state.session.id);
      if (state.session.status === "active") await loadDeck();
    } else {
      state.deck = [];
      closeSSE();
    }
    render();
  }

  async function loadWatchlist() {
    if (!state.group) return;
    const data = await api(`/api/groups/${state.group.id}/watchlist`);
    state.watchlist = data.items || [];
  }

  async function loadPersonalWatchlists() {
    if (!state.group) return;
    const data = await api(`/api/groups/${state.group.id}/personal-watchlists`);
    state.personalWatchlists = data.watchlists || [];
  }

  async function loadDeck() {
    if (!state.session) return;
    const data = await api(`/api/sessions/${state.session.id}/deck`);
    state.deck = data.cards || [];
    state.deckTotal = data.total || 0;
    state.deckVoted = data.voted || 0;
  }

  async function loadMatches() {
    if (!state.session) { state.matches = []; return; }
    const data = await api(`/api/sessions/${state.session.id}/matches`);
    state.matches = data.matches || [];
  }

  function showMatchModal(match) {
    const isCatalog = match.origin === "catalog" || match.in_catalog;
    const img = posterUrl(match.tmdb_id);
    $modal.innerHTML = `
      <div class="modal-backdrop" id="match-backdrop">
        <div class="modal">
          <div class="row">
            ${img ? `<img class="item-poster" src="${esc(img)}" alt="" />` : ""}
            <div class="stack-sm grow">
              <span class="badge badge-ok" style="width:fit-content">Match</span>
              <h2>${esc(match.title)}</h2>
              ${match.year ? `<span class="tiny mono">${esc(match.year)}</span>` : ""}
            </div>
          </div>
          ${
            isCatalog && match.jellyfin_url
              ? `<a class="btn btn-like" href="${esc(match.jellyfin_url)}" target="_blank" rel="noopener">Guarda su Jellyfin</a>`
              : match.action_taken === "download_requested"
              ? `<span class="muted">Download già richiesto su Seerr.</span>`
              : `<button class="btn btn-primary" id="btn-confirm-dl">Scarica via Seerr (Best ITA)</button>`
          }
          <button class="btn btn-ghost" id="btn-close-modal">Chiudi</button>
        </div>
      </div>
    `;
    document.getElementById("btn-close-modal").onclick = () => { $modal.innerHTML = ""; };
    document.getElementById("match-backdrop").onclick = (e) => {
      if (e.target.id === "match-backdrop") $modal.innerHTML = "";
    };
    const dlBtn = document.getElementById("btn-confirm-dl");
    if (dlBtn) {
      dlBtn.onclick = async () => {
        dlBtn.disabled = true;
        try {
          await api(`/api/matches/${match.id}/request-download`, { method: "POST" });
          $modal.innerHTML = "";
          await Promise.all([loadMatches(), loadWatchlist()]);
          toast("Richiesta inviata a Seerr");
          render();
        } catch (err) {
          toast(err.message);
          dlBtn.disabled = false;
        }
      };
    }
  }

  async function doSwipe(vote) {
    const card = state.deck[0];
    if (!card || !state.session || state.session.status !== "active") return;
    state.deck.shift();
    state.deckVoted++;
    render();
    try {
      const res = await api(`/api/sessions/${state.session.id}/swipe`, {
        method: "POST",
        body: JSON.stringify({ tmdb_id: card.tmdb_id, vote, origin: card.origin }),
      });
      if (res.matched && res.match) {
        await loadMatches();
        showMatchModal(res.match);
      }
    } catch (err) {
      state.deck.unshift(card);
      state.deckVoted = Math.max(0, state.deckVoted - 1);
      toast(err.message);
      render();
    }
  }

  function bindSwipeGestures() {
    const el = document.querySelector(".swipe-card.top");
    if (!el) return;
    const likeStamp = el.querySelector(".stamp-like");
    const passStamp = el.querySelector(".stamp-pass");
    let startX = 0, dx = 0, dragging = false;

    el.addEventListener("pointerdown", (e) => {
      dragging = true; startX = e.clientX; dx = 0;
      el.classList.add("dragging"); el.setPointerCapture(e.pointerId);
    });
    el.addEventListener("pointermove", (e) => {
      if (!dragging) return;
      dx = e.clientX - startX;
      el.style.transform = `translateX(${dx}px) rotate(${dx / 18}deg)`;
      const ratio = Math.min(1, Math.abs(dx) / 90);
      likeStamp.style.opacity = dx > 10 ? ratio : 0;
      passStamp.style.opacity = dx < -10 ? ratio : 0;
    });
    el.addEventListener("pointerup", () => {
      if (!dragging) return;
      dragging = false; el.classList.remove("dragging");
      if (dx > 95) {
        el.style.transform = "translateX(140%) rotate(18deg)";
        el.style.opacity = "0";
        setTimeout(() => doSwipe("like"), 140);
      } else if (dx < -95) {
        el.style.transform = "translateX(-140%) rotate(-18deg)";
        el.style.opacity = "0";
        setTimeout(() => doSwipe("pass"), 140);
      } else {
        el.style.transform = "";
        likeStamp.style.opacity = 0;
        passStamp.style.opacity = 0;
      }
    });
  }

  function renderLogin() {
    $app.innerHTML = `
      <div class="login-page">
        <div class="login-box stack">
          <div class="row" style="justify-content:center;gap:10px">
            <img src="/icon.svg" alt="mwatch" style="width:32px;height:32px" />
            <span style="font-size:1.5rem;font-weight:700;letter-spacing:-0.02em">mwatch</span>
            <span class="sidebar-tag">arr</span>
          </div>
          <form id="login-form" class="panel stack">
            <div class="stack-sm">
              <label class="tiny">Username Jellyfin</label>
              <input id="login-user" type="text" placeholder="Username" autocomplete="username" required />
            </div>
            <div class="stack-sm">
              <label class="tiny">Password</label>
              <input id="login-pass" type="password" placeholder="Password" autocomplete="current-password" />
            </div>
            <button class="btn btn-primary" type="submit">Accedi</button>
          </form>
        </div>
      </div>
    `;
    document.getElementById("login-form").onsubmit = async (e) => {
      e.preventDefault();
      try {
        const username = document.getElementById("login-user").value;
        const password = document.getElementById("login-pass").value;
        const data = await api("/api/auth/login", { method: "POST", body: JSON.stringify({ username, password }) });
        state.user = data.user;
        state.myProvidersDraft = null;
        await Promise.all([loadGroups(), loadStreaming()]);
        if (state.groups.length === 1) await selectGroup(state.groups[0].id, false);
        render();
      } catch {
        toast("Credenziali non valide");
      }
    };
  }

  function renderGroupsPicker() {
    const list = state.groups.length
      ? state.groups
          .map(
            (g) => `
          <div class="panel row-between">
            <div class="stack-sm">
              <strong>${esc(g.name)}</strong>
              <span class="tiny">Codice <code class="invite" data-copy="${esc(g.invite_code)}">${esc(g.invite_code)}</code></span>
            </div>
            <button class="btn btn-primary btn-sm" data-open-group="${g.id}">Apri</button>
          </div>`
          )
          .join("")
      : `<div class="panel empty"><p>Nessun gruppo configurato.</p></div>`;

    return `
      <div class="content content-narrow">
        ${list}
        <form id="create-group-form" class="panel stack">
          <h3>Nuovo gruppo</h3>
          <div class="row">
            <input id="new-group-name" type="text" placeholder="Nome gruppo" required />
            <button class="btn btn-primary" type="submit">Crea</button>
          </div>
        </form>
        <form id="join-group-form" class="panel stack">
          <h3>Entra con codice</h3>
          <div class="row">
            <input id="join-code" type="text" placeholder="Codice invito" required />
            <button class="btn btn-ghost" type="submit">Entra</button>
          </div>
        </form>
      </div>
    `;
  }

  function renderSwipeSection() {
    if (!state.group) return renderGroupsPicker();
    let inner = "";
    if (!state.session) {
      inner = `
        <div class="panel stack">
          <div class="panel-header" style="margin-bottom:0">
            <span class="panel-title">Nuova sessione · ${esc(state.group.name)}</span>
            <code class="invite" id="copy-invite">${esc(state.group.invite_code)}</code>
          </div>
          <div class="mode-grid">
            <button class="mode-card" id="start-programmed">
              <strong>Programmed</strong>
              <span>Watchlist condivisa + catalogo</span>
            </button>
            <button class="mode-card" id="start-instant">
              <strong>Instant</strong>
              <span>Solo catalogo locale</span>
            </button>
          </div>
        </div>
      `;
    } else if (state.session.status === "waiting") {
      const joined = new Set(state.session.participant_ids || []);
      const meJoined = joined.has(state.user.id);
      const rows = state.members
        .map((m) => {
          const ok = joined.has(m.id);
          return `
            <div class="member-pill">
              <strong>${esc(m.display_name)}</strong>
              <span class="badge ${ok ? "badge-ok" : "badge-muted"}"><span class="dot"></span>${ok ? "Pronto" : "In attesa"}</span>
            </div>`;
        })
        .join("");
      inner = `
        <div class="panel stack">
          <div class="row-between">
            <h3>Lobby · ${esc(state.session.mode)}</h3>
            <span class="tiny mono">${joined.size}/${state.members.length}</span>
          </div>
          <div class="stack-sm">${rows}</div>
          ${meJoined ? `<p class="muted" style="text-align:center">In attesa che tutti si uniscano…</p>` : `<button class="btn btn-primary" id="btn-join-session">Partecipa</button>`}
          <button class="btn btn-ghost btn-sm" id="btn-cancel-session">Annulla</button>
        </div>
      `;
    } else {
      const card = state.deck[0];
      const next = state.deck[1];
      const pct = state.deckTotal > 0 ? Math.min(100, Math.round((state.deckVoted / state.deckTotal) * 100)) : 0;
      if (!card) {
        inner = `
          <div class="panel empty">
            <h3>Mazzo completato</h3>
            <div class="mode-grid" style="width:100%">
              <button class="mode-card" id="start-programmed"><strong>Programmed</strong><span>Nuova sessione</span></button>
              <button class="mode-card" id="start-instant"><strong>Instant</strong><span>Solo catalogo</span></button>
            </div>
          </div>
        `;
      } else {
        const renderCard = (c, isTop) => {
          const img = posterUrl(c.tmdb_id);
          return `
            <div class="swipe-card ${isTop ? "top" : ""}" data-tmdb="${c.tmdb_id}" style="${isTop ? "" : "transform:scale(0.95) translateY(10px);opacity:0.5;pointer-events:none"}">
              ${isTop ? `<div class="stamp stamp-like">LIKE</div><div class="stamp stamp-pass">PASS</div>` : ""}
              <div class="poster-fallback">${esc(c.title)}</div>
              ${img ? `<img class="swipe-poster" src="${esc(img)}" alt="" draggable="false" onerror="this.style.display='none'" />` : ""}
              ${isTop ? `<div class="trailer-slot"></div>` : ""}
              <div class="swipe-scrim">
                <div class="row">${mediaBadge(c.origin, c.in_catalog, "")}<span class="tiny mono">${c.year ? esc(c.year) : ""}${c.runtime_minutes ? ` · ${c.runtime_minutes}m` : ""}</span></div>
                <div class="swipe-title">${esc(c.title)}</div>
                ${c.overview ? `<p class="swipe-overview">${esc(c.overview)}</p>` : ""}
              </div>
            </div>`;
        };
        inner = `
          <div class="stack-sm">
            <div class="row-between">
              <span class="tiny"><strong>${esc(state.session.mode)}</strong> · <span class="mono">${state.deckVoted}/${state.deckTotal}</span></span>
              <button class="btn btn-ghost btn-sm" id="btn-cancel-session">Chiudi</button>
            </div>
            <div class="progress-track"><div class="progress-fill" style="width:${pct}%"></div></div>
          </div>
          <div class="deck-stage">
            ${next ? renderCard(next, false) : ""}
            ${renderCard(card, true)}
          </div>
          <div class="swipe-actions">
            <button class="btn btn-pass" id="btn-pass">Pass</button>
            <button class="btn btn-like" id="btn-like">Like</button>
          </div>
        `;
      }
    }
    return `<div class="content content-narrow">${inner}</div>`;
  }

  function renderWatchlistSection() {
    if (!state.group) return renderGroupsPicker();
    const items = state.watchlist.length
      ? state.watchlist
          .map(
            (it) => `
          <div class="panel row">
            <img class="item-poster" src="${esc(posterUrl(it.tmdb_id))}" alt="" onerror="this.style.visibility='hidden'" />
            <div class="stack-sm grow">
              <strong>${esc(it.title)}</strong>
              <div class="row-wrap">
                ${mediaBadge(it.source, it.in_catalog, it.status)}
                ${it.year ? `<span class="tiny mono">${esc(it.year)}</span>` : ""}
              </div>
              <div class="row" style="margin-top:4px">
                ${it.in_catalog && it.jellyfin_url ? `<a class="btn btn-like btn-sm" href="${esc(it.jellyfin_url)}" target="_blank" rel="noopener">Guarda</a>` : ""}
                <button class="btn btn-ghost btn-sm" data-rm="${it.tmdb_id}">Rimuovi</button>
              </div>
            </div>
          </div>`
          )
          .join("")
      : `<div class="panel empty"><p>Watchlist condivisa vuota.</p></div>`;

    const importBlock = state.showImport
      ? state.personalWatchlists
          .map(
            (pw) => `
          <div class="panel stack">
            <strong>${esc(pw.display_name)}</strong>
            ${
              pw.items.length
                ? pw.items.map((i) => `<div class="row-between"><span class="grow">${esc(i.title || `TMDB ${i.tmdb_id}`)}</span><button class="btn btn-primary btn-sm" data-import="${i.tmdb_id}">Importa</button></div>`).join("")
                : `<span class="tiny">Nessun film</span>`
            }
          </div>`
          )
          .join("")
      : "";

    return `
      <div class="content">
        <div class="row-between">
          <span class="muted">${state.watchlist.length} titoli · ${esc(state.group.name)}</span>
          <div class="row">
            <button class="btn btn-ghost btn-sm" id="btn-sync">Sync</button>
            <button class="btn btn-primary btn-sm" id="btn-toggle-import">${state.showImport ? "Chiudi" : "Importa"}</button>
          </div>
        </div>
        ${importBlock}
        <div class="stack">${items}</div>
      </div>
    `;
  }

  function renderMatchesSection() {
    if (!state.group) return renderGroupsPicker();
    const list = state.matches.length
      ? state.matches
          .map(
            (m) => `
          <div class="panel row">
            <img class="item-poster" src="${esc(posterUrl(m.tmdb_id))}" alt="" onerror="this.style.visibility='hidden'" />
            <div class="stack-sm grow">
              <strong>${esc(m.title)}</strong>
              <div class="row">${mediaBadge(m.origin, m.in_catalog, m.action_taken === "download_requested" ? "requested" : "")}</div>
              <div class="row" style="margin-top:4px">
                ${
                  m.in_catalog && m.jellyfin_url
                    ? `<a class="btn btn-like btn-sm" href="${esc(m.jellyfin_url)}" target="_blank" rel="noopener">Guarda</a>`
                    : m.action_taken === "download_requested"
                    ? `<span class="tiny">Richiesto</span>`
                    : `<button class="btn btn-primary btn-sm" data-dl="${m.id}">Scarica</button>`
                }
              </div>
            </div>
          </div>`
          )
          .join("")
      : `<div class="panel empty"><p>Nessun match nella sessione corrente.</p></div>`;
    return `<div class="content content-narrow">${list}</div>`;
  }

  function renderStreamingSection() {
    const s = state.streaming;
    if (!s) {
      return `<div class="content"><div class="panel empty"><p>Caricamento Streaming Sync…</p></div></div>`;
    }
    const integ = s.integrations || {};
    const settings = s.settings || { mode: "dry_run", region: "IT" };
    const users = s.users || [];
    const inter = s.intersection || [];
    const pending = s.pending_items || [];
    const managed = s.managed_items || [];
    const excluded = s.excluded_items || [];
    const events = s.events || [];
    const me = users.find((u) => u.user_id === state.user?.id);
    const draft = state.myProvidersDraft || new Set(me?.providers || []);

    const pendingDel = pending.filter((x) => x.pending_action === "delete_unmonitor").length;
    const pendingReadd = pending.filter((x) => x.pending_action === "readd").length;
    const canScan = integ.tmdb && (integ.radarr || integ.sonarr);

    const pills = (s.providers || [])
      .map(
        (p) => `
      <button type="button" class="provider-pill ${draft.has(p.slug) ? "selected" : ""}" data-provider="${esc(p.slug)}">
        <span class="p-dot" style="background:${esc(p.color)}"></span>
        <span>${esc(p.name)}</span>
      </button>`
      )
      .join("");

    const userRows = users
      .map((u) => {
        const status = !u.configured
          ? `<span class="badge badge-muted">Non configurato · escluso</span>`
          : u.providers.length === 0
          ? `<span class="badge badge-danger">0 abbonamenti · incluso</span>`
          : u.providers.map((p) => `<span class="badge badge-info">${esc(providerName(p))}</span>`).join(" ");
        return `
          <tr>
            <td><strong>${esc(u.display_name)}</strong></td>
            <td><div class="row-wrap">${status}</div></td>
          </tr>`;
      })
      .join("");

    const pendingRows = pending.length
      ? pending
          .map(
            (it) => `
          <tr>
            <td><strong>${esc(it.title)}</strong> ${it.year ? `<span class="tiny mono">(${esc(it.year)})</span>` : ""}</td>
            <td><span class="badge badge-muted mono">${esc(it.media_type)}</span></td>
            <td>${it.pending_action === "delete_unmonitor" ? `<span class="badge badge-warn">delete-unmonitor</span>` : `<span class="badge badge-ok">re-add</span>`}</td>
            <td><div class="row-wrap">${(it.matched_providers || []).map((p) => `<span class="badge badge-info">${esc(providerName(p))}</span>`).join("") || `<span class="tiny">nessuna</span>`}</div></td>
            <td style="text-align:right;white-space:nowrap">
              <button class="btn btn-ghost btn-sm" data-exclude-type="${esc(it.media_type)}" data-exclude-id="${it.arr_id}" data-exclude-season="${it.season_number || 0}" data-exclude-val="1">Escludi</button>
              <button class="btn ${it.pending_action === "delete_unmonitor" ? "btn-danger" : "btn-like"} btn-sm" data-apply-type="${esc(it.media_type)}" data-apply-id="${it.arr_id}" data-apply-season="${it.season_number || 0}">Applica</button>
            </td>
          </tr>`
          )
          .join("")
      : `<tr><td colspan="5" class="muted" style="text-align:center;padding:18px">Nessuna azione in attesa.</td></tr>`;

    const excludedRows = excluded.length
      ? excluded
          .map(
            (it) => `
          <tr>
            <td><strong>${esc(it.title)}</strong> ${it.year ? `<span class="tiny mono">(${esc(it.year)})</span>` : ""}</td>
            <td><span class="badge badge-muted mono">${esc(it.media_type)}</span></td>
            <td><div class="row-wrap">${(it.matched_providers || []).map((p) => `<span class="badge badge-info">${esc(providerName(p))}</span>`).join("") || `<span class="tiny">—</span>`}</div></td>
            <td style="text-align:right">
              <button class="btn btn-ghost btn-sm" data-exclude-type="${esc(it.media_type)}" data-exclude-id="${it.arr_id}" data-exclude-season="${it.season_number || 0}" data-exclude-val="0">Rimuovi</button>
            </td>
          </tr>`
          )
          .join("")
      : `<tr><td colspan="4" class="muted" style="text-align:center;padding:16px">Nessun titolo escluso.</td></tr>`;

    const managedRows = managed.length
      ? managed
          .map(
            (it) => `
          <tr>
            <td><strong>${esc(it.title)}</strong> ${it.year ? `<span class="tiny mono">(${esc(it.year)})</span>` : ""}</td>
            <td><span class="badge badge-muted mono">${esc(it.media_type)}</span></td>
            <td><div class="row-wrap">${(it.matched_providers || []).map((p) => `<span class="badge badge-info">${esc(providerName(p))}</span>`).join("") || `<span class="tiny">uscito da tutte</span>`}</div></td>
            <td style="text-align:right;white-space:nowrap">
              <button class="btn btn-ghost btn-sm" data-release-type="${esc(it.media_type)}" data-release-id="${it.arr_id}" data-release-season="${it.season_number || 0}">Togli da sync</button>
            </td>
          </tr>`
          )
          .join("")
      : `<tr><td colspan="4" class="muted" style="text-align:center;padding:16px">Nessun titolo gestito da Streaming Sync.</td></tr>`;

    const eventRows = events.length
      ? events
          .slice(0, 12)
          .map(
            (ev) => `
          <tr>
            <td class="tiny mono">${esc((ev.created_at || "").replace("T", " ").slice(0, 16))}</td>
            <td><span class="badge ${ev.status === "error" ? "badge-danger" : ev.status === "dry_run" ? "badge-warn" : "badge-ok"}">${esc(ev.action)}</span></td>
            <td class="tiny">${esc(ev.title || "—")}</td>
            <td class="tiny">${esc(ev.message || "")}</td>
          </tr>`
          )
          .join("")
      : `<tr><td colspan="4" class="muted" style="text-align:center;padding:16px">Nessun evento registrato.</td></tr>`;

    return `
      <div class="content">
        <div class="grid-stats">
          <div class="stat-card">
            <span class="stat-label">Intersezione (I)</span>
            <span class="stat-value">${inter.length}</span>
          </div>
          <div class="stat-card">
            <span class="stat-label">Delete-Unmonitor</span>
            <span class="stat-value" style="color:var(--accent)">${pendingDel}</span>
          </div>
          <div class="stat-card">
            <span class="stat-label">Re-Add</span>
            <span class="stat-value" style="color:var(--ok)">${pendingReadd}</span>
          </div>
          <div class="stat-card">
            <span class="stat-label">Gestiti da Sync</span>
            <span class="stat-value">${managed.length}</span>
          </div>
        </div>

        <div class="panel stack">
          <div class="row-between" style="flex-wrap:wrap">
            <div class="row-wrap">
              <span class="badge ${integ.radarr ? "badge-ok" : "badge-danger"}"><span class="dot"></span>Radarr</span>
              <span class="badge ${integ.sonarr ? "badge-ok" : "badge-danger"}"><span class="dot"></span>Sonarr</span>
              <span class="badge ${integ.tmdb ? "badge-ok" : "badge-danger"}"><span class="dot"></span>TMDB</span>
              <span class="tiny mono">region=${esc(settings.region)}</span>
            </div>
            <div class="row-wrap">
              <div class="segmented">
                <button class="seg-btn ${settings.mode === "dry_run" ? "active" : ""}" data-mode="dry_run">Dry Run</button>
                <button class="seg-btn ${settings.mode === "manual" ? "active" : ""}" data-mode="manual">Manuale</button>
                <button class="seg-btn ${settings.mode === "auto" ? "active" : ""}" data-mode="auto">Auto</button>
              </div>
              <button class="btn btn-primary btn-sm" id="btn-scan-streaming" ${!canScan || state.streamingBusy ? "disabled" : ""}>${state.streamingBusy ? "Scansione…" : "Scansiona"}</button>
            </div>
          </div>
          ${!canScan ? `<p class="tiny">Imposta <code>RADARR_API_KEY</code>, <code>SONARR_API_KEY</code> e <code>TMDB_API_KEY</code> nel Deployment di <code>mwatch</code> per attivare la scansione live.</p>` : ""}
        </div>

        <div class="panel stack">
          <div class="panel-header" style="margin-bottom:0">
            <span class="panel-title">Le mie piattaforme</span>
            <span class="badge ${me?.configured ? "badge-ok" : "badge-muted"}">${me?.configured ? `Configurato (${me.providers.length})` : "Non ancora configurato"}</span>
          </div>
          <div class="provider-grid">${pills}</div>
          <div class="row-between" style="flex-wrap:wrap">
            <span class="tiny">Salvare con 0 servizi ti include comunque nell'intersezione (risultato vuoto).</span>
            <button class="btn btn-primary btn-sm" id="btn-save-providers">Salva preferenze</button>
          </div>
        </div>

        <div class="panel">
          <div class="panel-header">
            <span class="panel-title">Intersezione utenti</span>
            <div class="row-wrap">${inter.length ? inter.map((p) => `<span class="badge badge-warn">${esc(providerName(p))}</span>`).join("") : `<span class="badge badge-muted">Vuota</span>`}</div>
          </div>
          <div class="table-wrap">
            <table class="arr-table">
              <thead><tr><th>Utente</th><th>Piattaforme</th></tr></thead>
              <tbody>${userRows}</tbody>
            </table>
          </div>
        </div>

        <div class="panel">
          <div class="panel-header">
            <span class="panel-title">Azioni in attesa</span>
            ${pending.length ? `<button class="btn btn-primary btn-sm" id="btn-apply-all">Applica tutte (${pending.length})</button>` : ""}
          </div>
          <div class="table-wrap">
            <table class="arr-table">
              <thead><tr><th>Titolo</th><th>Tipo</th><th>Azione</th><th>Provider</th><th></th></tr></thead>
              <tbody>${pendingRows}</tbody>
            </table>
          </div>
        </div>

        <div class="panel">
          <div class="panel-header"><span class="panel-title">Esclusi (${excluded.length})</span></div>
          <div class="table-wrap">
            <table class="arr-table">
              <thead><tr><th>Titolo</th><th>Tipo</th><th>Provider</th><th></th></tr></thead>
              <tbody>${excludedRows}</tbody>
            </table>
          </div>
        </div>

        <div class="panel">
          <div class="panel-header"><span class="panel-title">Titoli gestiti da sync</span></div>
          <div class="table-wrap">
            <table class="arr-table">
              <thead><tr><th>Titolo</th><th>Tipo</th><th>Provider</th><th>Stato</th></tr></thead>
              <tbody>${managedRows}</tbody>
            </table>
          </div>
        </div>

        <div class="panel">
          <div class="panel-header"><span class="panel-title">Log attività</span></div>
          <div class="table-wrap">
            <table class="arr-table">
              <thead><tr><th>Data</th><th>Azione</th><th>Titolo</th><th>Dettaglio</th></tr></thead>
              <tbody>${eventRows}</tbody>
            </table>
          </div>
        </div>
      </div>
    `;
  }

  function renderMain() {
    const titles = {
      swipe: state.group ? `Swipe · ${state.group.name}` : "Gruppi",
      watchlist: "Watchlist Condivisa",
      matches: "Match",
      streaming: "Streaming Sync",
    };
    const matchCount = state.matches.length;
    const pendingCount = state.streaming?.pending_items?.length || 0;

    let body = "";
    if (state.section === "swipe") body = renderSwipeSection();
    else if (state.section === "watchlist") body = renderWatchlistSection();
    else if (state.section === "matches") body = renderMatchesSection();
    else body = renderStreamingSection();

    $app.innerHTML = `
      <div class="arr-shell">
        <aside class="sidebar">
          <div class="sidebar-brand">
            <img src="/icon.svg" alt="" />
            <span>mwatch</span>
            <span class="sidebar-tag">arr</span>
          </div>
          <nav class="sidebar-nav">
            <button class="side-btn ${state.section === "swipe" ? "active" : ""}" data-nav="swipe">
              <span>Swipe</span>
            </button>
            <button class="side-btn ${state.section === "watchlist" ? "active" : ""}" data-nav="watchlist">
              <span>Watchlist</span>
            </button>
            <button class="side-btn ${state.section === "matches" ? "active" : ""}" data-nav="matches">
              <span>Match</span>
              ${matchCount ? `<span class="badge badge-ok mono">${matchCount}</span>` : ""}
            </button>
            <button class="side-btn ${state.section === "streaming" ? "active" : ""}" data-nav="streaming">
              <span>Streaming Sync</span>
              ${pendingCount ? `<span class="badge badge-warn mono">${pendingCount}</span>` : ""}
            </button>
          </nav>
          <div class="sidebar-footer">
            <div class="user-chip"><span class="user-dot"></span><span>${esc(state.user.display_name)}</span></div>
            ${state.group ? `<button class="btn btn-ghost btn-sm" id="btn-switch-group">Cambia gruppo</button>` : ""}
            <button class="btn btn-ghost btn-sm" id="btn-logout">Esci</button>
          </div>
        </aside>

        <div class="main-area">
          <header class="header-bar">
            <div class="header-title">
              <h1>${esc(titles[state.section])}</h1>
            </div>
            <div class="row">
              ${state.group && state.section !== "streaming" ? `<code class="invite" id="header-invite">${esc(state.group.invite_code)}</code>` : ""}
            </div>
          </header>
          ${body}
        </div>
      </div>

      <nav class="mobile-nav">
        <div class="mobile-nav-inner">
          <button class="mob-btn ${state.section === "swipe" ? "active" : ""}" data-nav="swipe">Swipe</button>
          <button class="mob-btn ${state.section === "watchlist" ? "active" : ""}" data-nav="watchlist">Watchlist</button>
          <button class="mob-btn ${state.section === "matches" ? "active" : ""}" data-nav="matches">Match${matchCount ? ` (${matchCount})` : ""}</button>
          <button class="mob-btn ${state.section === "streaming" ? "active" : ""}" data-nav="streaming">Streaming</button>
        </div>
      </nav>
    `;

    // Global nav handlers
    document.querySelectorAll("[data-nav]").forEach((btn) => {
      btn.onclick = async () => {
        state.section = btn.dataset.nav;
        if (state.section === "watchlist" && state.group) await loadWatchlist();
        if (state.section === "matches" && state.group) await loadMatches();
        if (state.section === "streaming") { state.myProvidersDraft = null; await loadStreaming(); }
        render();
      };
    });
    const logoutBtn = document.getElementById("btn-logout");
    if (logoutBtn) logoutBtn.onclick = async () => {
      await api("/api/auth/logout", { method: "POST" });
      state.user = null; state.group = null; state.streaming = null; state.myProvidersDraft = null;
      closeSSE(); stopLobbyPoll(); render();
    };
    const switchBtn = document.getElementById("btn-switch-group");
    if (switchBtn) switchBtn.onclick = () => { state.group = null; state.section = "swipe"; closeSSE(); render(); };
    const headerInvite = document.getElementById("header-invite");
    if (headerInvite) headerInvite.onclick = () => { navigator.clipboard?.writeText(state.group.invite_code); toast("Codice copiato"); };

    // Group picker handlers
    document.querySelectorAll("[data-open-group]").forEach((btn) => {
      btn.onclick = () => selectGroup(Number(btn.dataset.openGroup));
    });
    document.querySelectorAll("[data-copy]").forEach((el) => {
      el.onclick = () => { navigator.clipboard?.writeText(el.dataset.copy); toast("Codice copiato"); };
    });
    const cgForm = document.getElementById("create-group-form");
    if (cgForm) cgForm.onsubmit = async (e) => {
      e.preventDefault();
      const name = document.getElementById("new-group-name").value;
      const data = await api("/api/groups", { method: "POST", body: JSON.stringify({ name }) });
      await loadGroups();
      await selectGroup(data.group.id);
    };
    const jgForm = document.getElementById("join-group-form");
    if (jgForm) jgForm.onsubmit = async (e) => {
      e.preventDefault();
      try {
        const invite_code = document.getElementById("join-code").value;
        const data = await api("/api/groups/join", { method: "POST", body: JSON.stringify({ invite_code }) });
        await loadGroups();
        await selectGroup(data.group.id);
      } catch { toast("Codice non trovato"); }
    };

    // Swipe & session handlers
    const copyInv = document.getElementById("copy-invite");
    if (copyInv) copyInv.onclick = () => { navigator.clipboard?.writeText(state.group.invite_code); toast("Codice copiato"); };
    const startSession = async (mode) => {
      const data = await api(`/api/groups/${state.group.id}/sessions`, { method: "POST", body: JSON.stringify({ mode }) });
      state.session = data.session;
      connectSSE(state.session.id);
      if (state.session.status === "active") await loadDeck();
      await loadMatches();
      render();
    };
    const sp = document.getElementById("start-programmed");
    if (sp) sp.onclick = () => startSession("programmed");
    const si = document.getElementById("start-instant");
    if (si) si.onclick = () => startSession("instant");
    const joinBtn = document.getElementById("btn-join-session");
    if (joinBtn) joinBtn.onclick = async () => {
      const data = await api(`/api/sessions/${state.session.id}/join`, { method: "POST" });
      state.session = data.session;
      if (state.session.status === "active") await loadDeck();
      render();
    };
    const cancelBtn = document.getElementById("btn-cancel-session");
    if (cancelBtn) cancelBtn.onclick = async () => {
      await api(`/api/sessions/${state.session.id}/close`, { method: "POST" });
      state.session = null; state.deck = []; closeSSE(); render();
    };
    const bp = document.getElementById("btn-pass");
    if (bp) bp.onclick = () => doSwipe("pass");
    const bl = document.getElementById("btn-like");
    if (bl) bl.onclick = () => doSwipe("like");

    // Watchlist & match handlers
    const syncBtn = document.getElementById("btn-sync");
    if (syncBtn) syncBtn.onclick = async () => {
      syncBtn.disabled = true;
      try {
        const r = await api(`/api/groups/${state.group.id}/sync`, { method: "POST" });
        await loadWatchlist();
        toast(`+${r.auto_imported} / -${r.auto_removed}`);
        render();
      } catch { toast("Sync fallito"); syncBtn.disabled = false; }
    };
    const impBtn = document.getElementById("btn-toggle-import");
    if (impBtn) impBtn.onclick = async () => {
      state.showImport = !state.showImport;
      if (state.showImport) await loadPersonalWatchlists();
      render();
    };
    document.querySelectorAll("[data-import]").forEach((btn) => {
      btn.onclick = async () => {
        await api(`/api/groups/${state.group.id}/watchlist/import`, { method: "POST", body: JSON.stringify({ tmdb_id: Number(btn.dataset.import) }) });
        await loadWatchlist(); toast("Importato"); render();
      };
    });
    document.querySelectorAll("[data-rm]").forEach((btn) => {
      btn.onclick = async () => {
        await api(`/api/groups/${state.group.id}/watchlist/${btn.dataset.rm}`, { method: "DELETE" });
        await loadWatchlist(); render();
      };
    });
    document.querySelectorAll("[data-dl]").forEach((btn) => {
      btn.onclick = () => {
        const m = state.matches.find((x) => String(x.id) === btn.dataset.dl);
        if (m) showMatchModal(m);
      };
    });

    // Streaming Sync handlers
    document.querySelectorAll("[data-provider]").forEach((btn) => {
      btn.onclick = () => {
        if (!state.myProvidersDraft) state.myProvidersDraft = new Set();
        const slug = btn.dataset.provider;
        if (state.myProvidersDraft.has(slug)) state.myProvidersDraft.delete(slug);
        else state.myProvidersDraft.add(slug);
        btn.classList.toggle("selected");
      };
    });
    const saveProvBtn = document.getElementById("btn-save-providers");
    if (saveProvBtn) saveProvBtn.onclick = async () => {
      try {
        const list = Array.from(state.myProvidersDraft || []);
        state.streaming = await api("/api/streaming/preferences", { method: "PUT", body: JSON.stringify({ providers: list }) });
        toast("Piattaforme salvate");
        render();
      } catch (err) { toast(err.message); }
    };
    document.querySelectorAll("[data-mode]").forEach((btn) => {
      btn.onclick = async () => {
        try {
          state.streaming = await api("/api/streaming/settings", { method: "PUT", body: JSON.stringify({ mode: btn.dataset.mode }) });
          toast(`Modalità: ${btn.dataset.mode}`);
          render();
        } catch (err) { toast(err.message); }
      };
    });
    const scanBtn = document.getElementById("btn-scan-streaming");
    if (scanBtn) scanBtn.onclick = async () => {
      state.streamingBusy = true; render();
      try {
        const res = await api("/api/streaming/scan", { method: "POST" });
        await loadStreaming();
        toast(`Scansionati ${res.summary.scanned} titoli`);
      } catch (err) { toast(err.message); }
      state.streamingBusy = false; render();
    };
    document.querySelectorAll("[data-apply-id]").forEach((btn) => {
      btn.onclick = async () => {
        btn.disabled = true;
        try {
          state.streaming = await api("/api/streaming/apply", {
            method: "POST",
            body: JSON.stringify({
              media_type: btn.dataset.applyType,
              arr_id: Number(btn.dataset.applyId),
              season_number: Number(btn.dataset.applySeason || 0),
            }),
          });
          toast("Azione applicata");
          render();
        } catch (err) { toast(err.message); btn.disabled = false; }
      };
    });
    document.querySelectorAll("[data-exclude-id]").forEach((btn) => {
      btn.onclick = async () => {
        btn.disabled = true;
        const val = btn.dataset.excludeVal === "1";
        try {
          state.streaming = await api("/api/streaming/exclude", {
            method: "POST",
            body: JSON.stringify({
              media_type: btn.dataset.excludeType,
              arr_id: Number(btn.dataset.excludeId),
              season_number: Number(btn.dataset.excludeSeason || 0),
              excluded: val,
            }),
          });
          toast(val ? "Titolo escluso dallo sync" : "Esclusione rimossa");
          render();
        } catch (err) { toast(err.message); btn.disabled = false; }
      };
    });
    document.querySelectorAll("[data-release-id]").forEach((btn) => {
      btn.onclick = async () => {
        btn.disabled = true;
        try {
          state.streaming = await api("/api/streaming/release", {
            method: "POST",
            body: JSON.stringify({
              media_type: btn.dataset.releaseType,
              arr_id: Number(btn.dataset.releaseId),
              season_number: Number(btn.dataset.releaseSeason || 0),
              exclude: false,
            }),
          });
          toast("Rimosso dal monitoraggio mwatch");
          render();
        } catch (err) { toast(err.message); btn.disabled = false; }
      };
    });
    const applyAllBtn = document.getElementById("btn-apply-all");
    if (applyAllBtn) applyAllBtn.onclick = async () => {
      applyAllBtn.disabled = true;
      try {
        const res = await api("/api/streaming/apply-all", { method: "POST" });
        await loadStreaming();
        toast(`Applicate ${res.applied} azioni`);
        render();
      } catch (err) { toast(err.message); applyAllBtn.disabled = false; }
    };

    // Gestures / polling
    if (state.section === "swipe" && state.group && state.session && state.session.status === "active") {
      stopLobbyPoll();
      bindSwipeGestures();
      if (state.deck[0]) loadTrailerForTopCard(state.deck[0].tmdb_id);
    } else if (state.section === "swipe" && state.group && (!state.session || state.session.status === "waiting")) {
      startLobbyPoll();
    } else {
      stopLobbyPoll();
    }
  }

  function render() {
    if (!state.user) return renderLogin();
    return renderMain();
  }

  init();
})();
