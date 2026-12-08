package chain

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
	"sync"
	"time"
)

var (
	ErrOrphan        = errors.New("orphan block: parent unknown")
	ErrKnownBlock    = errors.New("block already known")
	ErrSideChain     = errors.New("side chain block with not enough work")
	ErrReorgTooDeep  = errors.New("reorganization too deep")
	ErrInvalidBlock  = errors.New("invalid block")
)

type Chain struct {
	params  *Params
	store   *Store
	mempool *Mempool
	mu      sync.RWMutex
	tip     Hash
	height  uint64
	work    *big.Int
	blockCh chan *Block
}

func Open(params *Params, dbPath string) (*Chain, error) {
	store, err := OpenStore(dbPath)
	if err != nil {
		return nil, err
	}
	c := &Chain{
		params:  params,
		store:   store,
		mempool: NewMempool(),
		work:    new(big.Int),
		blockCh: make(chan *Block, 256),
	}
	tip, height, work, err := store.Tip()
	if err != nil {
		store.Close()
		return nil, err
	}
	if tip.IsZero() {
		genesis, err := c.buildGenesis()
		if err != nil {
			store.Close()
			return nil, err
		}
		if err := c.connectGenesis(genesis); err != nil {
			store.Close()
			return nil, fmt.Errorf("genesis: %w", err)
		}
	} else {
		c.tip, c.height, c.work = tip, height, work
	}
	return c, nil
}

func (c *Chain) Close() error { return c.store.Close() }

func (c *Chain) Params() *Params { return c.params }

func (c *Chain) Store() *Store { return c.store }

func (c *Chain) Mempool() *Mempool { return c.mempool }

// Blocks returns a channel of newly connected blocks.
func (c *Chain) Blocks() <-chan *Block { return c.blockCh }

func (c *Chain) buildGenesis() (*Block, error) {
	treasury, err := ParseAddress(c.params.TreasuryAddress)
	if err != nil {
		return nil, fmt.Errorf("treasury address: %w", err)
	}
	coinbase := &Tx{
		Version: TxVersion,
		Ins: []TxIn{{
			PrevIndex: CoinbaseIndex,
			Sig:       BuildCoinbaseData(0, nil, c.params.GenesisMessage),
		}},
		Outs: []TxOut{{Value: c.params.Premine, Addr: treasury}},
	}
	hdr := NewBlockHeader(ZeroHash, coinbase.ID(), c.params.GenesisTime, c.params.InitialBits)
	for nonce := uint32(0); ; nonce++ {
		hdr.Nonce = nonce
		hash := hdr.Hash()
		if CheckProofOfWork(hash, hdr.Bits) {
			break
		}
	}
	return &Block{Header: hdr, Txs: []*Tx{coinbase}}, nil
}

func (c *Chain) connectGenesis(g *Block) error {
	if len(g.Txs) != 1 || !g.Txs[0].IsCoinbase() {
		return errors.New("genesis must contain a single coinbase")
	}
	if g.Header.MerkleRoot != g.ComputeMerkleRoot() {
		return errors.New("genesis merkle mismatch")
	}
	if !CheckProofOfWork(g.ID(), g.Header.Bits) {
		return errors.New("genesis proof of work failed")
	}
	undo := &Undo{}
	var updates []UTXOUpdate
	for _, out := range g.Txs[0].Outs {
		op := OutPoint{TxID: g.Txs[0].ID(), Index: uint32(len(updates))}
		updates = append(updates, UTXOUpdate{Op: op, UTXO: &UTXO{Value: out.Value, Addr: out.Addr, Height: 0, Coinbase: true}})
		undo.Created = append(undo.Created, op)
	}
	work := WorkForBits(g.Header.Bits)
	if err := c.store.ApplyConnect(g, 0, work, updates, undo); err != nil {
		return err
	}
	c.tip = g.ID()
	c.height = 0
	c.work = work
	return nil
}

func (c *Chain) Height() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.height
}

func (c *Chain) Tip() (Hash, uint64) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.tip, c.height
}

func (c *Chain) TipHash() Hash {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.tip
}

func (c *Chain) GetBlockByHash(h Hash) (*Block, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.store.GetBlock(h)
}

func (c *Chain) GetBlockByHeight(height uint64) (*Block, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.store.GetBlockAtHeight(height)
}

func (c *Chain) GetHashByHeight(height uint64) (Hash, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.store.GetHashAtHeight(height)
}

func (c *Chain) HasBlock(h Hash) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.store.HasBlock(h)
}

func (c *Chain) medianTimePastLocked() uint32 {
	var stamps []uint32
	cur := c.tip
	for i := 0; i < 11; i++ {
		b, err := c.store.GetBlock(cur)
		if err != nil {
			break
		}
		stamps = append(stamps, b.Header.Time)
		if b.Header.PrevHash.IsZero() {
			break
		}
		cur = b.Header.PrevHash
	}
	if len(stamps) == 0 {
		return 0
	}
	sort.Slice(stamps, func(i, j int) bool { return stamps[i] < stamps[j] })
	return stamps[len(stamps)/2]
}

func (c *Chain) calcNextBitsLocked(prevHeight uint64) (uint32, error) {
	if c.params.AllowMinDifficulty {
		return c.params.InitialBits, nil
	}
	nextHeight := prevHeight + 1
	if nextHeight%uint64(c.params.RetargetInterval) != 0 {
		prev, err := c.store.GetBlockAtHeight(prevHeight)
		if err != nil {
			return 0, err
		}
		return prev.Header.Bits, nil
	}
	firstHeight := nextHeight - uint64(c.params.RetargetInterval)
	first, err := c.store.GetBlockAtHeight(firstHeight)
	if err != nil {
		return 0, err
	}
	last, err := c.store.GetBlockAtHeight(prevHeight)
	if err != nil {
		return 0, err
	}
	actual := int64(last.Header.Time) - int64(first.Header.Time)
	targetSpan := int64(c.params.RetargetInterval) * c.params.TargetSpacing
	if actual < targetSpan/4 {
		actual = targetSpan / 4
	}
	if actual > targetSpan*4 {
		actual = targetSpan * 4
	}
	if actual <= 0 {
		actual = targetSpan
	}
	oldTarget, err := CompactToTarget(last.Header.Bits)
	if err != nil {
		return 0, err
	}
	newTarget := new(big.Int).Mul(oldTarget, big.NewInt(actual))
	newTarget.Div(newTarget, big.NewInt(targetSpan))
	limit, err := CompactToTarget(c.params.InitialBits)
	if err != nil {
		return 0, err
	}
	if newTarget.Cmp(limit) > 0 {
		newTarget = limit
	}
	return TargetToCompact(newTarget), nil
}

// ProcessBlock validates and connects a block, reorging if it carries more work.
func (c *Chain) ProcessBlock(b *Block) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.processBlockLocked(b)
}

func (c *Chain) processBlockLocked(b *Block) error {
	hash := b.ID()
	if c.store.HasBlock(hash) {
		return ErrKnownBlock
	}
	rawSize := len(b.Serialize())
	if rawSize > c.params.MaxBlockBytes {
		return fmt.Errorf("%w: block too large", ErrInvalidBlock)
	}
	if !CheckProofOfWork(hash, b.Header.Bits) {
		return fmt.Errorf("%w: bad proof of work", ErrInvalidBlock)
	}
	if b.Header.MerkleRoot != b.ComputeMerkleRoot() {
		return fmt.Errorf("%w: merkle mismatch", ErrInvalidBlock)
	}
	if b.Header.Time > uint32(time.Now().Unix())+uint32(c.params.FutureDrift) {
		return fmt.Errorf("%w: timestamp too far in the future", ErrInvalidBlock)
	}
	height := uint64(0)
	if b.Header.PrevHash == c.tip {
		height = c.height + 1
		return c.connectLocked(b, height)
	}
	prevHeight, prevWork, ok := c.store.GetBlockIndex(b.Header.PrevHash)
	if !ok {
		return ErrOrphan
	}
	newWork := new(big.Int).Add(prevWork, WorkForBits(b.Header.Bits))
	if newWork.Cmp(c.work) <= 0 {
		if err := c.store.PutSideBlock(b, prevHeight+1, newWork); err != nil {
			return err
		}
		return ErrSideChain
	}
	if b.Header.Time <= c.medianTimePastLocked() {
		return fmt.Errorf("%w: timestamp not after median time", ErrInvalidBlock)
	}
	// Find the fork point on our main chain.
	forkHeight := uint64(0)
	forkHash := ZeroHash
	cur := b
	h := prevHeight + 1
	found := false
	for depth := uint64(0); depth <= c.params.MaxReorg; depth++ {
		if mainHash, ok := c.store.GetHashAtHeight(h); ok && mainHash == cur.ID() {
			forkHeight, forkHash, found = h, mainHash, true
			break
		}
		if h == 0 {
			break
		}
		parent, err := c.store.GetBlock(cur.Header.PrevHash)
		if err != nil {
			return ErrOrphan
		}
		cur = parent
		h--
	}
	if !found {
		return ErrReorgTooDeep
	}
	// Collect the winning branch above the fork point.
	var branch []*Block
	cur = b
	for !cur.ID().IsZero() && cur.ID() != forkHash {
		branch = append(branch, cur)
		if cur.Header.PrevHash == forkHash {
			break
		}
		parent, err := c.store.GetBlock(cur.Header.PrevHash)
		if err != nil {
			return ErrOrphan
		}
		cur = parent
	}
	for c.height > forkHeight {
		if err := c.disconnectTipLocked(); err != nil {
			return err
		}
	}
	for i := len(branch) - 1; i >= 0; i-- {
		next := c.height + 1
		if err := c.connectLocked(branch[i], next); err != nil {
			return err
		}
	}
	return nil
}

func (c *Chain) connectLocked(b *Block, height uint64) error {
	if b.Header.PrevHash != c.tip {
		return fmt.Errorf("%w: previous hash is not the tip", ErrInvalidBlock)
	}
	expectedBits, err := c.calcNextBitsLocked(c.height)
	if err != nil {
		return err
	}
	if b.Header.Bits != expectedBits {
		return fmt.Errorf("%w: wrong difficulty bits", ErrInvalidBlock)
	}
	if b.Header.Time <= c.medianTimePastLocked() {
		return fmt.Errorf("%w: timestamp not after median time", ErrInvalidBlock)
	}
	if len(b.Txs) == 0 || !b.Txs[0].IsCoinbase() {
		return fmt.Errorf("%w: first transaction must be coinbase", ErrInvalidBlock)
	}
	for _, tx := range b.Txs[1:] {
		if tx.IsCoinbase() {
			return fmt.Errorf("%w: multiple coinbase transactions", ErrInvalidBlock)
		}
	}
	cbData, err := ParseCoinbaseData(b.Txs[0].Ins[0].Sig)
	if err != nil {
		return fmt.Errorf("%w: bad coinbase data", ErrInvalidBlock)
	}
	if cbData.Height != height {
		return fmt.Errorf("%w: coinbase height mismatch", ErrInvalidBlock)
	}
	view := newUTXOView(c.store)
	undo := &Undo{}
	var updates []UTXOUpdate
	var fees uint64
	for ti, tx := range b.Txs[1:] {
		fee, spent, err := c.validateTxLocked(view, tx, height)
		if err != nil {
			return fmt.Errorf("%w: tx %d: %v", ErrInvalidBlock, ti+1, err)
		}
		fees += fee
		for _, s := range spent {
			_, madeInBlock := view.added[s.Op.Key()]
			if !madeInBlock {
				undo.Spent = append(undo.Spent, s)
			}
			updates = append(updates, UTXOUpdate{Op: s.Op, UTXO: nil})
			view.spent[s.Op.Key()] = true
		}
		for idx, out := range tx.Outs {
			op := OutPoint{TxID: tx.ID(), Index: uint32(idx)}
			u := UTXO{Value: out.Value, Addr: out.Addr, Height: height, Coinbase: false}
			updates = append(updates, UTXOUpdate{Op: op, UTXO: &u})
			view.markAdded(op, u)
			undo.Created = append(undo.Created, op)
		}
	}
	coinbase := b.Txs[0]
	cbTotal, err := coinbase.TotalOut()
	if err != nil {
		return fmt.Errorf("%w: coinbase: %v", ErrInvalidBlock, err)
	}
	subsidy := c.params.Subsidy(height)
	fund := c.params.FundShare(height)
	if cbTotal > subsidy+fees {
		return fmt.Errorf("%w: coinbase pays too much", ErrInvalidBlock)
	}
	if fund > 0 {
		treasury, err := ParseAddress(c.params.TreasuryAddress)
		if err != nil {
			return err
		}
		found := false
		for _, out := range coinbase.Outs {
			if out.Addr == treasury && out.Value == fund {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: missing community fund output", ErrInvalidBlock)
		}
	}
	for idx, out := range coinbase.Outs {
		op := OutPoint{TxID: coinbase.ID(), Index: uint32(idx)}
		u := UTXO{Value: out.Value, Addr: out.Addr, Height: height, Coinbase: true}
		updates = append(updates, UTXOUpdate{Op: op, UTXO: &u})
		undo.Created = append(undo.Created, op)
	}
	newWork := new(big.Int).Add(c.work, WorkForBits(b.Header.Bits))
	if err := c.store.ApplyConnect(b, height, newWork, updates, undo); err != nil {
		return err
	}
	c.tip = b.ID()
	c.height = height
	c.work = newWork
	for _, tx := range b.Txs {
		c.mempool.Remove(tx.ID())
	}
	select {
	case c.blockCh <- b:
	default:
	}
	return nil
}

func (c *Chain) disconnectTipLocked() error {
	tipBlock, err := c.store.GetBlock(c.tip)
	if err != nil {
		return err
	}
	undo, err := c.store.GetUndo(c.tip)
	if err != nil {
		return err
	}
	prevWork := new(big.Int).Sub(c.work, WorkForBits(tipBlock.Header.Bits))
	if prevWork.Sign() < 0 {
		prevWork = big.NewInt(0)
	}
	if err := c.store.ApplyDisconnect(tipBlock, c.height, prevWork, undo); err != nil {
		return err
	}
	c.tip = tipBlock.Header.PrevHash
	if c.height > 0 {
		c.height--
	}
	c.work = prevWork
	return nil
}

type utxoView struct {
	store *Store
	spent map[[36]byte]bool
	added map[[36]byte]UTXO
}

func newUTXOView(store *Store) *utxoView {
	return &utxoView{store: store, spent: make(map[[36]byte]bool), added: make(map[[36]byte]UTXO)}
}

func (v *utxoView) get(op OutPoint) (UTXO, bool) {
	k := op.Key()
	if v.spent[k] {
		return UTXO{}, false
	}
	if u, ok := v.added[k]; ok {
		return u, true
	}
	return v.store.GetUTXO(op)
}

func (v *utxoView) markAdded(op OutPoint, u UTXO) {
	k := op.Key()
	v.added[k] = u
}

// validateTxLocked checks a non-coinbase transaction against a UTXO view.
// It returns the fee and the outpoints it spends.
func (c *Chain) validateTxLocked(view *utxoView, tx *Tx, spendHeight uint64) (uint64, []SpentUTXO, error) {
	if tx.IsCoinbase() {
		return 0, nil, errors.New("unexpected coinbase")
	}
	if len(tx.Ins) == 0 || len(tx.Outs) == 0 {
		return 0, nil, errors.New("empty transaction")
	}
	if len(tx.Serialize()) > 100_000 {
		return 0, nil, errors.New("transaction too large")
	}
	totalOut, err := tx.TotalOut()
	if err != nil {
		return 0, nil, err
	}
	seen := make(map[[36]byte]bool)
	spent := make([]SpentUTXO, 0, len(tx.Ins))
	var totalIn uint64
	for idx, in := range tx.Ins {
		op := OutPoint{TxID: in.PrevTx, Index: in.PrevIndex}
		k := op.Key()
		if seen[k] {
			return 0, nil, errors.New("duplicate input")
		}
		seen[k] = true
		u, ok := view.get(op)
		if !ok {
			return 0, nil, fmt.Errorf("input %d: unknown or already spent output", idx)
		}
		if u.Coinbase && spendHeight < u.Height+c.params.CoinbaseMaturity {
			return 0, nil, fmt.Errorf("input %d: coinbase not mature", idx)
		}
		if err := VerifyInputSignature(tx, idx, u.Value, u.Addr); err != nil {
			return 0, nil, fmt.Errorf("input %d: %v", idx, err)
		}
		if totalIn > MaxMoney-u.Value {
			return 0, nil, errors.New("input sum overflow")
		}
		totalIn += u.Value
		spent = append(spent, SpentUTXO{Op: op, UTXO: u})
	}
	if totalIn < totalOut {
		return 0, nil, errors.New("outputs exceed inputs")
	}
	fee := totalIn - totalOut
	if fee < c.params.MinFee {
		return 0, nil, fmt.Errorf("fee %d below minimum %d", fee, c.params.MinFee)
	}
	return fee, spent, nil
}

// CheckTransaction validates a transaction against the current tip.
func (c *Chain) CheckTransaction(tx *Tx) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	view := newUTXOView(c.store)
	_, _, err := c.validateTxLocked(view, tx, c.height+1)
	return err
}

// AddToMempool validates a transaction and queues it for mining.
func (c *Chain) AddToMempool(tx *Tx) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if tx.IsCoinbase() {
		return errors.New("coinbase cannot enter the mempool")
	}
	for _, in := range tx.Ins {
		if c.mempool.HasSpend(OutPoint{TxID: in.PrevTx, Index: in.PrevIndex}) {
			return errors.New("transaction conflicts with mempool")
		}
	}
	view := newUTXOView(c.store)
	if _, _, err := c.validateTxLocked(view, tx, c.height+1); err != nil {
		return err
	}
	return c.mempool.Add(tx)
}

func (c *Chain) Balance(addrs []Address, minConf uint64) (uint64, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	set := make(map[Address]bool, len(addrs))
	for _, a := range addrs {
		set[a] = true
	}
	var total uint64
	err := c.store.ForEachUTXO(func(op OutPoint, u UTXO) bool {
		if !set[u.Addr] {
			return true
		}
		if c.height+1 < u.Height+minConf {
			return true
		}
		if total > MaxMoney-u.Value {
			total = MaxMoney
			return false
		}
		total += u.Value
		return true
	})
	if err != nil && !errors.Is(err, errIterStop) {
		return 0, err
	}
	return total, nil
}

type WalletUTXO struct {
	Op   OutPoint
	UTXO UTXO
}

func (c *Chain) SpendableUTXOs(addrs []Address, minConf uint64) ([]WalletUTXO, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	set := make(map[Address]bool, len(addrs))
	for _, a := range addrs {
		set[a] = true
	}
	var out []WalletUTXO
	err := c.store.ForEachUTXO(func(op OutPoint, u UTXO) bool {
		if !set[u.Addr] {
			return true
		}
		if c.height+1 < u.Height+minConf {
			return true
		}
		if u.Coinbase && c.height+1 < u.Height+c.params.CoinbaseMaturity {
			return true
		}
		out = append(out, WalletUTXO{Op: op, UTXO: u})
		return true
	})
	if err != nil && !errors.Is(err, errIterStop) {
		return nil, err
	}
	return out, nil
}

type BlockTemplate struct {
	Height      uint64
	PrevHash    Hash
	Time        uint32
	Bits        uint32
	Subsidy     uint64
	Fund        uint64
	Fees        uint64
	MinerReward uint64
	Treasury    Address
	Txs         []*Tx
	Target      *big.Int
}

func (c *Chain) BlockTemplate() (*BlockTemplate, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	bits, err := c.calcNextBitsLocked(c.height)
	if err != nil {
		return nil, err
	}
	now := uint32(time.Now().Unix())
	if now <= c.medianTimePastLocked() {
		now = c.medianTimePastLocked() + 1
	}
	height := c.height + 1
	subsidy := c.params.Subsidy(height)
	fund := c.params.FundShare(height)
	treasury, err := ParseAddress(c.params.TreasuryAddress)
	if err != nil {
		return nil, err
	}
	view := newUTXOView(c.store)
	type candidate struct {
		tx  *Tx
		fee uint64
	}
	var cands []candidate
	for _, tx := range c.mempool.All() {
		fee, _, err := c.validateTxLocked(view, tx, height)
		if err != nil {
			continue
		}
		cands = append(cands, candidate{tx: tx, fee: fee})
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].fee > cands[j].fee })
	var selected []*Tx
	usedView := newUTXOView(c.store)
	var fees uint64
	size := 200
	for _, cand := range cands {
		fee, spent, err := c.validateTxLocked(usedView, cand.tx, height)
		if err != nil {
			continue
		}
		txSize := len(cand.tx.Serialize())
		if size+txSize > c.params.MaxBlockBytes-2000 {
			continue
		}
		size += txSize
		fees += fee
		for _, s := range spent {
			usedView.spent[s.Op.Key()] = true
		}
		for idx, o := range cand.tx.Outs {
			op := OutPoint{TxID: cand.tx.ID(), Index: uint32(idx)}
			usedView.markAdded(op, UTXO{Value: o.Value, Addr: o.Addr, Height: height, Coinbase: false})
		}
		selected = append(selected, cand.tx)
	}
	target, err := CompactToTarget(bits)
	if err != nil {
		return nil, err
	}
	return &BlockTemplate{
		Height:      height,
		PrevHash:    c.tip,
		Time:        now,
		Bits:        bits,
		Subsidy:     subsidy,
		Fund:        fund,
		Fees:        fees,
		MinerReward: subsidy - fund + fees,
		Treasury:    treasury,
		Txs:         selected,
		Target:      target,
	}, nil
}
