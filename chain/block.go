package chain

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const HeaderSize = 80

type BlockHeader struct {
	Version    uint32
	PrevHash   Hash
	MerkleRoot Hash
	Time       uint32
	Bits       uint32
	Nonce      uint32
}

func (h *BlockHeader) Serialize() []byte {
	buf := make([]byte, 0, HeaderSize)
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], h.Version)
	buf = append(buf, tmp[:]...)
	buf = append(buf, h.PrevHash[:]...)
	buf = append(buf, h.MerkleRoot[:]...)
	binary.LittleEndian.PutUint32(tmp[:], h.Time)
	buf = append(buf, tmp[:]...)
	binary.LittleEndian.PutUint32(tmp[:], h.Bits)
	buf = append(buf, tmp[:]...)
	binary.LittleEndian.PutUint32(tmp[:], h.Nonce)
	buf = append(buf, tmp[:]...)
	return buf
}

func (h *BlockHeader) Hash() Hash { return DoubleSHA256(h.Serialize()) }

type Block struct {
	Header BlockHeader
	Txs    []*Tx
}

func (b *Block) Serialize() []byte {
	buf := make([]byte, 0, 512)
	buf = append(buf, b.Header.Serialize()...)
	buf = appendUvarint(buf, uint64(len(b.Txs)))
	for _, tx := range b.Txs {
		raw := tx.Serialize()
		buf = appendUvarint(buf, uint64(len(raw)))
		buf = append(buf, raw...)
	}
	return buf
}

func (b *Block) ID() Hash { return b.Header.Hash() }

func (b *Block) TxIDs() []Hash {
	ids := make([]Hash, len(b.Txs))
	for i, tx := range b.Txs {
		ids[i] = tx.ID()
	}
	return ids
}

func (b *Block) ComputeMerkleRoot() Hash { return MerkleRoot(b.TxIDs()) }

func DeserializeBlock(data []byte) (*Block, error) {
	if len(data) < HeaderSize {
		return nil, errors.New("block too short")
	}
	h := &BlockHeader{
		Version:  binary.LittleEndian.Uint32(data[0:4]),
		Time:     binary.LittleEndian.Uint32(data[68:72]),
		Bits:     binary.LittleEndian.Uint32(data[72:76]),
		Nonce:    binary.LittleEndian.Uint32(data[76:80]),
	}
	copy(h.PrevHash[:], data[4:36])
	copy(h.MerkleRoot[:], data[36:68])
	r := &reader{buf: data, pos: HeaderSize}
	count := r.uvarint()
	if r.err != nil {
		return nil, r.err
	}
	if count == 0 || count > 1_000_000 {
		return nil, fmt.Errorf("invalid tx count %d", count)
	}
	b := &Block{Header: *h, Txs: make([]*Tx, 0, count)}
	for i := uint64(0); i < count; i++ {
		raw := r.bytes()
		if r.err != nil {
			return nil, r.err
		}
		tx, err := DeserializeTx(raw)
		if err != nil {
			return nil, fmt.Errorf("tx %d: %w", i, err)
		}
		b.Txs = append(b.Txs, tx)
	}
	if r.pos != len(data) {
		return nil, errors.New("trailing bytes in block")
	}
	return b, nil
}

func NewBlockHeader(prev Hash, merkle Hash, timestamp uint32, bits uint32) BlockHeader {
	return BlockHeader{
		Version:    1,
		PrevHash:   prev,
		MerkleRoot: merkle,
		Time:       timestamp,
		Bits:       bits,
	}
}
