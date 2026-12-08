package wallet

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"ruda/chain"
)

type storedKey struct {
	PrivHex string `json:"priv"`
	PubHex  string `json:"pub"`
	Address string `json:"address"`
}

type fileFormat struct {
	Version int         `json:"version"`
	Keys    []storedKey `json:"keys"`
}

type Key struct {
	Priv    ed25519.PrivateKey
	Pub     ed25519.PublicKey
	Address chain.Address
	Text    string
}

type Wallet struct {
	mu   sync.Mutex
	path string
	keys []*Key
}

func LoadOrCreate(path string) (*Wallet, bool, error) {
	w := &Wallet{path: path}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, false, err
		}
		if err := w.NewAddressLocked(); err != nil {
			return nil, false, err
		}
		if err := w.save(); err != nil {
			return nil, false, err
		}
		return w, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	var f fileFormat
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, false, fmt.Errorf("wallet file: %w", err)
	}
	for _, sk := range f.Keys {
		priv, err := hex.DecodeString(sk.PrivHex)
		if err != nil || len(priv) != ed25519.SeedSize {
			return nil, false, errors.New("wallet file: invalid private key")
		}
		key := ed25519.NewKeyFromSeed(priv)
		pub := key.Public().(ed25519.PublicKey)
		addr := chain.AddressFromPubKey(pub)
		if sk.Address != "" {
			parsed, err := chain.ParseAddress(sk.Address)
			if err != nil || parsed != addr {
				return nil, false, errors.New("wallet file: address does not match key")
			}
		}
		w.keys = append(w.keys, &Key{
			Priv:    key,
			Pub:     pub,
			Address: addr,
			Text:    addr.String(),
		})
	}
	if len(w.keys) == 0 {
		if err := w.NewAddressLocked(); err != nil {
			return nil, false, err
		}
		if err := w.save(); err != nil {
			return nil, false, err
		}
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, false, err
	}
	return w, false, nil
}

func (w *Wallet) NewAddressLocked() error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	addr := chain.AddressFromPubKey(pub)
	w.keys = append(w.keys, &Key{Priv: priv, Pub: pub, Address: addr, Text: addr.String()})
	return nil
}

func (w *Wallet) NewAddress() (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.NewAddressLocked(); err != nil {
		return "", err
	}
	if err := w.save(); err != nil {
		return "", err
	}
	return w.keys[len(w.keys)-1].Text, nil
}

func (w *Wallet) save() error {
	f := fileFormat{Version: 1}
	for _, k := range w.keys {
		f.Keys = append(f.Keys, storedKey{
			PrivHex: hex.EncodeToString(k.Priv.Seed()),
			PubHex:  hex.EncodeToString(k.Pub),
			Address: k.Text,
		})
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := w.path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, w.path)
}

// ImportKey adds an existing ed25519 seed (hex) to the wallet.
func (w *Wallet) ImportKey(seedHex string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	seed, err := hex.DecodeString(seedHex)
	if err != nil || len(seed) != ed25519.SeedSize {
		return "", errors.New("private key must be 32 bytes of hex")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	addr := chain.AddressFromPubKey(pub)
	if existing := w.keyFor(addr); existing != nil {
		return existing.Text, nil
	}
	w.keys = append(w.keys, &Key{Priv: priv, Pub: pub, Address: addr, Text: addr.String()})
	if err := w.save(); err != nil {
		return "", err
	}
	return addr.String(), nil
}

func (w *Wallet) Addresses() []chain.Address {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]chain.Address, len(w.keys))
	for i, k := range w.keys {
		out[i] = k.Address
	}
	return out
}

func (w *Wallet) AddressStrings() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, len(w.keys))
	for i, k := range w.keys {
		out[i] = k.Text
	}
	return out
}

func (w *Wallet) Primary() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.keys) == 0 {
		return ""
	}
	return w.keys[0].Text
}

func (w *Wallet) keyFor(addr chain.Address) *Key {
	for _, k := range w.keys {
		if k.Address == addr {
			return k
		}
	}
	return nil
}

var ErrInsufficientFunds = errors.New("insufficient funds")

// Send builds, signs and submits a transaction to the local node mempool.
func (w *Wallet) Send(c *chain.Chain, to chain.Address, amount uint64) (chain.Hash, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var zero chain.Hash
	if amount == 0 {
		return zero, errors.New("amount must be positive")
	}
	if len(w.keys) == 0 {
		return zero, errors.New("wallet has no keys")
	}
	params := c.Params()
	fee := params.MinFee
	utxos, err := c.SpendableUTXOs(w.addressListLocked(), 1)
	if err != nil {
		return zero, err
	}
	sort.Slice(utxos, func(i, j int) bool {
		a, b := utxos[i].Op.Key(), utxos[j].Op.Key()
		for k := 0; k < len(a); k++ {
			if a[k] != b[k] {
				return a[k] < b[k]
			}
		}
		return false
	})
	var selected []chain.WalletUTXO
	var total uint64
	for _, u := range utxos {
		selected = append(selected, u)
		total += u.UTXO.Value
		if total >= amount+fee {
			break
		}
	}
	if total < amount+fee {
		return zero, ErrInsufficientFunds
	}
	tx := &chain.Tx{Version: chain.TxVersion}
	for _, u := range selected {
		tx.Ins = append(tx.Ins, chain.TxIn{PrevTx: u.Op.TxID, PrevIndex: u.Op.Index})
	}
	tx.Outs = append(tx.Outs, chain.TxOut{Value: amount, Addr: to})
	change := total - amount - fee
	const dustLimit = 1_000
	if change >= dustLimit {
		changeAddr := selected[0].UTXO.Addr
		if w.keyFor(changeAddr) == nil {
			changeAddr = w.keys[0].Address
		}
		tx.Outs = append(tx.Outs, chain.TxOut{Value: change, Addr: changeAddr})
	}
	for i, u := range selected {
		key := w.keyFor(u.UTXO.Addr)
		if key == nil {
			return zero, fmt.Errorf("no key for input address %s", u.UTXO.Addr)
		}
		if err := tx.SignInput(key.Priv, i, u.UTXO.Value); err != nil {
			return zero, err
		}
	}
	if err := c.AddToMempool(tx); err != nil {
		return zero, err
	}
	return tx.ID(), nil
}

func (w *Wallet) addressListLocked() []chain.Address {
	out := make([]chain.Address, len(w.keys))
	for i, k := range w.keys {
		out[i] = k.Address
	}
	return out
}
