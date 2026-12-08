package wallet

import (
	"crypto/ed25519"
	"encoding/hex"
	"path/filepath"
	"testing"

	"ruda/chain"
)

func keyFromByte(b byte) ed25519.PrivateKey {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = b
	}
	return ed25519.NewKeyFromSeed(seed)
}

func addrOf(priv ed25519.PrivateKey) chain.Address {
	pub := priv.Public().(ed25519.PublicKey)
	return chain.AddressFromPubKey(pub)
}

func mineBlock(t *testing.T, c *chain.Chain, miner chain.Address) {
	t.Helper()
	tmpl, err := c.BlockTemplate()
	if err != nil {
		t.Fatalf("template: %v", err)
	}
	treasury, err := chain.ParseAddress(c.Params().TreasuryAddress)
	if err != nil {
		t.Fatalf("treasury: %v", err)
	}
	coinbase := &chain.Tx{
		Version: chain.TxVersion,
		Ins: []chain.TxIn{{
			PrevIndex: chain.CoinbaseIndex,
			Sig:       chain.BuildCoinbaseData(tmpl.Height, []byte{0xaa}, ""),
		}},
		Outs: []chain.TxOut{{Value: tmpl.MinerReward, Addr: miner}},
	}
	if tmpl.Fund > 0 {
		coinbase.Outs = append(coinbase.Outs, chain.TxOut{Value: tmpl.Fund, Addr: treasury})
	}
	txs := append([]*chain.Tx{coinbase}, tmpl.Txs...)
	ids := make([]chain.Hash, len(txs))
	for i, tx := range txs {
		ids[i] = tx.ID()
	}
	hdr := chain.NewBlockHeader(tmpl.PrevHash, chain.MerkleRoot(ids), tmpl.Time, tmpl.Bits)
	for nonce := uint32(0); ; nonce++ {
		hdr.Nonce = nonce
		if chain.CheckProofOfWork(hdr.Hash(), hdr.Bits) {
			break
		}
	}
	if err := c.ProcessBlock(&chain.Block{Header: hdr, Txs: txs}); err != nil {
		t.Fatalf("mine block: %v", err)
	}
}

func TestSendAndMaturity(t *testing.T) {
	params := *chain.Regtest
	c, err := chain.Open(&params, filepath.Join(t.TempDir(), "chain.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	minerPriv := keyFromByte(1)
	minerAddr := addrOf(minerPriv)
	for i := 0; i < 7; i++ {
		mineBlock(t, c, minerAddr)
	}
	w, created, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"))
	if err != nil || !created {
		t.Fatalf("wallet: %v created=%v", err, created)
	}
	if _, err := w.ImportKey(hex.EncodeToString(minerPriv.Seed())); err != nil {
		t.Fatalf("import: %v", err)
	}
	recipient := addrOf(keyFromByte(2))
	txid, err := w.Send(c, recipient, chain.GrainsPerCoin/10)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if txid.IsZero() {
		t.Fatal("empty txid")
	}
	mineBlock(t, c, minerAddr)
	bal, err := c.Balance([]chain.Address{recipient}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if bal != chain.GrainsPerCoin/10 {
		t.Fatalf("recipient balance %d", bal)
	}

	// Premine of a fresh chain cannot be spent before maturity.
	params2 := *chain.Regtest
	c2, err := chain.Open(&params2, filepath.Join(t.TempDir(), "chain2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	treasury, _ := chain.ParseAddress(params2.TreasuryAddress)
	w2, _, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet2.json"))
	if err != nil {
		t.Fatal(err)
	}
	seed := "d1e9a6398e93aa5e7febfa7aed0edc35bdb00535a6511aa33a0cbdd8de757fa3"
	if _, err := w2.ImportKey(seed); err != nil {
		t.Fatal(err)
	}
	rawSeed, _ := hex.DecodeString(seed)
	if addrOf(ed25519.NewKeyFromSeed(rawSeed)) != treasury {
		t.Fatal("treasury key mismatch")
	}
	if _, err := w2.Send(c2, recipient, chain.GrainsPerCoin); err == nil {
		t.Fatal("immature premine spend must fail")
	}
	for i := 0; i < 4; i++ {
		mineBlock(t, c2, minerAddr)
	}
	if _, err := w2.Send(c2, recipient, chain.GrainsPerCoin); err != nil {
		t.Fatalf("mature premine spend: %v", err)
	}
}
