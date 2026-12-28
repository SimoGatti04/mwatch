(() => {
  const TMDB_IMG = "https://image.tmdb.org/t/p/w500";
  const state = {
    user: null,
    groups: [],
    group: null,
    members: [],
    tab: "swipe",
    sessionId: null,
    mode: "programmed",
    deck: [],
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

  function posterUrl(path) {
    if (!path) return "";
    if (path.startsWith("http")) return path;
    return TMDB_IMG + path;
  }

  function toast(msg) {
    $toast.innerHTML = `<div class="toast">${esc(msg)}</div>`;
    clearTimeout(toast._t);
    toast._t = setTimeout(() => { $toast.innerHTML = ""; }, 2800);
  }

  async function api(path, opts = {}) {
    const res = await fetch(path, {
      credentials: "same-origin",
      headers: { "Content-Type": "application/json", ...(opts.headers || {}) },
      ...opts,
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.error || `HTTP ${res.status}`);
    }
    return data;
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
    es.addEventListener("match", (ev) => {
      try {
        const match = JSON.parse(ev.data);
        loadMatches();
        showMatchModal(match);
      } catch {}
    });
    es.addEventListener("download_requested", () => {
      loadMatches();
      loadWatchlist();
      toast("Download richiesto su Seerr!");
    });
    state.eventSource = es;
  }

  function originBadge(origin, inCatalog, status) {
    if (status === "requested") return `<span class="badge badge-requested">Richiesto</span>`;
    if (inCatalog || origin === "catalog") return `<span class="badge badge-catalog">In catalogo</span>`;
    if (origin === "shared") return `<span class="badge badge-shared">Condivisa</span>`;
    return `<span class="badge badge-personal">Personale</span>`;
  }

  async function init() {
    if ("serviceWorker" in navigator) {
      navigator.serviceWorker.register("/sw.js").catch(() => {});
    }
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
    if (state.group) {
      const still = state.groups.find((g) => g.id === state.group.id);
      if (!still) state.group = null;
    }
  }

  async function selectGroup(groupId) {
    const data = await api(`/api/groups/${groupId}`);
    state.group = data.group;
    state.members = data.members || [];
    state.sessionId = data.active_session_id || null;
    state.tab = "swipe";
    await Promise.all([loadWatchlist(), loadMatches()]);
    if (state.sessionId) {
      await loadDeck();
      connectSSE(state.sessionId);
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
    if (!state.sessionId) return;
    const data = await api(`/api/sessions/${state.sessionId}/deck`);
    state.mode = data.mode;
    state.deck = data.cards || [];
  }

  async function loadMatches() {
    if (!state.sessionId) {
      state.matches = [];
      return;
    }
    const data = await api(`/api/sessions/${state.sessionId}/matches`);
    state.matches = data.matches || [];
  }

  function showMatchModal(match) {
    const isCatalog = match.origin === "catalog" || match.in_catalog;
    const img = posterUrl(match.poster_path);
    $modal.innerHTML = `
      <div class="modal-backdrop" id="match-backdrop">
        <div class="modal">
          <div class="row">
            ${img ? `<img class="item-poster" src="${esc(img)}" alt="" />` : ""}
            <div class="stack grow" style="gap:4px">
              <span class="badge badge-catalog" style="width:fit-content">Match!</span>
              <h2>${esc(match.title)}</h2>
              <span class="tiny">${match.year ? esc(match.year) : ""}</span>
            </div>
          </div>
          ${
            isCatalog && match.jellyfin_url
              ? `<p class="muted">Questo film è già pronto su Jellyfin!</p>
                 <a class="btn btn-like" href="${esc(match.jellyfin_url)}" target="_blank" rel="noopener">Guarda ora su Jellyfin</a>`
              : match.action_taken === "download_requested"
              ? `<p class="muted">Download già richiesto su Seerr (Best ITA).</p>`
              : `<p class="muted">Non è ancora scaricato. Vuoi metterlo in download su Seerr (profilo <strong>Best ITA</strong>)?</p>
                 <button class="btn btn-primary" id="btn-confirm-dl">Conferma download su Seerr</button>`
          }
          <button class="btn btn-ghost" id="btn-close-modal">Continua lo swipe</button>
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
          toast("Richiesta inviata a Seerr!");
          render();
        } catch (err) {
          toast("Errore: " + err.message);
          dlBtn.disabled = false;
        }
      };
    }
  }

  async function doSwipe(vote) {
    const card = state.deck[0];
    if (!card || !state.sessionId) return;
    state.deck.shift();
    render();
    try {
      const res = await api(`/api/sessions/${state.sessionId}/swipe`, {
        method: "POST",
        body: JSON.stringify({ tmdb_id: card.tmdb_id, vote, origin: card.origin }),
      });
      if (res.matched && res.match) {
        await loadMatches();
        showMatchModal(res.match);
      }
    } catch (err) {
      state.deck.unshift(card);
      toast("Errore swipe: " + err.message);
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
        setTimeout(() => doSwipe("like"), 150);
      } else if (dx < -95) {
        el.style.transform = "translateX(-140%) rotate(-18deg)";
        el.style.opacity = "0";
        setTimeout(() => doSwipe("pass"), 150);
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
        <p class="muted" style="text-align:center">Accedi con le stesse credenziali di Jellyfin.</p>
        <form id="login-form" class="card stack">
          <input id="login-user" type="text" placeholder="Username Jellyfin" autocomplete="username" required />
          <input id="login-pass" type="password" placeholder="Password" autocomplete="current-password" />
          <button class="btn btn-primary" type="submit">Entra</button>
        </form>
      </div>
    `;
    document.getElementById("login-form").onsubmit = async (e) => {
      e.preventDefault();
      try {
        const username = document.getElementById("login-user").value;
        const password = document.getElementById("login-pass").value;
        const data = await api("/api/auth/login", {
          method: "POST",
          body: JSON.stringify({ username, password }),
        });
        state.user = data.user;
        await loadGroups();
        render();
      } catch (err) {
        toast("Login fallito: " + err.message);
      }
    };
  }

  function renderGroups() {
    const list = state.groups.length
      ? state.groups
          .map(
            (g) => `
          <div class="card row-between">
            <div class="stack" style="gap:2px">
              <strong>${esc(g.name)}</strong>
              <span class="tiny">Codice invito: <code>${esc(g.invite_code)}</code></span>
            </div>
            <button class="btn btn-primary btn-sm" data-open-group="${g.id}">Apri</button>
          </div>`
          )
          .join("")
      : `<div class="card empty"><p>Nessun gruppo ancora. Creane uno o entra con un codice invito.</p></div>`;

    $app.innerHTML = `
      <div class="topbar">
        <div class="brand"><img src="/icon.svg" alt="" /><span>mwatch</span></div>
        <button class="btn btn-ghost btn-sm" id="btn-logout">Esci</button>
      </div>
      <div class="stack">
        <p class="muted">Ciao <strong>${esc(state.user.display_name)}</strong></p>
        ${list}
        <form id="create-group-form" class="card stack">
          <h3>Crea gruppo</h3>
          <div class="row">
            <input id="new-group-name" type="text" placeholder="Es. Simo + Fabio" required />
            <button class="btn btn-primary" type="submit">Crea</button>
          </div>
        </form>
        <form id="join-group-form" class="card stack">
          <h3>Entra con codice</h3>
          <div class="row">
            <input id="join-code" type="text" placeholder="Es. A1B2C3D4" required />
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
        toast("Errore: " + err.message);
      }
    };
  }

  function renderSwipeTab() {
    if (!state.sessionId) {
      return `
        <div class="card stack">
          <h3>Avvia sessione swipe</h3>
          <p class="muted">Scegli da quali film pescare:</p>
          <div class="mode-pills">
            <button class="btn btn-primary" id="start-programmed">Programmed</button>
            <button class="btn btn-ghost" id="start-instant">Instant (catalogo)</button>
          </div>
          <p class="tiny"><strong>Programmed</strong>: watchlist personali + condivisa + catalogo Jellyfin.<br><strong>Instant</strong>: solo film già pronti su Jellyfin.</p>
        </div>
      `;
    }

    const card = state.deck[0];
    const next = state.deck[1];
    if (!card) {
      return `
        <div class="card empty">
          <h3>Finito il mazzo!</h3>
          <p>Hai votato tutti i film disponibili in modalità <strong>${esc(state.mode)}</strong>.</p>
          <div class="mode-pills" style="width:100%">
            <button class="btn btn-primary btn-sm" id="start-programmed">Nuova Programmed</button>
            <button class="btn btn-ghost btn-sm" id="start-instant">Nuova Instant</button>
          </div>
        </div>
      `;
    }

    const renderCard = (c, isTop) => `
      <div class="swipe-card ${isTop ? "top" : ""}" style="${isTop ? "" : "transform:scale(0.95) translateY(10px);opacity:0.55;pointer-events:none"}">
        ${isTop ? `<div class="stamp stamp-like">LIKE</div><div class="stamp stamp-pass">PASS</div>` : ""}
        ${c.poster_path ? `<img class="swipe-poster" src="${esc(posterUrl(c.poster_path))}" alt="" draggable="false" />` : `<div class="swipe-poster"></div>`}
        <div class="swipe-scrim">
          <div class="row">${originBadge(c.origin, c.in_catalog, "")}<span class="tiny">${c.year ? esc(c.year) : ""}${c.runtime_minutes ? ` · ${c.runtime_minutes}m` : ""}</span></div>
          <div class="swipe-title">${esc(c.title)}</div>
          ${c.overview ? `<p class="swipe-overview">${esc(c.overview)}</p>` : ""}
        </div>
      </div>
    `;

    return `
      <div class="row-between">
        <span class="tiny">Modalità: <strong>${esc(state.mode)}</strong> · ${state.deck.length} rimasti</span>
        <button class="btn btn-ghost btn-sm" id="btn-new-session">Cambia</button>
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
            ${it.poster_path ? `<img class="item-poster" src="${esc(posterUrl(it.poster_path))}" alt="" />` : `<div class="item-poster"></div>`}
            <div class="stack grow" style="gap:4px">
              <strong>${esc(it.title)}</strong>
              <div class="row" style="flex-wrap:wrap;gap:6px">
                ${originBadge(it.source, it.in_catalog, it.status)}
                <span class="tiny">${it.year ? esc(it.year) : ""}</span>
              </div>
              <div class="row" style="margin-top:4px">
                ${it.in_catalog && it.jellyfin_url ? `<a class="btn btn-like btn-sm" href="${esc(it.jellyfin_url)}" target="_blank" rel="noopener">Guarda</a>` : ""}
                <button class="btn btn-ghost btn-sm" data-rm="${it.tmdb_id}">Rimuovi</button>
              </div>
            </div>
          </div>`
          )
          .join("")
      : `<div class="card empty"><p>La watchlist condivisa è vuota.</p></div>`;

    const importBlock = state.showImport
      ? state.personalWatchlists
          .map(
            (pw) => `
          <div class="card stack">
            <strong>Watchlist di ${esc(pw.display_name)}</strong>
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
                : `<span class="tiny">Vuota o utente Seerr non ancora collegato.</span>`
            }
          </div>`
          )
          .join("")
      : "";

    return `
      <div class="row-between">
        <button class="btn btn-ghost btn-sm" id="btn-sync">Sync ora</button>
        <button class="btn btn-primary btn-sm" id="btn-toggle-import">${state.showImport ? "Chiudi import" : "Importa da personali"}</button>
      </div>
      ${importBlock}
      ${items}
    `;
  }

  function renderMatchesTab() {
    if (!state.matches.length) {
      return `<div class="card empty"><p>Ancora nessun match in questa sessione.</p></div>`;
    }
    return state.matches
      .map(
        (m) => `
      <div class="card row">
        ${m.poster_path ? `<img class="item-poster" src="${esc(posterUrl(m.poster_path))}" alt="" />` : `<div class="item-poster"></div>`}
        <div class="stack grow" style="gap:4px">
          <strong>${esc(m.title)}</strong>
          <div class="row">${originBadge(m.origin, m.in_catalog, m.action_taken === "download_requested" ? "requested" : "")}</div>
          <div class="row" style="margin-top:4px">
            ${
              m.in_catalog && m.jellyfin_url
                ? `<a class="btn btn-like btn-sm" href="${esc(m.jellyfin_url)}" target="_blank" rel="noopener">Guarda su Jellyfin</a>`
                : m.action_taken === "download_requested"
                ? `<span class="tiny">Download già richiesto</span>`
                : `<button class="btn btn-primary btn-sm" data-dl="${m.id}">Scarica via Seerr</button>`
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
        <div class="stack" style="align-items:center;gap:0">
          <strong style="font-size:0.98rem">${esc(state.group.name)}</strong>
          <span class="tiny">${state.members.length} membri · <code id="copy-invite" style="cursor:pointer">${esc(state.group.invite_code)}</code></span>
        </div>
        <span style="width:62px"></span>
      </div>
      <div class="stack">${body}</div>
      <nav class="bottom-nav">
        <div class="bottom-nav-inner">
          <button class="nav-btn ${state.tab === "swipe" ? "active" : ""}" data-tab="swipe">Swipe</button>
          <button class="nav-btn ${state.tab === "watchlist" ? "active" : ""}" data-tab="watchlist">Watchlist</button>
          <button class="nav-btn ${state.tab === "matches" ? "active" : ""}" data-tab="matches">Match (${state.matches.length})</button>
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
        toast("Codice invito copiato!");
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
      state.sessionId = data.session.id;
      state.mode = mode;
      await Promise.all([loadDeck(), loadMatches()]);
      connectSSE(state.sessionId);
      render();
    };
    const sp = document.getElementById("start-programmed");
    if (sp) sp.onclick = () => startSession("programmed");
    const si = document.getElementById("start-instant");
    if (si) si.onclick = () => startSession("instant");
    const ns = document.getElementById("btn-new-session");
    if (ns) ns.onclick = () => { state.sessionId = null; closeSSE(); render(); };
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
          toast(`Sync OK (+${r.auto_imported} / -${r.auto_removed})`);
          render();
        } catch (err) {
          toast("Sync fallito: " + err.message);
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
        toast("Importato in watchlist condivisa!");
        render();
      };
    });
    document.querySelectorAll("[data-rm]").forEach((btn) => {
      btn.onclick = async () => {
        await api(`/api/groups/${state.group.id}/watchlist/${btn.dataset.rm}`, { method: "DELETE" });
        await loadWatchlist();
        toast("Rimosso dalla condivisa");
        render();
      };
    });
    document.querySelectorAll("[data-dl]").forEach((btn) => {
      btn.onclick = () => {
        const m = state.matches.find((x) => String(x.id) === btn.dataset.dl);
        if (m) showMatchModal(m);
      };
    });

    if (state.tab === "swipe" && state.sessionId) bindSwipeGestures();
  }

  function render() {
    if (!state.user) return renderLogin();
    if (!state.group) return renderGroups();
    return renderGroup();
  }

  init();
})();
