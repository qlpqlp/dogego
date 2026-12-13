// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wire

import (
	"encoding/binary"
	"fmt"
	"io"
)

// BlockWalletProbe is the Core rescan test applied at deserializer positions.
// SpendsOutpoint sees each non-coinbase prevout. TracksScript sees each output
// scriptPubKey. Slices alias the block buffer and must not be retained.
// Either method returns true to stop the walk.
type BlockWalletProbe interface {
	SpendsOutpoint(prevHash []byte, vout uint32) bool
	TracksScript(pkScript []byte) bool
}

// BlockTouchesWallet reports whether a stored block pays a tracked script or
// spends a wallet outpoint. It walks the same layout as ForEachBlockTx (header,
// optional AuxPoW, then Dogecoin transactions) without allocating a Tx per
// transaction. A hit still needs a full decode to record amounts. A walk error
// means the caller should fall back to that full decode.
func BlockTouchesWallet(raw []byte, p BlockWalletProbe) (bool, error) {
	if len(raw) < 81 {
		return false, fmt.Errorf("block too short %d", len(raw))
	}
	c := cur{b: raw, i: 80}
	ver := int32(binary.LittleEndian.Uint32(raw[0:4]))
	if isAuxPowVersion(ver) {
		if err := c.skipAuxPow(); err != nil {
			return false, err
		}
	}
	nTx, err := c.compact()
	if err != nil {
		return false, err
	}
	if nTx == 0 {
		return false, fmt.Errorf("zero transactions")
	}
	if nTx > 200000 {
		return false, fmt.Errorf("excessive tx count %d", nTx)
	}
	for i := uint64(0); i < nTx; i++ {
		hit, err := c.walkTx(p)
		if err != nil || hit {
			return hit, err
		}
	}
	if c.i != len(c.b) {
		return false, fmt.Errorf("trailing %d bytes after txs", len(c.b)-c.i)
	}
	return false, nil
}

// cur walks a block buffer without allocating script copies.
type cur struct {
	b []byte
	i int
}

func (c *cur) u32() (uint32, error) {
	if c.i+4 > len(c.b) {
		return 0, io.ErrUnexpectedEOF
	}
	v := binary.LittleEndian.Uint32(c.b[c.i:])
	c.i += 4
	return v, nil
}

func (c *cur) skip(n uint64) error {
	if n > uint64(len(c.b)-c.i) {
		return io.ErrUnexpectedEOF
	}
	c.i += int(n)
	return nil
}

func (c *cur) take(n uint64) ([]byte, error) {
	if n > maxTxBytes {
		return nil, fmt.Errorf("script too long")
	}
	start := c.i
	if err := c.skip(n); err != nil {
		return nil, err
	}
	return c.b[start:c.i], nil
}

func (c *cur) compact() (uint64, error) {
	if c.i >= len(c.b) {
		return 0, io.ErrUnexpectedEOF
	}
	b := c.b[c.i]
	c.i++
	switch b {
	case 0xff:
		if c.i+8 > len(c.b) {
			return 0, io.ErrUnexpectedEOF
		}
		v := binary.LittleEndian.Uint64(c.b[c.i:])
		c.i += 8
		return v, nil
	case 0xfe:
		if c.i+4 > len(c.b) {
			return 0, io.ErrUnexpectedEOF
		}
		v := uint64(binary.LittleEndian.Uint32(c.b[c.i:]))
		c.i += 4
		return v, nil
	case 0xfd:
		if c.i+2 > len(c.b) {
			return 0, io.ErrUnexpectedEOF
		}
		v := uint64(binary.LittleEndian.Uint16(c.b[c.i:]))
		c.i += 2
		return v, nil
	default:
		return uint64(b), nil
	}
}

func (c *cur) skipAuxPow() error {
	// Parent-chain coinbase. Its scripts are not Dogecoin wallet outputs.
	if _, err := c.walkTx(nil); err != nil {
		return fmt.Errorf("auxpow: %w", err)
	}
	if err := c.skip(32); err != nil {
		return err
	}
	nMB, err := c.compact()
	if err != nil {
		return err
	}
	if nMB > 64 {
		return fmt.Errorf("merkle branch too long %d", nMB)
	}
	if err := c.skip(nMB * 32); err != nil {
		return err
	}
	if _, err := c.u32(); err != nil {
		return err
	}
	nCB, err := c.compact()
	if err != nil {
		return err
	}
	if nCB > 64 {
		return fmt.Errorf("chain merkle branch too long %d", nCB)
	}
	if err := c.skip(nCB * 32); err != nil {
		return err
	}
	if _, err := c.u32(); err != nil {
		return err
	}
	return c.skip(80)
}

func (c *cur) walkTx(p BlockWalletProbe) (bool, error) {
	if _, err := c.u32(); err != nil {
		return false, err
	}
	nin, err := c.compact()
	if err != nil {
		return false, err
	}
	if nin > 1000000 {
		return false, fmt.Errorf("excessive input count %d", nin)
	}
	var flags byte
	if nin == 0 {
		if c.i >= len(c.b) {
			return false, io.ErrUnexpectedEOF
		}
		flags = c.b[c.i]
		c.i++
		if flags != 0 {
			nin, err = c.compact()
			if err != nil {
				return false, err
			}
			if nin > 1000000 {
				return false, fmt.Errorf("excessive input count %d", nin)
			}
			hit, err := c.walkInputs(nin, p)
			if err != nil || hit {
				return hit, err
			}
		}
	} else {
		hit, err := c.walkInputs(nin, p)
		if err != nil || hit {
			return hit, err
		}
	}
	hit, err := c.walkOutputs(p)
	if err != nil || hit {
		return hit, err
	}
	if flags&1 != 0 {
		flags ^= 1
		for i := uint64(0); i < nin; i++ {
			ns, err := c.compact()
			if err != nil {
				return false, err
			}
			for j := uint64(0); j < ns; j++ {
				sz, err := c.compact()
				if err != nil {
					return false, err
				}
				if sz > maxTxBytes {
					return false, fmt.Errorf("witness item too large")
				}
				if err := c.skip(sz); err != nil {
					return false, err
				}
			}
		}
	}
	if flags != 0 {
		return false, fmt.Errorf("unknown tx optional data 0x%x", flags)
	}
	_, err = c.u32()
	return false, err
}

func (c *cur) walkInputs(n uint64, p BlockWalletProbe) (bool, error) {
	for i := uint64(0); i < n; i++ {
		if c.i+36 > len(c.b) {
			return false, io.ErrUnexpectedEOF
		}
		prev := c.b[c.i : c.i+32]
		c.i += 32
		vout := binary.LittleEndian.Uint32(c.b[c.i:])
		c.i += 4
		if p != nil && !nullPrev(prev, vout) && p.SpendsOutpoint(prev, vout) {
			return true, nil
		}
		sl, err := c.compact()
		if err != nil {
			return false, err
		}
		if sl > maxTxBytes {
			return false, fmt.Errorf("script too long")
		}
		if err := c.skip(sl); err != nil {
			return false, err
		}
		if _, err := c.u32(); err != nil {
			return false, err
		}
	}
	return false, nil
}

func (c *cur) walkOutputs(p BlockWalletProbe) (bool, error) {
	nout, err := c.compact()
	if err != nil {
		return false, err
	}
	if nout > 1000000 {
		return false, fmt.Errorf("excessive output count %d", nout)
	}
	for i := uint64(0); i < nout; i++ {
		if err := c.skip(8); err != nil {
			return false, err
		}
		sl, err := c.compact()
		if err != nil {
			return false, err
		}
		pk, err := c.take(sl)
		if err != nil {
			return false, err
		}
		if p != nil && len(pk) > 0 && p.TracksScript(pk) {
			return true, nil
		}
	}
	return false, nil
}

func nullPrev(prev []byte, vout uint32) bool {
	if vout != 0xffffffff || len(prev) != 32 {
		return false
	}
	for _, b := range prev {
		if b != 0 {
			return false
		}
	}
	return true
}
