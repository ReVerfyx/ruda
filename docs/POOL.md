# Ruda Stratum pool (`rudapool`)

`rudapool` — solo-пул Stratum v1 для Ruda. Майнер получает задания от пула, пул собирает
coinbase-транзакцию и платит **напрямую на Ruda-адрес, указанный как логин майнера**.
Регистрации и внутреннего баланса нет: 90% награды уходит майнеру, 10% — в фонд сообщества,
как и при соло-майнинге.

## Запуск

```bash
# токен RPC лежит в datadir ноды
./bin/rudapool \
  -rpc http://127.0.0.1:9332 \
  -token-file ~/.ruda/mainnet/rpc.token \
  -listen 0.0.0.0:3333 \
  -stats 127.0.0.1:3334
```

Флаги:

| Флаг | По умолчанию | Назначение |
|---|---|---|
| `-rpc` | `http://127.0.0.1:9332` | JSON-RPC ноды |
| `-token` / `-token-file` | `~/.ruda/mainnet/rpc.token` | токен RPC |
| `-listen` | `0.0.0.0:3333` | Stratum-порт |
| `-stats` | `127.0.0.1:9334` | HTTP-статистика (`/stats`), пусто — выключить |
| `-share-factor` | `16` | share target = network target × factor |
| `-regtest` | выкл. | regtest-порты и токен |

Пул читает шаблон блока через `getblocktemplate` и обновляет его при новом блоке и раз в
несколько секунд. Блоки отправляются через `submitblock`.

## Подключение майнера

Логин — **Ruda-адрес** (`R...`), пароль любой. Подходит любой SHA-256d Stratum v1 майнер:
cgminer, bfgminer, cpuminer-multi, прошивки Antminer и GPU-майнеры с поддержкой SHA-256d.

```bash
# CPU, пример с cpuminer-multi
cpuminer -a sha256d -o stratum+tcp://POOL_HOST:3333 -u R... -p x

# GPU, cgminer/bfgminer (OpenCL)
cgminer -o stratum+tcp://POOL_HOST:3333 -u R... -p x --no-submit-stale
bfgminer -o stratum+tcp://POOL_HOST:3333 -u R... -p x
```

Особенности:

- Адрес в логине проверяется при `mining.authorize`; чужой или битый адрес отклоняется.
- Пароль не используется; воркеров можно запускать сколько угодно с одним адресом.
- Сложность шары = сложность сети / `share-factor`. На regtest, где цель сети почти
  максимальна, пул автоматически приравнивает шару к блоку.
- Stratum без TLS и без авторизации: ставьте пул за firewall, порт 3333 открывайте только
  майнерам, статистику держите на localhost.

## Статистика

`GET http://127.0.0.1:3334/stats`:

```json
{"connections":1,"miners":[{"miner":"R...","authorized":true,"shares_ok":12,"shares_bad":0}],
 "shares_accepted":12,"shares_rejected":0,"blocks_found":1,"height":1234,
 "network_target":"...","share_target":"...","difficulty":0.0039}
```

`blocks_found` считает только принятые нодой блоки; устаревшие шары и side-chain блоки
в счётчики блоков не попадают и логируются отдельно.

## systemd

```bash
sudo useradd -r -s /usr/sbin/nologin ruda
sudo mkdir -p /var/lib/ruda /opt/ruda/bin
sudo cp bin/rudapool /opt/ruda/bin/
sudo cp deploy/ruda-pool.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now ruda-pool
journalctl -u ruda-pool -f
```

Юнит предполагает, что нода уже работает и `/var/lib/ruda/mainnet/rpc.token` существует.

## Ограничения

- Это solo-пул: нет PPS/PPLNS, нет внутренних балансов и выплат по расписанию. Каждый
  найденный блок сразу уходит майнеру.
- Нет TLS и версификации воркеров; для публичного пула добавьте прокси/фаервол.
- Нет валидации `mining.suggest_difficulty` и `mining.extranonce.subscribe` — клиенты,
  которым это критично, работать не будут.
- Совместимость проверена встроенным тестовым клиентом и `cpuminer-multi 1.3.7` (sha256d):
  160/160 принятых шар, 6 блоков за 30 с на тестовом mainnet; на публичном пуле — 83/83 шар
  и 4 блока. GPU-майнер с тем же Stratum v1/SHA-256d должен работать так же, но конкретная
  GPU-сборка здесь не проверялась.
