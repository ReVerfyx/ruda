package stratum

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"ruda/chain"
)

// LedgerBlock is one accepted block and the share snapshot that earned it.
type LedgerBlock struct {
	Height  uint64            `json:"height"`
	Hash    string            `json:"hash"`
	Reward  uint64            `json:"reward_grains"`
	Shares  map[string]uint64 `json:"shares"`
	Settled bool              `json:"settled"`
	Time    int64             `json:"time"`
}

// PayoutRecord is one sendtoaddress attempt that succeeded.
type PayoutRecord struct {
	Address string `json:"address"`
	Grains  uint64 `json:"grains"`
	TxID    string `json:"txid"`
	Time    int64  `json:"time"`
}

type ledgerState struct {
	Payout  string            `json:"payout"`
	Round   map[string]uint64 `json:"round"`
	Blocks  []LedgerBlock     `json:"blocks"`
	Balance map[string]uint64 `json:"balance"`
	Payouts []PayoutRecord    `json:"payouts"`
}

// Ledger tracks PPLNS-style round shares for a shared pool. The coinbase pays
// the pool address; after maturity the ledger credits each worker in
// proportion to accepted shares and sends payouts from the node wallet.
type Ledger struct {
	mu        sync.Mutex
	path      string
	payout    chain.Address
	maturity  uint64
	minPayout uint64
	send      func(string, uint64) (string, error)

	state ledgerState
}

// NewLedger loads or creates a ledger. send may be nil in tests; payouts are
// then left in the balance ledger.
func NewLedger(path string, payout chain.Address, maturity, minPayout uint64, send func(string, uint64) (string, error)) (*Ledger, error) {
	if maturity == 0 {
		maturity = 100
	}
	if minPayout == 0 {
		minPayout = 50_000 // 0.0005 RDA
	}
	l := &Ledger{
		path:      path,
		payout:    payout,
		maturity:  maturity,
		minPayout: minPayout,
		send:      send,
		state: ledgerState{
			Round:   make(map[string]uint64),
			Balance: make(map[string]uint64),
		},
	}
	if path == "" {
		return l, nil
	}
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &l.state); err != nil {
			return nil, fmt.Errorf("ledger state: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("ledger read: %w", err)
	}
	if l.state.Round == nil {
		l.state.Round = make(map[string]uint64)
	}
	if l.state.Balance == nil {
		l.state.Balance = make(map[string]uint64)
	}
	if l.payout == (chain.Address{}) {
		if l.state.Payout != "" {
			addr, err := chain.ParseAddress(l.state.Payout)
			if err != nil {
				return nil, fmt.Errorf("ledger payout: %w", err)
			}
			l.payout = addr
		}
	}
	if l.payout == (chain.Address{}) && send != nil {
		return nil, errors.New("shared pool payout address is empty")
	}
	if l.payout != (chain.Address{}) {
		l.state.Payout = l.payout.String()
	}
	return l, nil
}

func (l *Ledger) Payout() chain.Address { return l.payout }

func (l *Ledger) saveLocked() error {
	if l.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(&l.state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, l.path)
}

// AddShare credits one accepted share to worker for the current round.
func (l *Ledger) AddShare(worker chain.Address) {
	if l == nil || worker == (chain.Address{}) {
		return
	}
	l.mu.Lock()
	l.state.Round[worker.String()]++
	l.mu.Unlock()
}

// RecordBlock snapshots the current round and closes it. Only call after the
// node accepted the block. If no shares were seen, the block is ignored.
func (l *Ledger) RecordBlock(height uint64, hash string, reward uint64) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.state.Round) == 0 || reward == 0 {
		l.state.Round = make(map[string]uint64)
		return
	}
	shares := make(map[string]uint64, len(l.state.Round))
	var total uint64
	for addr, n := range l.state.Round {
		shares[addr] = n
		total += n
	}
	if total == 0 {
		return
	}
	l.state.Blocks = append(l.state.Blocks, LedgerBlock{
		Height: height, Hash: hash, Reward: reward, Shares: shares, Time: time.Now().Unix(),
	})
	if len(l.state.Blocks) > 10_000 {
		l.state.Blocks = l.state.Blocks[len(l.state.Blocks)-10_000:]
	}
	l.state.Round = make(map[string]uint64)
	if err := l.saveLocked(); err != nil {
		log.Printf("pool ledger save: %v", err)
	}
}

// Settle credits matured blocks and sends payouts. tip is the current chain
// height. It is safe to call often.
func (l *Ledger) Settle(tip uint64) {
	if l == nil {
		return
	}
	l.mu.Lock()
	changed := false
	for i := range l.state.Blocks {
		b := &l.state.Blocks[i]
		if b.Settled || tip < b.Height+l.maturity+1 {
			continue
		}
		var total uint64
		for _, n := range b.Shares {
			total += n
		}
		if total == 0 {
			b.Settled = true
			changed = true
			continue
		}
		for addr, n := range b.Shares {
			credit := b.Reward * n / total
			if credit > 0 {
				l.state.Balance[addr] += credit
			}
		}
		b.Settled = true
		changed = true
	}
	if changed {
		if err := l.saveLocked(); err != nil {
			log.Printf("pool ledger save: %v", err)
		}
	}
	if l.send == nil {
		l.mu.Unlock()
		return
	}
	// Copy addresses to avoid sending while mutating the map.
	addrs := make([]string, 0, len(l.state.Balance))
	for addr, amount := range l.state.Balance {
		if amount >= l.minPayout {
			addrs = append(addrs, addr)
		}
	}
	sort.Strings(addrs)
	for _, addr := range addrs {
		amount := l.state.Balance[addr]
		if amount == 0 {
			continue
		}
		txid, err := l.send(addr, amount)
		if err != nil {
			log.Printf("pool payout %s %d grains: %v", addr, amount, err)
			continue
		}
		l.state.Balance[addr] = 0
		l.state.Payouts = append(l.state.Payouts, PayoutRecord{
			Address: addr, Grains: amount, TxID: txid, Time: time.Now().Unix(),
		})
		log.Printf("pool payout %s %s tx=%s", addr, formatGrains(amount), txid)
		changed = true
	}
	if changed {
		if err := l.saveLocked(); err != nil {
			log.Printf("pool ledger save: %v", err)
		}
	}
	l.mu.Unlock()
}

func (l *Ledger) Stats() map[string]any {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	var round uint64
	for _, n := range l.state.Round {
		round += n
	}
	var pending int
	for _, b := range l.state.Blocks {
		if !b.Settled {
			pending++
		}
	}
	return map[string]any{
		"payout":         l.payout.String(),
		"round_shares":   round,
		"pending_blocks": pending,
		"miners_owed":    len(l.state.Balance),
		"payouts":        len(l.state.Payouts),
	}
}

func formatGrains(grains uint64) string {
	whole := grains / chain.GrainsPerCoin
	frac := grains % chain.GrainsPerCoin
	if frac == 0 {
		return fmt.Sprintf("%d", whole)
	}
	s := fmt.Sprintf("%d.%08d", whole, frac)
	for len(s) > 0 && s[len(s)-1] == '0' {
		s = s[:len(s)-1]
	}
	return s
}
