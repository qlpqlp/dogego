package falcon

// Encoding and decoding primitives, transliterated from the reference
// codec.c.

// maxFgBits[logn] is the width used to encode the coefficients of f
// and g in a private key; F and G always use 8 bits.
var maxFgBits = [11]uint{
	0, // unused
	8, 8, 8, 8, 8, 7, 7, 6, 6, 5,
}

// maxSigBits[logn] is the coefficient width of the CT signature format.
var maxSigBits = [11]uint{
	0, // unused
	10, 11, 11, 12, 12, 12, 12, 12, 12, 12,
}

// trimI8Encode encodes n signed values with the given bit width;
// returns the number of bytes written, or 0 on error (value out of
// range or output too short).
func trimI8Encode(out []byte, x []int8, logn uint, bits uint) int {
	n := 1 << logn
	maxv := int8((1 << (bits - 1)) - 1)
	minv := -maxv
	for u := 0; u < n; u++ {
		if x[u] < minv || x[u] > maxv {
			return 0
		}
	}
	outLen := ((n * int(bits)) + 7) >> 3
	if outLen > len(out) {
		return 0
	}
	acc := uint32(0)
	accLen := uint(0)
	mask := (uint32(1) << bits) - 1
	v := 0
	for u := 0; u < n; u++ {
		acc = (acc << bits) | (uint32(uint8(x[u])) & mask)
		accLen += bits
		for accLen >= 8 {
			accLen -= 8
			out[v] = byte(acc >> accLen)
			v++
		}
	}
	if accLen > 0 {
		out[v] = byte(acc << (8 - accLen))
	}
	return outLen
}

// trimI8Decode decodes n signed values of the given bit width; returns
// the number of bytes read, or 0 on error (input too short, forbidden
// -2^(bits-1) value, or non-zero padding bits).
func trimI8Decode(x []int8, logn uint, bits uint, in []byte) int {
	n := 1 << logn
	inLen := ((n * int(bits)) + 7) >> 3
	if inLen > len(in) {
		return 0
	}
	u := 0
	acc := uint32(0)
	accLen := uint(0)
	mask1 := (uint32(1) << bits) - 1
	mask2 := uint32(1) << (bits - 1)
	v := 0
	for u < n {
		acc = (acc << 8) | uint32(in[v])
		v++
		accLen += 8
		for accLen >= bits && u < n {
			accLen -= bits
			w := (acc >> accLen) & mask1
			w |= -(w & mask2)
			if w == -mask2 {
				return 0
			}
			x[u] = int8(int32(w))
			u++
		}
	}
	if (acc & ((uint32(1) << accLen) - 1)) != 0 {
		return 0
	}
	return inLen
}

// compEncode encodes n signature coefficients in the variable-length
// compressed (Golomb-Rice) format; returns the number of bytes
// written, or 0 if a value is out of [-2047, 2047] or the output does
// not fit.
func compEncode(out []byte, x []int16, logn uint) int {
	n := 1 << logn
	for u := 0; u < n; u++ {
		if x[u] < -2047 || x[u] > +2047 {
			return 0
		}
	}

	acc := uint32(0)
	accLen := uint(0)
	v := 0
	for u := 0; u < n; u++ {
		// Sign bit, then the low 7 bits of the absolute value.
		acc <<= 1
		t := int32(x[u])
		if t < 0 {
			t = -t
			acc |= 1
		}
		w := uint32(t)
		acc <<= 7
		acc |= w & 127
		w >>= 7
		accLen += 8

		// Unary encoding of the high bits: w zeros then a one.
		acc <<= w + 1
		acc |= 1
		accLen += uint(w) + 1

		for accLen >= 8 {
			accLen -= 8
			if v >= len(out) {
				return 0
			}
			out[v] = byte(acc >> accLen)
			v++
		}
	}
	if accLen > 0 {
		if v >= len(out) {
			return 0
		}
		out[v] = byte(acc << (8 - accLen))
		v++
	}
	return v
}

// compDecode decodes n compressed-format coefficients; returns the
// number of bytes read, or 0 on error ("-0", out-of-range value, or
// non-zero padding bits).
func compDecode(x []int16, logn uint, in []byte) int {
	n := 1 << logn
	acc := uint32(0)
	accLen := uint(0)
	v := 0
	for u := 0; u < n; u++ {
		if v >= len(in) {
			return 0
		}
		acc = (acc << 8) | uint32(in[v])
		v++
		b := acc >> accLen
		s := b & 128
		m := b & 127

		for {
			if accLen == 0 {
				if v >= len(in) {
					return 0
				}
				acc = (acc << 8) | uint32(in[v])
				v++
				accLen = 8
			}
			accLen--
			if ((acc >> accLen) & 1) != 0 {
				break
			}
			m += 128
			if m > 2047 {
				return 0
			}
		}

		if s != 0 && m == 0 {
			return 0
		}
		if s != 0 {
			x[u] = int16(-int32(m))
		} else {
			x[u] = int16(m)
		}
	}
	if (acc & ((uint32(1) << accLen) - 1)) != 0 {
		return 0
	}
	return v
}

// trimI16Encode encodes n signed values with the given bit width (the
// CT signature format); returns bytes written, or 0 on error.
func trimI16Encode(out []byte, x []int16, logn uint, bits uint) int {
	n := 1 << logn
	maxv := int16((1 << (bits - 1)) - 1)
	minv := -maxv
	for u := 0; u < n; u++ {
		if x[u] < minv || x[u] > maxv {
			return 0
		}
	}
	outLen := ((n * int(bits)) + 7) >> 3
	if outLen > len(out) {
		return 0
	}
	acc := uint32(0)
	accLen := uint(0)
	mask := (uint32(1) << bits) - 1
	v := 0
	for u := 0; u < n; u++ {
		acc = (acc << bits) | (uint32(uint16(x[u])) & mask)
		accLen += bits
		for accLen >= 8 {
			accLen -= 8
			out[v] = byte(acc >> accLen)
			v++
		}
	}
	if accLen > 0 {
		out[v] = byte(acc << (8 - accLen))
	}
	return outLen
}

// trimI16Decode decodes n signed values with the given bit width;
// returns bytes read, or 0 on error.
func trimI16Decode(x []int16, logn uint, bits uint, in []byte) int {
	n := 1 << logn
	inLen := ((n * int(bits)) + 7) >> 3
	if inLen > len(in) {
		return 0
	}
	u := 0
	acc := uint32(0)
	accLen := uint(0)
	mask1 := (uint32(1) << bits) - 1
	mask2 := uint32(1) << (bits - 1)
	v := 0
	for u < n {
		acc = (acc << 8) | uint32(in[v])
		v++
		accLen += 8
		for accLen >= bits && u < n {
			accLen -= bits
			w := (acc >> accLen) & mask1
			w |= -(w & mask2)
			if w == -mask2 {
				return 0
			}
			w |= -(w & mask2)
			x[u] = int16(int32(w))
			u++
		}
	}
	if (acc & ((uint32(1) << accLen) - 1)) != 0 {
		return 0
	}
	return inLen
}

// modqEncode encodes n 14-bit values modulo q (the public key format);
// returns bytes written, or 0 on error.
func modqEncode(out []byte, x []uint16, logn uint) int {
	n := 1 << logn
	for u := 0; u < n; u++ {
		if x[u] >= q {
			return 0
		}
	}
	outLen := ((n * 14) + 7) >> 3
	if outLen > len(out) {
		return 0
	}
	acc := uint32(0)
	accLen := 0
	v := 0
	for u := 0; u < n; u++ {
		acc = (acc << 14) | uint32(x[u])
		accLen += 14
		for accLen >= 8 {
			accLen -= 8
			out[v] = byte(acc >> uint(accLen))
			v++
		}
	}
	if accLen > 0 {
		out[v] = byte(acc << uint(8-accLen))
	}
	return outLen
}

// modqDecode decodes n 14-bit values modulo q (the public key format);
// returns bytes read, or 0 on error.
func modqDecode(x []uint16, logn uint, in []byte) int {
	n := 1 << logn
	inLen := ((n * 14) + 7) >> 3
	if inLen > len(in) {
		return 0
	}
	acc := uint32(0)
	accLen := 0
	u := 0
	v := 0
	for u < n {
		acc = (acc << 8) | uint32(in[v])
		v++
		accLen += 8
		if accLen >= 14 {
			accLen -= 14
			w := (acc >> uint(accLen)) & 0x3FFF
			if w >= q {
				return 0
			}
			x[u] = uint16(w)
			u++
		}
	}
	if (acc & ((uint32(1) << uint(accLen)) - 1)) != 0 {
		return 0
	}
	return inLen
}
