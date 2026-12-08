package chain

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"
)

var (
	bucketBlocks = []byte("blocks")
	bucketIndex  = []byte("index")
	bucketHeight = []byte("height")
	bucketUTXO   = []byte("utxo")
	bucketUndo   = []byte("undo")
	bucketMeta   = []byte("meta")
)

var (
	keyTip    = []byte("tip")
	keyHeight = []byte("height")
	keyWork   = []byte("work")
)

type OutPoint struct {
	TxID  Hash
	Index uint32
}

func (o OutPoint) Key() [36]byte {
	var k [36]byte
	copy(k[:32], o.TxID[:])
	binary.BigEndian.PutUint32(k[32:], o.Index)
	return k
}

func OutPointFromKey(k []byte) (OutPoint, error) {
	var op OutPoint
	if len(k) != 36 {
		return op, errors.New("bad outpoint key length")
	}
	copy(op.TxID[:], k[:32])
	op.Index = binary.BigEndian.Uint32(k[32:])
	return op, nil
}

type UTXO struct {
	Value    uint64
	Addr     Address
	Height   uint64
	Coinbase bool
}

func encodeUTXO(u UTXO) []byte {
	buf := make([]byte, 37)
	binary.BigEndian.PutUint64(buf[:8], u.Value)
	copy(buf[8:28], u.Addr[:])
	binary.BigEndian.PutUint64(buf[28:36], u.Height)
	if u.Coinbase {
		buf[36] = 1
	}
	return buf
}

func decodeUTXO(b []byte) (UTXO, error) {
	var u UTXO
	if len(b) != 37 {
		return u, errors.New("bad utxo length")
	}
	u.Value = binary.BigEndian.Uint64(b[:8])
	copy(u.Addr[:], b[8:28])
	u.Height = binary.BigEndian.Uint64(b[28:36])
	u.Coinbase = b[36] == 1
	return u, nil
}

type SpentUTXO struct {
	Op   OutPoint
	UTXO UTXO
}

type Undo struct {
	Spent   []SpentUTXO
	Created []OutPoint
}

func (u *Undo) serialize() []byte {
	buf := make([]byte, 0, 64)
	buf = appendUvarint(buf, uint64(len(u.Spent)))
	for _, s := range u.Spent {
		k := s.Op.Key()
		buf = append(buf, k[:]...)
		buf = append(buf, encodeUTXO(s.UTXO)...)
	}
	buf = appendUvarint(buf, uint64(len(u.Created)))
	for _, op := range u.Created {
		k := op.Key()
		buf = append(buf, k[:]...)
	}
	return buf
}

func deserializeUndo(data []byte) (*Undo, error) {
	r := &reader{buf: data}
	u := &Undo{}
	spent := r.uvarint()
	if r.err != nil || spent > 1_000_000 {
		return nil, errors.New("bad undo spent count")
	}
	for i := uint64(0); i < spent; i++ {
		key := r.read(36)
		val := r.read(37)
		if r.err != nil {
			return nil, r.err
		}
		op, err := OutPointFromKey(key)
		if err != nil {
			return nil, err
		}
		utxo, err := decodeUTXO(val)
		if err != nil {
			return nil, err
		}
		u.Spent = append(u.Spent, SpentUTXO{Op: op, UTXO: utxo})
	}
	created := r.uvarint()
	if r.err != nil || created > 1_000_000 {
		return nil, errors.New("bad undo created count")
	}
	for i := uint64(0); i < created; i++ {
		key := r.read(36)
		if r.err != nil {
			return nil, r.err
		}
		op, err := OutPointFromKey(key)
		if err != nil {
			return nil, err
		}
		u.Created = append(u.Created, op)
	}
	if r.pos != len(data) {
		return nil, errors.New("trailing bytes in undo")
	}
	return u, nil
}

type UTXOUpdate struct {
	Op   OutPoint
	UTXO *UTXO // nil deletes
}

type Store struct {
	db   *bolt.DB
	path string
}

func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 10 * time.Second})
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{bucketBlocks, bucketIndex, bucketHeight, bucketUTXO, bucketUndo, bucketMeta} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, path: path}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) HasBlock(h Hash) bool {
	found := false
	_ = s.db.View(func(tx *bolt.Tx) error {
		found = tx.Bucket(bucketBlocks).Get(h[:]) != nil
		return nil
	})
	return found
}

func (s *Store) GetBlock(h Hash) (*Block, error) {
	var raw []byte
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(bucketBlocks).Get(h[:])
		if v == nil {
			return fmt.Errorf("block %s not found", h)
		}
		raw = append([]byte(nil), v...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return DeserializeBlock(raw)
}

func (s *Store) GetBlockIndex(h Hash) (height uint64, work *big.Int, ok bool) {
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(bucketIndex).Get(h[:])
		if v == nil {
			return nil
		}
		if len(v) != 48 {
			return errors.New("corrupt index record")
		}
		height = binary.BigEndian.Uint64(v[:8])
		work = new(big.Int).SetBytes(v[8:48])
		ok = true
		return nil
	})
	if err != nil {
		return 0, nil, false
	}
	return height, work, ok
}

func (s *Store) GetHashAtHeight(height uint64) (Hash, bool) {
	var h Hash
	found := false
	_ = s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(bucketHeight).Get(itob(height))
		if v != nil {
			copy(h[:], v)
			found = true
		}
		return nil
	})
	return h, found
}

func (s *Store) GetBlockAtHeight(height uint64) (*Block, error) {
	h, ok := s.GetHashAtHeight(height)
	if !ok {
		return nil, fmt.Errorf("no block at height %d", height)
	}
	return s.GetBlock(h)
}

func (s *Store) Tip() (Hash, uint64, *big.Int, error) {
	var h Hash
	var height uint64
	work := new(big.Int)
	err := s.db.View(func(tx *bolt.Tx) error {
		meta := tx.Bucket(bucketMeta)
		tip := meta.Get(keyTip)
		if tip == nil {
			return nil
		}
		copy(h[:], tip)
		height = binary.BigEndian.Uint64(meta.Get(keyHeight))
		work.SetBytes(meta.Get(keyWork))
		return nil
	})
	return h, height, work, err
}

func (s *Store) GetUTXO(op OutPoint) (UTXO, bool) {
	var u UTXO
	found := false
	_ = s.db.View(func(tx *bolt.Tx) error {
		k := op.Key()
		v := tx.Bucket(bucketUTXO).Get(k[:])
		if v != nil {
			decoded, err := decodeUTXO(v)
			if err == nil {
				u = decoded
				found = true
			}
		}
		return nil
	})
	return u, found
}

var errIterStop = errors.New("iteration stopped")

func (s *Store) ForEachUTXO(fn func(op OutPoint, u UTXO) bool) error {
	return s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketUTXO).ForEach(func(k, v []byte) error {
			op, err := OutPointFromKey(k)
			if err != nil {
				return err
			}
			u, err := decodeUTXO(v)
			if err != nil {
				return err
			}
			if !fn(op, u) {
				return errIterStop
			}
			return nil
		})
	})
}

// PutSideBlock stores a block that is not yet part of the main chain.
func (s *Store) PutSideBlock(b *Block, height uint64, work *big.Int) error {
	hash := b.ID()
	return s.db.Update(func(tx *bolt.Tx) error {
		blocks := tx.Bucket(bucketBlocks)
		if blocks.Get(hash[:]) != nil {
			return nil
		}
		if err := blocks.Put(hash[:], b.Serialize()); err != nil {
			return err
		}
		irec := make([]byte, 48)
		binary.BigEndian.PutUint64(irec[:8], height)
		work.FillBytes(irec[8:48])
		return tx.Bucket(bucketIndex).Put(hash[:], irec)
	})
}

// ApplyConnect atomically stores a block, applies utxo changes and moves the tip.
func (s *Store) ApplyConnect(b *Block, height uint64, work *big.Int, updates []UTXOUpdate, undo *Undo) error {
	hash := b.ID()
	return s.db.Update(func(tx *bolt.Tx) error {
		raw := b.Serialize()
		if err := tx.Bucket(bucketBlocks).Put(hash[:], raw); err != nil {
			return err
		}
		irec := make([]byte, 48)
		binary.BigEndian.PutUint64(irec[:8], height)
		work.FillBytes(irec[8:48])
		if err := tx.Bucket(bucketIndex).Put(hash[:], irec); err != nil {
			return err
		}
		if err := tx.Bucket(bucketHeight).Put(itob(height), hash[:]); err != nil {
			return err
		}
		utxos := tx.Bucket(bucketUTXO)
		for _, upd := range updates {
			k := upd.Op.Key()
			if upd.UTXO == nil {
				if err := utxos.Delete(k[:]); err != nil {
					return err
				}
			} else {
				if err := utxos.Put(k[:], encodeUTXO(*upd.UTXO)); err != nil {
					return err
				}
			}
		}
		if err := tx.Bucket(bucketUndo).Put(hash[:], undo.serialize()); err != nil {
			return err
		}
		meta := tx.Bucket(bucketMeta)
		wbuf := make([]byte, 48)
		work.FillBytes(wbuf)
		if err := meta.Put(keyTip, hash[:]); err != nil {
			return err
		}
		hbuf := itob(height)
		if err := meta.Put(keyHeight, hbuf); err != nil {
			return err
		}
		return meta.Put(keyWork, wbuf)
	})
}

// ApplyDisconnect removes the tip height mapping, reverses utxo changes and
// moves the tip back to the parent block.
func (s *Store) ApplyDisconnect(b *Block, height uint64, prevWork *big.Int, undo *Undo) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		utxos := tx.Bucket(bucketUTXO)
		for _, created := range undo.Created {
			k := created.Key()
			if err := utxos.Delete(k[:]); err != nil {
				return err
			}
		}
		for _, spent := range undo.Spent {
			k := spent.Op.Key()
			if err := utxos.Put(k[:], encodeUTXO(spent.UTXO)); err != nil {
				return err
			}
		}
		if height > 0 {
			if err := tx.Bucket(bucketHeight).Delete(itob(height)); err != nil {
				return err
			}
		}
		meta := tx.Bucket(bucketMeta)
		wbuf := make([]byte, 48)
		prevWork.FillBytes(wbuf)
		prev := b.Header.PrevHash
		if err := meta.Put(keyTip, prev[:]); err != nil {
			return err
		}
		if err := meta.Put(keyHeight, itob(height-1)); err != nil {
			return err
		}
		return meta.Put(keyWork, wbuf)
	})
}

func (s *Store) GetUndo(hash Hash) (*Undo, error) {
	var raw []byte
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(bucketUndo).Get(hash[:])
		if v == nil {
			return errors.New("undo data not found")
		}
		raw = append([]byte(nil), v...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return deserializeUndo(raw)
}

func itob(v uint64) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	return b[:]
}
