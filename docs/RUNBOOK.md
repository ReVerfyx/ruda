# Ruda: запуск сети, ноды и бота

## 1. Подготовка сервера (Ubuntu 24.04, 2 ГБ RAM, 20 ГБ диска)

```bash
adduser --system --group --home /opt/ruda ruda
mkdir -p /opt/ruda/bin /var/lib/ruda/mainnet /var/lib/ruda/bot /etc/ruda
# бинарники из dist/ или собранные на этом сервере:
install -m 0755 bin/rudad bin/rudacli bin/rudaminer /opt/ruda/bin/
chown -R ruda:ruda /opt/ruda /var/lib/ruda
```

Файрвол: открыть **9333/tcp** (P2P) и **443/tcp** (nginx). RPC 9332 и HTTP бота
8088 наружу не выставлять.

## 2. Казначейский ключ

Genesis-премайн и 10% фонда привязаны к адресу
`Ra7sAgUK7ABu8prAjJe5YfUiEnR9pRhD5b3`. Приватный ключ лежит в исходниках в
`secrets/treasury.key` (поле `priv_hex`, 32 байта hex).

**Сделай офлайн-бэкап `treasury.key` и `wallet.json` до запуска.**
Потеря ключа = потеря премайна и фонда. Ключ нужен только оператору; в репозиторий
его не коммитить, на публичных серверах хранить с правами 0600.

Импорт ключа в кошелёк ноды (после первого запуска):

```bash
TOKEN=$(sudo cat /var/lib/ruda/mainnet/rpc.token)
sudo -u ruda /opt/ruda/bin/rudacli -token "$TOKEN" importkey <priv_hex>
sudo -u ruda /opt/ruda/bin/rudacli -token "$TOKEN" listaddresses
```

Премайн — coinbase-выход: тратится только после 100 блоков. Для тестового regtest
это 5 блоков.

## 3. Нода (systemd)

```bash
sudo cp deploy/ruda-node.service /etc/systemd/system/
sudo nano /etc/systemd/system/ruda-node.service   # вписать свои seed-адреса
sudo systemctl daemon-reload
sudo systemctl enable --now ruda-node
journalctl -u ruda-node -f
```

Проверка:

```bash
TOKEN=$(sudo cat /var/lib/ruda/mainnet/rpc.token)
sudo -u ruda /opt/ruda/bin/rudacli -token "$TOKEN" getinfo
sudo -u ruda /opt/ruda/bin/rudacli -token "$TOKEN" getpeerinfo
```

Первый публичный узел запускается без `-seeds`; остальные указывают его адрес:
`-seeds 1.2.3.4:9333`. Для сети нужно ≥2 независимых узла, иначе это одна точка отказа.

## 4. Майнинг

```bash
ADDR=$(sudo -u ruda /opt/ruda/bin/rudacli -token "$TOKEN" getnewaddress | tr -d '"')
sudo -u ruda /opt/ruda/bin/rudaminer -token-file /var/lib/ruda/mainnet/rpc.token \
  -address "$ADDR" -threads "$(nproc)"
```

Майнер работает как отдельный процесс; для постоянной работы сделай unit по образцу
`ruda-node.service` (ExecStart — rudaminer) или запускай в tmux. Награда идёт на
`$ADDR`, который принадлежит кошельку ноды. Бэкап `wallet.json` — обязателен.

## 5. Бот и мини-апп

1) Создай бота у @BotFather: `/newbot`, получи токен. Затем `/setmenubutton` →
URL мини-аппа: `https://<домен>/miniapp/` (Telegram требует HTTPS).
2) DNS: A-запись домена на сервер.
3) nginx + TLS:

```bash
sudo apt install -y nginx certbot python3-certbot-nginx
sudo cp deploy/nginx.conf.example /etc/nginx/sites-available/ruda
sudo ln -s /etc/nginx/sites-available/ruda /etc/nginx/sites-enabled/ruda
sudo nano /etc/nginx/sites-available/ruda   # домен и пути к сертификату
sudo certbot --nginx -d <домен>
sudo nginx -t && sudo systemctl reload nginx
```

4) Конфиг бота:

```bash
sudo cp tg/config.env.example /etc/ruda/bot.env
sudo nano /etc/ruda/bot.env    # токен, домен, пути
sudo chown root:ruda /etc/ruda/bot.env && sudo chmod 640 /etc/ruda/bot.env
sudo mkdir -p /var/lib/ruda/bot && sudo chown ruda:ruda /var/lib/ruda/bot
```

5) Запуск:

```bash
sudo cp deploy/ruda-bot.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now ruda-bot
journalctl -u ruda-bot -f
```

6) Проверка API без Telegram (только для отладки, `RUDA_DEMO=1`):

```bash
curl -s http://127.0.0.1:8088/api/stats
curl -s -H 'X-Demo-User: 1:test' http://127.0.0.1:8088/api/me
```

В production `RUDA_DEMO=0`.

## 6. Выплаты и бухгалтерия

- Бот списывает баланс и комиссию, создаёт запись `payouts` со статусом `pending`,
  затем вызывает `sendtoaddress` ноды. Успех → `sent` + txid; ошибка → возврат
  баланса и статус `failed`.
- Если процесс упал между списанием и отправкой, в `payouts` останется `pending`.
  Разбор вручную:

```bash
sudo -u ruda sqlite3 /var/lib/ruda/bot/ruda_bot.db \
  "SELECT id,tg_id,address,amount,status,created_at FROM payouts WHERE status='pending';"
```

Сверь адрес/сумму с журналом ноды (`journalctl -u ruda-node`) и историей кошелька;
при необходимости верни баланс SQL-запросом и закрой выплату вручную.

- Ликвидность: `rudacli getbalance Ra7s...` показывает on-chain остаток казначейства.
  Он должен покрывать сумму всех пользовательских балансов (SQL:
  `SELECT SUM(balance)/100000000.0 FROM users;`). Если фонд ниже — останови выводы
  и пополни казначейство майнингом.

## 7. Бэкапы

Ежедневно:

- `/var/lib/ruda/mainnet/wallet.json` — ключи кошелька ноды;
- `/var/lib/ruda/bot/ruda_bot.db` — балансы пользователей;
- `secrets/treasury.key` — офлайн, вне сервера.

`chain.db` можно не бэкапить: узел досинхронизируется с сети. SQLite бэкапить
командой `sqlite3 ... ".backup /backup/bot.db"`, не копированием в момент записи.

## 8. Диагностика

| Симптом | Причина / решение |
|---|---|
| `getpeerinfo` пусто | закрой firewall, проверь `-seeds host:9333`, что seed слушает 0.0.0.0 |
| Высота 0 и не растёт | нет пиров или неверные параметры сети (mainnet/regtest) |
| 401 от RPC | неверный токен: перечитай `rpc.token`, передавай заголовок Bearer |
| Мини-апп пустой | открыт не в Telegram или `RUDA_MINIAPP_URL` не HTTPS |
| `unauthorized` в API | initData просрочен (>24 ч) или неверный bot token — переоткрой мини-апп |
| Вывод: «нода не отправила» | нет зрелых UTXO казначейства (нужно 100 блоков), не импортирован ключ, нода недоступна |
| Блоки отклоняются | у узлов разные параметры genesis/сеть, расходятся часы >2 ч |

## 9. Обновление

```bash
sudo systemctl stop ruda-bot ruda-node
# заменить бинарники, применить миграции (бот создаёт схему сам)
sudo systemctl start ruda-node ruda-bot
```

Перед обновлением консенсуса — остановить сеть или согласовать активацию на высоте.
