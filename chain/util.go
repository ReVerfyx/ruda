package chain

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
)

type Hash [32]byte

var ZeroHash Hash

func DoubleSHA256(b []byte) Hash {
	first := sha256.Sum256(b)
	return sha256.Sum256(first[:])
}

func (h Hash) String() string { return hex.EncodeToString(h[:]) }

func (h Hash) IsZero() bool { return h == ZeroHash }

func HashFromString(s string) (Hash, error) {
	var h Hash
	b, err := hex.DecodeString(s)
	if err != nil {
		return h, err
	}
	if len(b) != 32 {
		return h, fmt.Errorf("hash must be 32 bytes, got %d", len(b))
	}
	copy(h[:], b)
	return h, nil
}

// MerkleRoot computes the Bitcoin-style merkle root (last node duplicated).
func MerkleRoot(txids []Hash) Hash {
	if len(txids) == 0 {
		return ZeroHash
	}
	level := make([]Hash, len(txids))
	copy(level, txids)
	for len(level) > 1 {
		if len(level)%2 == 1 {
			level = append(level, level[len(level)-1])
		}
		next := make([]Hash, len(level)/2)
		for i := 0; i < len(level); i += 2 {
			buf := make([]byte, 0, 64)
			buf = append(buf, level[i][:]...)
			buf = append(buf, level[i+1][:]...)
			next[i/2] = DoubleSHA256(buf)
		}
		level = next
	}
	return level[0]
}

// Compact bits <-> target, Bitcoin compatible.
func CompactToTarget(bits uint32) (*big.Int, error) {
	mant := int64(bits & 0x007fffff)
	exp := uint(bits >> 24)
	negative := bits&0x00800000 != 0
	if mant == 0 || negative {
		return nil, errors.New("invalid compact bits")
	}
	var target *big.Int
	if exp <= 3 {
		target = big.NewInt(mant >> (8 * (3 - exp)))
	} else {
		target = big.NewInt(mant)
		target.Lsh(target, 8*(exp-3))
	}
	if target.Sign() <= 0 || target.BitLen() > 256 {
		return nil, errors.New("target out of range")
	}
	return target, nil
}

func TargetToCompact(target *big.Int) uint32 {
	if target == nil || target.Sign() <= 0 {
		return 0
	}
	bytesLen := (target.BitLen() + 7) / 8
	var compact uint32
	if bytesLen <= 3 {
		compact = uint32(target.Int64() << (8 * (3 - bytesLen)))
	} else {
		tmp := new(big.Int).Rsh(target, uint(8*(bytesLen-3)))
		compact = uint32(tmp.Int64())
	}
	if compact&0x00800000 != 0 {
		compact >>= 8
		bytesLen++
	}
	return uint32(bytesLen)<<24 | compact
}

// HashToBig interprets a digest as a little-endian 256-bit number, the same
// convention SHA-256d miners use for the block target. Bitcoin displays the
// same number byte-reversed.
func HashToBig(hash Hash) *big.Int {
	var rev Hash
	for i := 0; i < len(hash); i++ {
		rev[i] = hash[len(hash)-1-i]
	}
	return new(big.Int).SetBytes(rev[:])
}

func CheckProofOfWork(hash Hash, bits uint32) bool {
	target, err := CompactToTarget(bits)
	if err != nil {
		return false
	}
	return HashToBig(hash).Cmp(target) <= 0
}

// WorkForBits returns the expected number of hashes for the given target,
// i.e. floor(2^256 / (target + 1)).
func WorkForBits(bits uint32) *big.Int {
	target, err := CompactToTarget(bits)
	if err != nil {
		return big.NewInt(0)
	}
	denom := new(big.Int).Add(target, big.NewInt(1))
	num := new(big.Int).Lsh(big.NewInt(1), 256)
	return new(big.Int).Div(num, denom)
}

const base58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

func Base58Encode(b []byte) string {
	n := new(big.Int).SetBytes(b)
	mod := new(big.Int)
	var out []byte
	for n.Sign() > 0 {
		n.DivMod(n, big.NewInt(58), mod)
		out = append(out, base58Alphabet[mod.Int64()])
	}
	for _, c := range b {
		if c != 0 {
			break
		}
		out = append(out, '1')
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}

func Base58Decode(s string) ([]byte, error) {
	n := big.NewInt(0)
	for _, c := range s {
		idx := bytes.IndexByte([]byte(base58Alphabet), byte(c))
		if idx < 0 {
			return nil, fmt.Errorf("invalid base58 character %q", c)
		}
		n.Mul(n, big.NewInt(58))
		n.Add(n, big.NewInt(int64(idx)))
	}
	decoded := n.Bytes()
	leading := 0
	for leading < len(s) && s[leading] == '1' {
		leading++
	}
	out := make([]byte, leading+len(decoded))
	copy(out[leading:], decoded)
	return out, nil
}

type Address [20]byte

const addressVersion = 0x52

func (a Address) String() string {
	payload := make([]byte, 0, 25)
	payload = append(payload, addressVersion)
	payload = append(payload, a[:]...)
	check := DoubleSHA256(payload)
	payload = append(payload, check[:4]...)
	return "R" + Base58Encode(payload)
}

func ParseAddress(s string) (Address, error) {
	var a Address
	if len(s) < 2 || s[0] != 'R' {
		return a, errors.New("address must start with R")
	}
	raw, err := Base58Decode(s[1:])
	if err != nil {
		return a, err
	}
	if len(raw) != 25 {
		return a, fmt.Errorf("invalid address length %d", len(raw))
	}
	body, checksum := raw[:21], raw[21:]
	got := DoubleSHA256(body)
	if !bytes.Equal(got[:4], checksum) {
		return a, errors.New("address checksum mismatch")
	}
	if body[0] != addressVersion {
		return a, errors.New("unknown address version")
	}
	copy(a[:], body[1:])
	return a, nil
}

func AddressFromPubKey(pub []byte) Address {
	sum := sha256.Sum256(pub)
	var a Address
	copy(a[:], sum[:20])
	return a
}

// Binary helpers.

func appendUvarint(dst []byte, v uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	return append(dst, buf[:n]...)
}

func appendBytes(dst []byte, b []byte) []byte {
	dst = appendUvarint(dst, uint64(len(b)))
	return append(dst, b...)
}

type reader struct {
	buf []byte
	pos int
	err error
}

func (r *reader) remaining() int { return len(r.buf) - r.pos }

func (r *reader) fail(err error) {
	if r.err == nil {
		r.err = err
	}
}

func (r *reader) read(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n < 0 || r.pos+n > len(r.buf) {
		r.fail(errors.New("unexpected end of data"))
		return nil
	}
	out := r.buf[r.pos : r.pos+n]
	r.pos += n
	return out
}

func (r *reader) u8() byte {
	b := r.read(1)
	if b == nil {
		return 0
	}
	return b[0]
}

func (r *reader) u32() uint32 {
	b := r.read(4)
	if b == nil {
		return 0
	}
	return binary.LittleEndian.Uint32(b)
}

func (r *reader) u64() uint64 {
	b := r.read(8)
	if b == nil {
		return 0
	}
	return binary.LittleEndian.Uint64(b)
}

func (r *reader) uvarint() uint64 {
	if r.err != nil {
		return 0
	}
	v, n := binary.Uvarint(r.buf[r.pos:])
	if n <= 0 {
		r.fail(errors.New("invalid uvarint"))
		return 0
	}
	r.pos += n
	return v
}

func (r *reader) bytes() []byte {
	n := r.uvarint()
	if r.err != nil {
		return nil
	}
	if n > uint64(r.remaining()) {
		r.fail(errors.New("length prefix exceeds data"))
		return nil
	}
	return r.read(int(n))
}

func (r *reader) hash() Hash {
	var h Hash
	b := r.read(32)
	if b != nil {
		copy(h[:], b)
	}
	return h
}
