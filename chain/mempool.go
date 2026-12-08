package chain

import (
	"errors"
	"sync"
)

type Mempool struct {
	mu     sync.Mutex
	txs    map[Hash]*Tx
	spends map[[36]byte]Hash
}

func NewMempool() *Mempool {
	return &Mempool{
		txs:    make(map[Hash]*Tx),
		spends: make(map[[36]byte]Hash),
	}
}

func (m *Mempool) Add(tx *Tx) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := tx.ID()
	if _, ok := m.txs[id]; ok {
		return errors.New("transaction already in mempool")
	}
	for _, in := range tx.Ins {
		op := OutPoint{TxID: in.PrevTx, Index: in.PrevIndex}
		if _, ok := m.spends[op.Key()]; ok {
			return errors.New("transaction conflicts with mempool")
		}
	}
	for _, in := range tx.Ins {
		op := OutPoint{TxID: in.PrevTx, Index: in.PrevIndex}
		m.spends[op.Key()] = id
	}
	m.txs[id] = tx
	return nil
}

func (m *Mempool) HasSpend(op OutPoint) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.spends[op.Key()]
	return ok
}

func (m *Mempool) Has(txid Hash) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.txs[txid]
	return ok
}

func (m *Mempool) Remove(txid Hash) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tx, ok := m.txs[txid]
	if !ok {
		return
	}
	delete(m.txs, txid)
	for _, in := range tx.Ins {
		op := OutPoint{TxID: in.PrevTx, Index: in.PrevIndex}
		delete(m.spends, op.Key())
	}
}

func (m *Mempool) All() []*Tx {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Tx, 0, len(m.txs))
	for _, tx := range m.txs {
		out = append(out, tx)
	}
	return out
}

func (m *Mempool) IDs() []Hash {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Hash, 0, len(m.txs))
	for id := range m.txs {
		out = append(out, id)
	}
	return out
}

func (m *Mempool) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.txs)
}
