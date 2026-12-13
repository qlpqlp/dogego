package main

// This file provides cgo access to the internal (falcon_inner_*)
// functions of the reference C implementation, for generating
// inner-stage test vectors. The C object code itself is compiled and
// linked through the import of the github.com/algorand/falcon package
// (whose directory contains the C sources); here we only declare and
// call the symbols.

/*
#cgo CFLAGS: -I${SRCDIR}/reference/falcon
#include <stdint.h>
#include <string.h>
#include "inner.h"

// Fixed-salt constructors from deterministic{1024,512}.c (extern but
// not declared in deterministic.h).
void falcon_det1024_write_salt(uint8_t dst[40], uint8_t salt_version);
void falcon_det512_write_salt(uint8_t dst[40], uint8_t salt_version);

static void kat_prng_from_seed(prng *p, const uint8_t *seed, size_t seed_len) {
	inner_shake256_context sc;
	inner_shake256_init(&sc);
	inner_shake256_inject(&sc, seed, seed_len);
	inner_shake256_flip(&sc);
	falcon_inner_prng_init(p, &sc);
}

// Extract 'count' (u64, u8) pairs from a freshly seeded PRNG, using the
// same inline extraction helpers (prng_get_u64, prng_get_u8) that the
// signature sampler uses.
static void kat_prng_stream(const uint8_t *seed, size_t seed_len,
	uint64_t *u64s, uint8_t *u8s, size_t count) {
	prng p;
	size_t i;
	kat_prng_from_seed(&p, seed, seed_len);
	for (i = 0; i < count; i ++) {
		u64s[i] = prng_get_u64(&p);
		u8s[i] = (uint8_t)prng_get_u8(&p);
	}
}

static void kat_gaussian0(const uint8_t *seed, size_t seed_len,
	int32_t *out, size_t count) {
	prng p;
	size_t i;
	kat_prng_from_seed(&p, seed, seed_len);
	for (i = 0; i < count; i ++) {
		out[i] = falcon_inner_gaussian0_sampler(&p);
	}
}

// Run SamplerZ over a sequence of (mu, isigma) inputs, all drawing from
// a single freshly seeded PRNG. mu and isigma are passed as raw
// IEEE-754 binary64 bit patterns (the FPEMU 'fpr' representation).
static void kat_samplerz(const uint8_t *seed, size_t seed_len, unsigned logn,
	const uint64_t *mu, const uint64_t *isigma, int32_t *out, size_t count) {
	sampler_context sc;
	size_t i;
	kat_prng_from_seed(&sc.p, seed, seed_len);
	sc.sigma_min = fpr_sigma_min[logn];
	for (i = 0; i < count; i ++) {
		out[i] = falcon_inner_sampler(&sc, (fpr)mu[i], (fpr)isigma[i]);
	}
}
*/
import "C"

import "unsafe"

func cPrngStream(seed []byte, count int) ([]uint64, []byte) {
	u64s := make([]uint64, count)
	u8s := make([]byte, count)
	C.kat_prng_stream(
		(*C.uint8_t)(unsafe.Pointer(&seed[0])), C.size_t(len(seed)),
		(*C.uint64_t)(unsafe.Pointer(&u64s[0])),
		(*C.uint8_t)(unsafe.Pointer(&u8s[0])), C.size_t(count))
	return u64s, u8s
}

func cGaussian0(seed []byte, count int) []int32 {
	out := make([]int32, count)
	C.kat_gaussian0(
		(*C.uint8_t)(unsafe.Pointer(&seed[0])), C.size_t(len(seed)),
		(*C.int32_t)(unsafe.Pointer(&out[0])), C.size_t(count))
	return out
}

func cSamplerZ(seed []byte, logn uint, mu []uint64, isigma []uint64) []int32 {
	out := make([]int32, len(mu))
	C.kat_samplerz(
		(*C.uint8_t)(unsafe.Pointer(&seed[0])), C.size_t(len(seed)),
		C.uint(logn),
		(*C.uint64_t)(unsafe.Pointer(&mu[0])),
		(*C.uint64_t)(unsafe.Pointer(&isigma[0])),
		(*C.int32_t)(unsafe.Pointer(&out[0])), C.size_t(len(mu)))
	return out
}

func cWriteSalt(logn uint, version byte) []byte {
	var salt [40]byte
	switch logn {
	case 9:
		C.falcon_det512_write_salt((*C.uint8_t)(unsafe.Pointer(&salt[0])),
			C.uint8_t(version))
	case 10:
		C.falcon_det1024_write_salt((*C.uint8_t)(unsafe.Pointer(&salt[0])),
			C.uint8_t(version))
	default:
		panic("bad logn")
	}
	return salt[:]
}
