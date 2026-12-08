const assert = require("assert");
require("./bip39-words.js");
const C = require("./ruda-core.js");
const nacl = require("./nacl-fast.min.js");

(async () => {
  const seed = C.fromHex("11".repeat(32));
  const kp = C.keyPair(seed);
  const address = await C.addressFromPub(kp.publicKey);
  assert.strictEqual(address, "Ra2EurkjRCxK41Adv8e2bhnEU276fXVCE5q");
  const tx = await C.buildTx({
    utxos: [{ txid: "00".repeat(32), vout: 0, grains: 500000000 }],
    to: address,
    amount: 100000000,
    fee: 10000,
    seed,
  });
  assert.strictEqual(tx.txid, "47622d1f2553f4fe465e04bb92da6b75bf9a5bcdd49331cb02436467b92b7514");
  assert.strictEqual(tx.change, 399990000);
  assert.strictEqual(tx.hex.length, 400);
  assert.strictEqual((await C.mnemonicFromEntropy(new Uint8Array(16))).join(" "), "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about");
  const bseed = await C.mnemonicToSeed("abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about", "TREZOR");
  assert.strictEqual(C.hex(bseed).slice(0, 16), "c55257c360c07c72");
  const m = await C.generateMnemonic(24);
  assert.strictEqual(m.length, 24);
  assert.strictEqual((await C.mnemonicToEntropy(m.join(" "))).length, 32);
  console.log("wallet-core: OK", address, tx.txid, "mnemonic", m.length);
})().catch((e) => { console.error(e); process.exit(1); });
