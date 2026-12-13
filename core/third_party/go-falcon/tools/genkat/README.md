# genkat

Generates the known-answer test vectors in `testdata/` by
running the reference C implementation of deterministic Falcon, and
provides a live differential check between the C and Go
implementations.

## Requirements

- The reference C implementation, pinned as a git submodule at
  `reference/falcon` (a fork of `github.com/algorand/falcon` carrying
  the det512 work not yet merged upstream). Fetch it with:

      git submodule update --init

  The `replace` directive in `go.mod` and the `#cgo CFLAGS` include
  path in `inner_c.go` both point into the submodule.
- cgo (a working C compiler). The C sources are compiled through the
  import of the `algorand/falcon` package; `inner_c.go` additionally calls the
  internal `falcon_inner_*` symbols for the inner-stage vectors.

## Usage

Regenerate the KAT files (after changing the vector sets, or to confirm
the committed files are reproducible):

    go run . -mode gen

Differential check: generates random seeds and messages, runs keygen,
signing, CT conversion, and verification through both implementations,
and requires byte-for-byte identical output. Exits non-zero on the
first divergence.

    go run . -mode diff -n 100

## What the vectors cover

- `det1024.json`, `det512.json`: seeded keygen, deterministic
  compressed signatures, CT signatures, salt versions, and the exact
  key/signature sizes, for n=1024 and n=512.
- `inner.json`: inner-stage vectors for the pieces that must be ported
  bit-exactly and are hard to debug end-to-end:
  - ChaCha20 PRNG streams as (u64, u8) extraction pairs crossing
    several 512-byte buffer refills;
  - `gaussian0_sampler` outputs;
  - `SamplerZ` outputs for (mu, isigma) inputs given as IEEE-754
    binary64 bit patterns (the FPEMU `fpr` representation);
  - the fixed versioned salt for both degrees;
  - hash-to-point coefficient vectors.
