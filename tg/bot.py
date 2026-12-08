#!/usr/bin/env python3
"""Ruda Telegram bot + referral ledger + Mini App API (stdlib only)."""

import base64
import hashlib
import hmac
import html
import json
import mimetypes
import os
import re
import sqlite3
import sys
import threading
import time
import traceback
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

ROOT = Path(__file__).resolve().parent
GRAINS = 100_000_000
ADDRESS_RE = re.compile(r"^R[1-9A-HJ-NP-Za-km-z]{25,40}$")
AMOUNT_RE = re.compile(r"^[0-9]+(\.[0-9]{1,8})?$")


@dataclass
class Config:
    bot_token: str = ""
    bot_username: str = "RudaCoinBot"
    miniapp_url: str = ""
    node_rpc: str = "http://127.0.0.1:9332"
    node_token: str = ""
    db_path: str = str(ROOT / "ruda_bot.db")
    listen: str = "127.0.0.1:8088"
    static_dir: str = str(ROOT / "miniapp")
    network: str = "mainnet"
    demo: bool = False
    admin_ids: set = field(default_factory=set)
    ref_reward: int = 5 * GRAINS // 1000
    welcome_bonus: int = 1 * GRAINS // 1000
    daily_bonus: int = 5 * GRAINS // 10000
    min_withdraw: int = 1 * GRAINS // 10
    withdraw_fee: int = 1 * GRAINS // 10000
    ref_daily_cap: int = 20
    pool_stats: str = "http://127.0.0.1:3334/stats"
    pool_stratum: str = "pool.ruda.work.gd:3333"
    nft_dir: str = str(ROOT / "nft_data")
    http: ThreadingHTTPServer = None


def parse_amount(s):
    s = str(s).strip()
    if not AMOUNT_RE.match(s):
        raise ValueError("некорректная сумма")
    if "." in s:
        whole, frac = s.split(".")
    else:
        whole, frac = s, ""
    frac = (frac + "00000000")[:8]
    return int(whole) * GRAINS + int(frac)


def format_amount(grains):
    whole, frac = divmod(int(grains), GRAINS)
    s = f"{whole}.{frac:08d}".rstrip("0").rstrip(".")
    return s or "0"


def load_env_file(path):
    out = {}
    for line in Path(path).read_text().splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        k, v = line.split("=", 1)
        out[k.strip()] = v.strip().strip('"').strip("'")
    return out


def load_config(argv):
    env = dict(os.environ)
    if len(argv) > 1 and os.path.isfile(argv[1]):
        env = {**load_env_file(argv[1]), **env}
    token = env.get("RUDA_BOT_TOKEN", "")
    token_file = env.get("RUDA_TOKEN_FILE", os.path.expanduser("~/.ruda/mainnet/rpc.token"))
    if not env.get("RUDA_NODE_TOKEN") and os.path.isfile(token_file):
        token_file_value = Path(token_file).read_text().strip()
    else:
        token_file_value = ""
    cfg = Config(
        bot_token=token,
        bot_username=env.get("RUDA_BOT_USERNAME", "RudaCoinBot"),
        miniapp_url=env.get("RUDA_MINIAPP_URL", ""),
        node_rpc=env.get("RUDA_NODE_RPC", "http://127.0.0.1:9332"),
        node_token=env.get("RUDA_NODE_TOKEN") or token_file_value,
        db_path=env.get("RUDA_DB", str(ROOT / "ruda_bot.db")),
        listen=env.get("RUDA_LISTEN", "127.0.0.1:8088"),
        static_dir=env.get("RUDA_STATIC", str(ROOT / "miniapp")),
        network=env.get("RUDA_NETWORK", "mainnet"),
        demo=env.get("RUDA_DEMO", "0") == "1",
        admin_ids={int(x) for x in env.get("RUDA_ADMIN_IDS", "").replace(",", " ").split() if x.isdigit()},
        ref_reward=parse_amount(env.get("RUDA_REF_REWARD", "0.005")),
        welcome_bonus=parse_amount(env.get("RUDA_WELCOME", "0.001")),
        daily_bonus=parse_amount(env.get("RUDA_DAILY", "0.0005")),
        min_withdraw=parse_amount(env.get("RUDA_MIN_WITHDRAW", "0.001")),
        withdraw_fee=parse_amount(env.get("RUDA_WITHDRAW_FEE", "0.0001")),
        ref_daily_cap=int(env.get("RUDA_REF_DAILY_CAP", "20")),
        pool_stats=env.get("RUDA_POOL_STATS", "http://127.0.0.1:3334/stats"),
        pool_stratum=env.get("RUDA_POOL_STRATUM", "pool.ruda.work.gd:3333"),
        nft_dir=env.get("RUDA_NFT_DIR", str(ROOT / "nft_data")),
    )
    return cfg


SCHEMA = """
CREATE TABLE IF NOT EXISTS users (
    tg_id INTEGER PRIMARY KEY,
    username TEXT,
    first_name TEXT,
    balance INTEGER NOT NULL DEFAULT 0,
    referrer_id INTEGER,
    created_at INTEGER NOT NULL,
    last_claim INTEGER NOT NULL DEFAULT 0,
    ref_code TEXT UNIQUE
);
CREATE TABLE IF NOT EXISTS referrals (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    referrer_id INTEGER NOT NULL,
    invited_id INTEGER NOT NULL UNIQUE,
    reward INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS payouts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    tg_id INTEGER NOT NULL,
    address TEXT NOT NULL,
    amount INTEGER NOT NULL,
    fee INTEGER NOT NULL,
    status TEXT NOT NULL,
    txid TEXT,
    error TEXT,
    created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT
);
CREATE TABLE IF NOT EXISTS nfts (
    token_id TEXT PRIMARY KEY,
    owner TEXT NOT NULL,
    creator_id INTEGER,
    name TEXT NOT NULL,
    description TEXT,
    image TEXT NOT NULL,
    mime TEXT NOT NULL,
    metadata_hash TEXT,
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_nfts_owner ON nfts(owner, created_at DESC);
"""


def db_connect(path):
    parent = os.path.dirname(os.path.abspath(path))
    os.makedirs(parent, exist_ok=True)
    conn = sqlite3.connect(path, timeout=10)
    conn.row_factory = sqlite3.Row
    conn.execute("PRAGMA journal_mode=WAL")
    conn.execute("PRAGMA busy_timeout=5000")
    conn.execute("PRAGMA foreign_keys=ON")
    return conn


def init_db(path):
    conn = db_connect(path)
    conn.executescript(SCHEMA)
    conn.commit()
    conn.close()


def user_dict(row):
    return dict(row) if row else None


def get_user(conn, tg_id):
    return user_dict(conn.execute("SELECT * FROM users WHERE tg_id=?", (tg_id,)).fetchone())


def ensure_user(conn, tg_id, username="", first_name="", referrer_id=None):
    row = conn.execute("SELECT * FROM users WHERE tg_id=?", (tg_id,)).fetchone()
    if row:
        conn.execute(
            "UPDATE users SET username=?, first_name=? WHERE tg_id=?",
            (username or row["username"], first_name or row["first_name"], tg_id),
        )
        return get_user(conn, tg_id), False
    now = int(time.time())
    conn.execute(
        "INSERT INTO users (tg_id, username, first_name, balance, referrer_id, created_at, last_claim, ref_code) "
        "VALUES (?, ?, ?, 0, ?, ?, 0, ?)",
        (tg_id, username, first_name, referrer_id, now, str(tg_id)),
    )
    return get_user(conn, tg_id), True


def referrals_last_day(conn, referrer_id):
    since = int(time.time()) - 86400
    return conn.execute(
        "SELECT COUNT(*) FROM referrals WHERE referrer_id=? AND created_at>=?",
        (referrer_id, since),
    ).fetchone()[0]


def register_referral(conn, cfg, referrer_id, invited_id):
    """Credit a referral once. Returns the reward paid to the referrer."""
    exists = conn.execute(
        "SELECT 1 FROM referrals WHERE invited_id=?", (invited_id,)
    ).fetchone()
    if exists:
        return 0
    if referrals_last_day(conn, referrer_id) >= cfg.ref_daily_cap:
        conn.execute(
            "INSERT INTO referrals (referrer_id, invited_id, reward, created_at) VALUES (?, ?, 0, ?)",
            (referrer_id, invited_id, int(time.time())),
        )
        return 0
    reward = cfg.ref_reward
    conn.execute(
        "INSERT INTO referrals (referrer_id, invited_id, reward, created_at) VALUES (?, ?, ?, ?)",
        (referrer_id, invited_id, reward, int(time.time())),
    )
    conn.execute("UPDATE users SET balance=balance+? WHERE tg_id=?", (reward, referrer_id))
    return reward


def process_start(cfg, tg_id, username, first_name, payload=""):
    """Handle /start. Returns (text, is_new)."""
    referrer_id = None
    payload = (payload or "").strip()
    if payload.startswith("ref"):
        candidate = payload[3:]
        if candidate.isdigit():
            referrer_id = int(candidate)
    conn = db_connect(cfg.db_path)
    try:
        conn.execute("BEGIN IMMEDIATE")
        user, created = ensure_user(conn, tg_id, username, first_name)
        if created:
            if referrer_id and referrer_id != tg_id:
                referrer = get_user(conn, referrer_id)
                if referrer:
                    conn.execute("UPDATE users SET referrer_id=? WHERE tg_id=?", (referrer_id, tg_id))
                    register_referral(conn, cfg, referrer_id, tg_id)
            if cfg.welcome_bonus > 0:
                conn.execute(
                    "UPDATE users SET balance=balance+? WHERE tg_id=?", (cfg.welcome_bonus, tg_id)
                )
        conn.commit()
        user = get_user(conn, tg_id)
    except Exception:
        conn.rollback()
        raise
    finally:
        conn.close()
    if created:
        text = (
            f"Добро пожаловать в Ruda, {first_name or 'майнер'}!\n"
            f"На счёт зачислен приветственный бонус {format_amount(cfg.welcome_bonus)} RDA.\n\n"
            "Открывай мини-апп, приглашай друзей и выводи монеты."
        )
    else:
        text = f"Твой баланс: {format_amount(user['balance'])} RDA."
    return text, created


def claim_bonus(cfg, tg_id):
    conn = db_connect(cfg.db_path)
    try:
        conn.execute("BEGIN IMMEDIATE")
        user = get_user(conn, tg_id)
        if not user:
            raise ValueError("пользователь не найден")
        now = int(time.time())
        if now - user["last_claim"] < 86400:
            return {
                "ok": False,
                "error": "бонус уже получен сегодня",
                "next_claim_in": 86400 - (now - user["last_claim"]),
            }
        conn.execute(
            "UPDATE users SET balance=balance+?, last_claim=? WHERE tg_id=?",
            (cfg.daily_bonus, now, tg_id),
        )
        conn.commit()
        user = get_user(conn, tg_id)
        return {
            "ok": True,
            "credited_rda": format_amount(cfg.daily_bonus),
            "balance_rda": format_amount(user["balance"]),
            "next_claim_in": 86400,
        }
    except Exception:
        conn.rollback()
        raise
    finally:
        conn.close()


def me_payload(cfg, tg_id):
    conn = db_connect(cfg.db_path)
    try:
        user, _ = ensure_user(conn, tg_id)
        conn.commit()
        refs = conn.execute(
            "SELECT COUNT(*) AS c, COALESCE(SUM(reward),0) AS s FROM referrals WHERE referrer_id=?",
            (tg_id,),
        ).fetchone()
        now = int(time.time())
        next_claim = max(0, 86400 - (now - user["last_claim"])) if user["last_claim"] else 0
        return {
            "ok": True,
            "user": {
                "id": tg_id,
                "username": user["username"] or "",
                "balance_rda": format_amount(user["balance"]),
                "balance_grains": user["balance"],
                "ref_code": user["ref_code"],
                "ref_link": f"https://t.me/{cfg.bot_username}?start=ref{tg_id}",
                "refs_count": refs["c"],
                "ref_earned_rda": format_amount(refs["s"]),
                "can_claim": next_claim == 0,
                "next_claim_in": next_claim,
            },
        }
    finally:
        conn.close()


def leaderboard(cfg, limit=10):
    conn = db_connect(cfg.db_path)
    try:
        rows = conn.execute(
            "SELECT u.username, u.tg_id, COUNT(r.id) AS refs, COALESCE(SUM(r.reward),0) AS earned "
            "FROM referrals r JOIN users u ON u.tg_id=r.referrer_id "
            "GROUP BY r.referrer_id ORDER BY refs DESC, earned DESC LIMIT ?",
            (limit,),
        ).fetchall()
        top = [
            {
                "username": r["username"] or f"id{r['tg_id']}",
                "refs": r["refs"],
                "earned_rda": format_amount(r["earned"]),
            }
            for r in rows
        ]
        return {"ok": True, "top": top}
    finally:
        conn.close()


class NodeClient:
    def __init__(self, url, token, timeout=30):
        self.url = url
        self.token = token
        self.timeout = timeout
        self._lock = threading.Lock()

    def call(self, method, params=None):
        body = json.dumps(
            {"jsonrpc": "2.0", "id": 1, "method": method, "params": params or []}
        ).encode()
        req = urllib.request.Request(
            self.url,
            data=body,
            headers={
                "Content-Type": "application/json",
                "Authorization": "Bearer " + self.token,
            },
        )
        with urllib.request.urlopen(req, timeout=self.timeout) as resp:
            data = json.loads(resp.read().decode())
        if data.get("error"):
            raise RuntimeError(data["error"].get("message", "node error"))
        return data.get("result")

    def sendtoaddress(self, address, amount_rda):
        with self._lock:
            return self.call("sendtoaddress", [address, amount_rda])

    def height(self):
        return int(self.call("getblockcount"))

    def treasury_balance(self, address):
        res = self.call("getbalance", [address])
        return res.get("rda", "0") if isinstance(res, dict) else "0"

    def utxos(self, address, minconf=1):
        return self.call("getutxos", [address, minconf])

    def balance(self, address):
        res = self.call("getbalance", [address])
        return int(res.get("grains", 0)) if isinstance(res, dict) else 0

    def broadcast(self, raw_hex):
        return self.call("sendrawtransaction", [raw_hex])


def withdraw(cfg, node, tg_id, address, amount_str):
    address = (address or "").strip()
    if not ADDRESS_RE.match(address):
        return {"ok": False, "error": "некорректный адрес Ruda"}, 400
    try:
        amount = parse_amount(amount_str)
    except ValueError:
        return {"ok": False, "error": "некорректная сумма"}, 400
    if amount < cfg.min_withdraw:
        return {"ok": False, "error": f"минимум {format_amount(cfg.min_withdraw)} RDA"}, 400
    total = amount + cfg.withdraw_fee
    conn = db_connect(cfg.db_path)
    payout_id = None
    try:
        conn.execute("BEGIN IMMEDIATE")
        user = get_user(conn, tg_id)
        if not user:
            raise ValueError("пользователь не найден")
        if user["balance"] < total:
            conn.rollback()
            return {"ok": False, "error": "недостаточно средств (сумма + комиссия)"}, 400
        conn.execute(
            "UPDATE users SET balance=balance-? WHERE tg_id=? AND balance>=?",
            (total, tg_id, total),
        )
        cur = conn.execute(
            "INSERT INTO payouts (tg_id, address, amount, fee, status, created_at) "
            "VALUES (?, ?, ?, ?, 'pending', ?)",
            (tg_id, address, amount, cfg.withdraw_fee, int(time.time())),
        )
        payout_id = cur.lastrowid
        conn.commit()
    except Exception:
        conn.rollback()
        conn.close()
        raise
    finally:
        try:
            conn.close()
        except Exception:
            pass

    try:
        txid = node.sendtoaddress(address, format_amount(amount))
    except Exception as exc:
        conn = db_connect(cfg.db_path)
        try:
            conn.execute("BEGIN IMMEDIATE")
            conn.execute(
                "UPDATE users SET balance=balance+? WHERE tg_id=?", (total, tg_id)
            )
            conn.execute(
                "UPDATE payouts SET status='failed', error=? WHERE id=?",
                (str(exc)[:300], payout_id),
            )
            conn.commit()
        finally:
            conn.close()
        return {"ok": False, "error": "нода не отправила транзакцию, средства возвращены"}, 502
    conn = db_connect(cfg.db_path)
    try:
        conn.execute(
            "UPDATE payouts SET status='sent', txid=? WHERE id=?", (txid, payout_id)
        )
        conn.commit()
    finally:
        conn.close()
    return {"ok": True, "txid": txid, "amount_rda": format_amount(amount)}, 200


NFT_NAME_MAX = 80
NFT_DESC_MAX = 1000
NFT_IMAGE_MAX = 2_000_000
NFT_TYPES = {
    "image/png": ".png",
    "image/jpeg": ".jpg",
    "image/webp": ".webp",
    "image/gif": ".gif",
}


def nft_dict(row):
    return {
        "token_id": row["token_id"],
        "owner": row["owner"],
        "name": row["name"],
        "description": row["description"] or "",
        "image": row["image"],
        "mime": row["mime"],
        "metadata_hash": row["metadata_hash"],
        "created_at": row["created_at"],
        "standard": "ruda-nft-offchain-v0",
    }


def list_nfts(cfg, owner=None, limit=60):
    conn = db_connect(cfg.db_path)
    try:
        if owner:
            rows = conn.execute(
                "SELECT * FROM nfts WHERE owner=? ORDER BY created_at DESC LIMIT ?",
                (owner, limit),
            ).fetchall()
        else:
            rows = conn.execute(
                "SELECT * FROM nfts ORDER BY created_at DESC LIMIT ?", (limit,)
            ).fetchall()
        return [nft_dict(r) for r in rows]
    finally:
        conn.close()


def make_nft_svg(name, owner, token_id):
    safe_name = html.escape(name or "Ruda NFT")[:60]
    safe_owner = html.escape(owner)
    h = hashlib.sha256(token_id.encode()).digest()
    c1 = "#%02x%02x%02x" % (40 + h[0] % 160, 120 + h[1] % 100, 90 + h[2] % 120)
    c2 = "#%02x%02x%02x" % (10 + h[3] % 80, 30 + h[4] % 90, 60 + h[5] % 120)
    return (
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 600 600" width="600" height="600">'
        '<defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1">'
        f'<stop offset="0" stop-color="{c1}"/><stop offset="1" stop-color="{c2}"/>'
        '</linearGradient></defs>'
        '<rect width="600" height="600" rx="36" fill="url(#g)"/>'
        '<circle cx="470" cy="130" r="170" fill="#ffffff" opacity="0.08"/>'
        '<circle cx="110" cy="510" r="210" fill="#000000" opacity="0.16"/>'
        '<text x="42" y="92" fill="#ffffff" opacity="0.72" font-family="Inter,Arial,sans-serif" font-size="22">RUDA NFT</text>'
        f'<text x="42" y="430" fill="#ffffff" font-family="Inter,Arial,sans-serif" font-size="44" font-weight="700">{safe_name}</text>'
        f'<text x="42" y="474" fill="#ffffff" opacity="0.72" font-family="monospace" font-size="15">{html.escape(token_id)}</text>'
        f'<text x="42" y="540" fill="#ffffff" opacity="0.72" font-family="monospace" font-size="14">{safe_owner[:20]}</text>'
        '</svg>'
    ).encode()


def mint_nft(cfg, owner, name, description, image_data):
    owner = (owner or "").strip()
    if not ADDRESS_RE.match(owner):
        return {"ok": False, "error": "некорректный адрес владельца Ruda"}, 400
    name = (name or "").strip()
    description = (description or "").strip()
    if not name or len(name) > NFT_NAME_MAX:
        return {"ok": False, "error": f"имя 1-{NFT_NAME_MAX} символов"}, 400
    if len(description) > NFT_DESC_MAX:
        return {"ok": False, "error": "слишком длинное описание"}, 400
    mime, ext, raw = "", "", b""
    if image_data:
        if not isinstance(image_data, str) or not image_data.startswith("data:"):
            return {"ok": False, "error": "изображение должно быть data URL"}, 400
        try:
            head, payload = image_data.split(",", 1)
            mime = head[5:].split(";", 1)[0].lower()
            raw = base64.b64decode(payload, validate=True)
        except Exception:
            return {"ok": False, "error": "не удалось прочитать изображение"}, 400
        if mime not in NFT_TYPES:
            return {"ok": False, "error": "поддерживаются PNG, JPEG, WEBP, GIF"}, 400
        if not raw or len(raw) > NFT_IMAGE_MAX:
            return {"ok": False, "error": "изображение до 2 МБ"}, 400
        ext = NFT_TYPES[mime]
    seed = hashlib.sha256(
        (owner + "\n" + name + "\n" + str(time.time_ns())).encode()
    ).hexdigest()
    token_id = "ruda-nft-" + seed[:16]
    if not raw:
        mime, ext = "image/svg+xml", ".svg"
        raw = make_nft_svg(name, owner, token_id)
    meta = json.dumps(
        {"name": name, "description": description, "owner": owner, "image_mime": mime},
        ensure_ascii=False,
        sort_keys=True,
    ).encode()
    meta_hash = hashlib.sha256(meta).hexdigest()
    nft_dir = Path(cfg.nft_dir).resolve()
    nft_dir.mkdir(parents=True, exist_ok=True)
    filename = token_id + ext
    (nft_dir / filename).write_bytes(raw)
    conn = db_connect(cfg.db_path)
    try:
        conn.execute(
            "INSERT INTO nfts(token_id, owner, creator_id, name, description, image, mime, metadata_hash, created_at) "
            "VALUES (?, ?, NULL, ?, ?, ?, ?, ?, ?)",
            (token_id, owner, name, description, filename, mime, meta_hash, int(time.time())),
        )
        conn.commit()
        row = conn.execute("SELECT * FROM nfts WHERE token_id=?", (token_id,)).fetchone()
    finally:
        conn.close()
    return {"ok": True, "nft": nft_dict(row)}, 200


def nft_image(cfg, token_id):
    if not re.match(r"^ruda-nft-[0-9a-f]{16}$", token_id or ""):
        return None, None
    conn = db_connect(cfg.db_path)
    try:
        row = conn.execute("SELECT image, mime FROM nfts WHERE token_id=?", (token_id,)).fetchone()
    finally:
        conn.close()
    if not row:
        return None, None
    path = (Path(cfg.nft_dir).resolve() / row["image"]).resolve()
    try:
        path.relative_to(Path(cfg.nft_dir).resolve())
    except ValueError:
        return None, None
    if not path.is_file():
        return None, None
    return path.read_bytes(), row["mime"]


def pool_payload(cfg):
    out = {"ok": True, "stratum": cfg.pool_stratum, "pool": None, "updated_at": int(time.time())}
    try:
        req = urllib.request.Request(cfg.pool_stats, headers={"User-Agent": "RudaBot/0.1"})
        with urllib.request.urlopen(req, timeout=4) as resp:
            pool = json.loads(resp.read().decode())
            if isinstance(pool, dict) and isinstance(pool.get("miners"), list):
                pool["miners"] = [
                    {k: v for k, v in m.items() if k != "remote"}
                    for m in pool["miners"] if isinstance(m, dict)
                ]
            out["pool"] = pool
    except Exception as exc:
        out["ok"] = False
        out["error"] = "пул недоступен"
        out["detail"] = str(exc)
    return out


def stats(cfg, node):
    data = {"users": 0, "paid_rda": "0", "height": 0, "network": cfg.network, "fund_rda": "0"}
    conn = db_connect(cfg.db_path)
    try:
        data["users"] = conn.execute("SELECT COUNT(*) FROM users").fetchone()[0]
        paid = conn.execute(
            "SELECT COALESCE(SUM(amount),0) FROM payouts WHERE status='sent'"
        ).fetchone()[0]
        data["paid_rda"] = format_amount(paid)
    finally:
        conn.close()
    if node is not None:
        try:
            data["height"] = node.height()
        except Exception:
            pass
        try:
            data["fund_rda"] = node.treasury_balance(TREASURY_ADDRESS)
        except Exception:
            pass
    return {"ok": True, "stats": data}


TREASURY_ADDRESS = "Ra7sAgUK7ABu8prAjJe5YfUiEnR9pRhD5b3"


def validate_init_data(init_data, bot_token, max_age=86400):
    if not init_data:
        return None
    try:
        pairs = urllib.parse.parse_qsl(init_data, keep_blank_values=True, strict_parsing=False)
        data = dict(pairs)
        received_hash = data.pop("hash", None)
        if not received_hash:
            return None
        data_check = "\n".join(f"{k}={v}" for k, v in sorted(data.items()))
        secret = hmac.new(b"WebAppData", bot_token.encode(), hashlib.sha256).digest()
        calculated = hmac.new(secret, data_check.encode(), hashlib.sha256).hexdigest()
        if not hmac.compare_digest(calculated, received_hash):
            return None
        auth_date = int(data.get("auth_date", "0"))
        if max_age and abs(time.time() - auth_date) > max_age:
            return None
        user = json.loads(data.get("user", "{}"))
        if not user.get("id"):
            return None
        return user
    except Exception:
        return None


def tg_api(cfg, method, payload=None, timeout=35):
    url = f"https://api.telegram.org/bot{cfg.bot_token}/{method}"
    body = json.dumps(payload or {}).encode()
    req = urllib.request.Request(url, data=body, headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return json.loads(resp.read().decode())


def send_message(cfg, chat_id, text, keyboard=None):
    payload = {"chat_id": chat_id, "text": text, "disable_web_page_preview": True}
    if keyboard:
        payload["reply_markup"] = keyboard
    try:
        tg_api(cfg, "sendMessage", payload, timeout=15)
    except Exception as exc:
        print("sendMessage failed:", exc, file=sys.stderr)


def mini_app_keyboard(cfg):
    if cfg.miniapp_url.startswith("https://"):
        return {
            "inline_keyboard": [[
                {"text": "Открыть кошелёк Ruda", "web_app": {"url": cfg.miniapp_url}}
            ]]
        }
    return None


def polling_loop(cfg):
    if not cfg.bot_token:
        print("no bot token: telegram polling disabled", file=sys.stderr)
        return
    offset = 0
    try:
        me = tg_api(cfg, "getMe", timeout=15)
        username = me.get("result", {}).get("username")
        if username:
            cfg.bot_username = username
    except Exception as exc:
        print("getMe failed:", exc, file=sys.stderr)
    if cfg.miniapp_url.startswith("https://"):
        try:
            tg_api(cfg, "setChatMenuButton", {
                "menu_button": {"type": "web_app", "text": "Ruda", "web_app": {"url": cfg.miniapp_url}}
            }, timeout=15)
        except Exception as exc:
            print("setChatMenuButton failed:", exc, file=sys.stderr)
    while True:
        try:
            data = tg_api(cfg, "getUpdates", {"offset": offset, "timeout": 30}, timeout=40)
            for upd in data.get("result", []):
                offset = max(offset, upd["update_id"] + 1)
                msg = upd.get("message")
                if not msg:
                    continue
                text = msg.get("text", "")
                chat_id = msg["chat"]["id"]
                frm = msg.get("from", {})
                tg_id = frm.get("id")
                username = frm.get("username", "")
                first_name = frm.get("first_name", "")
                if not tg_id:
                    continue
                if text.startswith("/start"):
                    parts = text.split(maxsplit=1)
                    payload = parts[1] if len(parts) > 1 else ""
                    reply, _ = process_start(cfg, tg_id, username, first_name, payload)
                    send_message(cfg, chat_id, reply, mini_app_keyboard(cfg))
                elif text.startswith("/balance"):
                    conn = db_connect(cfg.db_path)
                    try:
                        user, _ = ensure_user(conn, tg_id, username, first_name)
                        conn.commit()
                    finally:
                        conn.close()
                    send_message(cfg, chat_id, f"Баланс: {format_amount(user['balance'])} RDA", mini_app_keyboard(cfg))
                elif text.startswith("/bonus"):
                    res = claim_bonus(cfg, tg_id)
                    if res.get("ok"):
                        send_message(cfg, chat_id, f"Бонус {res['credited_rda']} RDA зачислен. Баланс: {res['balance_rda']} RDA", mini_app_keyboard(cfg))
                    else:
                        mins = max(1, res.get("next_claim_in", 0) // 60)
                        send_message(cfg, chat_id, f"Бонус уже получен. Возвращайся через {mins} мин.", mini_app_keyboard(cfg))
                elif text.startswith("/help"):
                    send_message(
                        cfg,
                        chat_id,
                        "Ruda (RDA) — своя сеть с майнингом.\n\n"
                        "/start — создать кошелёк и получить бонус\n"
                        "/balance — баланс\n"
                        "/bonus — ежедневный бонус\n\n"
                        "Мини-апп: приглашай друзей и выводи RDA.",
                        mini_app_keyboard(cfg),
                    )
        except Exception as exc:
            print("polling error:", exc, file=sys.stderr)
            time.sleep(3)


class Handler(BaseHTTPRequestHandler):
    cfg = None
    node = None
    server_version = "RudaBot/0.1"

    def log_message(self, fmt, *args):
        sys.stderr.write("%s - %s\n" % (self.address_string(), fmt % args))

    def _json(self, obj, status=200):
        raw = json.dumps(obj, ensure_ascii=False).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def _bytes(self, data, ctype, cache="no-cache", extra=None):
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Cache-Control", cache)
        self.send_header("X-Content-Type-Options", "nosniff")
        if extra:
            for k, v in extra.items():
                self.send_header(k, v)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def _auth(self):
        cfg = self.cfg
        init_data = self.headers.get("X-Tg-Init-Data", "")
        user = validate_init_data(init_data, cfg.bot_token) if cfg.bot_token else None
        if user:
            return user
        if cfg.demo:
            demo = self.headers.get("X-Demo-User", "")
            if ":" in demo:
                uid, name = demo.split(":", 1)
                if uid.isdigit():
                    return {"id": int(uid), "username": name, "first_name": name}
        return None

    def _body_json(self, max_bytes=65536):
        try:
            length = int(self.headers.get("Content-Length", "0"))
        except ValueError:
            return {}
        if length <= 0 or length > max_bytes:
            return {}
        raw = self.rfile.read(length)
        try:
            data = json.loads(raw.decode() or "{}")
            return data if isinstance(data, dict) else {}
        except Exception:
            return {}

    def do_GET(self):
        parsed = urllib.parse.urlparse(self.path)
        path = parsed.path
        if path == "/api/me":
            user = self._auth()
            if not user:
                return self._json({"ok": False, "error": "unauthorized"}, 401)
            return self._json(me_payload(self.cfg, int(user["id"])))
        if path == "/api/stats":
            return self._json(stats(self.cfg, self.node))
        if path == "/api/leaderboard":
            return self._json(leaderboard(self.cfg))
        if path == "/api/config":
            return self._json({
                "ok": True,
                "network": self.cfg.network,
                "min_fee_grains": 10000,
                "min_withdraw_grains": self.cfg.min_withdraw,
                "withdraw_fee_grains": self.cfg.withdraw_fee,
                "ref_reward_grains": self.cfg.ref_reward,
                "welcome_grains": self.cfg.welcome_bonus,
                "daily_grains": self.cfg.daily_bonus,
                "pool_stratum": self.cfg.pool_stratum,
            })
        if path == "/api/pool":
            return self._json(pool_payload(self.cfg))
        if path == "/api/wallet/utxos":
            qs = urllib.parse.parse_qs(parsed.query)
            address = (qs.get("address") or [""])[0].strip()
            if not ADDRESS_RE.match(address):
                return self._json({"ok": False, "error": "некорректный адрес Ruda"}, 400)
            try:
                res = self.node.utxos(address, 1)
                total = self.node.balance(address)
                spendable = int(res.get("grains", 0)) if isinstance(res, dict) else 0
                pending = max(0, total - spendable)
                return self._json({"ok": True, **res, "total_grains": total, "pending_grains": pending})
            except Exception as exc:
                print("utxos error:", repr(exc), file=sys.stderr)
                return self._json({"ok": False, "error": "нода недоступна"}, 502)
        if path == "/api/wallet/broadcast":
            return self._json({"ok": False, "error": "POST required"}, 405)
        if path == "/":
            self.send_response(302)
            self.send_header("Location", "/miniapp/")
            self.end_headers()
            return
        if path.startswith("/miniapp/"):
            return self._static(path)
        self._json({"ok": False, "error": "not found"}, 404)

    def _static(self, path):
        rel = path[len("/miniapp/"):]
        if rel == "":
            rel = "index.html"
        base = Path(self.cfg.static_dir).resolve()
        try:
            target = (base / rel).resolve()
            target.relative_to(base)
        except (ValueError, OSError):
            return self._json({"ok": False, "error": "not found"}, 404)
        if not target.is_file():
            return self._json({"ok": False, "error": "not found"}, 404)
        data = target.read_bytes()
        ctype = mimetypes.guess_type(str(target))[0] or "application/octet-stream"
        if ctype.startswith("text/") or ctype in ("application/javascript", "application/json"):
            ctype += "; charset=utf-8"
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Cache-Control", "no-cache")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        parsed = urllib.parse.urlparse(self.path)
        path = parsed.path
        if path == "/api/claim":
            user = self._auth()
            if not user:
                return self._json({"ok": False, "error": "unauthorized"}, 401)
            try:
                res = claim_bonus(self.cfg, int(user["id"]))
                return self._json(res, 200 if res.get("ok") else 400)
            except Exception as exc:
                print("claim error:", repr(exc), file=sys.stderr)
                return self._json({"ok": False, "error": "внутренняя ошибка"}, 500)
        if path == "/api/wallet/broadcast":
            body = self._body_json(512_000)
            raw = (body.get("hex") or "").strip().lower()
            if not raw or len(raw) > 400_000 or not re.match(r"^[0-9a-f]+$", raw):
                return self._json({"ok": False, "error": "некорректная транзакция"}, 400)
            if len(raw) % 2:
                return self._json({"ok": False, "error": "некорректная транзакция"}, 400)
            try:
                txid = self.node.broadcast(raw)
                return self._json({"ok": True, "txid": txid})
            except Exception as exc:
                print("broadcast error:", repr(exc), file=sys.stderr)
                return self._json({"ok": False, "error": str(exc)}, 400)
        if path == "/api/withdraw":
            user = self._auth()
            if not user:
                return self._json({"ok": False, "error": "unauthorized"}, 401)
            body = self._body_json()
            try:
                res, code = withdraw(
                    self.cfg, self.node, int(user["id"]), body.get("address", ""), body.get("amount_rda", "")
                )
                return self._json(res, code)
            except Exception as exc:
                print("withdraw error:", repr(exc), file=sys.stderr)
                return self._json({"ok": False, "error": "внутренняя ошибка"}, 500)
        self._json({"ok": False, "error": "not found"}, 404)


def run_http(cfg, node):
    handler = type("BoundHandler", (Handler,), {"cfg": cfg, "node": node})
    host, port = cfg.listen.rsplit(":", 1)
    httpd = ThreadingHTTPServer((host, int(port)), handler)
    httpd.daemon_threads = True
    cfg.http = httpd
    print(f"bot http on {cfg.listen}, db {cfg.db_path}, network {cfg.network}")
    httpd.serve_forever()


def main():
    cfg = load_config(sys.argv)
    init_db(cfg.db_path)
    node = NodeClient(cfg.node_rpc, cfg.node_token)
    if cfg.bot_token:
        threading.Thread(target=polling_loop, args=(cfg,), daemon=True).start()
    try:
        run_http(cfg, node)
    except KeyboardInterrupt:
        print("stopped")


if __name__ == "__main__":
    main()
