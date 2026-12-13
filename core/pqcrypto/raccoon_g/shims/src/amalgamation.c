/*
 * Amalgamation entry for DogeGo CGO. Included from raccoon_cgo.go so the
 * vendored libdogecoin raccoon_g tree + shims compile into the pqcrypto package.
 */
#include "shim_mem.c"
#include "shim_sha2.c"
#include "shim_random.c"
#include "ctaes.c"

#if defined(_WIN32) && !defined(GMP_STATICLIB)
/* MSYS2 gmp.h dllimports MPFR unless this is set; static libmpfr.a has no __imp_*. */
#define GMP_STATICLIB
#endif

#include "../native/shake256.c"
#include "../native/polyr.c"
#include "../native/ntt.c"
#include "../native/gaussian.c"
#include "../native/keygen_kdf.c"
#include "../native/thrc.c"
#include "../native/raccoong.c"
