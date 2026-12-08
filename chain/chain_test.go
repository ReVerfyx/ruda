package chain

import (
	"bytes"
	"crypto/ed25519"
	"math/big"
	"path/filepath"
	"testing"
	"time"
)

func testParams() *Params {
	p := *Regtest
	return &p
}

func testChain(t *testing.T) *Chain {
	t.Helper()
	p := testParams()
	c, err := Open(p, filepath.Join(t.TempDir(), "chain.db"))
	if err != nil {
		t.Fatalf("open chain: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func keyFromByte(b byte) ed25519.PrivateKey {
	seed := bytes.Repeat([]byte{b}, ed25519.SeedSize)
	return ed25519.NewKeyFromSeed(seed)
}

func addrOf(priv ed25519.PrivateKey) Address {
	pub := priv.Public().(ed25519.PublicKey)
	return AddressFromPubKey(pub)
}

func mineTemplateBlock(t *testing.T, c *Chain, miner Address) *Block {
	t.Helper()
	tmpl, err := c.BlockTemplate()
	if err != nil {
		t.Fatalf("template: %v", err)
	}
	treasury, err := ParseAddress(c.params.TreasuryAddress)
	if err != nil {
		t.Fatalf("treasury: %v", err)
	}
	coinbase := &Tx{
		Version: TxVersion,
		Ins: []TxIn{{
			PrevIndex: CoinbaseIndex,
			Sig:       BuildCoinbaseData(tmpl.Height, []byte{0xde, 0xad}, ""),
		}},
		Outs: []TxOut{{Value: tmpl.MinerReward, Addr: miner}},
	}
	if tmpl.Fund > 0 {
		coinbase.Outs = append(coinbase.Outs, TxOut{Value: tmpl.Fund, Addr: treasury})
	}
	txs := append([]*Tx{coinbase}, tmpl.Txs...)
	txids := make([]Hash, len(txs))
	for i, tx := range txs {
		txids[i] = tx.ID()
	}
	hdr := NewBlockHeader(tmpl.PrevHash, MerkleRoot(txids), tmpl.Time, tmpl.Bits)
	for nonce := uint32(0); ; nonce++ {
		hdr.Nonce = nonce
		if CheckProofOfWork(hdr.Hash(), hdr.Bits) {
			break
		}
	}
	b := &Block{Header: hdr, Txs: txs}
	if err := c.ProcessBlock(b); err != nil {
		t.Fatalf("process template block %d: %v", tmpl.Height, err)
	}
	return b
}

func mineBlocks(t *testing.T, c *Chain, miner Address, n int) []*Block {
	t.Helper()
	var out []*Block
	for i := 0; i < n; i++ {
		out = append(out, mineTemplateBlock(t, c, miner))
	}
	return out
}

// mineManualBlock builds a block on an arbitrary parent, for fork tests.
func mineManualBlock(t *testing.T, c *Chain, prev Hash, height uint64, miner Address, timestamp uint32) *Block {
	t.Helper()
	treasury, err := ParseAddress(c.params.TreasuryAddress)
	if err != nil {
		t.Fatalf("treasury: %v", err)
	}
	subsidy := c.params.Subsidy(height)
	fund := c.params.FundShare(height)
	coinbase := &Tx{
		Version: TxVersion,
		Ins: []TxIn{{
			PrevIndex: CoinbaseIndex,
			Sig:       BuildCoinbaseData(height, []byte{0xbe, 0xef}, ""),
		}},
		Outs: []TxOut{{Value: subsidy - fund, Addr: miner}},
	}
	if fund > 0 {
		coinbase.Outs = append(coinbase.Outs, TxOut{Value: fund, Addr: treasury})
	}
	hdr := NewBlockHeader(prev, coinbase.ID(), timestamp, c.params.InitialBits)
	for nonce := uint32(0); ; nonce++ {
		hdr.Nonce = nonce
		if CheckProofOfWork(hdr.Hash(), hdr.Bits) {
			break
		}
	}
	return &Block{Header: hdr, Txs: []*Tx{coinbase}}
}

func TestAddressRoundTrip(t *testing.T) {
	for i := 1; i <= 5; i++ {
		priv := keyFromByte(byte(i))
		addr := addrOf(priv)
		text := addr.String()
		parsed, err := ParseAddress(text)
		if err != nil {
			t.Fatalf("parse %s: %v", text, err)
		}
		if parsed != addr {
			t.Fatalf("roundtrip mismatch: %s", text)
		}
	}
	if _, err := ParseAddress("Rnotanaddress"); err == nil {
		t.Fatal("expected invalid address")
	}
	if _, err := ParseAddress("Xa7sAgUK7ABu8prAjJe5YfUiEnR9pRhD5b3"); err == nil {
		t.Fatal("expected invalid prefix")
	}
}

func TestVerifyInputSignatureBindsAddress(t *testing.T) {
	priv := keyFromByte(7)
	other := addrOf(keyFromByte(8))
	owner := addrOf(priv)
	tx := &Tx{
		Version: TxVersion,
		Ins:     []TxIn{{}},
		Outs:    []TxOut{{Value: 1, Addr: other}},
	}
	if err := tx.SignInput(priv, 0, 100); err != nil {
		t.Fatalf("sign: %v", err)
	}
	if err := VerifyInputSignature(tx, 0, 100, owner); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := VerifyInputSignature(tx, 0, 100, other); err == nil {
		t.Fatal("signature accepted for a different address")
	}
	tx.Ins[0].Sig[0] ^= 1
	if err := VerifyInputSignature(tx, 0, 100, owner); err == nil {
		t.Fatal("tampered signature accepted")
	}
}

func TestTreasuryAddressParses(t *testing.T) {
	if _, err := ParseAddress(Mainnet.TreasuryAddress); err != nil {
		t.Fatalf("mainnet treasury: %v", err)
	}
	if _, err := ParseAddress(Regtest.TreasuryAddress); err != nil {
		t.Fatalf("regtest treasury: %v", err)
	}
}

func TestCompactTargetRoundTrip(t *testing.T) {
	cases := []uint32{0x1e00ffff, 0x1d00ffff, 0x207fffff, 0x1b0404cb}
	for _, bits := range cases {
		target, err := CompactToTarget(bits)
		if err != nil {
			t.Fatalf("bits %08x: %v", bits, err)
		}
		got := TargetToCompact(target)
		if got != bits {
			t.Fatalf("roundtrip %08x -> %08x", bits, got)
		}
	}
	if _, err := CompactToTarget(0); err == nil {
		t.Fatal("expected error for zero bits")
	}
}

func TestProofOfWork(t *testing.T) {
	bits := uint32(0x207fffff)
	target, _ := CompactToTarget(bits)
	var at Hash
	tb := target.Bytes()
	for i := 0; i < len(tb); i++ {
		at[i] = tb[len(tb)-1-i]
	}
	if !CheckProofOfWork(at, bits) {
		t.Fatal("hash at target should pass")
	}
	ob := new(big.Int).Add(target, big.NewInt(1)).Bytes()
	var reordered Hash
	for i := 0; i < len(ob); i++ {
		reordered[i] = ob[len(ob)-1-i]
	}
	if CheckProofOfWork(reordered, bits) {
		t.Fatal("hash above target should fail")
	}
}

func TestMerkleRoot(t *testing.T) {
	var a, b, c Hash
	a[0], b[0], c[0] = 1, 2, 3
	if MerkleRoot([]Hash{a}) != a {
		t.Fatal("single leaf merkle")
	}
	root := MerkleRoot([]Hash{a, b})
	var pair []byte
	pair = append(pair, a[:]...)
	pair = append(pair, b[:]...)
	if root != DoubleSHA256(pair) {
		t.Fatal("two leaf merkle")
	}
	root3 := MerkleRoot([]Hash{a, b, c})
	if root3 == ZeroHash {
		t.Fatal("odd merkle root zero")
	}
}

func TestGenesisAndSubsidy(t *testing.T) {
	c := testChain(t)
	if c.Height() != 0 {
		t.Fatalf("height = %d, want 0", c.Height())
	}
	treasury, _ := ParseAddress(c.params.TreasuryAddress)
	bal, err := c.Balance([]Address{treasury}, 1)
	if err != nil {
		t.Fatalf("balance: %v", err)
	}
	if bal != c.params.Premine {
		t.Fatalf("premine balance = %d, want %d", bal, c.params.Premine)
	}
	gen, err := c.GetBlockByHeight(0)
	if err != nil {
		t.Fatalf("genesis: %v", err)
	}
	if gen.Header.PrevHash != ZeroHash {
		t.Fatal("genesis prev not zero")
	}
	if !CheckProofOfWork(gen.ID(), gen.Header.Bits) {
		t.Fatal("genesis pow")
	}
	// Deterministic genesis across chains.
	c2 := testChain(t)
	gen2, _ := c2.GetBlockByHeight(0)
	if gen.ID() != gen2.ID() {
		t.Fatal("genesis is not deterministic")
	}
}

func TestReorg(t *testing.T) {
	c := testChain(t)
	alice := addrOf(keyFromByte(4))
	bob := addrOf(keyFromByte(5))
	base := mineBlocks(t, c, alice, 5)
	if c.Height() != 5 {
		t.Fatalf("height %d", c.Height())
	}
	baseTime := base[2].Header.Time
	aliceBalBefore, _ := c.Balance([]Address{alice}, 1)

	// Build a competing chain from block 3: heights 4,5,6.
	prev := base[2].ID()
	var fork []*Block
	for h := uint64(4); h <= 6; h++ {
		b := mineManualBlock(t, c, prev, h, bob, baseTime+uint32(h-3))
		fork = append(fork, b)
		prev = b.ID()
		if h < 6 {
			if err := c.ProcessBlock(b); err == nil {
				t.Fatalf("side block %d must not become tip yet", h)
			}
		}
	}
	if err := c.ProcessBlock(fork[2]); err != nil {
		t.Fatalf("reorg block: %v", err)
	}
	if c.Height() != 6 {
		t.Fatalf("height after reorg = %d, want 6", c.Height())
	}
	if c.TipHash() != fork[2].ID() {
		t.Fatal("tip is not the fork block")
	}
	hash4, ok := c.GetHashByHeight(4)
	if !ok || hash4 != fork[0].ID() {
		t.Fatal("height 4 not moved to fork")
	}
	bobBal, _ := c.Balance([]Address{bob}, 1)
	if bobBal == 0 {
		t.Fatal("bob got no reorg rewards")
	}
	aliceBal, _ := c.Balance([]Address{alice}, 1)
	if aliceBal >= aliceBalBefore {
		t.Fatalf("alice balance not rolled back: before=%d after=%d", aliceBalBefore, aliceBal)
	}
}

func TestBlockTemplateSubsidySplit(t *testing.T) {
	c := testChain(t)
	miner := addrOf(keyFromByte(6))
	tmpl, err := c.BlockTemplate()
	if err != nil {
		t.Fatal(err)
	}
	if tmpl.Height != 1 {
		t.Fatalf("template height %d", tmpl.Height)
	}
	if tmpl.Fund != tmpl.Subsidy/10 {
		t.Fatalf("fund = %d, subsidy = %d", tmpl.Fund, tmpl.Subsidy)
	}
	if tmpl.MinerReward != tmpl.Subsidy-tmpl.Fund+tmpl.Fees {
		t.Fatalf("miner reward mismatch")
	}
	b := mineTemplateBlock(t, c, miner)
	if b.Header.PrevHash != tmpl.PrevHash {
		t.Fatal("template prev mismatch")
	}
}

func TestInvalidProofOfWorkRejected(t *testing.T) {
	c := testChain(t)
	miner := addrOf(keyFromByte(7))
	b := mineManualBlock(t, c, c.TipHash(), 1, miner, c.params.GenesisTime+60)
	b.Header.Bits = 0x1d00ffff
	if err := c.ProcessBlock(b); err == nil {
		t.Fatal("invalid pow accepted")
	}
}

func TestFutureTimestampRejected(t *testing.T) {
	c := testChain(t)
	miner := addrOf(keyFromByte(8))
	future := uint32(time.Now().Unix()) + uint32(c.params.FutureDrift) + 600
	b := mineManualBlock(t, c, c.TipHash(), 1, miner, future)
	if err := c.ProcessBlock(b); err == nil {
		t.Fatal("future block accepted")
	}
}

func TestRuda2MonetaryPolicy(t *testing.T) {
	if Mainnet.InitialSubsidy != 5_000_000 {
		t.Fatalf("initial subsidy = %d, want 5_000_000", Mainnet.InitialSubsidy)
	}
	if Mainnet.Premine != 21*GrainsPerCoin {
		t.Fatalf("premine = %d, want 21 RDA", Mainnet.Premine)
	}
	if Mainnet.HalvingInterval != 210_000 {
		t.Fatalf("halving interval = %d", Mainnet.HalvingInterval)
	}
	var mined uint64
	for epoch := 0; epoch < 64; epoch++ {
		sub := Mainnet.InitialSubsidy >> uint(epoch)
		if sub == 0 {
			break
		}
		mined += sub * Mainnet.HalvingInterval
	}
	want := 21_000 * GrainsPerCoin
	if mined > want {
		t.Fatalf("mined supply = %d, exceeds %d", mined, want)
	}
	if mined < want-2*GrainsPerCoin {
		t.Fatalf("mined supply too low: %d", mined)
	}
	if mined+Mainnet.Premine > 21_021*GrainsPerCoin {
		t.Fatalf("max supply = %d", mined+Mainnet.Premine)
	}
}
