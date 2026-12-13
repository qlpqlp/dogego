package falcon

import (
	"encoding/binary"
	"io"
	"runtime"
)

// prng is a bit-exact port of the ChaCha20-based PRNG from the
// reference C implementation (rng.c). The signing sampler draws all of
// its randomness from this generator, so the buffer refill pattern (8
// ChaCha20 blocks with AVX2-style word interleaving) and the extraction
// rules of prng_get_u64/prng_get_u8 (including dropping the last few
// buffer bytes when fewer than 9 remain) must be reproduced exactly.
type prng struct {
	buf   [512]byte
	ptr   int
	state [56]byte // 48 bytes key/IV material, 8 bytes block counter
}

// prngInit seeds the PRNG with 56 bytes from src (a SHAKE256 context in
// output mode, in the C code) and fills the first buffer.
func (p *prng) init(src io.Reader) error {
	if _, err := io.ReadFull(src, p.state[:]); err != nil {
		return err
	}
	p.refill()
	return nil
}

// wipe zeroes the PRNG's key material and output buffer.
func (p *prng) wipe() {
	clear(p.buf[:])
	clear(p.state[:])
	p.ptr = 0
	runtime.KeepAlive(p)
}

var chachaCW = [4]uint32{0x61707865, 0x3320646e, 0x79622d32, 0x6b206574}

func (p *prng) refill() {
	cc := binary.LittleEndian.Uint64(p.state[48:])
	for u := 0; u < 8; u++ {
		var st [16]uint32
		copy(st[:4], chachaCW[:])
		for v := 0; v < 12; v++ {
			st[4+v] = binary.LittleEndian.Uint32(p.state[v<<2:])
		}
		st[14] ^= uint32(cc)
		st[15] ^= uint32(cc >> 32)
		for i := 0; i < 10; i++ {
			qround(&st, 0, 4, 8, 12)
			qround(&st, 1, 5, 9, 13)
			qround(&st, 2, 6, 10, 14)
			qround(&st, 3, 7, 11, 15)
			qround(&st, 0, 5, 10, 15)
			qround(&st, 1, 6, 11, 12)
			qround(&st, 2, 7, 8, 13)
			qround(&st, 3, 4, 9, 14)
		}
		for v := 0; v < 4; v++ {
			st[v] += chachaCW[v]
		}
		for v := 4; v < 14; v++ {
			st[v] += binary.LittleEndian.Uint32(p.state[(v-4)<<2:])
		}
		st[14] += binary.LittleEndian.Uint32(p.state[40:]) ^ uint32(cc)
		st[15] += binary.LittleEndian.Uint32(p.state[44:]) ^ uint32(cc>>32)
		cc++

		// Words are interleaved across the 8 blocks, mimicking the
		// AVX2 implementation of the C reference.
		for v := 0; v < 16; v++ {
			binary.LittleEndian.PutUint32(p.buf[(u+(v<<3))<<2:], st[v])
		}
	}
	binary.LittleEndian.PutUint64(p.state[48:], cc)
	p.ptr = 0
}

func qround(st *[16]uint32, a, b, c, d int) {
	st[a] += st[b]
	st[d] ^= st[a]
	st[d] = st[d]<<16 | st[d]>>16
	st[c] += st[d]
	st[b] ^= st[c]
	st[b] = st[b]<<12 | st[b]>>20
	st[a] += st[b]
	st[d] ^= st[a]
	st[d] = st[d]<<8 | st[d]>>24
	st[c] += st[d]
	st[b] ^= st[c]
	st[b] = st[b]<<7 | st[b]>>25
}

// getU64 mirrors prng_get_u64: if fewer than 9 bytes remain in the
// buffer, the remainder is discarded and the buffer refilled.
func (p *prng) getU64() uint64 {
	u := p.ptr
	if u >= len(p.buf)-9 {
		p.refill()
		u = 0
	}
	p.ptr = u + 8
	return binary.LittleEndian.Uint64(p.buf[u:])
}

// getU8 mirrors prng_get_u8.
func (p *prng) getU8() byte {
	v := p.buf[p.ptr]
	p.ptr++
	if p.ptr == len(p.buf) {
		p.refill()
	}
	return v
}
