# Ruda Wallet / Mini App / RudaMiner

## URLs (live)
- Site: https://ruda.work.gd/
- PWA wallet: https://ruda.work.gd/wallet.html
- Telegram Mini App: https://ruda.work.gd/miniapp/ (`@RudaTakebot`)
- API base: https://ruda.work.gd/api/

## Web wallet
- Non-custodial: BIP39 24-word mnemonic generated in browser, stored in `localStorage` (`ruda_wallet_mnemonic_v1`). Legacy 32-byte hex/base64 seed in `ruda_wallet_seed_v1` is still importable.
- Derivation: PBKDF2-HMAC-SHA512(mnemonic, "mnemonic", 2048) -> 64 bytes; first 32 bytes -> Ed25519 key. Address: `R` + base58check(`0x52` + sha256(pubkey)[:20] + checksum4).
- Send: fetch spendable UTXOs, build tx, sign each input with Ed25519 over double-SHA256 sighash, POST raw hex.
- Core: `site/ruda-core.js`, wordlist `site/bip39-words.js`; UI: `site/wallet.html`, `site/wallet.js`, `site/wallet.css`.
- Test: `node site/core.test.js` (BIP39 vector, fixed address/txid); live regtest tx accepted by node.

## API
- `GET /api/config` (includes `min_withdraw_grains`, `withdraw_fee_grains`, faucet amounts)
- `GET /api/pool`
- `GET /api/wallet/utxos?address=R...` -> spendable + total + pending (immature coinbase)
- `POST /api/wallet/broadcast {"hex":"..."}`
- Telegram: `GET /api/me`, `POST /api/claim`, `POST /api/withdraw`, `GET /api/stats`, `GET /api/leaderboard`.

## Deployment
- Bot: `ruda-bot.service`, env `/etc/ruda/bot.env`, static `/opt/ruda/tg/miniapp`.
- RudaMiner downloads: `/var/www/ruda/downloads/` (Windows zip/exe, Linux amd64/arm64 tar.gz, SHA256SUMS.txt).
- Site: `/var/www/ruda` via nginx `location ^~ /ruda/`.
- Nginx API: `location ^~ /ruda/api/` -> `127.0.0.1:8088/api/`; Mini App: `location ^~ /ruda/miniapp/`.

## RudaMiner
- Source: `cmd/rudacpu` (CPU SHA-256d, Stratum v1, reconnect, `-t` threads).
- Build: `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o ruda-miner.exe ./cmd/rudacpu`.
- Live binaries: `https://ruda.work.gd/downloads/`; Linux amd64 and arm64 tested against the public pool, Windows cross-compiled but not executed on Windows.
