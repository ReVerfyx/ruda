(function (root, factory) {
  if (typeof module === "object" && module.exports) {
    module.exports = factory(require("./nacl-fast.min.js"));
  } else {
    root.RudaCore = factory(root.nacl);
  }
})(typeof globalThis !== "undefined" ? globalThis : this, function (nacl) {
  "use strict";

  const enc = new TextEncoder();
  const ALPHABET = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz";

  function hex(bytes) {
    return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
  }

  function fromHex(s) {
    if (typeof s !== "string" || s.length % 2) throw new Error("bad hex");
    const out = new Uint8Array(s.length / 2);
    for (let i = 0; i < out.length; i++) out[i] = parseInt(s.slice(i * 2, i * 2 + 2), 16);
    return out;
  }

  function concat(...items) {
    const total = items.reduce((n, a) => n + a.length, 0);
    const out = new Uint8Array(total);
    let pos = 0;
    for (const a of items) {
      out.set(a, pos);
      pos += a.length;
    }
    return out;
  }

  function b58encode(bytes) {
    let n = 0n;
    for (const b of bytes) n = (n << 8n) | BigInt(b);
    let out = "";
    while (n > 0n) {
      out = ALPHABET[Number(n % 58n)] + out;
      n /= 58n;
    }
    for (const b of bytes) {
      if (b !== 0) break;
      out = "1" + out;
    }
    return out;
  }

  function b58decode(s) {
    let n = 0n;
    for (const ch of s) {
      const idx = ALPHABET.indexOf(ch);
      if (idx < 0) throw new Error("bad base58");
      n = n * 58n + BigInt(idx);
    }
    let hexs = n === 0n ? "" : n.toString(16);
    if (hexs.length % 2) hexs = "0" + hexs;
    let out = fromHex(hexs);
    let leading = 0;
    while (leading < s.length && s[leading] === "1") leading++;
    if (leading) out = concat(new Uint8Array(leading), out);
    return out;
  }

  async function sha256(data) {
    const digest = await crypto.subtle.digest("SHA-256", data);
    return new Uint8Array(digest);
  }

  async function doubleSha(data) {
    return sha256(await sha256(data));
  }

  function addressFromPub(pub) {
    return sha256(pub).then((h) => {
      const body = concat(new Uint8Array([0x52]), h.slice(0, 20));
      return doubleSha(body).then((chk) => "R" + b58encode(concat(body, chk.slice(0, 4))));
    });
  }

  function parseAddress(s) {
    if (!s || s[0] !== "R") throw new Error("Адрес должен начинаться с R");
    const raw = b58decode(s.slice(1));
    if (raw.length !== 25) throw new Error("Неверная длина адреса");
    const body = raw.slice(0, 21);
    return doubleSha(body).then((chk) => {
      for (let i = 0; i < 4; i++) if (chk[i] !== raw[21 + i]) throw new Error("Неверная контрольная сумма адреса");
      if (body[0] !== 0x52) throw new Error("Неизвестная версия адреса");
      return body.slice(1);
    });
  }


  function words() {
    if (typeof BIP39_WORDS !== "undefined") return BIP39_WORDS;
    if (typeof require === "function") return require("./bip39-words.js");
    throw new Error("BIP39 wordlist is not loaded");
  }

  function bitsOf(bytes) {
    let out = "";
    for (const b of bytes) out += b.toString(2).padStart(8, "0");
    return out;
  }

  async function mnemonicFromEntropy(entropy) {
    if (![16, 20, 24, 28, 32].includes(entropy.length)) throw new Error("Bad entropy length");
    const hash = await sha256(entropy);
    const csBits = entropy.length / 4;
    const all = bitsOf(entropy) + bitsOf(hash).slice(0, csBits);
    const list = words();
    const out = [];
    for (let i = 0; i < all.length; i += 11) out.push(list[parseInt(all.slice(i, i + 11), 2)]);
    return out;
  }

  async function generateMnemonic(wordCount = 24) {
    const sizes = { 12: 16, 15: 20, 18: 24, 21: 28, 24: 32 };
    const size = sizes[wordCount];
    if (!size) throw new Error("Use 12, 15, 18, 21 or 24 words");
    return mnemonicFromEntropy(randomSeed().slice(0, size));
  }

  async function mnemonicToEntropy(phrase) {
    const parts = String(phrase || "").trim().toLowerCase().split(/\s+/).filter(Boolean);
    if (![12, 15, 18, 21, 24].includes(parts.length)) throw new Error("Нужно 12, 15, 18, 21 или 24 слова");
    const list = words();
    const map = new Map(list.map((w, i) => [w, i]));
    let bits = "";
    for (const w of parts) {
      const idx = map.get(w);
      if (idx === undefined) throw new Error("Неизвестное слово: " + w);
      bits += idx.toString(2).padStart(11, "0");
    }
    const csBits = parts.length / 3;
    const entBits = bits.length - csBits;
    const entropy = new Uint8Array(entBits / 8);
    for (let i = 0; i < entropy.length; i++) entropy[i] = parseInt(bits.slice(i * 8, i * 8 + 8), 2);
    const hash = await sha256(entropy);
    const want = bitsOf(hash).slice(0, csBits);
    if (bits.slice(entBits) !== want) throw new Error("Неверная контрольная сумма seed-фразы");
    return entropy;
  }

  async function mnemonicToSeed(phrase, passphrase = "") {
    const mnemonic = String(phrase || "").trim().toLowerCase().normalize("NFKD");
    const salt = ("mnemonic" + passphrase).normalize("NFKD");
    const key = await crypto.subtle.importKey("raw", enc.encode(mnemonic), "PBKDF2", false, ["deriveBits"]);
    const bits = await crypto.subtle.deriveBits(
      { name: "PBKDF2", salt: enc.encode(salt), iterations: 2048, hash: "SHA-512" },
      key,
      512
    );
    return new Uint8Array(bits);
  }

  async function keyPairFromMnemonic(phrase, passphrase = "") {
    const seed64 = await mnemonicToSeed(phrase, passphrase);
    return keyPair(seed64.slice(0, 32));
  }

  function randomSeed() {
    const seed = new Uint8Array(32);
    crypto.getRandomValues(seed);
    return seed;
  }

  function keyPair(seed) {
    const kp = nacl.sign.keyPair.fromSeed(seed);
    return { seed, publicKey: kp.publicKey, secretKey: kp.secretKey };
  }

  function u32(n) {
    const b = new Uint8Array(4);
    new DataView(b.buffer).setUint32(0, n, true);
    return b;
  }

  function u64(n) {
    const b = new Uint8Array(8);
    new DataView(b.buffer).setBigUint64(0, BigInt(n), true);
    return b;
  }

  function varint(n) {
    const out = [];
    n = Number(n);
    while (n >= 0x80) {
      out.push((n & 0x7f) | 0x80);
      n = Math.floor(n / 128);
    }
    out.push(n);
    return new Uint8Array(out);
  }

  function varbytes(bytes) {
    return concat(varint(bytes.length), bytes);
  }

  function serialize(tx, withSigs) {
    const parts = [u32(tx.version), varint(tx.inputs.length)];
    for (const input of tx.inputs) {
      parts.push(input.prevTx, u32(input.prevIndex));
      if (withSigs) parts.push(varbytes(input.sig || new Uint8Array()), varbytes(input.pubKey || new Uint8Array()));
      else parts.push(varint(0), varint(0));
    }
    parts.push(varint(tx.outputs.length));
    for (const out of tx.outputs) parts.push(u64(out.value), out.addr);
    parts.push(u32(tx.lockTime));
    return concat(...parts);
  }

  async function sighash(tx, index, prevValue) {
    return doubleSha(concat(enc.encode("RudaSigHash"), serialize(tx, false), u32(index), u64(prevValue)));
  }

  async function buildTx(opts) {
    const { utxos, to, amount, fee, seed } = opts;
    const amountN = Number(amount);
    const feeN = Number(fee);
    if (!utxos || !utxos.length) throw new Error("Нет доступных монет");
    if (!Number.isSafeInteger(amountN) || amountN <= 0) throw new Error("Неверная сумма");
    if (!Number.isSafeInteger(feeN) || feeN < 0) throw new Error("Неверная комиссия");
    const toAddr = await parseAddress(to);
    const kp = keyPair(seed);
    const fromAddress = await addressFromPub(kp.publicKey);
    const fromAddr = await parseAddress(fromAddress);
    let total = 0;
    const inputs = [];
    for (const u of utxos) {
      const value = Number(u.grains);
      if (!Number.isSafeInteger(value) || value <= 0) continue;
      total += value;
      inputs.push({ prevTx: fromHex(u.txid), prevIndex: u.vout, value });
      if (total >= amountN + feeN) break;
    }
    if (total < amountN + feeN) throw new Error("Недостаточно средств с учётом комиссии");
    const change = total - amountN - feeN;
    const outputs = [{ value: amountN, addr: toAddr }];
    if (change > 0) outputs.push({ value: change, addr: fromAddr });
    const tx = { version: 1, lockTime: 0, inputs, outputs };
    for (let i = 0; i < inputs.length; i++) {
      const h = await sighash(tx, i, inputs[i].value);
      inputs[i].sig = nacl.sign.detached(h, kp.secretKey);
      inputs[i].pubKey = kp.publicKey;
    }
    const raw = serialize(tx, true);
    const txid = hex(await doubleSha(raw));
    return { hex: hex(raw), txid, from: fromAddress, change, inputs: inputs.length };
  }

  return {
    hex,
    fromHex,
    concat,
    b58encode,
    b58decode,
    sha256,
    doubleSha,
    addressFromPub,
    parseAddress,
    randomSeed,
    keyPair,
    generateMnemonic,
    mnemonicFromEntropy,
    mnemonicToEntropy,
    mnemonicToSeed,
    keyPairFromMnemonic,
    serialize,
    sighash,
    buildTx,
  };
});
