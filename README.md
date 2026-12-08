# Ruda (RDA)

Собственная криптовалюта с блокчейном с нуля: PoW на двойном SHA-256, UTXO-транзакции,
P2P-сеть, нода, кошелёк, CPU-майнер, Telegram-бот с мини-аппом и рефералами.

**Сеть:** mainnet · **Тикер:** RDA · **Единица:** 1 RDA = 100 000 000 гранул
**Блок:** 10 минут · **Награда:** 0.05 RDA с халвингом каждые 210 000 блоков
**Эмиссия:** 21 000 RDA майнингом + 21 RDA genesis-фонд; максимум 21 021 RDA
**Фонд сообщества:** 10% каждой награды за блок (90% майнеру)

## Что внутри

| Компонент | Описание |
|---|---|
| `cmd/rudad` | Полная нода: консенсус, UTXO, mempool, P2P, JSON-RPC, кошелёк |
| `cmd/rudacli` | CLI для RPC: баланс, адреса, переводы, блоки |
| `cmd/rudaminer` | RPC-майнер для своей ноды (соло) |
| `cmd/rudacpu` | RudaMiner: CPU SHA-256d клиент для публичного Stratum-пула |
| `cmd/rudapool` | Stratum v1 пул: shared/PPLNS-леджер, выплаты после maturity; solo-режим тоже есть |
| `tg/bot.py` | Telegram-бот, кастодиальный реестр, рефералы, API мини-аппа, stdlib only |
| `tg/miniapp` | Telegram Mini App: баланс, бонус, рефералы, вывод, майнинг |
| `site` | Статический сайт в стиле ton.org, некастодиальный PWA-кошелёк с 24 словами, RudaMiner downloads |
| `chain` | Ядро: блоки, транзакции, сложность, хранилище (bbolt) |
| `p2p` | TCP-сеть: handshake, синхронизация блоков, ретрансляция |
| `wallet` | Ключи Ed25519, подпись, выбор UTXO |
| `docs` | Протокол, токеномика, runbook |

## Экономика

Сеть Ruda 2.0: 0.05 RDA/блок, максимум 21 021 RDA, тот же халвинг 210 000. Расчёт эмиссии и честные границы цены: `docs/ECONOMY.md`.

## Быстрая установка RudaMiner

Linux/macOS, одна команда (скачивает release, проверяет SHA-256, запускает майнинг):

```bash
curl -fsSL https://raw.githubusercontent.com/ReVerfyx/ruda/main/install.sh | bash -s -- -u R... -t 4
```

Windows PowerShell:

```powershell
$env:RUDA_ADDRESS="R..."; irm https://raw.githubusercontent.com/ReVerfyx/ruda/main/install.ps1 | iex
```

Пул по умолчанию: `pool.ruda.work.gd:3333`. Другой пул: `-o host:port`.
`-d` ставит systemd-сервис `ruda-miner` (нужен root).

## Сборка

Нужен Go 1.22+.

```bash
make build        # bin/rudad, bin/rudacli, bin/rudaminer, bin/ruda-miner, bin/rudapool
make test         # go test ./...
make dist         # кросс-сборка linux/windows/macos в dist/
```

Бот и мини-апп собирать не нужно, только Python 3.10+.

## Быстрый старт (regtest, локально)

```bash
./bin/rudad -regtest -datadir /tmp/ruda-test &
TOKEN=$(cat /tmp/ruda-test/rpc.token)

# адрес кошелька
ADDR=$(./bin/rudacli -regtest -token "$TOKEN" listaddresses | python3 -c 'import json,sys;print(json.load(sys.stdin)[0])')

# майним (regtest — мгновенно)
./bin/rudaminer -regtest -token "$TOKEN" -address "$ADDR"

# в другом терминале
./bin/rudacli -regtest -token "$TOKEN" getbalance
./bin/rudacli -regtest -token "$TOKEN" getblockcount

# перевод
NEW=$(./bin/rudacli -regtest -token "$TOKEN" getnewaddress | tr -d '"')
./bin/rudacli -regtest -token "$TOKEN" sendtoaddress "$NEW" 5
```

Остановка: `./bin/rudacli -regtest -token "$TOKEN" stop` или Ctrl-C.

## Mainnet

```bash
./bin/rudad -datadir ~/.ruda/mainnet -seeds seed1.example.com:9333,seed2.example.com:9333
```

- Первый запуск создаёт genesis (детерминированный; на загруженном VPS майнится несколько минут, до ~5) и кошелёк.
- Первые 2016 блоков идут быстрее целевых 10 минут: сложность начинает подстраиваться
  только после первого пересчёта. Это нормальный bootstrap-период новой сети, затем темп
  выравнивается к 10 минутам.
- P2P слушает `0.0.0.0:9333`, RPC — только `127.0.0.1:9332` с токеном в `rpc.token`.
- Для запуска сети нужен хотя бы один публичный seed-узел; остальные подключаются флагом `-seeds`.
- Текущий публичный seed: `ruda.work.gd:9333`. Первый блок и пул подняты на нём; genesis hash
  `0c4f1f0ea1387f15c358190ace0fd9d65ddff5a9f10423e290c8da9426000000`.
- Кошелёк ноды: `~/.ruda/mainnet/wallet.json` (права 0600). **Бэкап обязателен.**
- Казначейский ключ премайна: `secrets/treasury.key` (см. `docs/RUNBOOK.md`). Без него премайн и фонд не потратить.

### Пул для GPU/ASIC

```bash
./bin/rudapool -rpc http://127.0.0.1:9332 -token-file ~/.ruda/mainnet/rpc.token \
  -listen 0.0.0.0:3333 -stats 127.0.0.1:3334

# RudaMiner (репозиторий) или любой SHA-256d Stratum-майнер
go build -trimpath -o bin/ruda-miner ./cmd/rudacpu
./bin/ruda-miner -o stratum+tcp://pool.ruda.work.gd:3333 -u R... -t 4

# готовые сборки: https://ruda.work.gd/#downloads
```

Пул shared: coinbase платит на адрес пула, шары учитываются в PPLNS-леджере, выплаты уходят воркерам после 100 подтверждений. Solo-режим остаётся через `-shared=false`.
Подробности, статистика и systemd: `docs/POOL.md`.

### RPC

```bash
curl -s -X POST http://127.0.0.1:9332 \
  -H "Authorization: Bearer $(cat ~/.ruda/mainnet/rpc.token)" \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"getinfo","params":[]}'
```

Методы: `getinfo`, `getblockcount`, `getbestblockhash`, `getblockhash`, `getblock`,
`getrawmempool`, `getrawtransaction`, `gettx`, `getbalance`, `getnewaddress`,
`listaddresses`, `importkey`, `sendtoaddress`, `sendrawtransaction`,
`getblocktemplate`, `submitblock`, `validateaddress`, `getpeerinfo`, `getmininginfo`, `stop`.

## Telegram-бот и мини-апп

```bash
cp tg/config.env.example tg/config.env
# вписать RUDA_BOT_TOKEN, RUDA_MINIAPP_URL (https), путь к токену ноды
cd tg && python3 bot.py config.env
```

- Бот ведёт кастодиальный баланс в SQLite, начисляет бонусы, принимает заявки на вывод и отправляет реальные транзакции из кошелька ноды.
- Мини-апп и API отдаются ботом; на 86 nginx проксирует `/ruda/api/` и `/ruda/miniapp/`, сайт — `/ruda/`.
- Веб-кошелёк: BIP39-фраза из 24 слов хранится в localStorage, транзакции подписываются Ed25519 в браузере; старый hex/base64 seed импортируется для совместимости.
- Реферальная ссылка: `https://t.me/<bot>?start=ref<id>`.
- Полная инструкция по развёртыванию: `docs/RUNBOOK.md`. Награды бота — микро-бонусы (0.005 / 0.001 / 0.0005 RDA), минимум вывода 0.001 RDA. Это не меняет награду блока в консенсусе.

Тесты бота:

```bash
cd tg && python3 -m unittest -v test_bot
```

## Параметры консенсуса

| Параметр | Значение |
|---|---|
| Хеш | двойной SHA-256, 80-байтовый заголовок |
| Подпись | Ed25519 (не secp256k1) |
| Адрес | `R` + Base58Check(0x52 ‖ SHA-256(pubkey)[:20]) |
| Начальная сложность | bits `0x1e00ffff` (mainnet) |
| Пересчёт сложности | каждые 2016 блоков, кламп ×4 / ÷4 |
| Coinbase maturity | 100 блоков |
| Минимальная комиссия | 0.0001 RDA |
| Mempool | только подтверждённые входы, без цепочек |
| Макс. размер блока | 1 000 000 байт |
| Макс. реорг | 100 блоков |

Подробности формата: `docs/PROTOCOL.md`.

## Ограничения v0.1 (честно)

- Нет скриптового языка: один тип входа — подпись Ed25519.
- Нет headers-first синхронизации; P2P синхронизирует блоки батчами с глубиной 20 блоков.
- `gettx` ищет транзакции только в mempool (индекса txid в цепи нет).
- Нет обозревателя блоков и биржевого рынка; пул есть (`cmd/rudapool`, `docs/POOL.md`).
- Проверено на regtest: полный цикл бота (claim → вывод 0.05 RDA → транзакция в мемпуле → блок → зачисление адресату), синхронизация двух нод и добыча блока через Stratum-пул с выплатой на адрес майнера.
- Сеть не проходила независимый аудит. Перед реальными деньгами — аудит консенсуса и нагрузочные тесты.
- Telegram-бот кастодиальный: пользовательские балансы — обязательство оператора; см. риски в `docs/TOKENOMICS.md`.

## Лицензия

MIT (см. `LICENSE`).
