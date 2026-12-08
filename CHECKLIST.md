# Ruda — чек-лист релиза

Обновлено: 2026-12-07

## Сделано
- [x] Mainnet, нода, P2P, Stratum, stats.
- [x] BIP39-кошелёк на 24 слова, импорт старого seed.
- [x] Сайт, кошелёк и Mini App без NFT.
- [x] RudaMiner 1.0.0 для Linux amd64/arm64 и Windows amd64.
- [x] Shared-пул с ledger и выплатами (включён на 86).
- [x] Микро-награды бота: 0.005 / 0.001 / 0.0005 RDA.
- [x] NFT API удалён; тестовые записи вычищены.
- [x] HSTS, CSP, nosniff, rate limit на `/ruda/api/`.
- [x] `/api/pool` больше не отдаёт IP майнеров.
- [x] Клиент берёт min withdraw/fee из `/api/config`.

## В работе
- [ ] Мобильный и десктопный редизайн кошелька и Mini App.
- [ ] Одна команда установки RudaMiner с GitHub.
- [ ] GitHub-репозиторий и официальный release.
- [ ] Домен `ruda.work.gd` + `pool.ruda.work.gd`, убрать IP из публичных файлов.
- [ ] TLS для домена, редирект HTTP→HTTPS.
- [ ] Второй пул (GPU) на отдельном сервере.

## Блокеры
- [ ] Для `ruda.work.gd` нужен аккаунт DNSExit с email (регистрация бесплатная, но требует подтверждение).
- [ ] Для CPU-пула на 31 нужен доступ/свободное место; для GPU-пула — сервер с GPU.
- [ ] Листинг на биржах: нужны юрлицо/контакты, аудит, ликвидность, market maker; это не делается кодом.

## Проверки перед релизом
- [ ] `go test ./...`
- [ ] `cd tg && python3 -m unittest -v test_bot`
- [ ] `node site/core.test.js`
- [ ] `curl` всех download-ссылок = 200 и SHA256 сходится.
- [ ] Мобильный Chrome: 360×640, 390×844, 412×915 — нет горизонтального скролла, кнопки не уезжают.
- [ ] Desktop: 1280×800 — двухколоночный вид.
- [ ] Shared pool: шары в ledger, выплата после maturity.
- [ ] `ruda-node`, `ruda-pool`, `ruda-bot` active.
