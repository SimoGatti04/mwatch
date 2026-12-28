(() => {
  const TMDB_IMG = "https://image.tmdb.org/t/p/w500";
  const state = {
    user: null,
    groups: [],
    group: null,
    members: [],
    tab: "swipe",
    session: null,
    deck: [],
    deckTotal: 0,
    deckVoted: 0,
    watchlist: [],
    personalWatchlists: [],
    showImport: false,
    matches: [],
    eventSource: null,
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
    if (!tmdbId) return "";
    return `/api/posters/${tmdbId}`;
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

  function toast(msg) {
    $toast.innerHTML = `<div class="toast">${esc(msg)}</div>`;
    clearTimeout(toast._t);
    toast._t = setTimeout(() => { $toast.innerHTML = ""; }, 2400);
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
      if (!state.group || state.tab !== "swipe" || $modal.innerHTML) return;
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
      try {
        state.session = JSON.parse(ev.data);
        render();
      } catch {}
    });
    es.addEventListener("session_started", async (ev) => {
      try {
        state.session = JSON.parse(ev.data);
        await loadDeck();
        render();
      } catch {}
    });
    es.addEventListener("session_closed", () => {
      state.session = null;
      state.deck = [];
      state.deckTotal = 0;
      state.deckVoted = 0;
      closeSSE();
      render();
    });
    es.addEventListener("match", (ev) => {
      try {
        const match = JSON.parse(ev.data);
        loadMatches();
        showMatchModal(match);
      } catch {}
    });
    es.addEventListener("download_requested", async () => {
      await Promise.all([loadMatches(), loadWatchlist()]);
      toast("Download richiesto su Seerr");
      render();
    });
    state.eventSource = es;
  }

  function badge(origin, inCatalog, status) {
    if (status === "requested") return `<span class="badge badge-requested">Richiesto</span>`;
    if (inCatalog || origin === "catalog") return `<span class="badge badge-catalog">Catalogo</span>`;
    if (origin === "shared") return `<span class="badge badge-shared">Condivisa</span>`;
    return `<span class="badge badge-personal">Personale</span>`;
  }

  async function init() {
    if ("serviceWorker" in navigator) navigator.serviceWorker.register("/sw.js").catch(() => {});
    document.addEventListener("keydown", (e) => {
      if (!state.group || state.tab !== "swipe" || !state.session || state.session.status !== "active") return;
      if ($modal.innerHTML) return;
      if (e.key === "ArrowRight") doSwipe("like");
      if (e.key === "ArrowLeft") doSwipe("pass");
    });
    try {
      const me = await api("/api/auth/me");
      state.user = me.user;
      await loadGroups();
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

  async function selectGroup(groupId) {
    const data = await api(`/api/groups/${groupId}`);
    state.group = data.group;
    state.members = data.members || [];
    state.session = data.active_session || null;
    state.tab = "swipe";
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
    if (!state.session) {
      state.matches = [];
      return;
    }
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
              <span class="badge badge-catalog" style="width:fit-content">Match</span>
              <h2>${esc(match.title)}</h2>
              ${match.year ? `<span class="tiny">${esc(match.year)}</span>` : ""}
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
      dragging = true;
      startX = e.clientX;
      dx = 0;
      el.classList.add("dragging");
      el.setPointerCapture(e.pointerId);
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
      dragging = false;
      el.classList.remove("dragging");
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
      <div class="login-wrap stack">
        <div class="brand" style="justify-content:center;font-size:1.5rem">
          <img src="/icon.svg" alt="mwatch" />
          <span>mwatch</span>
        </div>
        <form id="login-form" class="card stack">
          <input id="login-user" type="text" placeholder="Username" autocomplete="username" required />
          <input id="login-pass" type="password" placeholder="Password" autocomplete="current-password" />
          <button class="btn btn-primary" type="submit">Accedi</button>
        </form>
        <p class="tiny" style="text-align:center">Account Jellyfin</p>
      </div>
    `;
    document.getElementById("login-form").onsubmit = async (e) => {
      e.preventDefault();
      try {
        const username = document.getElementById("login-user").value;
        const password = document.getElementById("login-pass").value;
        const data = await api("/api/auth/login", { method: "POST", body: JSON.stringify({ username, password }) });
        state.user = data.user;
        await loadGroups();
        render();
      } catch (err) {
        toast("Credenziali non valide");
      }
    };
  }

  function renderGroups() {
    const list = state.groups.length
      ? state.groups
          .map(
            (g) => `
          <div class="card row-between">
            <div class="stack-sm">
              <strong>${esc(g.name)}</strong>
              <span class="tiny">Codice <code class="invite" data-copy="${esc(g.invite_code)}">${esc(g.invite_code)}</code></span>
            </div>
            <button class="btn btn-primary btn-sm" data-open-group="${g.id}">Apri</button>
          </div>`
          )
          .join("")
      : `<div class="card empty"><p>Nessun gruppo.</p></div>`;

    $app.innerHTML = `
      <div class="topbar">
        <div class="brand"><img src="/icon.svg" alt="" /><span>mwatch</span></div>
        <button class="btn btn-ghost btn-sm" id="btn-logout">Esci</button>
      </div>
      <div class="stack">
        ${list}
        <form id="create-group-form" class="card stack">
          <h3>Nuovo gruppo</h3>
          <div class="row">
            <input id="new-group-name" type="text" placeholder="Nome gruppo" required />
            <button class="btn btn-primary" type="submit">Crea</button>
          </div>
        </form>
        <form id="join-group-form" class="card stack">
          <h3>Entra</h3>
          <div class="row">
            <input id="join-code" type="text" placeholder="Codice invito" required />
            <button class="btn btn-ghost" type="submit">Entra</button>
          </div>
        </form>
      </div>
    `;
    document.getElementById("btn-logout").onclick = async () => {
      await api("/api/auth/logout", { method: "POST" });
      state.user = null;
      state.group = null;
      closeSSE();
      render();
    };
    document.querySelectorAll("[data-open-group]").forEach((btn) => {
      btn.onclick = () => selectGroup(Number(btn.dataset.openGroup));
    });
    document.querySelectorAll("[data-copy]").forEach((el) => {
      el.onclick = () => {
        navigator.clipboard?.writeText(el.dataset.copy);
        toast("Codice copiato");
      };
    });
    document.getElementById("create-group-form").onsubmit = async (e) => {
      e.preventDefault();
      const name = document.getElementById("new-group-name").value;
      const data = await api("/api/groups", { method: "POST", body: JSON.stringify({ name }) });
      await loadGroups();
      await selectGroup(data.group.id);
    };
    document.getElementById("join-group-form").onsubmit = async (e) => {
      e.preventDefault();
      try {
        const invite_code = document.getElementById("join-code").value;
        const data = await api("/api/groups/join", { method: "POST", body: JSON.stringify({ invite_code }) });
        await loadGroups();
        await selectGroup(data.group.id);
      } catch (err) {
        toast("Codice non trovato");
      }
    };
  }

  function renderSwipeTab() {
    if (!state.session) {
      return `
        <div class="card stack">
          <h3>Nuova sessione</h3>
          <div class="mode-grid">
            <button class="mode-card" id="start-programmed">
              <strong>Programmed</strong>
              <span>Watchlist + catalogo</span>
            </button>
            <button class="mode-card" id="start-instant">
              <strong>Instant</strong>
              <span>Solo catalogo</span>
            </button>
          </div>
        </div>
      `;
    }

    if (state.session.status === "waiting") {
      const joined = new Set(state.session.participant_ids || []);
      const meJoined = joined.has(state.user.id);
      const rows = state.members
        .map((m) => {
          const ok = joined.has(m.id);
          return `
            <div class="member-pill">
              <strong>${esc(m.display_name)}</strong>
              <span class="badge ${ok ? "badge-catalog" : "badge-waiting"}"><span class="dot"></span>${ok ? "Pronto" : "In attesa"}</span>
            </div>`;
        })
        .join("");

      return `
        <div class="card stack">
          <div class="row-between">
            <h3>Lobby · ${esc(state.session.mode)}</h3>
            <span class="tiny">${joined.size} / ${state.members.length}</span>
          </div>
          <div class="stack-sm">${rows}</div>
          ${
            meJoined
              ? `<p class="muted" style="text-align:center">In attesa che tutti si uniscano...</p>`
              : `<button class="btn btn-primary" id="btn-join-session">Partecipa</button>`
          }
          <button class="btn btn-ghost btn-sm" id="btn-cancel-session">Annulla</button>
        </div>
      `;
    }

    const card = state.deck[0];
    const next = state.deck[1];
    const pct = state.deckTotal > 0 ? Math.min(100, Math.round((state.deckVoted / state.deckTotal) * 100)) : 0;

    if (!card) {
      return `
        <div class="card empty">
          <h3>Mazzo completato</h3>
          <div class="mode-grid" style="width:100%">
            <button class="mode-card" id="start-programmed"><strong>Programmed</strong><span>Nuova sessione</span></button>
            <button class="mode-card" id="start-instant"><strong>Instant</strong><span>Solo catalogo</span></button>
          </div>
        </div>
      `;
    }

    const renderCard = (c, isTop) => {
      const img = posterUrl(c.tmdb_id);
      return `
        <div class="swipe-card ${isTop ? "top" : ""}" data-tmdb="${c.tmdb_id}" style="${isTop ? "" : "transform:scale(0.95) translateY(10px);opacity:0.5;pointer-events:none"}">
          ${isTop ? `<div class="stamp stamp-like">LIKE</div><div class="stamp stamp-pass">PASS</div>` : ""}
          <div class="poster-fallback">${esc(c.title)}</div>
          ${img ? `<img class="swipe-poster" src="${esc(img)}" alt="" draggable="false" onerror="this.style.display='none'" />` : ""}
          ${isTop ? `<div class="trailer-slot"></div>` : ""}
          <div class="swipe-scrim">
            <div class="row">${badge(c.origin, c.in_catalog, "")}<span class="tiny">${c.year ? esc(c.year) : ""}${c.runtime_minutes ? ` · ${c.runtime_minutes}m` : ""}</span></div>
            <div class="swipe-title">${esc(c.title)}</div>
            ${c.overview ? `<p class="swipe-overview">${esc(c.overview)}</p>` : ""}
          </div>
        </div>`;
    };

    return `
      <div class="stack-sm">
        <div class="row-between">
          <span class="tiny"><strong>${esc(state.session.mode)}</strong> · ${state.deckVoted}/${state.deckTotal}</span>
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

  function renderWatchlistTab() {
    const items = state.watchlist.length
      ? state.watchlist
          .map(
            (it) => `
          <div class="card row">
            <img class="item-poster" src="${esc(posterUrl(it.tmdb_id))}" alt="" onerror="this.style.visibility='hidden'" />
            <div class="stack-sm grow">
              <strong>${esc(it.title)}</strong>
              <div class="row" style="flex-wrap:wrap;gap:6px">
                ${badge(it.source, it.in_catalog, it.status)}
                ${it.year ? `<span class="tiny">${esc(it.year)}</span>` : ""}
              </div>
              <div class="row" style="margin-top:4px">
                ${it.in_catalog && it.jellyfin_url ? `<a class="btn btn-like btn-sm" href="${esc(it.jellyfin_url)}" target="_blank" rel="noopener">Guarda</a>` : ""}
                <button class="btn btn-ghost btn-sm" data-rm="${it.tmdb_id}">Rimuovi</button>
              </div>
            </div>
          </div>`
          )
          .join("")
      : `<div class="card empty"><p>Watchlist vuota.</p></div>`;

    const importBlock = state.showImport
      ? state.personalWatchlists
          .map(
            (pw) => `
          <div class="card stack">
            <strong>${esc(pw.display_name)}</strong>
            ${
              pw.items.length
                ? pw.items
                    .map(
                      (i) => `
                  <div class="row-between">
                    <span class="grow">${esc(i.title || `TMDB ${i.tmdb_id}`)}</span>
                    <button class="btn btn-primary btn-sm" data-import="${i.tmdb_id}">Importa</button>
                  </div>`
                    )
                    .join("")
                : `<span class="tiny">Nessun film</span>`
            }
          </div>`
          )
          .join("")
      : "";

    return `
      <div class="row-between">
        <button class="btn btn-ghost btn-sm" id="btn-sync">Sync</button>
        <button class="btn btn-primary btn-sm" id="btn-toggle-import">${state.showImport ? "Chiudi" : "Importa"}</button>
      </div>
      ${importBlock}
      ${items}
    `;
  }

  function renderMatchesTab() {
    if (!state.matches.length) {
      return `<div class="card empty"><p>Nessun match.</p></div>`;
    }
    return state.matches
      .map(
        (m) => `
      <div class="card row">
        <img class="item-poster" src="${esc(posterUrl(m.tmdb_id))}" alt="" onerror="this.style.visibility='hidden'" />
        <div class="stack-sm grow">
          <strong>${esc(m.title)}</strong>
          <div class="row">${badge(m.origin, m.in_catalog, m.action_taken === "download_requested" ? "requested" : "")}</div>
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
      .join("");
  }

  function renderGroup() {
    const body = state.tab === "swipe" ? renderSwipeTab() : state.tab === "watchlist" ? renderWatchlistTab() : renderMatchesTab();
    $app.innerHTML = `
      <div class="topbar">
        <button class="btn btn-ghost btn-sm" id="btn-back">← Gruppi</button>
        <div class="stack-sm" style="align-items:center;gap:2px">
          <strong style="font-size:0.96rem">${esc(state.group.name)}</strong>
          <code class="invite" id="copy-invite">${esc(state.group.invite_code)}</code>
        </div>
        <span style="width:68px"></span>
      </div>
      <div class="stack">${body}</div>
      <nav class="bottom-nav">
        <div class="bottom-nav-inner">
          <button class="nav-btn ${state.tab === "swipe" ? "active" : ""}" data-tab="swipe">Swipe</button>
          <button class="nav-btn ${state.tab === "watchlist" ? "active" : ""}" data-tab="watchlist">Watchlist</button>
          <button class="nav-btn ${state.tab === "matches" ? "active" : ""}" data-tab="matches">Match${state.matches.length ? ` (${state.matches.length})` : ""}</button>
        </div>
      </nav>
    `;

    document.getElementById("btn-back").onclick = () => {
      state.group = null;
      closeSSE();
      render();
    };
    const copyEl = document.getElementById("copy-invite");
    if (copyEl) {
      copyEl.onclick = () => {
        navigator.clipboard?.writeText(state.group.invite_code);
        toast("Codice copiato");
      };
    }
    document.querySelectorAll("[data-tab]").forEach((btn) => {
      btn.onclick = async () => {
        state.tab = btn.dataset.tab;
        if (state.tab === "watchlist") await loadWatchlist();
        if (state.tab === "matches") await loadMatches();
        render();
      };
    });

    const startSession = async (mode) => {
      const data = await api(`/api/groups/${state.group.id}/sessions`, {
        method: "POST",
        body: JSON.stringify({ mode }),
      });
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
    if (joinBtn) {
      joinBtn.onclick = async () => {
        const data = await api(`/api/sessions/${state.session.id}/join`, { method: "POST" });
        state.session = data.session;
        if (state.session.status === "active") await loadDeck();
        render();
      };
    }
    const cancelBtn = document.getElementById("btn-cancel-session");
    if (cancelBtn) {
      cancelBtn.onclick = async () => {
        await api(`/api/sessions/${state.session.id}/close`, { method: "POST" });
        state.session = null;
        state.deck = [];
        closeSSE();
        render();
      };
    }

    const bp = document.getElementById("btn-pass");
    if (bp) bp.onclick = () => doSwipe("pass");
    const bl = document.getElementById("btn-like");
    if (bl) bl.onclick = () => doSwipe("like");

    const syncBtn = document.getElementById("btn-sync");
    if (syncBtn) {
      syncBtn.onclick = async () => {
        syncBtn.disabled = true;
        try {
          const r = await api(`/api/groups/${state.group.id}/sync`, { method: "POST" });
          await loadWatchlist();
          toast(`+${r.auto_imported} / -${r.auto_removed}`);
          render();
        } catch (err) {
          toast("Sync fallito");
          syncBtn.disabled = false;
        }
      };
    }
    const impBtn = document.getElementById("btn-toggle-import");
    if (impBtn) {
      impBtn.onclick = async () => {
        state.showImport = !state.showImport;
        if (state.showImport) await loadPersonalWatchlists();
        render();
      };
    }
    document.querySelectorAll("[data-import]").forEach((btn) => {
      btn.onclick = async () => {
        await api(`/api/groups/${state.group.id}/watchlist/import`, {
          method: "POST",
          body: JSON.stringify({ tmdb_id: Number(btn.dataset.import) }),
        });
        await loadWatchlist();
        toast("Importato");
        render();
      };
    });
    document.querySelectorAll("[data-rm]").forEach((btn) => {
      btn.onclick = async () => {
        await api(`/api/groups/${state.group.id}/watchlist/${btn.dataset.rm}`, { method: "DELETE" });
        await loadWatchlist();
        render();
      };
    });
    document.querySelectorAll("[data-dl]").forEach((btn) => {
      btn.onclick = () => {
        const m = state.matches.find((x) => String(x.id) === btn.dataset.dl);
        if (m) showMatchModal(m);
      };
    });

    if (state.tab === "swipe" && state.session && state.session.status === "active") {
      stopLobbyPoll();
      bindSwipeGestures();
      if (state.deck[0]) loadTrailerForTopCard(state.deck[0].tmdb_id);
    } else if (state.tab === "swipe" && (!state.session || state.session.status === "waiting")) {
      startLobbyPoll();
    } else {
      stopLobbyPoll();
    }
  }

  function render() {
    if (!state.user) return renderLogin();
    if (!state.group) return renderGroups();
    return renderGroup();
  }

  init();
})();
