// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wire

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
)

const maxTxBytes = 4 << 20 // 4 MiB (generous for aux coinbase)

// Minimum wire sizes used to bound peer-supplied counts against the bytes
// actually remaining, so a tiny message cannot request a huge allocation.
const (
	minTxInWireBytes  = 32 + 4 + 1 + 4
	minTxOutWireBytes = 8 + 1
	// version + vin count + vout count + locktime.
	minTxWireBytes = 4 + 1 + 1 + 4
)

// CheckCountFits rejects a decoded element count that cannot possibly fit in
// the remaining payload when each element needs at least minEach bytes.
func CheckCountFits(r *bytes.Reader, n uint64, minEach int, what string) error {
	if minEach < 1 {
		minEach = 1
	}
	if r == nil || n > uint64(r.Len())/uint64(minEach) {
		return fmt.Errorf("%s count %d exceeds remaining payload", what, n)
	}
	return nil
}

// Tx is a deserialized transaction (witness may be present).
type Tx struct {
	Version  int32
	Vin      []TxIn
	Vout     []TxOut
	LockTime uint32
	// hash/hasHash cache TxHash. ConnectBlock hashes the same tx again while
	// applying the UTXO set; reflection-based reserialization dominated replay.
	hash    [32]byte
	hasHash bool
}

type TxIn struct {
	PrevHash [32]byte
	PrevIdx  uint32
	Script   []byte
	Sequence uint32
	Witness  [][]byte // stack, empty if none
}

type TxOut struct {
	Value    int64
	PkScript []byte
}

// TxHash returns double-SHA256 of legacy serialization (no witness), Core CTransaction::GetHash.
func (t *Tx) TxHash() [32]byte {
	if t == nil {
		return [32]byte{}
	}
	if t.hasHash {
		return t.hash
	}
	s := t.SerializeForHash()
	h := sha256.Sum256(s)
	t.hash = sha256.Sum256(h[:])
	t.hasHash = true
	return t.hash
}

// putCompactSize appends a Bitcoin compact size without encoding/binary reflection.
func putCompactSize(b []byte, n uint64) []byte {
	if n < 253 {
		return append(b, byte(n))
	}
	if n <= 0xffff {
		var u [3]byte
		u[0] = 253
		binary.LittleEndian.PutUint16(u[1:], uint16(n))
		return append(b, u[:]...)
	}
	if n <= 0xffffffff {
		var u [5]byte
		u[0] = 254
		binary.LittleEndian.PutUint32(u[1:], uint32(n))
		return append(b, u[:]...)
	}
	var u [9]byte
	u[0] = 255
	binary.LittleEndian.PutUint64(u[1:], n)
	return append(b, u[:]...)
}

// SerializeForHash serializes version|vin|vout|locktime without witness markers.
func (t *Tx) SerializeForHash() []byte {
	if t == nil {
		return nil
	}
	b := make([]byte, 0, 128)
	var u4 [4]byte
	binary.LittleEndian.PutUint32(u4[:], uint32(t.Version))
	b = append(b, u4[:]...)
	b = putCompactSize(b, uint64(len(t.Vin)))
	for _, in := range t.Vin {
		b = append(b, in.PrevHash[:]...)
		binary.LittleEndian.PutUint32(u4[:], in.PrevIdx)
		b = append(b, u4[:]...)
		b = putCompactSize(b, uint64(len(in.Script)))
		b = append(b, in.Script...)
		binary.LittleEndian.PutUint32(u4[:], in.Sequence)
		b = append(b, u4[:]...)
	}
	// BIP141: zero-input txs use extended serialization (flags byte before outputs).
	if len(t.Vin) == 0 {
		b = append(b, 0)
	}
	b = putCompactSize(b, uint64(len(t.Vout)))
	var u8 [8]byte
	for _, o := range t.Vout {
		binary.LittleEndian.PutUint64(u8[:], uint64(o.Value))
		b = append(b, u8[:]...)
		b = putCompactSize(b, uint64(len(o.PkScript)))
		b = append(b, o.PkScript...)
	}
	binary.LittleEndian.PutUint32(u4[:], t.LockTime)
	b = append(b, u4[:]...)
	return b
}

// ReadTx reads a network-encoded transaction (witness-capable, Core-compatible).
func readU32(r *bytes.Reader) (uint32, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b[:]), nil
}

func readU64(r *bytes.Reader) (uint64, error) {
	var b [8]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b[:]), nil
}

func ReadTx(r *bytes.Reader) (*Tx, error) {
	t := &Tx{}
	ver, err := readU32(r)
	if err != nil {
		return nil, err
	}
	t.Version = int32(ver)
	flags := byte(0)
	nin, err := ReadCompactSize(r)
	if err != nil {
		return nil, err
	}
	if err := CheckCountFits(r, nin, minTxInWireBytes, "tx input"); err != nil {
		return nil, err
	}
	t.Vin = make([]TxIn, nin)
	for i := range t.Vin {
		if err := readTxIn(r, &t.Vin[i]); err != nil {
			return nil, err
		}
	}

	if len(t.Vin) == 0 {
		fl, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		flags = fl
		if flags != 0 {
			nin2, err := ReadCompactSize(r)
			if err != nil {
				return nil, err
			}
			if err := CheckCountFits(r, nin2, minTxInWireBytes, "tx input"); err != nil {
				return nil, err
			}
			t.Vin = make([]TxIn, nin2)
			for i := range t.Vin {
				if err := readTxIn(r, &t.Vin[i]); err != nil {
					return nil, err
				}
			}
		}
		if err := readTxOuts(r, t); err != nil {
			return nil, err
		}
	} else {
		if err := readTxOuts(r, t); err != nil {
			return nil, err
		}
	}

	if flags&1 != 0 {
		flags ^= 1
		for i := range t.Vin {
			ns, err := ReadCompactSize(r)
			if err != nil {
				return nil, err
			}
			if err := CheckCountFits(r, ns, 1, "witness item"); err != nil {
				return nil, err
			}
			t.Vin[i].Witness = make([][]byte, ns)
			for j := range t.Vin[i].Witness {
				sz, err := ReadCompactSize(r)
				if err != nil {
					return nil, err
				}
				if sz > maxTxBytes || sz > uint64(r.Len()) {
					return nil, fmt.Errorf("witness item too large")
				}
				t.Vin[i].Witness[j] = make([]byte, sz)
				if _, err := io.ReadFull(r, t.Vin[i].Witness[j]); err != nil {
					return nil, err
				}
			}
		}
	}
	if flags != 0 {
		return nil, fmt.Errorf("unknown tx optional data 0x%x", flags)
	}
	lock, err := readU32(r)
	if err != nil {
		return nil, err
	}
	t.LockTime = lock
	return t, nil
}

func readTxOuts(r *bytes.Reader, t *Tx) error {
	nout, err := ReadCompactSize(r)
	if err != nil {
		return err
	}
	if err := CheckCountFits(r, nout, minTxOutWireBytes, "tx output"); err != nil {
		return err
	}
	t.Vout = make([]TxOut, nout)
	for i := range t.Vout {
		if err := readTxOut(r, &t.Vout[i]); err != nil {
			return err
		}
	}
	return nil
}

func readTxIn(r *bytes.Reader, o *TxIn) error {
	if _, err := io.ReadFull(r, o.PrevHash[:]); err != nil {
		return err
	}
	idx, err := readU32(r)
	if err != nil {
		return err
	}
	o.PrevIdx = idx
	sl, err := ReadCompactSize(r)
	if err != nil {
		return err
	}
	if sl > maxTxBytes || sl > uint64(r.Len()) {
		return fmt.Errorf("script too long")
	}
	o.Script = make([]byte, sl)
	if _, err := io.ReadFull(r, o.Script); err != nil {
		return err
	}
	seq, err := readU32(r)
	if err != nil {
		return err
	}
	o.Sequence = seq
	return nil
}

func readTxOut(r *bytes.Reader, o *TxOut) error {
	val, err := readU64(r)
	if err != nil {
		return err
	}
	o.Value = int64(val)
	sl, err := ReadCompactSize(r)
	if err != nil {
		return err
	}
	if sl > maxTxBytes || sl > uint64(r.Len()) {
		return fmt.Errorf("pk script too long")
	}
	o.PkScript = make([]byte, sl)
	_, err = io.ReadFull(r, o.PkScript)
	return err
}
