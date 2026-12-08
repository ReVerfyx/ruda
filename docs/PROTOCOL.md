# Ruda: протокол сети

## Единицы и адреса

- 1 RDA = 100 000 000 гранул (uint64).
- Публичный ключ: Ed25519, 32 байта.
- Адрес: `R` + Base58Check(version=0x52 ‖ SHA-256(pubkey)[0:20] ‖ checksum4).
  Контрольная сумма — первые 4 байта двойного SHA-256 от version+hash20.

## Транзакция

Бинарный формат, little-endian:

```
version: u32
vin_count: uvarint
  prev_txid: 32 bytes
  prev_index: u32
  sig_len: uvarint, sig: bytes (Ed25519, 64 bytes)
  pubkey_len: uvarint, pubkey: bytes (32 bytes)
vout_count: uvarint
  value: u64 (граны)
  address: 20 bytes
locktime: u32
```

- TxID = double-SHA256 всей транзакции с подписями.
- Подпись входа: `double-SHA256("RudaSigHash" ‖ tx_без_подписей ‖ input_index:u32 ‖ prev_value:u64)`.
- Все входы подписываются отдельно; каждый вход обязан ссылаться на UTXO,
  адрес которого равен SHA-256(pubkey)[0:20].
- Комиссия = сумма входов − сумма выходов, минимум 0.0001 RDA (10 000 гранул).
- Входы не могут повторяться; выходы не могут быть нулевыми; сумма ≤ 2.2e15 гранул.

## Coinbase

- Ровно одна на первом месте, вход: prev_txid=0, index=0xffffffff.
- Данные входа: `height:u64 LE ‖ [msg_len:u16 ‖ msg] ‖ extra`.
- Обязательный выход на казначейский адрес: 10% субсидии (кроме genesis).
- Сумма выходов ≤ субсидия + комиссии блока. Недоплата сгорает.
- Coinbase-выходы тратятся через 100 блоков.

## Блок

```
version: u32
prev_hash: 32
merkle_root: 32
time: u32
bits: u32 (compact)
nonce: u32
tx_count: uvarint
txs: [uvarint len ‖ tx bytes]...
```

- Заголовок 80 байт; ID = double-SHA256(header).
- Merkle root: SHA-256d парами, последний элемент дублируется.
- PoW: hash интерпретируется как little-endian uint256 ≤ target из bits — как у Bitcoin/SHA-256d
  майнеров. `Hash.String()` печатает digest в прямом порядке байт (не reversed, как в Bitcoin).
- Время блока > медианы последних 11 блоков и ≤ now + 2 часа.
- Сложность: target пересчитывается каждые 2016 блоков по фактическому времени,
  кламп 1/4…×4, ограничение сверху genesis-target. Хранится в compact bits.
- Реорг: цепь с большей накопленной работой (`2^256/(target+1)` на блок) побеждает;
  глубина ≤ 100. Undo-данные (потраченные UTXO и созданные outpoint'ы) хранятся в БД.

## P2P

TCP, сообщения: 4-байтовая длина big-endian + JSON.

```json
{"type":"version","proto":1,"height":123,"agent":"rudad/0.1"}
{"type":"verack"}
{"type":"getblocks","from":100,"count":100}
{"type":"blocks","blocks":["<hex>", "..."]}
{"type":"block","block":"<hex>"}
{"type":"tx","tx":"<hex>"}
{"type":"ping"} {"type":"pong"}
```

Синхронизация: при подключении обе стороны шлют version; узел с меньшей высотой
запрашивает батчи по 100 блоков, начиная с height−20 (перекрытие для коротких
форков). Новые блоки и транзакции ретранслируются всем пирам. Лимит сообщения 10 МБ.

## RPC

HTTP POST JSON-RPC 2.0, авторизация: `Authorization: Bearer <token>` или `X-Auth-Token`.
Слушает 127.0.0.1 по умолчанию. Токен создаётся в `rpc.token` (0600).

Ключевые ответы:
- `getbalance` → `{"grains": N, "rda": "1.5"}`
- `getblocktemplate` → высота, prevhash, time, bits, target (hex), subsidy, fund,
  fees, miner_reward, treasury, txs (hex)
- `submitblock` → `{"accepted": true|false, ...}`

## Отличия от Bitcoin и известные ограничения

- Подписи Ed25519 вместо ECDSA secp256k1; адреса — собственный формат.
- Нет скриптов, мультисига и segwit.
- Нет headers-first и компактных блоков; синхронизация батчами.
- Индекса транзакций нет: `gettx` смотрит только mempool.
- Mempool не поддерживает цепочки неподтверждённых транзакций.
- Максимальная глубина реорга 100 блоков.
- Нет чекпоинтов; безопасность на старте зависит от честного большинства хешрейта.
