package chain

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	TxVersion      = uint32(1)
	CoinbaseIndex  = uint32(0xffffffff)
	sigHashTag     = "RudaSigHash"
)

type TxIn struct {
	PrevTx    Hash
	PrevIndex uint32
	Sig       []byte
	PubKey    []byte
}

type TxOut struct {
	Value uint64
	Addr  Address
}

type Tx struct {
	Version  uint32
	Ins      []TxIn
	Outs     []TxOut
	LockTime uint32
}

// CoinbaseData is the unlock data of a coinbase input.
type CoinbaseData struct {
	Height    uint64
	Extra     []byte
	Message   string
}

func (tx *Tx) IsCoinbase() bool {
	return len(tx.Ins) == 1 && tx.Ins[0].PrevTx.IsZero() && tx.Ins[0].PrevIndex == CoinbaseIndex
}

func (tx *Tx) SerializeWithSigs(withSigs bool) []byte {
	buf := make([]byte, 0, 256)
	var tmp [8]byte
	binary.LittleEndian.PutUint32(tmp[:4], tx.Version)
	buf = append(buf, tmp[:4]...)
	buf = appendUvarint(buf, uint64(len(tx.Ins)))
	for _, in := range tx.Ins {
		buf = append(buf, in.PrevTx[:]...)
		binary.LittleEndian.PutUint32(tmp[:4], in.PrevIndex)
		buf = append(buf, tmp[:4]...)
		if withSigs {
			buf = appendBytes(buf, in.Sig)
			buf = appendBytes(buf, in.PubKey)
		} else {
			buf = appendUvarint(buf, 0)
			buf = appendUvarint(buf, 0)
		}
	}
	buf = appendUvarint(buf, uint64(len(tx.Outs)))
	for _, out := range tx.Outs {
		binary.LittleEndian.PutUint64(tmp[:8], out.Value)
		buf = append(buf, tmp[:8]...)
		buf = append(buf, out.Addr[:]...)
	}
	binary.LittleEndian.PutUint32(tmp[:4], tx.LockTime)
	buf = append(buf, tmp[:4]...)
	return buf
}

func (tx *Tx) Serialize() []byte { return tx.SerializeWithSigs(true) }

func (tx *Tx) ID() Hash { return DoubleSHA256(tx.Serialize()) }

func (tx *Tx) SigHash(inputIndex int, prevValue uint64) Hash {
	buf := make([]byte, 0, 128)
	buf = append(buf, []byte(sigHashTag)...)
	buf = append(buf, tx.SerializeWithSigs(false)...)
	var tmp [8]byte
	binary.LittleEndian.PutUint32(tmp[:4], uint32(inputIndex))
	buf = append(buf, tmp[:4]...)
	binary.LittleEndian.PutUint64(tmp[:8], prevValue)
	buf = append(buf, tmp[:8]...)
	return DoubleSHA256(buf)
}

func (tx *Tx) SignInput(priv ed25519.PrivateKey, idx int, prevValue uint64) error {
	if idx < 0 || idx >= len(tx.Ins) {
		return errors.New("input index out of range")
	}
	pub := priv.Public().(ed25519.PublicKey)
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("bad public key")
	}
	h := tx.SigHash(idx, prevValue)
	tx.Ins[idx].Sig = ed25519.Sign(priv, h[:])
	tx.Ins[idx].PubKey = append([]byte(nil), pub...)
	return nil
}

func DeserializeTx(data []byte) (*Tx, error) {
	r := &reader{buf: data}
	tx := &Tx{}
	tx.Version = r.u32()
	inCount := r.uvarint()
	if r.err != nil {
		return nil, r.err
	}
	if inCount == 0 || inCount > 10_000 {
		return nil, fmt.Errorf("invalid input count %d", inCount)
	}
	tx.Ins = make([]TxIn, 0, inCount)
	for i := uint64(0); i < inCount; i++ {
		in := TxIn{PrevTx: r.hash(), PrevIndex: r.u32()}
		in.Sig = append([]byte(nil), r.bytes()...)
		in.PubKey = append([]byte(nil), r.bytes()...)
		tx.Ins = append(tx.Ins, in)
	}
	outCount := r.uvarint()
	if r.err != nil {
		return nil, r.err
	}
	if outCount == 0 || outCount > 10_000 {
		return nil, fmt.Errorf("invalid output count %d", outCount)
	}
	tx.Outs = make([]TxOut, 0, outCount)
	for i := uint64(0); i < outCount; i++ {
		out := TxOut{Value: r.u64()}
		a := r.read(20)
		if a != nil {
			copy(out.Addr[:], a)
		}
		tx.Outs = append(tx.Outs, out)
	}
	tx.LockTime = r.u32()
	if r.err != nil {
		return nil, r.err
	}
	if r.pos != len(data) {
		return nil, errors.New("trailing bytes in transaction")
	}
	return tx, nil
}

func ParseCoinbaseData(sig []byte) (CoinbaseData, error) {
	var cb CoinbaseData
	if len(sig) < 8 {
		return cb, errors.New("coinbase data too short")
	}
	cb.Height = binary.LittleEndian.Uint64(sig[:8])
	rest := sig[8:]
	if len(rest) >= 2 {
		mlen := int(binary.LittleEndian.Uint16(rest[:2]))
		if mlen > 0 && 2+mlen <= len(rest) {
			cb.Message = string(rest[2 : 2+mlen])
			rest = rest[2+mlen:]
		}
	}
	cb.Extra = append([]byte(nil), rest...)
	return cb, nil
}

func BuildCoinbaseData(height uint64, extra []byte, message string) []byte {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint64(buf, height)
	if len(message) > 0 {
		m := []byte(message)
		if len(m) > 64 {
			m = m[:64]
		}
		var l [2]byte
		binary.LittleEndian.PutUint16(l[:], uint16(len(m)))
		buf = append(buf, l[:]...)
		buf = append(buf, m...)
	}
	buf = append(buf, extra...)
	return buf
}

func (tx *Tx) TotalOut() (uint64, error) {
	var sum uint64
	for _, out := range tx.Outs {
		if out.Value == 0 {
			return 0, errors.New("zero-value output")
		}
		if sum > MaxMoney-out.Value {
			return 0, errors.New("output sum overflow")
		}
		sum += out.Value
	}
	return sum, nil
}

func VerifyInputSignature(tx *Tx, idx int, prevValue uint64, utxoAddr Address) error {
	if idx < 0 || idx >= len(tx.Ins) {
		return errors.New("input index out of range")
	}
	in := tx.Ins[idx]
	if len(in.PubKey) != ed25519.PublicKeySize {
		return errors.New("invalid public key length")
	}
	if len(in.Sig) != ed25519.SignatureSize {
		return errors.New("invalid signature length")
	}
	if AddressFromPubKey(in.PubKey) != utxoAddr {
		return errors.New("public key does not match previous output address")
	}
	h := tx.SigHash(idx, prevValue)
	if !ed25519.Verify(ed25519.PublicKey(in.PubKey), h[:], in.Sig) {
		return errors.New("invalid input signature")
	}
	return nil
}

func PubKeyHash(pub []byte) [20]byte { return AddressFromPubKey(pub) }

func sha256Bytes(b []byte) []byte {
	s := sha256.Sum256(b)
	return s[:]
}
