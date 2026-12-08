import hashlib
import hmac
import json
import tempfile
import time
import unittest
import urllib.parse
from pathlib import Path

import bot


def make_cfg(tmp, **overrides):
    cfg = bot.Config(
        bot_token="123456:TESTTOKEN",
        bot_username="RudaTestBot",
        db_path=str(Path(tmp) / "bot.db"),
        network="regtest",
    )
    for k, v in overrides.items():
        setattr(cfg, k, v)
    bot.init_db(cfg.db_path)
    return cfg


def signed_init_data(token, user, auth_date=None):
    data = {
        "auth_date": str(auth_date or int(time.time())),
        "query_id": "AAHtest",
        "user": json.dumps(user, separators=(",", ":")),
    }
    check = "\n".join(f"{k}={v}" for k, v in sorted(data.items()))
    secret = hmac.new(b"WebAppData", token.encode(), hashlib.sha256).digest()
    data["hash"] = hmac.new(secret, check.encode(), hashlib.sha256).hexdigest()
    return urllib.parse.urlencode(data)


class FakeNode:
    def __init__(self, fail=False):
        self.fail = fail
        self.sent = []

    def sendtoaddress(self, address, amount_rda):
        if self.fail:
            raise RuntimeError("node down")
        self.sent.append((address, amount_rda))
        return "ab" * 32

    def height(self):
        return 42

    def treasury_balance(self, address):
        return "210000"

    def utxos(self, address, minconf=1):
        return {"address": address, "utxos": [], "count": 0, "grains": 0, "rda": "0"}

    def balance(self, address):
        return 0


class BotTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.cfg = make_cfg(self.tmp)

    def test_init_data_validation(self):
        data = signed_init_data(self.cfg.bot_token, {"id": 777, "username": "durov"})
        user = bot.validate_init_data(data, self.cfg.bot_token)
        self.assertEqual(user["id"], 777)
        tampered = data.replace("777", "778")
        self.assertIsNone(bot.validate_init_data(tampered, self.cfg.bot_token))
        old = signed_init_data(self.cfg.bot_token, {"id": 777}, auth_date=int(time.time()) - 200000)
        self.assertIsNone(bot.validate_init_data(old, self.cfg.bot_token))
        self.assertIsNone(bot.validate_init_data("", self.cfg.bot_token))

    def test_referral_flow(self):
        text, created = bot.process_start(self.cfg, 1001, "alice", "Alice")
        self.assertTrue(created)
        self.assertIn("RDA", text)
        conn = bot.db_connect(self.cfg.db_path)
        alice = bot.get_user(conn, 1001)
        conn.close()
        self.assertEqual(alice["balance"], self.cfg.welcome_bonus)

        text, created = bot.process_start(self.cfg, 2002, "bob", "Bob", "ref1001")
        self.assertTrue(created)
        conn = bot.db_connect(self.cfg.db_path)
        alice = bot.get_user(conn, 1001)
        bob = bot.get_user(conn, 2002)
        conn.close()
        self.assertEqual(alice["balance"], self.cfg.welcome_bonus + self.cfg.ref_reward)
        self.assertEqual(bob["balance"], self.cfg.welcome_bonus)
        self.assertEqual(bob["referrer_id"], 1001)

        bot.process_start(self.cfg, 2002, "bob", "Bob", "ref1001")
        conn = bot.db_connect(self.cfg.db_path)
        alice = bot.get_user(conn, 1001)
        refs = conn.execute("SELECT COUNT(*) FROM referrals").fetchone()[0]
        conn.close()
        self.assertEqual(alice["balance"], self.cfg.welcome_bonus + self.cfg.ref_reward)
        self.assertEqual(refs, 1)

    def test_ref_cap(self):
        self.cfg.ref_daily_cap = 1
        bot.process_start(self.cfg, 3001, "carol", "Carol")
        bot.process_start(self.cfg, 3002, "d1", "D1", "ref3001")
        bot.process_start(self.cfg, 3003, "d2", "D2", "ref3001")
        conn = bot.db_connect(self.cfg.db_path)
        carol = bot.get_user(conn, 3001)
        rewards = conn.execute("SELECT reward FROM referrals WHERE referrer_id=3001 ORDER BY id").fetchall()
        conn.close()
        self.assertEqual(carol["balance"], self.cfg.welcome_bonus + self.cfg.ref_reward)
        self.assertEqual([r[0] for r in rewards], [self.cfg.ref_reward, 0])

    def test_nft_mint_and_list(self):
        owner = "Ra7sAgUK7ABu8prAjJe5YfUiEnR9pRhD5b3"
        res, code = bot.mint_nft(self.cfg, owner, "Test ore", "desc", "")
        self.assertEqual(code, 200)
        self.assertTrue(res["ok"])
        token = res["nft"]["token_id"]
        self.assertRegex(token, r"^ruda-nft-[0-9a-f]{16}$")
        items = bot.list_nfts(self.cfg, owner)
        self.assertEqual(len(items), 1)
        data, mime = bot.nft_image(self.cfg, token)
        self.assertEqual(mime, "image/svg+xml")
        self.assertIn(b"<svg", data)
        bad, code = bot.mint_nft(self.cfg, "not-an-address", "x", "", "")
        self.assertEqual(code, 400)
        self.assertFalse(bad["ok"])

    def test_daily_claim(self):
        bot.process_start(self.cfg, 4001, "eve", "Eve")
        res = bot.claim_bonus(self.cfg, 4001)
        self.assertTrue(res["ok"])
        self.assertEqual(res["credited_rda"], bot.format_amount(self.cfg.daily_bonus))
        again = bot.claim_bonus(self.cfg, 4001)
        self.assertFalse(again["ok"])
        self.assertGreater(again["next_claim_in"], 0)
        conn = bot.db_connect(self.cfg.db_path)
        conn.execute("UPDATE users SET last_claim=? WHERE tg_id=4001", (int(time.time()) - 90000,))
        conn.commit()
        conn.close()
        self.assertTrue(bot.claim_bonus(self.cfg, 4001)["ok"])

    def test_withdraw(self):
        node = FakeNode()
        bot.process_start(self.cfg, 5001, "frank", "Frank")
        conn = bot.db_connect(self.cfg.db_path)
        conn.execute("UPDATE users SET balance=? WHERE tg_id=5001", (100 * bot.GRAINS,))
        conn.commit()
        conn.close()
        address = "Ra7sAgUK7ABu8prAjJe5YfUiEnR9pRhD5b3"
        res, code = bot.withdraw(self.cfg, node, 5001, address, "50")
        self.assertEqual(code, 200, res)
        self.assertTrue(res["ok"])
        self.assertEqual(node.sent, [(address, "50")])
        conn = bot.db_connect(self.cfg.db_path)
        user = bot.get_user(conn, 5001)
        payout = conn.execute("SELECT * FROM payouts").fetchone()
        conn.close()
        self.assertEqual(user["balance"], 100 * bot.GRAINS - 50 * bot.GRAINS - self.cfg.withdraw_fee)
        self.assertEqual(payout["status"], "sent")
        self.assertEqual(payout["txid"], "ab" * 32)

    def test_withdraw_validation_and_refund(self):
        bot.process_start(self.cfg, 6001, "gina", "Gina")
        conn = bot.db_connect(self.cfg.db_path)
        conn.execute("UPDATE users SET balance=? WHERE tg_id=6001", (60 * bot.GRAINS,))
        conn.commit()
        conn.close()
        address = "Ra7sAgUK7ABu8prAjJe5YfUiEnR9pRhD5b3"
        res, code = bot.withdraw(self.cfg, FakeNode(), 6001, "bad", "50")
        self.assertEqual(code, 400)
        res, code = bot.withdraw(self.cfg, FakeNode(), 6001, address, "0.00001")
        self.assertEqual(code, 400)
        res, code = bot.withdraw(self.cfg, FakeNode(), 6001, address, "60")
        self.assertEqual(code, 400)
        res, code = bot.withdraw(self.cfg, FakeNode(fail=True), 6001, address, "50")
        self.assertEqual(code, 502)
        conn = bot.db_connect(self.cfg.db_path)
        user = bot.get_user(conn, 6001)
        payout = conn.execute("SELECT status FROM payouts ORDER BY id DESC").fetchone()
        conn.close()
        self.assertEqual(user["balance"], 60 * bot.GRAINS)
        self.assertEqual(payout["status"], "failed")

    def test_me_payload_and_leaderboard(self):
        bot.process_start(self.cfg, 7001, "hank", "Hank")
        bot.process_start(self.cfg, 7002, "ivy", "Ivy", "ref7001")
        payload = bot.me_payload(self.cfg, 7001)
        self.assertTrue(payload["ok"])
        user = payload["user"]
        self.assertEqual(user["refs_count"], 1)
        self.assertEqual(user["ref_earned_rda"], bot.format_amount(self.cfg.ref_reward))
        self.assertIn("ref7001", user["ref_link"])
        self.assertIn("RudaTestBot", user["ref_link"])
        board = bot.leaderboard(self.cfg)
        self.assertEqual(board["top"][0]["username"], "hank")
        self.assertEqual(board["top"][0]["refs"], 1)
        stats = bot.stats(self.cfg, FakeNode())
        self.assertEqual(stats["stats"]["users"], 2)
        self.assertEqual(stats["stats"]["height"], 42)

    def test_amount_parsing(self):
        self.assertEqual(bot.parse_amount("1.5"), 150_000_000)
        self.assertEqual(bot.parse_amount("0.00000001"), 1)
        self.assertEqual(bot.format_amount(150_000_000), "1.5")
        for bad in ["", "-1", "1.123456789", "abc", "1,5"]:
            with self.assertRaises(ValueError):
                bot.parse_amount(bad)


if __name__ == "__main__":
    unittest.main()
