/* RSSH Remote — dashboard application (no framework, no external runtime). */
(function () {
  "use strict";

  const t = function (key, vars) { return window.I18N.t(key, vars); };
  const $ = function (sel, root) { return (root || document).querySelector(sel); };
  const $$ = function (sel, root) { return Array.prototype.slice.call((root || document).querySelectorAll(sel)); };
  const enc = encodeURIComponent;

  let token = "";
  let state = null;
  let quitting = false;
  let polling = false;
  let pollTimer = null;

  let settingsLoaded = false;
  let settingsDirty = false;
  let tokenVisible = false;
  let lastLogId = -1;
  let keysSig = "";
  let knownSig = "";
  let connsSig = "";
  let targetsSig = "";
  let settingsOkTimer = null;

  let tabs = [];
  let activeTab = null;

  let modalIntent = "terminal";
  let connecting = false;

  const file = {
    connId: "",
    path: "",
    parent: "/",
    entries: [],
    loading: false,
    loaded: false,
    req: 0
  };

  const VIEW_META = {
    dashboard: ["pages.dashboard.title", "pages.dashboard.subtitle"],
    terminal: ["pages.terminal.title", "pages.terminal.subtitle"],
    files: ["pages.files.title", "pages.files.subtitle"],
    settings: ["pages.settings.title", "pages.settings.subtitle"]
  };
  let currentView = "dashboard";

  /* ------------------------------------------------------------------ */
  /* Helpers                                                             */
  /* ------------------------------------------------------------------ */

  function icon(name, cls) {
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    svg.setAttribute("class", "icon" + (cls ? " " + cls : ""));
    const use = document.createElementNS("http://www.w3.org/2000/svg", "use");
    use.setAttribute("href", "#i-" + name);
    svg.appendChild(use);
    return svg;
  }

  function el(tag, attrs, children) {
    const node = document.createElement(tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (k) {
        if (k === "class") node.className = attrs[k];
        else if (k === "text") node.textContent = attrs[k];
        else if (k === "html") node.innerHTML = attrs[k];
        else if (k.indexOf("on") === 0 && typeof attrs[k] === "function") node.addEventListener(k.slice(2), attrs[k]);
        else if (attrs[k] !== null && attrs[k] !== undefined) node.setAttribute(k, attrs[k]);
      });
    }
    if (children) {
      (Array.isArray(children) ? children : [children]).forEach(function (c) {
        if (c === null || c === undefined) return;
        node.appendChild(typeof c === "string" ? document.createTextNode(c) : c);
      });
    }
    return node;
  }

  function fmtSize(bytes) {
    if (bytes === null || bytes === undefined || bytes < 0) return "—";
    if (bytes < 1024) return bytes + " B";
    const units = ["KB", "MB", "GB", "TB"];
    let v = bytes;
    let i = -1;
    do { v /= 1024; i++; } while (v >= 1024 && i < units.length - 1);
    return (v >= 100 ? v.toFixed(0) : v >= 10 ? v.toFixed(1) : v.toFixed(2)) + " " + units[i];
  }

  function fmtTime(epochSec) {
    if (!epochSec) return "—";
    try {
      const locale = window.I18N.getLang() === "fa" ? "fa-IR" : undefined;
      return new Intl.DateTimeFormat(locale, {
        year: "numeric", month: "short", day: "2-digit", hour: "2-digit", minute: "2-digit"
      }).format(new Date(epochSec * 1000));
    } catch (e) {
      return new Date(epochSec * 1000).toLocaleString();
    }
  }

  function fmtUptime(seconds) {
    if (!isFinite(seconds) || seconds < 0) seconds = 0;
    const s = Math.floor(seconds % 60);
    const m = Math.floor((seconds / 60) % 60);
    const h = Math.floor((seconds / 3600) % 24);
    const d = Math.floor(seconds / 86400);
    const pad = function (n) { return (n < 10 ? "0" : "") + n; };
    if (d > 0) return d + "d " + pad(h) + ":" + pad(m) + ":" + pad(s);
    return pad(h) + ":" + pad(m) + ":" + pad(s);
  }

  function joinRemote(dir, name) {
    const d = (dir || "").replace(/\/+$/, "");
    if (!d) return "/" + name;
    return d + "/" + name;
  }

  function baseName(p) {
    const clean = String(p || "").replace(/\/+$/, "");
    const idx = clean.lastIndexOf("/");
    return idx >= 0 ? clean.slice(idx + 1) : clean;
  }

  function extOf(name) {
    const idx = name.lastIndexOf(".");
    return idx > 0 ? name.slice(idx + 1).toLowerCase() : "";
  }

  /* ------------------------------------------------------------------ */
  /* API / tokens / toasts / dialogs                                     */
  /* ------------------------------------------------------------------ */

  function readToken() {
    let params;
    try { params = new URLSearchParams(window.location.search); } catch (e) { params = null; }
    let tkn = params ? params.get("token") : "";
    if (tkn) {
      try { sessionStorage.setItem("rssh.token", tkn); } catch (e) { /* ignore */ }
      try {
        params.delete("token");
        const q = params.toString();
        window.history.replaceState(null, "", window.location.pathname + (q ? "?" + q : "") + window.location.hash);
      } catch (e) { /* ignore */ }
    } else {
      try { tkn = sessionStorage.getItem("rssh.token") || ""; } catch (e) { tkn = ""; }
    }
    token = tkn || "";
  }

  async function api(path, opts) {
    opts = opts || {};
    const headers = Object.assign({ "X-Rssh-Token": token }, opts.headers || {});
    let body = opts.body;
    if (Object.prototype.hasOwnProperty.call(opts, "json")) {
      opts.method = opts.method || "POST";
      headers["Content-Type"] = "application/json";
      body = JSON.stringify(opts.json);
    }
    let res;
    try {
      res = await fetch(path, { method: opts.method || "GET", headers: headers, body: body, cache: "no-store" });
    } catch (e) {
      throw new Error(t("errors.network"));
    }
    if (res.status === 401) {
      showGate(true);
      throw new Error(t("errors.network"));
    }
    const text = await res.text();
    let data = null;
    if (text) { try { data = JSON.parse(text); } catch (e) { data = null; } }
    if (!res.ok) {
      const msg = (data && data.error) ? data.error : ("HTTP " + res.status);
      throw new Error(msg);
    }
    return data || {};
  }

  function showGate(show) {
    const gate = $("#tokenGate");
    if (gate) gate.hidden = !show;
  }

  function showToast(message, kind, duration) {
    const stack = $("#toastStack");
    if (!stack) return;
    const iconName = kind === "error" ? "alert" : kind === "success" ? "check" : "info";
    const node = el("div", { class: "toast " + (kind || "info") }, [
      icon(iconName),
      el("span", { text: String(message || "") })
    ]);
    stack.appendChild(node);
    const ms = duration || 4200;
    setTimeout(function () {
      node.classList.add("out");
      setTimeout(function () { if (node.parentNode === stack) stack.removeChild(node); }, 220);
    }, ms);
  }

  async function copyText(text) {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text);
        return true;
      }
    } catch (e) { /* fall through */ }
    try {
      const ta = document.createElement("textarea");
      ta.value = text;
      ta.setAttribute("readonly", "");
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      ta.select();
      const ok = document.execCommand("copy");
      document.body.removeChild(ta);
      return ok;
    } catch (e) {
      return false;
    }
  }

  function openDialog(id) {
    const dlg = document.getElementById(id);
    if (!dlg) return null;
    if (!dlg.open) {
      if (typeof dlg.showModal === "function") dlg.showModal();
      else dlg.setAttribute("open", "");
    }
    return dlg;
  }

  function closeDialog(id) {
    const dlg = document.getElementById(id);
    if (dlg && dlg.open) dlg.close();
  }

  function askConfirm(opts) {
    return new Promise(function (resolve) {
      const dlg = $("#confirmModal");
      const form = $("#confirmForm");
      if (!dlg || !form) { resolve(window.confirm(opts.message || opts.title || "")); return; }
      $("#confirmTitle").textContent = opts.title || "";
      $("#confirmMessage").textContent = opts.message || "";
      const okBtn = $("#confirmOkBtn");
      okBtn.textContent = opts.okText || t("actions.confirm");
      okBtn.classList.toggle("btn-danger", !!opts.danger);
      let done = false;
      function cleanup() {
        form.removeEventListener("submit", onSubmit);
        dlg.removeEventListener("close", onClose);
      }
      function finish(v) {
        if (done) return;
        done = true;
        cleanup();
        if (dlg.open) dlg.close();
        resolve(v);
      }
      function onSubmit(e) { e.preventDefault(); finish(true); }
      function onClose() { finish(false); }
      form.addEventListener("submit", onSubmit);
      dlg.addEventListener("close", onClose);
      openDialog("confirmModal");
    });
  }

  function askPrompt(opts) {
    return new Promise(function (resolve) {
      const dlg = $("#promptModal");
      const form = $("#promptForm");
      const input = $("#promptInput");
      const err = $("#promptError");
      if (!dlg || !form) { resolve(window.prompt(opts.label || "", opts.value || "")); return; }
      $("#promptTitle").textContent = opts.title || "";
      $("#promptLabel").textContent = opts.label || "";
      input.value = opts.value || "";
      input.placeholder = opts.placeholder || "";
      err.hidden = true;
      err.textContent = "";
      const okBtn = $("#promptConfirmBtn");
      okBtn.textContent = opts.okText || t("actions.confirm");
      okBtn.classList.toggle("btn-danger", !!opts.danger);
      let done = false;
      function cleanup() {
        form.removeEventListener("submit", onSubmit);
        dlg.removeEventListener("close", onClose);
      }
      function finish(v) {
        if (done) return;
        done = true;
        cleanup();
        if (dlg.open) dlg.close();
        resolve(v);
      }
      function onSubmit(e) {
        e.preventDefault();
        const v = input.value.trim();
        if (!v) {
          err.textContent = opts.emptyError || t("errors.generic");
          err.hidden = false;
          input.focus();
          return;
        }
        finish(v);
      }
      function onClose() { finish(null); }
      form.addEventListener("submit", onSubmit);
      dlg.addEventListener("close", onClose);
      openDialog("promptModal");
      setTimeout(function () { try { input.focus(); input.select(); } catch (e) { /* ignore */ } }, 30);
    });
  }

  /* ------------------------------------------------------------------ */
  /* Navigation                                                          */
  /* ------------------------------------------------------------------ */

  function updateViewMeta() {
    const meta = VIEW_META[currentView] || VIEW_META.dashboard;
    $("#pageTitle").textContent = t(meta[0]);
    $("#pageSubtitle").textContent = t(meta[1]);
  }

  function closeSidebar() {
    const sb = $("#sidebar"), bd = $("#sidebarBackdrop");
    if (sb) sb.classList.remove("open");
    if (bd) bd.classList.remove("open");
  }

  function showView(name) {
    if (!VIEW_META[name]) name = "dashboard";
    const changed = currentView !== name;
    currentView = name;
    $$(".view").forEach(function (v) { v.classList.toggle("active", v.id === "view-" + name); });
    $$(".nav-item").forEach(function (b) { b.classList.toggle("active", b.dataset.view === name); });
    updateViewMeta();
    closeSidebar();
    if (name === "terminal") {
      requestAnimationFrame(fitActiveTab);
    } else if (name === "files") {
      if (changed) { syncFileConnections(true); }
      if (file.connId && !file.loading && (!file.loaded || changed)) {
        loadFiles(file.path || "");
      } else if (!file.connId) {
        updateFilesChrome();
      }
    }
  }

  function updateLangButton() {
    const label = $("#langToggleLabel");
    if (label) label.textContent = window.I18N.getLang() === "fa" ? "English" : "فارسی";
  }

  /* ------------------------------------------------------------------ */
  /* State polling & dashboard                                           */
  /* ------------------------------------------------------------------ */

  async function refreshState(force) {
    if (quitting) return;
    try {
      const data = await api("/api/state");
      state = data;
      applyState(force);
    } catch (e) {
      if (token) markDisconnected();
    }
  }

  function markDisconnected() {
    const pill = $("#topAgentPill");
    if (pill) {
      pill.classList.remove("online");
      pill.classList.add("offline");
      const txt = $("#topAgentText");
      if (txt) txt.textContent = "—";
    }
    const side = $("#sidebarStatus");
    if (side) {
      side.classList.remove("online");
      const st = $("#sidebarStatusText");
      if (st) st.textContent = t("errors.network");
    }
  }

  function applyState(force) {
    if (!state) return;
    renderDevice();
    renderAgent();
    renderLogs();
    renderKeys();
    renderKnown();
    renderTargets();
    renderSettings();
    syncFileConnections(false);
    updateTermCount();
  }

  function renderDevice() {
    const d = state.device || {};
    const idEl = $("#dashDeviceId");
    if (idEl) idEl.textContent = d.formattedId || d.id || "—";
    const fp = $("#dashFingerprint");
    if (fp) fp.textContent = "ed25519:" + (d.fingerprint || "—");
    const chip = $("#deviceAliasChip");
    if (chip) {
      if (d.alias) { chip.textContent = d.alias; chip.hidden = false; }
      else { chip.hidden = true; }
    }
    const tokEl = $("#dashAccessToken");
    if (tokEl) tokEl.textContent = tokenVisible ? (d.accessToken || "") : "••••••••";
    const toggle = $("#toggleTokenBtn");
    if (toggle) {
      const use = toggle.querySelector("use");
      if (use) use.setAttribute("href", tokenVisible ? "#i-eye-off" : "#i-eye");
      toggle.setAttribute("title", tokenVisible ? t("dashboard.device.hideToken") : t("dashboard.device.showToken"));
    }

    const ui = state.ui || {};
    const ver = ui.version || "dev";
    const vl = $("#versionLabel"); if (vl) vl.textContent = ver;
    const av = $("#aboutVersion"); if (av) av.textContent = ver;
    const ap = $("#aboutPlatform"); if (ap) ap.textContent = (ui.os || "—") + "/" + (ui.arch || "—");
    const ad = $("#aboutConfigDir"); if (ad) ad.textContent = d.dir || "—";
  }

  function transportLabel(key) {
    const map = { "LAN": "transport.lan", "CF-WSS": "transport.cf", "MQTT-WSS": "transport.mqtt", "NOSTR-443": "transport.nostr" };
    return map[key] ? t(map[key]) : key;
  }

  function statusText(st) {
    const s = String(st || "").toLowerCase();
    if (s.indexOf("online") >= 0 || s.indexOf("connected") >= 0 || s.indexOf("open") >= 0) return "up";
    if (s.indexOf("connect") >= 0 || s.indexOf("start") >= 0) return "connecting";
    if (s.indexOf("err") >= 0 || s.indexOf("offline") >= 0 || s.indexOf("fail") >= 0) return "down";
    return "connecting";
  }

  function renderAgent() {
    const ag = state.agent || {};
    const running = !!ag.running;
    const conns = state.connections || [];

    const pill = $("#topAgentPill");
    if (pill) {
      pill.classList.toggle("online", running);
      pill.classList.toggle("offline", !running);
    }
    const topText = $("#topAgentText");
    if (topText) topText.textContent = running ? t("agent.running") : t("agent.stopped");

    const side = $("#sidebarStatus");
    const sideText = $("#sidebarStatusText");
    if (side && sideText) {
      side.classList.toggle("online", running);
      sideText.textContent = running ? t("agent.running") : t("agent.stopped");
    }

    const dot = $("#agentStateDot");
    if (dot) {
      dot.classList.toggle("online", running);
      dot.classList.toggle("offline", !running);
    }
    const label = $("#agentStateLabel");
    if (label) label.textContent = running ? t("agent.running") : t("agent.stopped");
    const sub = $("#agentSubtitle");
    if (sub) sub.textContent = t("dashboard.agent.subtitle");

    const up = $("#agentUptime");
    if (up) {
      if (running && ag.startedAt && !String(ag.startedAt).startsWith("0001-")) {
        const started = new Date(ag.startedAt).getTime();
        const secs = isFinite(started) ? Math.max(0, (Date.now() - started) / 1000) : 0;
        up.textContent = t("agent.uptime", { t: fmtUptime(secs) });
      } else {
        up.textContent = running ? t("agent.uptime", { t: fmtUptime(0) }) : "—";
      }
    }
    const sc = $("#agentSessionsCount");
    if (sc) sc.textContent = String(conns.length);

    const btn = $("#agentToggleBtn");
    if (btn) {
      const use = btn.querySelector("use");
      if (use) use.setAttribute("href", running ? "#i-stop" : "#i-play");
      const span = btn.querySelector("span");
      if (span) span.textContent = running ? t("agent.stop") : t("agent.start");
      btn.disabled = btn.dataset.busy === "1";
    }

    const grid = $("#transportGrid");
    if (grid) {
      const statuses = ag.statuses || {};
      const order = ["LAN", "CF-WSS", "MQTT-WSS", "NOSTR-443"];
      const keys = order.filter(function (k) { return Object.prototype.hasOwnProperty.call(statuses, k) || running; });
      Object.keys(statuses).forEach(function (k) {
        if (keys.indexOf(k) < 0 && k !== "STUN-P2P") keys.push(k);
      });
      const sig = JSON.stringify(keys.map(function (k) { return [k, statuses[k] || ""]; })) + "|" + running + "|" + window.I18N.getLang();
      if (grid.dataset.sig !== sig) {
        grid.dataset.sig = sig;
        grid.textContent = "";
        if (!keys.length) {
          grid.appendChild(el("div", { class: "transport-item", style: "grid-column:1/-1" }, [
            el("span", { class: "transport-state", text: t("transport.offline") })
          ]));
        }
        keys.forEach(function (k) {
          const raw = statuses[k] || "";
          const st = !running ? "down" : raw ? statusText(raw) : "down";
          const stateLabel = st === "up" ? t("transport.online") : st === "connecting" ? t("transport.connecting") : st === "down" && raw === "" ? t("transport.offline") : (raw || t("transport.offline"));
          const item = el("div", { class: "transport-item" + (st === "up" ? " up" : ""), title: raw || "" }, [
            el("span", { class: "transport-name" }, [el("span", { class: "status-dot" + (st === "up" ? " online" : "") }), transportLabel(k)]),
            el("span", { class: "transport-state", text: stateLabel })
          ]);
          grid.appendChild(item);
        });
      }
    }
  }

  function renderLogs() {
    const logs = state.logs || [];
    const list = $("#logList");
    if (!list) return;
    const last = logs.length ? logs[logs.length - 1].id : 0;
    if (last === lastLogId && list.dataset.lang === window.I18N.getLang()) return;
    lastLogId = last;
    list.dataset.lang = window.I18N.getLang();
    const nearBottom = list.scrollHeight - list.scrollTop - list.clientHeight < 40;
    list.textContent = "";
    if (!logs.length) {
      list.appendChild(el("div", { class: "log-empty", text: t("logs.empty") }));
      return;
    }
    logs.forEach(function (entry) {
      const line = entry.line || "";
      const low = line.toLowerCase();
      const cls = (low.indexOf("fail") >= 0 || low.indexOf("error") >= 0 || low.indexOf("reject") >= 0 || low.indexOf("denied") >= 0) ? " err"
        : (low.indexOf("restart") >= 0 || low.indexOf("warn") >= 0) ? " warn" : "";
      list.appendChild(el("div", { class: "log-line" + cls }, [
        el("span", { class: "log-time", text: entry.time || "" }),
        el("span", { class: "log-text", text: line })
      ]));
    });
    if (nearBottom || lastLogId === 0) list.scrollTop = list.scrollHeight;
  }

  function renderKeys() {
    const keys = (state && state.keys) || [];
    const list = $("#keysList");
    if (!list) return;
    const sig = JSON.stringify(keys) + "|" + window.I18N.getLang();
    if (sig === keysSig) return;
    keysSig = sig;
    list.textContent = "";
    if (!keys.length) {
      list.appendChild(el("div", { class: "list-empty", text: t("settings.keys.empty") }));
      return;
    }
    keys.forEach(function (key, idx) {
      const parts = key.split(/\s+/);
      const title = parts.length >= 3 ? parts.slice(2).join(" ") : (parts.length >= 2 ? parts[1].slice(0, 24) + "…" : key);
      const copy = el("div", { class: "list-copy" }, [
        el("strong", { text: title }),
        el("code", { text: key })
      ]);
      const removeBtn = el("button", { class: "icon-btn danger", type: "button", title: t("actions.delete") }, [icon("trash")]);
      removeBtn.addEventListener("click", function () { removeKey(idx); });
      list.appendChild(el("div", { class: "list-item" }, [copy, removeBtn]));
    });
  }

  function renderKnown() {
    const known = (state && state.known) || [];
    const list = $("#knownList");
    if (!list) return;
    const sig = JSON.stringify(known.map(function (k) { return [k.id, k.formatted, k.publicKey]; })) + "|" + window.I18N.getLang();
    if (sig === knownSig) return;
    knownSig = sig;
    list.textContent = "";
    if (!known.length) {
      list.appendChild(el("div", { class: "list-empty", text: t("settings.known.empty") }));
      return;
    }
    known.forEach(function (k) {
      const copy = el("div", { class: "list-copy" }, [
        el("strong", { text: k.formatted || k.id }),
        el("code", { text: k.publicKey || "" })
      ]);
      const forgetBtn = el("button", { class: "icon-btn danger", type: "button", title: t("settings.known.forgetTitle") }, [icon("trash")]);
      forgetBtn.addEventListener("click", function () { forgetKnown(k); });
      list.appendChild(el("div", { class: "list-item" }, [copy, forgetBtn]));
    });
  }

  function renderTargets() {
    const dl = $("#targetList");
    if (!dl || !state) return;
    const targets = [];
    (state.known || []).forEach(function (k) { if (k.formatted) targets.push(k.formatted); });
    (state.connections || []).forEach(function (c) {
      const label = c.formatted || c.target;
      if (label && targets.indexOf(label) < 0) targets.push(label);
    });
    const sig = targets.join("|");
    if (sig === targetsSig) return;
    targetsSig = sig;
    dl.textContent = "";
    targets.forEach(function (v) { dl.appendChild(el("option", { value: v })); });
  }

  function renderSettings(force) {
    if (!state) return;
    if (settingsLoaded && settingsDirty && !force) return;
    const d = state.device || {};
    const ui = state.ui || {};
    const setVal = function (id, v) { const n = $(id); if (n) n.value = v === undefined || v === null ? "" : v; };
    setVal("#setAlias", d.alias || "");
    setVal("#setToken", d.accessToken || "");
    setVal("#setNetKey", d.netKey || "");
    setVal("#setCfUrl", d.cloudflareUrl || "");
    setVal("#setCfToken", d.cloudflareToken || "");
    setVal("#setMqtt", (d.mqttBrokers || []).join("\n"));
    setVal("#setNostr", (d.nostrRelays || []).join("\n"));
    const auto = $("#setAutoAgent"); if (auto) auto.checked = !!ui.autoStart;
    const launch = $("#setLaunchAtLogin"); if (launch) launch.checked = !!ui.launchAtLogin;
    settingsLoaded = true;
    if (force) settingsDirty = false;
  }

  /* ------------------------------------------------------------------ */
  /* Agent / keys / known / config actions                               */
  /* ------------------------------------------------------------------ */

  async function toggleAgent() {
    if (!state || !state.agent) return;
    const running = !!state.agent.running;
    const btn = $("#agentToggleBtn");
    if (btn) { btn.dataset.busy = "1"; btn.disabled = true; }
    try {
      await api(running ? "/api/agent/stop" : "/api/agent/start", { json: {} });
      showToast(running ? t("toast.agentStopped") : t("toast.agentStarted"), "success");
    } catch (e) {
      showToast(e.message || t("errors.generic"), "error");
    } finally {
      if (btn) { btn.dataset.busy = "0"; btn.disabled = false; }
      await refreshState(true);
    }
  }

  async function addKey() {
    const input = $("#newKeyInput");
    if (!input) return;
    const key = input.value.trim();
    if (!key) { showToast(t("settings.keys.addPlaceholder"), "error"); input.focus(); return; }
    try {
      await api("/api/keys/add", { json: { key: key } });
      input.value = "";
      showToast(t("toast.keyAdded"), "success");
      await refreshState(true);
    } catch (e) {
      showToast(e.message || t("errors.generic"), "error");
    }
  }

  async function removeKey(index) {
    const ok = await askConfirm({
      title: t("settings.keys.removeTitle"),
      message: t("settings.keys.removeMessage"),
      okText: t("actions.delete"),
      danger: true
    });
    if (!ok) return;
    try {
      await api("/api/keys/remove", { json: { index: index } });
      showToast(t("toast.keyRemoved"), "success");
      await refreshState(true);
    } catch (e) {
      showToast(e.message || t("errors.generic"), "error");
    }
  }

  async function forgetKnown(k) {
    const ok = await askConfirm({
      title: t("settings.known.forgetTitle"),
      message: t("settings.known.forgetMessage", { id: k.formatted || k.id }),
      okText: t("actions.delete"),
      danger: true
    });
    if (!ok) return;
    try {
      await api("/api/known/forget", { json: { id: k.id } });
      showToast(t("toast.forgotten"), "success");
      await refreshState(true);
    } catch (e) {
      showToast(e.message || t("errors.generic"), "error");
    }
  }

  function splitLines(v) {
    return String(v || "").split(/\r?\n/).map(function (s) { return s.trim(); }).filter(Boolean);
  }

  async function saveSettings(e) {
    e.preventDefault();
    const btn = $("#settingsSaveBtn");
    const errEl = $("#settingsError");
    const okEl = $("#settingsOk");
    if (errEl) { errEl.hidden = true; errEl.textContent = ""; }
    if (okEl) okEl.hidden = true;
    if (btn) btn.disabled = true;
    const payload = {
      alias: ($("#setAlias") || {}).value || "",
      accessToken: ($("#setToken") || {}).value || "",
      netKey: ($("#setNetKey") || {}).value || "",
      cloudflareUrl: ($("#setCfUrl") || {}).value || "",
      cloudflareToken: ($("#setCfToken") || {}).value || "",
      mqttBrokers: splitLines(($("#setMqtt") || {}).value || ""),
      nostrRelays: splitLines(($("#setNostr") || {}).value || ""),
      autoStart: !!($("#setAutoAgent") || {}).checked,
      launchAtLogin: !!($("#setLaunchAtLogin") || {}).checked
    };
    try {
      await api("/api/config", { json: payload });
      settingsDirty = false;
      if (okEl) {
        okEl.hidden = false;
        if (settingsOkTimer) clearTimeout(settingsOkTimer);
        settingsOkTimer = setTimeout(function () { okEl.hidden = true; }, 2800);
      }
      showToast(t("toast.configSaved"), "success");
      await refreshState(true);
    } catch (err) {
      if (errEl) { errEl.hidden = false; errEl.textContent = err.message || t("settings.saveFailed"); }
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  async function quitApp() {
    const ok = await askConfirm({
      title: t("settings.about.quitTitle"),
      message: t("settings.about.quitMessage"),
      okText: t("actions.quit"),
      danger: true
    });
    if (!ok) return;
    try {
      await api("/api/quit", { json: {} });
    } catch (e) { /* server may drop connection as it exits */ }
    quitting = true;
    if (pollTimer) clearInterval(pollTimer);
    tabs.slice().forEach(function (tb) { closeTab(tb, true); });
    const gate = $("#tokenGate");
    if (gate) {
      const h2 = gate.querySelector("h2"), p = gate.querySelector("p");
      if (h2) { h2.removeAttribute("data-i18n"); h2.textContent = "RSSH"; }
      if (p) { p.removeAttribute("data-i18n"); p.textContent = t("toast.quitSent"); }
      gate.hidden = false;
    }
  }

  /* ------------------------------------------------------------------ */
  /* Connections & connect modal                                         */
  /* ------------------------------------------------------------------ */

  function openConnectModal(intent) {
    modalIntent = intent === "files" ? "files" : "terminal";
    const dlg = $("#connectModal");
    const errEl = $("#modalConnectError");
    if (errEl) { errEl.hidden = true; errEl.textContent = ""; }
    const btn = $("#modalConnectBtn");
    if (btn) { btn.classList.remove("loading"); btn.disabled = false; }
    const cmd = $("#modalCommand");
    if (cmd) cmd.value = "";
    const tok = $("#modalToken");
    if (tok) tok.value = "";
    setTimeout(function () {
      const target = $("#modalTarget");
      if (target) { target.focus(); }
    }, 30);
    openDialog("connectModal");
    if (dlg && intent !== "files") { /* keep target empty for new connection */ }
  }

  async function submitConnectModal(e) {
    if (e) e.preventDefault();
    if (connecting) return;
    const target = (($("#modalTarget") || {}).value || "").trim();
    const password = ($("#modalToken") || {}).value || "";
    const transport = ($("#modalTransport") || {}).value || "auto";
    const cmd = (($("#modalCommand") || {}).value || "").trim();
    const errEl = $("#modalConnectError");
    const btn = $("#modalConnectBtn");
    if (!target) {
      if (errEl) { errEl.hidden = false; errEl.textContent = t("connect.targetLabel"); }
      return;
    }
    connecting = true;
    if (errEl) { errEl.hidden = true; errEl.textContent = ""; }
    if (btn) { btn.classList.add("loading"); btn.disabled = true; }
    try {
      const res = await api("/api/connect", { json: { target: target, password: password, transport: transport } });
      connecting = false;
      closeDialog("connectModal");
      if (modalIntent === "files") {
        file.connId = res.id;
        file.loaded = false;
        await refreshState(true);
        syncFileConnections(true);
        await loadFiles("");
        showToast(t("toast.connected", { target: res.formatted || target }), "success");
      } else {
        await refreshState(true);
        const tab = createTerminalTab(res, cmd);
        showView("terminal");
        showToast(t("toast.connected", { target: res.formatted || target }), "success");
        if (tab) activateTab(tab, true);
      }
    } catch (err) {
      if (errEl) { errEl.hidden = false; errEl.textContent = err.message || t("connect.failed"); }
      if (err && /unauthorized|not found/i.test(err.message || "")) { /* keep message */ }
    } finally {
      connecting = false;
      if (btn) { btn.classList.remove("loading"); btn.disabled = false; }
    }
  }

  async function submitDashboardConnect(e) {
    e.preventDefault();
    const target = (($("#dashTarget") || {}).value || "").trim();
    const password = ($("#dashToken") || {}).value || "";
    const transport = ($("#dashTransport") || {}).value || "auto";
    const errEl = $("#dashConnectError");
    const btn = $("#dashConnectBtn");
    if (!target) {
      if (errEl) { errEl.hidden = false; errEl.textContent = t("connect.targetLabel"); }
      return;
    }
    if (errEl) { errEl.hidden = true; errEl.textContent = ""; }
    if (btn) btn.disabled = true;
    try {
      const res = await api("/api/connect", { json: { target: target, password: password, transport: transport } });
      if ($("#dashToken")) $("#dashToken").value = "";
      await refreshState(true);
      createTerminalTab(res, "");
      showView("terminal");
      showToast(t("toast.connected", { target: res.formatted || target }), "success");
    } catch (err) {
      if (errEl) { errEl.hidden = false; errEl.textContent = err.message || t("connect.failed"); }
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  /* ------------------------------------------------------------------ */
  /* Terminal tabs                                                       */
  /* ------------------------------------------------------------------ */

  function updateTermCount() {
    const badge = $("#navTermCount");
    if (badge) {
      badge.textContent = String(tabs.length);
      badge.hidden = tabs.length === 0;
    }
    const empty = $("#termEmpty");
    if (empty) empty.hidden = tabs.length > 0;
    const closeBtn = $("#termCloseBtn");
    if (closeBtn) closeBtn.hidden = tabs.length === 0;
  }

  function updateTabElement(tab) {
    if (!tab || !tab.tabEl) return;
    const dot = tab.tabEl.querySelector(".tab-dot");
    if (dot) {
      dot.style.background = tab.status === "connected" ? "var(--emerald)" : (tab.status === "connecting" ? "var(--amber)" : "var(--slate)");
    }
    tab.tabEl.classList.toggle("closed", tab.status !== "connected" && tab.status !== "connecting");
    tab.tabEl.classList.toggle("active", activeTab === tab);
    tab.tabEl.title = tab.target + (tab.engine ? " · " + tab.engine : "");
  }

  function showTabBanner(tab, text, showReconnect) {
    if (!tab || !tab.banner) return;
    tab.banner.hidden = false;
    const txt = tab.banner.querySelector(".term-banner-text");
    if (txt) txt.textContent = text;
    const actions = tab.banner.querySelector(".term-reconnect");
    if (actions) {
      actions.textContent = "";
      if (showReconnect) {
        const btn = el("button", { class: "btn btn-secondary btn-sm", type: "button" }, [icon("refresh"), el("span", { text: t("terminal.reconnect") })]);
        btn.addEventListener("click", function () { reconnectTab(tab); });
        actions.appendChild(btn);
      }
    }
  }

  function hideTabBanner(tab) {
    if (tab && tab.banner) tab.banner.hidden = true;
  }

  function createTerminalTab(conn, cmd) {
    if (!window.Terminal || !window.FitAddon) {
      showToast("xterm assets failed to load", "error");
      return null;
    }
    const target = conn.formatted || conn.target || conn.id;
    const tab = {
      connId: conn.id,
      target: target,
      engine: conn.engine || "",
      cmd: cmd || "",
      ws: null,
      term: null,
      fit: null,
      pane: null,
      tabEl: null,
      banner: null,
      status: "connecting",
      userClosed: false
    };

    const tabEl = el("div", { class: "term-tab", role: "tab", tabindex: "0" }, [
      el("span", { class: "tab-dot" }),
      el("span", { class: "tab-title", text: target }),
      el("button", { class: "tab-close", type: "button", title: t("actions.close") }, [icon("x")])
    ]);
    tabEl.querySelector(".tab-close").addEventListener("click", function (ev) {
      ev.stopPropagation();
      closeTab(tab);
    });
    tabEl.addEventListener("click", function () { activateTab(tab, true); });
    tabEl.addEventListener("keydown", function (ev) {
      if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); activateTab(tab, true); }
    });
    tab.tabEl = tabEl;
    $("#termTabList").appendChild(tabEl);

    const pane = el("div", { class: "term-pane" });
    const banner = el("div", { class: "term-status-banner", hidden: "" }, [
      el("span", { class: "term-banner-text" }),
      el("span", { class: "term-reconnect" })
    ]);
    pane.appendChild(banner);
    tab.banner = banner;

    // The terminal mount must exist inside the pane before xterm opens.
    const mount = el("div", { class: "term-mount" });
    mount.style.width = "100%";
    mount.style.height = "100%";
    pane.insertBefore(mount, banner);
    $("#termPanes").appendChild(pane);
    tab.pane = pane;

    const term = new window.Terminal({
      cursorBlink: true,
      cursorStyle: "bar",
      fontFamily: '"JetBrains Mono", "Vazirmatn", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
      fontSize: 13,
      lineHeight: 1.2,
      scrollback: 8000,
      theme: {
        background: "#070a12",
        foreground: "#dbe4ff",
        cursor: "#22d3ee",
        cursorAccent: "#070a12",
        selectionBackground: "rgba(99, 102, 241, 0.38)",
        black: "#1b2238",
        red: "#fb7185",
        green: "#34d399",
        yellow: "#fbbf24",
        blue: "#60a5fa",
        magenta: "#c084fc",
        cyan: "#22d3ee",
        white: "#e2e8f0",
        brightBlack: "#64748b",
        brightRed: "#fda4af",
        brightGreen: "#6ee7b7",
        brightYellow: "#fde68a",
        brightBlue: "#93c5fd",
        brightMagenta: "#d8b4fe",
        brightCyan: "#67e8f9",
        brightWhite: "#f8fafc"
      }
    });
    const fit = new window.FitAddon.FitAddon();
    term.loadAddon(fit);
    term.open(mount);
    tab.term = term;
    tab.fit = fit;

    const textEncoder = new TextEncoder();
    term.onData(function (data) {
      if (tab.ws && tab.ws.readyState === WebSocket.OPEN) {
        tab.ws.send(textEncoder.encode(data));
      }
    });
    term.onResize(function (size) {
      if (tab.ws && tab.ws.readyState === WebSocket.OPEN) {
        tab.ws.send(JSON.stringify({ type: "resize", cols: size.cols, rows: size.rows }));
      }
    });

    tabs.push(tab);
    updateTermCount();
    activateTab(tab, true);
    requestAnimationFrame(function () {
      fitTab(tab);
      openTermSocket(tab);
    });
    return tab;
  }

  function fitTab(tab) {
    if (!tab || !tab.fit || !tab.pane) return;
    if (!tab.pane.classList.contains("active")) return;
    const mount = tab.pane.querySelector(".term-mount");
    if (!mount || mount.clientWidth < 20 || mount.clientHeight < 20) return;
    try { tab.fit.fit(); } catch (e) { /* ignore */ }
  }

  function fitActiveTab() {
    if (activeTab) fitTab(activeTab);
  }

  function activateTab(tab, focus) {
    if (!tab) return;
    activeTab = tab;
    tabs.forEach(function (tb) {
      if (tb.pane) tb.pane.classList.toggle("active", tb === tab);
      if (tb.tabEl) tb.tabEl.classList.toggle("active", tb === tab);
    });
    requestAnimationFrame(function () {
      fitTab(tab);
      if (focus && tab.term) { try { tab.term.focus(); } catch (e) { /* ignore */ } }
    });
  }

  function reconnectTab(tab) {
    if (!tab || tab.userClosed) return;
    const alive = state && (state.connections || []).some(function (c) { return c.id === tab.connId; });
    if (!alive) {
      showToast(t("terminal.connectionLost"), "error");
      return;
    }
    hideTabBanner(tab);
    openTermSocket(tab);
  }

  function openTermSocket(tab) {
    if (tab.userClosed) return;
    if (tab.ws && (tab.ws.readyState === WebSocket.OPEN || tab.ws.readyState === WebSocket.CONNECTING)) return;
    tab.status = "connecting";
    updateTabElement(tab);
    showTabBanner(tab, t("terminal.connecting"), false);
    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    let url = proto + "//" + window.location.host + "/ws/term?token=" + enc(token) +
      "&id=" + enc(tab.connId) + "&cols=" + tab.term.cols + "&rows=" + tab.term.rows;
    if (tab.cmd) url += "&cmd=" + enc(tab.cmd);
    let ws;
    try {
      ws = new WebSocket(url);
    } catch (e) {
      tab.status = "closed";
      updateTabElement(tab);
      showTabBanner(tab, (e && e.message) || t("terminal.connectionLost"), false);
      return;
    }
    ws.binaryType = "arraybuffer";
    tab.ws = ws;

    ws.onmessage = function (ev) {
      if (tab.ws !== ws) return;
      if (typeof ev.data === "string") {
        let msg;
        try { msg = JSON.parse(ev.data); } catch (e) { return; }
        if (!msg || !msg.type) return;
        if (msg.type === "connected") {
          tab.status = "connected";
          updateTabElement(tab);
          hideTabBanner(tab);
        } else if (msg.type === "error") {
          tab.status = "closed";
          updateTabElement(tab);
          tab.term.writeln("\r\n\x1b[31m" + (msg.message || t("terminal.connectionLost")) + "\x1b[0m");
          showTabBanner(tab, msg.message || t("terminal.connectionLost"), true);
        } else if (msg.type === "exit") {
          tab.status = "exited";
          updateTabElement(tab);
          const detail = msg.code ? t("terminal.exited", { code: msg.code }) : t("terminal.remoteClosed");
          showTabBanner(tab, msg.message ? detail + " — " + msg.message : detail, true);
        }
      } else if (ev.data instanceof ArrayBuffer) {
        tab.term.write(new Uint8Array(ev.data));
      } else if (ev.data instanceof Blob) {
        ev.data.arrayBuffer().then(function (buf) {
          if (tab.ws === ws) tab.term.write(new Uint8Array(buf));
        }).catch(function () {});
      }
    };

    ws.onclose = function () {
      if (tab.ws !== ws) return;
      tab.ws = null;
      if (tab.userClosed) return;
      if (tab.status === "connected" || tab.status === "connecting") {
        tab.status = "closed";
        updateTabElement(tab);
        showTabBanner(tab, t("terminal.connectionLost"), true);
      }
    };
    ws.onerror = function () { /* onclose handles UI */ };
  }

  function closeTab(tab, skipDisconnect) {
    if (!tab) return;
    tab.userClosed = true;
    if (tab.ws) {
      try { tab.ws.close(); } catch (e) { /* ignore */ }
      tab.ws = null;
    }
    if (tab.term) {
      try { tab.term.dispose(); } catch (e) { /* ignore */ }
    }
    if (tab.pane && tab.pane.parentNode) tab.pane.parentNode.removeChild(tab.pane);
    if (tab.tabEl && tab.tabEl.parentNode) tab.tabEl.parentNode.removeChild(tab.tabEl);
    tabs = tabs.filter(function (tb) { return tb !== tab; });
    if (activeTab === tab) {
      activeTab = tabs.length ? tabs[tabs.length - 1] : null;
      if (activeTab) activateTab(activeTab, true);
    }
    updateTermCount();
    if (!skipDisconnect && tab.connId) {
      api("/api/disconnect", { json: { id: tab.connId } }).then(function () {
        refreshState(true);
      }).catch(function () { /* connection may already be gone */ });
    }
  }

  function closeAllTerminals() {
    tabs.slice().forEach(function (tb) { closeTab(tb); });
  }

  /* ------------------------------------------------------------------ */
  /* File manager                                                        */
  /* ------------------------------------------------------------------ */

  function connLabel(c) {
    const target = c.formatted || c.target || c.id;
    return target + (c.engine ? " · " + c.engine : "");
  }

  function syncFileConnections(force) {
    const sel = $("#fileConnSelect");
    if (!sel || !state) return;
    const conns = state.connections || [];
    const sig = JSON.stringify(conns.map(function (c) { return [c.id, connLabel(c)]; })) + "|" + file.connId;
    if (!force && sig === connsSig) {
      updateFilesChrome();
      return;
    }
    connsSig = sig;
    const prev = file.connId;
    if (!conns.some(function (c) { return c.id === file.connId; })) {
      file.connId = conns.length ? conns[0].id : "";
      if (file.connId !== prev) {
        file.loaded = false;
        file.path = "";
        file.entries = [];
      }
    }
    sel.textContent = "";
    sel.appendChild(el("option", { value: "", text: t("files.noConnOption") }));
    conns.forEach(function (c) {
      sel.appendChild(el("option", { value: c.id, text: connLabel(c) }));
    });
    sel.value = file.connId;
    updateFilesChrome();
    if (currentView === "files" && file.connId && !file.loaded && !file.loading) {
      loadFiles(file.path || "");
    }
  }

  function updateFilesChrome() {
    const hasConn = !!file.connId;
    const empty = $("#fileEmpty");
    const table = $("#fileTableWrap");
    if (!empty || !table) return;
    const hasEntries = hasConn && file.loaded;
    if (!hasConn) {
      empty.hidden = false;
      table.hidden = true;
      const title = $("#fileEmptyTitle"), desc = $("#fileEmptyDesc");
      if (title) { title.removeAttribute("data-i18n"); title.textContent = t("files.emptyNoConn.title"); }
      if (desc) { desc.removeAttribute("data-i18n"); desc.textContent = t("files.emptyNoConn.desc"); }
    } else {
      empty.hidden = hasEntries;
      table.hidden = !hasEntries;
    }
    ["#fileUpBtn", "#fileRefreshBtn", "#fileMkdirBtn", "#fileUploadBtn", "#filePathForm"].forEach(function (sel) {
      const n = $(sel);
      if (!n) return;
      const input = n.querySelector && n.querySelector("input");
      if (n.tagName === "FORM") {
        const inp = n.querySelector("input");
        if (inp) inp.disabled = !hasConn;
        const b = n.querySelector("button");
        if (b) b.disabled = !hasConn;
      } else {
        n.disabled = !hasConn;
      }
    });
    const pathInput = $("#filePathInput");
    if (pathInput && !hasConn) pathInput.value = "";
  }

  async function loadFiles(path) {
    if (!file.connId) { updateFilesChrome(); return; }
    const connId = file.connId;
    const req = ++file.req;
    file.loading = true;
    const loading = $("#fileLoading");
    if (loading) loading.hidden = false;
    try {
      const res = await api("/api/sftp/list", { json: { connId: connId, path: path || "" } });
      if (file.connId !== connId || req !== file.req) return;
      file.path = res.path || "/";
      file.parent = res.parent || "/";
      file.entries = (res.entries || []).slice().sort(function (a, b) {
        if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
        return String(a.name).localeCompare(String(b.name), undefined, { numeric: true, sensitivity: "base" });
      });
      file.loaded = true;
      const pathInput = $("#filePathInput");
      if (pathInput) pathInput.value = file.path;
      renderFileTable();
      updateFilesChrome();
    } catch (e) {
      if (file.connId === connId && req === file.req) {
        showToast(e.message || t("errors.generic"), "error");
        if (/not found or closed|not found/i.test(e.message || "")) {
          file.loaded = false;
          file.entries = [];
          file.path = "";
          await refreshState(true);
          syncFileConnections(true);
          updateFilesChrome();
        }
      }
    } finally {
      if (req === file.req) {
        file.loading = false;
        if (loading) loading.hidden = true;
      }
    }
  }

  function fileIconInfo(entry) {
    if (entry.isDir) return { cls: "dir", icon: "folder" };
    const ext = extOf(entry.name);
    if (["png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "ico", "avif"].indexOf(ext) >= 0) return { cls: "img", icon: "image" };
    if (["js", "ts", "tsx", "jsx", "go", "py", "rb", "rs", "c", "h", "cpp", "java", "sh", "bash", "zsh", "ps1", "json", "yaml", "yml", "toml", "xml", "html", "css", "sql"].indexOf(ext) >= 0) return { cls: "code", icon: "code" };
    if (["zip", "tar", "gz", "tgz", "bz2", "xz", "7z", "rar", "zst"].indexOf(ext) >= 0) return { cls: "archive", icon: "archive" };
    if (["txt", "md", "log", "conf", "cfg", "ini", "csv"].indexOf(ext) >= 0) return { cls: "", icon: "file-text" };
    return { cls: "", icon: "file" };
  }

  function renderFileTable() {
    const tbody = $("#fileList");
    if (!tbody) return;
    tbody.textContent = "";
    if (!file.entries.length) {
      tbody.appendChild(el("tr", { class: "files-empty-row" }, [el("td", { colspan: "4", text: t("files.emptyDir") })]));
      return;
    }
    file.entries.forEach(function (entry) {
      const isDir = !!entry.isDir;
      const info = fileIconInfo(entry);
      const iconBox = el("span", { class: "file-icon" + (isDir ? " dir" : info.cls ? " " + info.cls : "") }, [icon(info.icon)]);
      const name = el("span", { class: "file-name", text: entry.name });
      const nameCell = el("td", null, [el("div", { class: "file-name-cell" }, [iconBox, name])]);
      const sizeCell = el("td", { class: "col-size file-size", text: isDir ? "—" : fmtSize(entry.size) });
      const modCell = el("td", { class: "col-mod file-mod", text: fmtTime(entry.modTime) });

      const actions = el("div", { class: "file-actions" });
      if (!isDir) {
        const dl = el("button", { class: "icon-btn", type: "button", title: t("files.download") }, [icon("download")]);
        dl.addEventListener("click", function (ev) { ev.stopPropagation(); downloadFile(entry); });
        actions.appendChild(dl);
      }
      const rn = el("button", { class: "icon-btn", type: "button", title: t("files.rename") }, [icon("edit")]);
      rn.addEventListener("click", function (ev) { ev.stopPropagation(); renameEntry(entry); });
      actions.appendChild(rn);
      const del = el("button", { class: "icon-btn danger", type: "button", title: t("files.delete") }, [icon("trash")]);
      del.addEventListener("click", function (ev) { ev.stopPropagation(); deleteEntry(entry); });
      actions.appendChild(del);
      const actionsCell = el("td", { class: "col-actions" }, [actions]);

      const tr = el("tr", { class: isDir ? "dir" : "" }, [nameCell, sizeCell, modCell, actionsCell]);
      if (isDir) {
        tr.addEventListener("click", function (ev) {
          if (ev.target.closest && ev.target.closest(".file-actions")) return;
          loadFiles(entry.path);
        });
      }
      tbody.appendChild(tr);
    });
  }

  function downloadFile(entry) {
    if (!file.connId) return;
    const url = "/api/sftp/download?connId=" + enc(file.connId) + "&path=" + enc(entry.path) + "&token=" + enc(token);
    const a = document.createElement("a");
    a.href = url;
    a.download = entry.name || "download";
    a.rel = "noopener";
    a.style.display = "none";
    document.body.appendChild(a);
    a.click();
    setTimeout(function () { if (a.parentNode) a.parentNode.removeChild(a); }, 500);
    showToast(t("files.downloading", { name: entry.name }), "info");
  }

  function setTransfer(name, ratio) {
    const bar = $("#transferBar");
    if (!bar) return;
    bar.hidden = false;
    const txt = $("#transferText");
    if (txt) txt.textContent = t("files.uploading", { name: name });
    const pct = Math.max(0, Math.min(100, Math.round(ratio * 100)));
    const p = $("#transferPercent");
    if (p) p.textContent = pct + "%";
    const fill = $("#transferFill");
    if (fill) fill.style.width = pct + "%";
  }

  function hideTransfer(delay) {
    setTimeout(function () {
      const bar = $("#transferBar");
      if (bar) bar.hidden = true;
      const fill = $("#transferFill");
      if (fill) fill.style.width = "0%";
    }, delay || 0);
  }

  function uploadOne(connId, dir, fileObj) {
    return new Promise(function (resolve, reject) {
      const xhr = new XMLHttpRequest();
      const url = "/api/sftp/upload?connId=" + enc(connId) + "&dir=" + enc(dir) + "&name=" + enc(fileObj.name);
      xhr.open("POST", url);
      xhr.setRequestHeader("X-Rssh-Token", token);
      xhr.setRequestHeader("Content-Type", "application/octet-stream");
      xhr.upload.onprogress = function (ev) {
        if (ev.lengthComputable) setTransfer(fileObj.name, ev.loaded / ev.total);
      };
      xhr.onload = function () {
        let data = null;
        try { data = JSON.parse(xhr.responseText); } catch (e) { /* ignore */ }
        if (xhr.status >= 200 && xhr.status < 300) resolve(data || {});
        else reject(new Error((data && data.error) || ("HTTP " + xhr.status)));
      };
      xhr.onerror = function () { reject(new Error(t("errors.uploadFailed"))); };
      xhr.onabort = function () { reject(new Error(t("errors.uploadFailed"))); };
      setTransfer(fileObj.name, 0);
      xhr.send(fileObj);
    });
  }

  async function uploadFiles(fileList, dir) {
    if (!file.connId) { showToast(t("files.connBusy"), "error"); return; }
    const list = Array.prototype.slice.call(fileList || []);
    if (!list.length) return;
    const connId = file.connId;
    const targetDir = dir || file.path || "/";
    let uploaded = 0;
    for (let i = 0; i < list.length; i++) {
      const f = list[i];
      try {
        await uploadOne(connId, targetDir, f);
        uploaded++;
      } catch (e) {
        showToast((f.name || "") + ": " + (e.message || t("errors.uploadFailed")), "error", 6000);
      }
    }
    hideTransfer(400);
    if (uploaded > 0) {
      showToast(list.length === 1 ? t("files.uploaded", { name: list[0].name }) : (uploaded + " / " + list.length), "success");
      if (file.connId === connId) await loadFiles(file.path);
    }
  }

  async function createFolder() {
    if (!file.connId) return;
    const name = await askPrompt({
      title: t("files.newFolderTitle"),
      label: t("files.newFolderLabel"),
      placeholder: "new-folder",
      okText: t("actions.newFolder"),
      emptyError: t("errors.mkdirFailed")
    });
    if (name === null) return;
    try {
      await api("/api/sftp/mkdir", { json: { connId: file.connId, path: joinRemote(file.path || "/", name) } });
      showToast(t("toast.folderCreated"), "success");
      await loadFiles(file.path);
    } catch (e) {
      showToast(e.message || t("errors.mkdirFailed"), "error");
    }
  }

  async function renameEntry(entry) {
    if (!file.connId) return;
    const name = await askPrompt({
      title: t("files.renameTitle"),
      label: t("files.renameLabel"),
      value: entry.name,
      okText: t("actions.save"),
      emptyError: t("errors.renameFailed")
    });
    if (name === null || name === entry.name) return;
    try {
      await api("/api/sftp/rename", { json: { connId: file.connId, oldPath: entry.path, newPath: joinRemote(file.path || "/", name) } });
      showToast(t("toast.renamed"), "success");
      await loadFiles(file.path);
    } catch (e) {
      showToast(e.message || t("errors.renameFailed"), "error");
    }
  }

  async function deleteEntry(entry) {
    if (!file.connId) return;
    const ok = await askConfirm({
      title: t("files.deleteTitle", { name: entry.name }),
      message: t("files.deleteMessage", { name: entry.name }),
      okText: t("actions.delete"),
      danger: true
    });
    if (!ok) return;
    try {
      await api("/api/sftp/remove", { json: { connId: file.connId, path: entry.path, isDir: !!entry.isDir } });
      showToast(t("toast.deleted"), "success");
      await loadFiles(file.path);
    } catch (e) {
      showToast(e.message || t("errors.deleteFailed"), "error");
    }
  }

  /* ------------------------------------------------------------------ */
  /* Event bindings                                                      */
  /* ------------------------------------------------------------------ */

  function bindEvents() {
    // Navigation
    $$(".nav-item").forEach(function (btn) {
      btn.addEventListener("click", function () { showView(btn.dataset.view); });
    });
    $("#mobileMenuBtn").addEventListener("click", function () {
      $("#sidebar").classList.toggle("open");
      $("#sidebarBackdrop").classList.toggle("open");
    });
    $("#sidebarBackdrop").addEventListener("click", closeSidebar);

    $("#langToggle").addEventListener("click", function () {
      const next = window.I18N.getLang() === "fa" ? "en" : "fa";
      window.I18N.setLang(next);
      updateLangButton();
      updateViewMeta();
      updateFilesChrome();
      // Re-render dynamic pieces in the new language.
      keysSig = ""; knownSig = ""; connsSig = ""; targetsSig = "";
      const grid = $("#transportGrid");
      if (grid) grid.dataset.sig = "";
      renderLogs();
      if (state) applyState();
      if (currentView === "files" && file.loaded) renderFileTable();
      closeSidebar();
    });

    // Quick actions
    $("#topQuickConnect").addEventListener("click", function () { openConnectModal("terminal"); });
    $("#termNewBtn").addEventListener("click", function () { openConnectModal("terminal"); });
    $("#termEmptyConnect").addEventListener("click", function () { openConnectModal("terminal"); });
    $("#termCloseBtn").addEventListener("click", function () { if (activeTab) closeTab(activeTab); });
    $("#fileNewConnBtn").addEventListener("click", function () { openConnectModal("files"); });
    $("#fileEmptyConnect").addEventListener("click", function () { openConnectModal("files"); });

    // Modals
    $("#connectForm").addEventListener("submit", submitConnectModal);
    $$("[data-close-dialog]").forEach(function (btn) {
      btn.addEventListener("click", function () { closeDialog(btn.getAttribute("data-close-dialog")); });
    });
    $$("dialog.modal").forEach(function (dlg) {
      dlg.addEventListener("click", function (ev) { if (ev.target === dlg) dlg.close(); });
    });

    // Dashboard
    $("#dashConnectForm").addEventListener("submit", submitDashboardConnect);
    $("#copyDeviceIdBtn").addEventListener("click", async function () {
      const text = (state && state.device && (state.device.formattedId || state.device.id)) || "";
      const ok = await copyText(text);
      showToast(ok ? t("toast.copied") : t("toast.copyFailed"), ok ? "success" : "error");
    });
    $("#copyTokenBtn").addEventListener("click", async function () {
      const text = (state && state.device && state.device.accessToken) || "";
      const ok = await copyText(text);
      showToast(ok ? t("toast.copied") : t("toast.copyFailed"), ok ? "success" : "error");
    });
    $("#toggleTokenBtn").addEventListener("click", function () {
      tokenVisible = !tokenVisible;
      if (state) renderDevice();
    });
    $("#agentToggleBtn").addEventListener("click", toggleAgent);

    // Settings
    $("#settingsForm").addEventListener("submit", saveSettings);
    $("#settingsForm").addEventListener("input", function () { settingsDirty = true; });
    $("#settingsForm").addEventListener("change", function () { settingsDirty = true; });
    $$(".reveal-btn").forEach(function (btn) {
      btn.addEventListener("click", function () {
        const input = document.getElementById(btn.getAttribute("data-target"));
        if (!input) return;
        const show = input.type === "password";
        input.type = show ? "text" : "password";
        const use = btn.querySelector("use");
        if (use) use.setAttribute("href", show ? "#i-eye-off" : "#i-eye");
        btn.setAttribute("title", show ? t("actions.hide") : t("actions.show"));
      });
    });
    $("#addKeyBtn").addEventListener("click", addKey);
    $("#quitBtn").addEventListener("click", quitApp);

    // Files
    $("#fileConnSelect").addEventListener("change", function (e) {
      const id = e.target.value;
      if (id === file.connId) return;
      file.connId = id;
      file.loaded = false;
      file.path = "";
      file.entries = [];
      connsSig = "";
      updateFilesChrome();
      if (id) loadFiles(""); else updateFilesChrome();
    });
    $("#filePathForm").addEventListener("submit", function (e) {
      e.preventDefault();
      const p = ($("#filePathInput").value || "").trim();
      if (file.connId) loadFiles(p);
    });
    $("#fileUpBtn").addEventListener("click", function () {
      if (!file.connId) return;
      if (file.parent && file.parent !== file.path) loadFiles(file.parent);
    });
    $("#fileRefreshBtn").addEventListener("click", function () {
      if (file.connId) loadFiles(file.path);
    });
    $("#fileMkdirBtn").addEventListener("click", createFolder);
    $("#fileUploadBtn").addEventListener("click", function () {
      if (!file.connId) { showToast(t("files.connBusy"), "error"); return; }
      const input = $("#fileInput");
      input.value = "";
      input.click();
    });
    $("#fileInput").addEventListener("change", function (e) {
      const files = e.target.files;
      if (files && files.length) uploadFiles(files, file.path || "/");
    });

    // Drag & drop upload
    const dropZone = $("#fileDropZone");
    let dragDepth = 0;
    ["dragenter", "dragover"].forEach(function (evName) {
      dropZone.addEventListener(evName, function (e) {
        if (!file.connId) return;
        const types = e.dataTransfer && e.dataTransfer.types;
        if (types && Array.prototype.indexOf.call(types, "Files") < 0) return;
        e.preventDefault();
        if (evName === "dragenter") dragDepth++;
        dropZone.classList.add("dragover");
      });
    });
    dropZone.addEventListener("dragleave", function () {
      dragDepth = Math.max(0, dragDepth - 1);
      if (dragDepth === 0) dropZone.classList.remove("dragover");
    });
    dropZone.addEventListener("drop", function (e) {
      e.preventDefault();
      dragDepth = 0;
      dropZone.classList.remove("dragover");
      if (!file.connId) { showToast(t("files.connBusy"), "error"); return; }
      const files = e.dataTransfer && e.dataTransfer.files;
      if (files && files.length) uploadFiles(files, file.path || "/");
    });

    // Window resize / visibility
    let resizeTimer = null;
    window.addEventListener("resize", function () {
      if (currentView !== "terminal") return;
      if (resizeTimer) clearTimeout(resizeTimer);
      resizeTimer = setTimeout(fitActiveTab, 80);
    });

    document.addEventListener("visibilitychange", function () {
      if (!document.hidden && token && !quitting) {
        refreshState();
        if (currentView === "terminal") requestAnimationFrame(fitActiveTab);
      }
    });
  }

  /* ------------------------------------------------------------------ */
  /* Startup                                                             */
  /* ------------------------------------------------------------------ */

  function startPolling() {
    if (pollTimer) clearInterval(pollTimer);
    pollTimer = setInterval(async function () {
      if (polling || quitting || document.hidden) return;
      polling = true;
      try { await refreshState(); } finally { polling = false; }
    }, 1800);
  }

  function init() {
    window.I18N.init();
    readToken();
    bindEvents();
    updateLangButton();
    showView("dashboard");
    updateFilesChrome();
    showGate(!token);
    if (token) {
      refreshState(true).then(function () { startPolling(); });
    }
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})();
