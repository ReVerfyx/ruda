package stratum

import (
	"testing"

	"ruda/chain"
)

func TestMerkleBranchMatchesChainRoot(t *testing.T) {
	for n := 0; n <= 17; n++ {
		txs := make([]*chain.Tx, n)
		for i := range txs {
			tx := &chain.Tx{
				Version: chain.TxVersion,
				Ins:     []chain.TxIn{{PrevIndex: chain.CoinbaseIndex, Sig: []byte{byte(i), byte(n)}}},
				Outs:    []chain.TxOut{{Value: 1, Addr: chain.Address{}}},
			}
			txs[i] = tx
		}
		cb := &chain.Tx{
			Version: chain.TxVersion,
			Ins:     []chain.TxIn{{PrevIndex: chain.CoinbaseIndex, Sig: []byte("coinbase")}},
			Outs:    []chain.TxOut{{Value: 2, Addr: chain.Address{}}},
		}
		branch := merkleBranch(txs)
		root := cb.ID()
		for _, b := range branch {
			buf := make([]byte, 0, 64)
			buf = append(buf, root[:]...)
			buf = append(buf, b[:]...)
			root = chain.DoubleSHA256(buf)
		}
		ids := append([]chain.Hash{cb.ID()}, func() []chain.Hash {
			out := make([]chain.Hash, len(txs))
			for i, tx := range txs {
				out[i] = tx.ID()
			}
			return out
		}()...)
		want := chain.MerkleRoot(ids)
		if root != want {
			t.Fatalf("n=%d: branch root %s, chain root %s (branch %d)", n, root, want, len(branch))
		}
	}
}
