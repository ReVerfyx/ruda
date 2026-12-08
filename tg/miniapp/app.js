(function () {
  "use strict";

  const $ = (id) => document.getElementById(id);
  const $$ = (s) => Array.from(document.querySelectorAll(s));
  const tg = window.Telegram && window.Telegram.WebApp;
  const ROOT = (() => {
    const i = location.pathname.indexOf("/miniapp/");
    return i >= 0 ? location.pathname.slice(0, i) : "";
  })();
  const WORKER_KEY = "ruda_mini_worker";

  const state = {
    me: null,
    nextClaim: 0,
    claimTicker: null,
    busy: false,
    poolTimer: null,
    config: { min_withdraw_rda: 0.001, withdraw_fee_rda: 0.0001 },
  };

  class ApiError extends Error {
    constructor(message, data) {
      super(message);
      this.data = data || {};
    }
  }

  function haptic(type) {
    try { if (tg && tg.HapticFeedback) tg.HapticFeedback.impactOccurred(type || "light"); } catch (e) {}
  }

  function toast(text) {
    const el = $("toast");
    el.textContent = text;
    el.classList.remove("hidden");
    clearTimeout(toast._t);
    toast._t = setTimeout(() => el.classList.add("hidden"), 2800);
  }

  async function api(path, method, body, auth = true) {
    const headers = {};
    if (auth && tg) headers["X-Tg-Init-Data"] = tg.initData;
    const options = { method: method || "GET", headers };
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      options.body = JSON.stringify(body);
    }
    let resp;
    try {
      resp = await fetch(ROOT + path, options);
    } catch (e) {
      throw new ApiError("Нет связи с сервером");
    }
    let data = null;
    try { data = await resp.json(); } catch (e) { throw new ApiError("Сервер вернул некорректный ответ"); }
    if (!data || data.ok !== true) throw new ApiError((data && data.error) || "Ошибка запроса", data);
    return data;
  }

  function gate(text) {
    $("gate-text").textContent = text;
    $("gate").classList.remove("hidden");
    $("app").classList.add("hidden");
  }

  function plural(n, forms) {
    const abs = Math.abs(n) % 100;
    const last = abs % 10;
    if (abs > 10 && abs < 20) return forms[2];
    if (last === 1) return forms[0];
    if (last >= 2 && last <= 4) return forms[1];
    return forms[2];
  }

  function fmtCountdown(seconds) {
    if (seconds <= 0) return "";
    const h = Math.floor(seconds / 3600);
    const m = Math.floor((seconds % 3600) / 60);
    const s = seconds % 60;
    if (h > 0) return "Через " + h + " ч " + m + " мин";
    if (m > 0) return "Через " + m + " мин " + s + " с";
    return "Через " + s + " с";
  }

  function humanHash(h) {
    h = Number(h || 0);
    if (!h) return "0 H/s";
    const units = ["H/s", "kH/s", "MH/s", "GH/s", "TH/s", "PH/s"];
    let i = 0;
    while (h >= 1000 && i < units.length - 1) { h /= 1000; i++; }
    return h.toFixed(h >= 100 ? 0 : h >= 10 ? 1 : 2) + " " + units[i];
  }

  function renderMe() {
    const u = state.me;
    if (!u) return;
    $("username").textContent = u.username ? "@" + u.username : "Ruda";
    $("balance").textContent = u.balance_rda;
    $("refs-count").textContent = u.refs_count + " " + plural(u.refs_count, ["друг", "друга", "друзей"]);
    $("ref-earned").textContent = u.ref_earned_rda;
    $("ref-link").value = u.ref_link;
    $("wd-available").textContent = u.balance_rda;
    if (!$("worker-address").value) $("worker-address").value = localStorage.getItem(WORKER_KEY) || "";
    startClaimCountdown(u.next_claim_in || 0);
  }

  function startClaimCountdown(seconds) {
    state.nextClaim = seconds;
    const btn = $("claim-btn");
    const note = $("claim-note");
    clearInterval(state.claimTicker);
    if (seconds <= 0) {
      btn.disabled = false;
      btn.textContent = "Получить бонус";
      note.textContent = "Ежедневный бонус доступен";
      return;
    }
    btn.disabled = true;
    const tick = () => {
      if (state.nextClaim <= 0) {
        clearInterval(state.claimTicker);
        btn.disabled = false;
        btn.textContent = "Получить бонус";
        note.textContent = "Ежедневный бонус доступен";
        return;
      }
      btn.textContent = fmtCountdown(state.nextClaim);
      note.textContent = "Бонус уже получен сегодня";
      state.nextClaim -= 1;
    };
    tick();
    state.claimTicker = setInterval(tick, 1000);
  }

  async function loadMe() {
    const data = await api("/api/me");
    state.me = data.user;
    renderMe();
  }

  async function loadStats() {
    try {
      const data = await api("/api/stats", "GET", undefined, false);
      const s = data.stats || {};
      $("stat-users").textContent = Number(s.users || 0).toLocaleString("ru-RU");
      $("stat-height").textContent = Number(s.height || 0).toLocaleString("ru-RU");
      $("stat-fund").textContent = Number(s.fund_rda || 0).toLocaleString("ru-RU", { maximumFractionDigits: 2 });
    } catch (e) {}
  }

  async function loadPool() {
    const status = $("pool-status");
    status.textContent = "проверка";
    status.className = "status-dot";
    try {
      const data = await api("/api/pool", "GET", undefined, false);
      if (!data.ok || !data.pool) throw new Error(data.error || "пул недоступен");
      const p = data.pool;
      $("m-height").textContent = p.height ? Number(p.height).toLocaleString("ru-RU") : "—";
      $("m-diff").textContent = p.difficulty ? Number(p.difficulty).toLocaleString("ru-RU", { maximumFractionDigits: 4 }) : "—";
      $("m-hashrate").textContent = humanHash(p.hashrate);
      $("m-blocks").textContent = p.blocks_found ?? "—";
      $("stratum-host").textContent = data.stratum || "—";
      $("stratum-pill").textContent = "stratum :3333";
      status.textContent = "онлайн";
      const worker = ($("worker-address").value || "").trim();
      const miners = Array.isArray(p.miners) ? p.miners : [];
      const mine = miners.filter((m) => m.miner === worker);
      if (mine.length) {
        const shares = mine.reduce((n, m) => n + Number(m.shares_ok || 0), 0);
        const rate = mine.reduce((n, m) => n + Number(m.hashrate || 0), 0);
        const connected = Math.max(...mine.map((m) => Number(m.connected_sec || 0)));
        $("worker-state").textContent = "онлайн";
        $("m-my-hashrate").textContent = humanHash(rate);
        $("m-my-shares").textContent = shares.toLocaleString("ru-RU");
        $("m-my-time").textContent = connected ? Math.floor(connected / 60) + " мин" : "—";
      } else {
        $("worker-state").textContent = worker ? "не найден" : "—";
        $("m-my-hashrate").textContent = "0 H/s";
        $("m-my-shares").textContent = "0";
        $("m-my-time").textContent = "—";
      }
      updateMineCommand();
    } catch (e) {
      status.textContent = "офлайн";
      status.classList.add("bad");
      toast(e.message || "Пул недоступен");
    }
  }

  function updateMineCommand() {
    const worker = ($("worker-address").value || "R...").trim();
    const host = $("stratum-host").textContent.trim() || "pool.ruda.work.gd:3333";
    $("mine-cmd").textContent = `ruda-miner -o stratum+tcp://${host} -u ${worker} -t 4`;
  }

  async function claim() {
    if (state.busy) return;
    state.busy = true;
    const btn = $("claim-btn");
    btn.disabled = true;
    haptic("medium");
    try {
      const data = await api("/api/claim", "POST", {});
      toast("+" + data.credited_rda + " RDA зачислено");
      state.me.balance_rda = data.balance_rda;
      $("balance").textContent = data.balance_rda;
      $("wd-available").textContent = data.balance_rda;
      startClaimCountdown(data.next_claim_in || 86400);
    } catch (e) {
      toast(e.message);
      if (e.data && e.data.next_claim_in) startClaimCountdown(e.data.next_claim_in);
      else btn.disabled = false;
    } finally {
      state.busy = false;
    }
  }

  async function copyText(text, msg) {
    if (!text) return;
    try {
      if (navigator.clipboard && navigator.clipboard.writeText) await navigator.clipboard.writeText(text);
      else {
        const t = document.createElement("textarea");
        t.value = text;
        document.body.appendChild(t);
        t.select();
        document.execCommand("copy");
        t.remove();
      }
      haptic("light");
      toast(msg || "Скопировано");
    } catch (e) { toast("Не удалось скопировать"); }
  }

  function shareRef() {
    const link = $("ref-link").value;
    if (!link) return;
    haptic("light");
    const text = "Забирай бесплатные RDA в Ruda — своя сеть с майнингом. " + link;
    if (tg && tg.openTelegramLink) tg.openTelegramLink("https://t.me/share/url?url=" + encodeURIComponent(link) + "&text=" + encodeURIComponent(text));
    else if (navigator.share) navigator.share({ text }).catch(() => {});
    else copyText(link, "Ссылка скопирована");
  }

  async function submitWithdraw() {
    if (state.busy) return;
    const address = $("wd-address").value.trim();
    const amountRaw = $("wd-amount").value.trim().replace(",", ".");
    const result = $("wd-result");
    result.classList.add("hidden");
    if (!/^R[1-9A-HJ-NP-Za-km-z]{20,45}$/.test(address)) return showResult("Введи корректный адрес Ruda.", true);
    if (!/^\d+(\.\d{1,8})?$/.test(amountRaw)) return showResult("Введи сумму числом, например 0.1.", true);
    const amount = Number(amountRaw);
    const available = Number(state.me ? state.me.balance_rda : 0);
    const minWithdraw = Number(state.config.min_withdraw_rda || 0);
    const fee = Number(state.config.withdraw_fee_rda || 0);
    if (amount < minWithdraw) return showResult("Минимум для вывода — " + minWithdraw + " RDA.", true);
    if (amount + fee > available) return showResult("Недостаточно средств с учётом комиссии " + fee + " RDA.", true);
    state.busy = true;
    const btn = $("wd-submit");
    btn.disabled = true;
    btn.textContent = "Отправляем…";
    try {
      if (tg && tg.enableClosingConfirmation) tg.enableClosingConfirmation();
      const data = await api("/api/withdraw", "POST", { address, amount_rda: amountRaw });
      showResult("Отправлено " + data.amount_rda + " RDA. TXID: " + data.txid, false);
      haptic("medium");
      toast("Вывод отправлен");
      await loadMe();
    } catch (e) {
      showResult(e.message, true);
      haptic("heavy");
    } finally {
      state.busy = false;
      btn.disabled = false;
      btn.textContent = "Вывести";
      try { if (tg && tg.disableClosingConfirmation) tg.disableClosingConfirmation(); } catch (e) {}
    }
  }

  function showResult(text, isError) {
    const el = $("wd-result");
    el.textContent = text;
    el.classList.remove("hidden");
    el.classList.toggle("error", !!isError);
  }

  async function loadLeaders() {
    const list = $("leaders");
    try {
      const data = await api("/api/leaderboard", "GET", undefined, false);
      const top = data.top || [];
      list.textContent = "";
      if (!top.length) {
        const li = document.createElement("li");
        li.className = "muted";
        li.textContent = "Пока никого — стань первым.";
        list.appendChild(li);
        return;
      }
      top.forEach((row, i) => {
        const li = document.createElement("li");
        const name = row.username ? (String(row.username).startsWith("id") ? row.username : "@" + row.username) : "игрок";
        li.textContent = (i + 1) + ". " + name + " · " + row.refs + " " + plural(row.refs, ["друг", "друга", "друзей"]);
        const b = document.createElement("b");
        b.className = "lb-balance";
        b.textContent = row.earned_rda + " RDA";
        li.appendChild(b);
        list.appendChild(li);
      });
    } catch (e) {
      list.textContent = "";
      const li = document.createElement("li");
      li.className = "muted";
      li.textContent = "Не удалось загрузить список.";
      list.appendChild(li);
    }
  }

  function switchScreen(name) {
    $$(".screen").forEach((s) => s.classList.add("hidden"));
    const screen = $("screen-" + name);
    if (screen) screen.classList.remove("hidden");
    $$(".tab").forEach((t) => t.classList.toggle("active", t.dataset.screen === name));
    haptic("light");
    if (name === "leaders") loadLeaders();
    if (name === "withdraw" && state.me) $("wd-available").textContent = state.me.balance_rda;
    if (name === "mining") loadPool();
  }

  function bind() {
    $("claim-btn").addEventListener("click", claim);
    $("copy-btn").addEventListener("click", () => copyText($("ref-link").value, "Ссылка скопирована"));
    $("share-btn").addEventListener("click", shareRef);
    $("wd-submit").addEventListener("click", submitWithdraw);
    $("worker-save").addEventListener("click", () => {
      localStorage.setItem(WORKER_KEY, $("worker-address").value.trim());
      updateMineCommand();
      loadPool();
    });
    $("worker-address").addEventListener("input", updateMineCommand);
    $$("[data-copy]").forEach((b) => b.addEventListener("click", () => {
      const el = $(b.dataset.copy);
      copyText(el ? el.textContent : "", "Скопировано");
    }));
    $$(".tab").forEach((tab) => tab.addEventListener("click", () => switchScreen(tab.dataset.screen)));
  }

  async function boot() {
    if (!tg) {
      gate("Открой это приложение в Telegram.");
      return;
    }
    try {
      tg.ready();
      tg.expand();
      if (tg.setHeaderColor) tg.setHeaderColor("#10161f");
      if (tg.setBackgroundColor) tg.setBackgroundColor("#10161f");
    } catch (e) {}
    if (!tg.initData) {
      gate("Открой это приложение в Telegram.");
      return;
    }
    $("gate").classList.add("hidden");
    $("app").classList.remove("hidden");
    bind();
    try {
      await loadMe();
    } catch (e) {
      toast(e.message);
      gate("Авторизация не прошла. Переоткрой мини-апп из Telegram.");
      return;
    }
    try {
      const config = await api("/api/config", "GET", undefined, false);
      if (config && config.ok) {
        state.config = config;
        if (config.min_withdraw_grains != null) state.config.min_withdraw_rda = Number(config.min_withdraw_grains) / 1e8;
        if (config.withdraw_fee_grains != null) state.config.withdraw_fee_rda = Number(config.withdraw_fee_grains) / 1e8;
        if ($("wd-min")) $("wd-min").textContent = state.config.min_withdraw_rda;
        if ($("wd-fee")) $("wd-fee").textContent = state.config.withdraw_fee_rda;
        if ($("wd-fee-hint")) $("wd-fee-hint").textContent = state.config.withdraw_fee_rda;
      }
    } catch (e) {}
    await loadStats();
    if (state.poolTimer) clearInterval(state.poolTimer);
    state.poolTimer = setInterval(() => {
      if (!$("screen-mining").classList.contains("hidden")) loadPool();
    }, 15000);
  }

  boot();
})();
