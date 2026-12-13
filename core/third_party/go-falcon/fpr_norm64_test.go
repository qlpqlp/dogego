package falcon

import (
	"math/rand"
	"testing"
)

// TestFprNorm64Equivalence checks that the build-tagged fprNorm64 (the
// CLZ form on amd64/arm64) agrees with the C reference's masked ladder
// on edge cases and random values.
func TestFprNorm64Equivalence(t *testing.T) {
	check := func(m uint64, e int) {
		gm, ge := fprNorm64(m, e)
		lm, le := fprNorm64Ladder(m, e)
		if gm != lm || ge != le {
			t.Fatalf("fprNorm64(%#x, %d) = (%#x, %d), ladder gives (%#x, %d)",
				m, e, gm, ge, lm, le)
		}
	}

	for _, e := range []int{-2000, -1, 0, 1, 1076, 2000} {
		check(0, e)
		for b := 0; b < 64; b++ {
			check(1<<b, e)          // single bit at every position
			check(1<<b|1, e)        // lowest bit set alongside it
			check(^uint64(0)>>b, e) // all-ones runs of every length
		}
	}

	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 1_000_000; i++ {
		check(rng.Uint64()>>uint(rng.Intn(64)), rng.Intn(4000)-2000)
	}
}

var norm64Sink uint64

func benchNorm64(b *testing.B, f func(uint64, int) (uint64, int)) {
	rng := rand.New(rand.NewSource(2))
	var inputs [1024]uint64
	for i := range inputs {
		inputs[i] = rng.Uint64() >> uint(rng.Intn(64))
	}
	b.ResetTimer()
	var acc uint64
	for i := 0; i < b.N; i++ {
		m, e := f(inputs[i&1023], 100)
		acc += m + uint64(e)
	}
	norm64Sink = acc
}

func BenchmarkFprNorm64(b *testing.B)       { benchNorm64(b, fprNorm64) }
func BenchmarkFprNorm64Ladder(b *testing.B) { benchNorm64(b, fprNorm64Ladder) }
