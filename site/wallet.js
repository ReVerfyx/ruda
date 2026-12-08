(() => {
  "use strict";
  const $ = (s) => document.querySelector(s);
  const $$ = (s) => Array.from(document.querySelectorAll(s));
  const C = window.RudaCore;
  const API = new URL("api/", location.href);
  const SEED_KEY = "ruda_wallet_seed_v1";
  const MNEMONIC_KEY = "ruda_wallet_mnemonic_v1";
  const WORKER_KEY = "ruda_worker_address";
  const state = { seed: null, mnemonic: null, address: "", utxos: [], balance: 0, config: { min_fee_grains: 10000 }, poolTimer: null };

  const b64 = (bytes) => btoa(String.fromCharCode(...bytes));
  const unb64 = (s) => Uint8Array.from(atob(s), (c) => c.charCodeAt(0));

  async function api(path, options = {}) {
    const url = new URL(path.replace(/^\/+/, ""), API);
    const resp = await fetch(url, {
      ...options,
      headers: { "Content-Type": "application/json", ...(options.headers || {}) },
    });
    let data;
    try { data = await resp.json(); } catch { data = { ok: false, error: "Сервер вернул не JSON" }; }
    if (!resp.ok && data.ok !== false) data.ok = false;
    return data;
  }

  function toast(text) {
    const el = $("#toast");
    el.textContent = text;
    el.classList.remove("hidden");
    clearTimeout(toast.t);
    toast.t = setTimeout(() => el.classList.add("hidden"), 3200);
  }

  function fmt(grains) {
    const n = Number(grains || 0) / 1e8;
    if (!isFinite(n)) return "0";
    return n.toLocaleString("ru-RU", { maximumFractionDigits: 8 });
  }

  function parseRda(value) {
    const s = String(value || "").trim().replace(",", ".");
    if (!/^\d+(\.\d{0,8})?$/.test(s)) throw new Error("Неверная сумма");
    const [w, f = ""] = s.split(".");
    const grains = BigInt(w) * 100000000n + BigInt((f + "00000000").slice(0, 8));
    if (grains <= 0n) throw new Error("Сумма должна быть больше нуля");
    if (grains > 2100000000000000n) throw new Error("Слишком большая сумма");
    return Number(grains);
  }

  function humanHash(h) {
    h = Number(h || 0);
    if (!h) return "0 H/s";
    const units = ["H/s", "kH/s", "MH/s", "GH/s", "TH/s", "PH/s"];
    let i = 0;
    while (h >= 1000 && i < units.length - 1) { h /= 1000; i++; }
    return `${h.toFixed(h >= 100 ? 0 : h >= 10 ? 1 : 2)} ${units[i]}`;
  }

  function shortAddr(a) {
    return a ? a.slice(0, 9) + "…" + a.slice(-6) : "R…";
  }

  function show(id) {
    $$(".screen").forEach((s) => s.classList.add("hidden"));
    $("#screen-" + id).classList.remove("hidden");
    $$(".tab").forEach((b) => b.classList.toggle("active", b.dataset.go === id));
    if (id === "mining") loadPool();
  }

  function openModal(id) {
    $("#" + id).classList.remove("hidden");
  }
  function closeModals() {
    $$(".modal").forEach((m) => m.classList.add("hidden"));
  }

  async function copy(text, label = "Скопировано") {
    try {
      await navigator.clipboard.writeText(text);
      toast(label);
    } catch {
      const t = document.createElement("textarea");
      t.value = text;
      document.body.appendChild(t);
      t.select();
      document.execCommand("copy");
      t.remove();
      toast(label);
    }
  }

  function saveSeed(seed) {
    localStorage.setItem(SEED_KEY, b64(seed));
    state.seed = seed;
  }

  function loadSeed() {
    const raw = localStorage.getItem(SEED_KEY);
    if (!raw) return null;
    try { return unb64(raw); } catch { return null; }
  }

  function saveMnemonic(phrase) {
    const words = (Array.isArray(phrase) ? phrase.join(" ") : String(phrase))
      .trim().toLowerCase().split(/\s+/).filter(Boolean);
    localStorage.setItem(MNEMONIC_KEY, words.join(" "));
    localStorage.removeItem(SEED_KEY);
    state.mnemonic = words;
    state.seed = null;
  }

  function loadMnemonic() {
    const raw = localStorage.getItem(MNEMONIC_KEY);
    if (!raw) return null;
    const words = raw.trim().toLowerCase().split(/\s+/).filter(Boolean);
    return words.length ? words : null;
  }

  async function deriveSeed() {
    if (state.mnemonic) {
      await C.mnemonicToEntropy(state.mnemonic.join(" "));
      const seed64 = await C.mnemonicToSeed(state.mnemonic.join(" "));
      state.seed = seed64.slice(0, 32);
    }
    if (!state.seed || state.seed.length !== 32) throw new Error("Seed-фраза не загружена");
  }

  function renderMnemonic() {
    const grid = $("#seed-words");
    grid.innerHTML = "";
    if (state.mnemonic) {
      state.mnemonic.forEach((w, i) => {
        const cell = document.createElement("div");
        cell.className = "seed-word";
        cell.innerHTML = "<small></small><span></span>";
        cell.querySelector("small").textContent = String(i + 1);
        cell.querySelector("span").textContent = w;
        grid.appendChild(cell);
      });
      grid.classList.remove("legacy");
    } else {
      const cell = document.createElement("div");
      cell.className = "seed-word legacy";
      cell.textContent = C.hex(state.seed || new Uint8Array());
      grid.appendChild(cell);
      grid.classList.add("legacy");
    }
  }

  function showSeed() {
    renderMnemonic();
    openModal("modal-seed");
  }

  function setAddress(address) {
    state.address = address;
    $("#address-short").textContent = shortAddr(address);
    $("#receive-address").textContent = address;
    $("#settings-address").textContent = address;
    if (!$("#worker-address").value) {
      $("#worker-address").value = localStorage.getItem(WORKER_KEY) || address;
    }
  }

  async function unlock() {
    await deriveSeed();
    $("#onboarding").classList.add("hidden");
    $("#app").classList.remove("hidden");
    const kp = C.keyPair(state.seed);
    setAddress(await C.addressFromPub(kp.publicKey));
    try {
      const cfg = await api("config");
      if (cfg.ok) {
        state.config = cfg;
        $("#net-pill").innerHTML = "<i></i> " + (cfg.network || "mainnet");
        $("#settings-network").textContent = cfg.network || "mainnet";
        $("#settings-fee").textContent = fmt(cfg.min_fee_grains) + " RDA";
        $("#send-fee").textContent = fmt(cfg.min_fee_grains);
        $("#stratum-host").textContent = cfg.pool_stratum || "—";
      }
    } catch { /* node may be offline */ }
    await refreshWallet();
    updateMineCommand();
    if (state.poolTimer) clearInterval(state.poolTimer);
    state.poolTimer = setInterval(() => {
      if (!$("#screen-wallet").classList.contains("hidden")) refreshWallet(true);
    }, 20000);
  }

  async function refreshWallet(silent = false) {
    if (!state.address) return;
    $("#refresh-btn").disabled = true;
    try {
      const data = await api("wallet/utxos?address=" + encodeURIComponent(state.address));
      if (!data.ok) throw new Error(data.error || "нода недоступна");
      state.utxos = data.utxos || [];
      state.balance = Number(data.grains || 0);
      const pending = Number(data.pending_grains || 0);
      $("#balance").textContent = fmt(state.balance);
      $("#asset-balance").textContent = fmt(state.balance);
      $("#send-available").textContent = fmt(state.balance);
      $("#utxo-count").textContent = state.utxos.length + " UTXO";
      const pn = $("#pending-note");
      if (pending > 0) {
        pn.textContent = "+ " + fmt(pending) + " RDA ждут 100 подтверждений";
        pn.classList.remove("hidden");
      } else {
        pn.classList.add("hidden");
      }
    } catch (e) {
      if (!silent) toast(e.message || "Не удалось получить баланс");
    } finally {
      $("#refresh-btn").disabled = false;
    }
  }

  async function send() {
    const btn = $("#send-submit");
    const out = $("#send-result");
    out.className = "result hidden";
    try {
      const to = $("#send-to").value.trim();
      const amount = parseRda($("#send-amount").value);
      btn.disabled = true;
      btn.textContent = "Подписываю…";
      await refreshWallet(true);
      if (state.balance < amount + Number(state.config.min_fee_grains || 10000)) throw new Error("Недостаточно средств с учётом комиссии");
      const tx = await C.buildTx({
        utxos: state.utxos,
        to,
        amount,
        fee: Number(state.config.min_fee_grains || 10000),
        seed: state.seed,
      });
      const res = await api("wallet/broadcast", { method: "POST", body: JSON.stringify({ hex: tx.hex }) });
      if (!res.ok) throw new Error(res.error || "Нода отклонила транзакцию");
      out.className = "result";
      out.textContent = "Отправлено. TXID: " + (res.txid || tx.txid);
      $("#send-amount").value = "";
      toast("Транзакция принята в мемпул");
      await refreshWallet(true);
    } catch (e) {
      out.className = "result err";
      out.textContent = e.message || String(e);
    } finally {
      btn.disabled = false;
      btn.textContent = "Подписать и отправить";
    }
  }

  async function loadPool() {
    const status = $("#pool-status");
    status.textContent = "проверка";
    status.className = "status-dot";
    try {
      const data = await api("pool");
      if (!data.ok || !data.pool) throw new Error(data.error || "пул не отвечает");
      const p = data.pool;
      $("#m-height").textContent = p.height ? Number(p.height).toLocaleString("ru-RU") : "—";
      $("#m-diff").textContent = p.difficulty ? Number(p.difficulty).toLocaleString("ru-RU", { maximumFractionDigits: 4 }) : "—";
      $("#m-hashrate").textContent = humanHash(p.hashrate);
      $("#m-blocks").textContent = p.blocks_found ?? "—";
      $("#stratum-host").textContent = data.stratum || "—";
      $("#stratum-pill").textContent = "stratum :3333";
      status.textContent = "онлайн";
      const worker = ($("#worker-address").value || "").trim();
      const miners = Array.isArray(p.miners) ? p.miners : [];
      const mine = miners.filter((m) => m.miner === worker);
      if (mine.length) {
        const shares = mine.reduce((n, m) => n + Number(m.shares_ok || 0), 0);
        const rate = mine.reduce((n, m) => n + Number(m.hashrate || 0), 0);
        const connected = Math.max(...mine.map((m) => Number(m.connected_sec || 0)));
        $("#worker-state").textContent = "онлайн";
        $("#m-my-hashrate").textContent = humanHash(rate);
        $("#m-my-shares").textContent = shares.toLocaleString("ru-RU");
        $("#m-my-time").textContent = connected ? Math.floor(connected / 60) + " мин" : "—";
      } else {
        $("#worker-state").textContent = worker ? "не найден" : "не подключён";
        $("#m-my-hashrate").textContent = "0 H/s";
        $("#m-my-shares").textContent = "0";
        $("#m-my-time").textContent = "—";
      }
      updateMineCommand();
    } catch (e) {
      status.textContent = "офлайн";
      status.classList.add("bad");
      $("#m-height").textContent = "—";
      $("#m-diff").textContent = "—";
      $("#m-hashrate").textContent = "—";
      $("#m-blocks").textContent = "—";
    }
  }

  function updateMineCommand() {
    const worker = ($("#worker-address").value || state.address || "R...").trim();
    const host = $("#stratum-host").textContent.trim() || "pool.ruda.work.gd:3333";
    $("#mine-cmd").textContent = `ruda-miner -o stratum+tcp://${host} -u ${worker} -t 4`;
  }

  function bind() {
    $("#create-wallet").onclick = async () => {
      try {
        const m = await C.generateMnemonic(24);
        saveMnemonic(m);
        await unlock();
        showSeed();
        toast("Кошелёк создан. Сохрани 24 слова");
      } catch (e) {
        toast(e.message || "Не удалось создать кошелёк");
      }
    };
    $("#import-wallet").onclick = () => importSeed();
    $("#refresh-btn").onclick = () => refreshWallet();
    $("#copy-address").onclick = () => copy(state.address, "Адрес скопирован");
    $("#receive-copy").onclick = () => copy(state.address, "Адрес скопирован");
    $("#open-send").onclick = () => { $("#send-available").textContent = fmt(state.balance); openModal("modal-send"); };
    $("#open-receive").onclick = () => openModal("modal-receive");
    $("#send-submit").onclick = send;
    $$("[data-go]").forEach((b) => b.onclick = () => show(b.dataset.go));
    $$("[data-close]").forEach((b) => b.onclick = closeModals);
    $$(".modal").forEach((m) => m.addEventListener("click", (e) => { if (e.target === m) closeModals(); }));
    $("#worker-save").onclick = () => {
      localStorage.setItem(WORKER_KEY, $("#worker-address").value.trim());
      updateMineCommand();
      loadPool();
    };
    $("#worker-address").addEventListener("input", updateMineCommand);
    $$("[data-copy]").forEach((b) => b.onclick = () => {
      const el = document.getElementById(b.dataset.copy);
      copy(el ? (el.textContent || "") : "", "Скопировано");
    });
    $("#export-seed").onclick = showSeed;
    $("#seed-copy").onclick = () => {
      const text = state.mnemonic ? state.mnemonic.join(" ") : C.hex(state.seed);
      copy(text, "Seed скопирован — храни в тайне");
    };
    $("#import-seed").onclick = () => importSeed();
    $("#import-submit").onclick = doImport;
    $("#reset-wallet").onclick = () => {
      if (!confirm("Удалить кошелёк с этого устройства? Без seed восстановить нельзя.")) return;
      localStorage.removeItem(SEED_KEY);
      localStorage.removeItem(MNEMONIC_KEY);
      state.seed = null;
      state.mnemonic = null;
      state.address = "";
      $("#app").classList.add("hidden");
      $("#onboarding").classList.remove("hidden");
      $$(".modal").forEach((m) => m.classList.add("hidden"));
    };
  }

  function importSeed() {
    $("#import-value").value = "";
    $("#import-result").className = "result hidden";
    openModal("modal-import");
  }

  async function doImport() {
    const btn = $("#import-submit");
    const out = $("#import-result");
    const raw = $("#import-value").value.trim();
    out.className = "result hidden";
    btn.disabled = true;
    btn.textContent = "Проверяю…";
    try {
      if (!raw) throw new Error("Вставь seed-фразу");
      const words = raw.toLowerCase().split(/\s+/).filter(Boolean);
      if (words.length >= 12) {
        await C.mnemonicToEntropy(words.join(" "));
        saveMnemonic(words.join(" "));
      } else {
        const s = raw.replace(/^0x/i, "");
        let seed;
        if (/^[0-9a-fA-F]{64}$/.test(s)) seed = C.fromHex(s);
        else seed = unb64(s);
        if (!seed || seed.length !== 32) throw new Error("Нужно 24 слова или 32 байта в hex/base64");
        localStorage.removeItem(MNEMONIC_KEY);
        state.mnemonic = null;
        saveSeed(seed);
      }
      await unlock();
      closeModals();
      toast("Кошелёк импортирован");
    } catch (e) {
      out.className = "result err";
      out.textContent = e.message || "Неверный seed";
    } finally {
      btn.disabled = false;
      btn.textContent = "Импортировать";
    }
  }

  async function boot() {
    const phrase = loadMnemonic();
    const seed = loadSeed();
    if (phrase) state.mnemonic = phrase;
    if (seed && seed.length === 32) state.seed = seed;
    if (phrase || (seed && seed.length === 32)) {
      try { await unlock(); } catch (e) { toast(e.message || "Ошибка кошелька"); }
    } else {
      $("#boot").classList.add("hidden");
      $("#onboarding").classList.remove("hidden");
    }
    $("#boot").classList.add("hidden");
  }

  bind();
  boot();
})();
