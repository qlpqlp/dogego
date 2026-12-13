# Third-party dependencies

This page lists every third-party library, tool, and online service DogeGo uses, and the package that needs it. Use it when a later build should keep those pieces locally and stop fetching them from someone else's server.

Versions below match `go.mod` at the top of this repository (`go 1.22.0`).

The default node build is:

```text
CGO_ENABLED=0 go build -o dogego ./cmd/dogego
```

That build does not link GMP, MPFR, libzmq, or OpenCL. Sync, wallet, P2P, mining (CPU scrypt), and the dashboard still compile.

A local-only build has three layers:

1. **Go modules** in `go.mod`. `go mod vendor` (or a private module proxy) stops the build from contacting `proxy.golang.org` and `sum.golang.org`.
2. **C libraries**, only when compiling the optional Raccoon-G tag.
3. **Online services** the running program calls (updates, the extension catalog, fonts, DNS). Those are not link libraries. Replacing them means hosting the same data ourselves, or bundling it in the binary.

Dogecoin Core is not one of these. The node syncs, mines, and serves RPC on its own. Core is optional, and only for side-by-side parity checks (`core_rpc_addr`).

## 1. Go toolchain

| Piece | Where it is needed | Local replacement |
|-------|--------------------|-------------------|
| Go 1.22 | Compiling every package | Install the toolchain from a copy you control. The standard library (`net/http`, `crypto/sha256`, `embed`, and the rest) ships inside that toolchain. |

## 2. Direct modules in the default node

These are the `require` block entries that DogeGo packages import. Indirect modules that only appear because one of these imports them are in [section 7](#7-indirect-go-modules).

| Module | Version | DogeGo package | Why it is needed |
|--------|---------|----------------|------------------|
| `github.com/decred/dcrd/dcrec/secp256k1/v4` | v4.0.1 | `secp256k1/` | ECDSA and public keys for the wallet and for script checks. The node does not use OpenSSL for this. |
| `golang.org/x/crypto` | v0.31.0 | `wallet/`, `pow/scrypt_doge.go`, `rpc/` address helpers, `ui/websecurity/gate.go` | RIPEMD160 (Dogecoin addresses), scrypt and PBKDF2 (wallet encryption, BIP38, BIP39, and Dogecoin proof-of-work), bcrypt (dashboard PIN). |
| `github.com/cockroachdb/pebble` | v1.1.5 | `store/`, `wallet/txdb/` | On-disk chainstate, tx index, block filters, address index, and `wallet.db`. |
| `github.com/klauspost/compress` | v1.17.11 | `store/block_record.go` | zstd compression of stored block bodies. |
| `github.com/quic-go/quic-go` | v0.48.2 | `node/dgr/` | DogeGo relay (CGNAT) over QUIC. |
| `github.com/huin/goupnp` | v1.3.0 | `netfw/upnp/` | UPnP IGD port mapping on the local gateway. |
| `github.com/jackpal/go-nat-pmp` | v1.0.2 | `netfw/upnp/` | NAT-PMP port mapping on the local gateway. |
| `github.com/go-webauthn/webauthn` | v0.10.2 | `ui/websecurity/` | Dashboard passkeys (WebAuthn). PIN login does not use this module. |
| `github.com/go-zeromq/zmq4` | v0.17.0 | `zmqnotify/` | Optional ZeroMQ PUB for `hashblock`, `hashtx`, `rawblock`, `rawtx`. Idle unless those endpoints are set. Pure Go API. The default `CGO_ENABLED=0` build does not link libzmq. |
| `fyne.io/systray` | v1.11.0 | `desktop/` | Operating-system tray icon and menu. |
| `github.com/srwiley/oksvg` | v0.0.0-20221011165216-be6e8873101c | `desktop/tray_menu_icons.go` | Parse the tray SVG icons. |
| `github.com/srwiley/rasterx` | v0.0.0-20220730225603-2ab79fcdd4ef | `desktop/tray_menu_icons.go` | Rasterize those SVGs for the tray. |
| `golang.org/x/sys` | v0.28.0 | `cmd/dogego/` (Windows console and session end), `desktop/notify_windows.go`, `autostart/windows.go`, `store/pebble_fs_windows.go` | Windows system calls: stdio, shutdown notification, autostart registry, Pebble filesystem hooks. |
| `golang.org/x/text` | v0.21.0 | `wallet/bip38.go` | Unicode normalization when decoding BIP38 keys. |
| `github.com/cloudflare/circl` | v1.6.1 | `pqcrypto/dilithium.go`, `extensions/catalog/zkl2/` | Dilithium2 (post-quantum signatures). The ZK L2 extension also uses CIRCL's BLS12-381 for Groth16. |
| `github.com/nullun/go-falcon` | vendored at `third_party/go-falcon` | `pqcrypto/falcon.go` | Classic Falcon-512 compressed signatures for new FLC1 proofs (the liboqs encoding). |
| `github.com/pornin/go-fn-dsa` | v0.1.0 | `pqcrypto/falcon.go` | Verifies older fixed 666-byte FN-DSA Falcon proofs. New sends do not use it. |
| `github.com/tetratelabs/wazero` | v1.8.2 | `extensions/wasm_ext.go` | Run a WebAssembly extension inside the node. Idle when no wasm extension is installed. |
| `github.com/btcsuite/btcd` | v0.24.2 | `extensions/catalog/dogevm/` only | DogeVM builds and parses Dogecoin transactions with btcd's `wire` and `txscript` packages. |
| `github.com/btcsuite/btcd/btcec/v2` | v2.3.4 | `extensions/catalog/dogevm/` | Signing inside the DogeVM extension. The main wallet uses Decred's secp256k1 module instead. |
| `github.com/btcsuite/btcd/btcutil` | v1.1.6 | `extensions/catalog/dogevm/` | Addresses and amounts inside DogeVM. |
| `github.com/btcsuite/btcd/chaincfg/chainhash` | v1.1.0 | `extensions/catalog/dogevm/` | Transaction hashes inside DogeVM. |

The main node wire format, script interpreter, and scrypt miner are in this repository (`wire/`, `consensus/`, `pow/`). They do not import btcd.

## 3. C libraries (Raccoon-G build only)

The default binary leaves Raccoon-G unavailable (`backend=unavailable`). Falcon and Dilithium still work. OP_RETURN tag checks for `RCG4` still work.

| Library | Where it is needed | Notes |
|---------|--------------------|-------|
| libgmp | `pqcrypto/raccoon_g/` when building with `CGO_ENABLED=1 -tags raccoon_g` | Same requirement as libdogecoin `--enable-raccoon-g`. |
| libmpfr | same | Same. |
| libzstd | Release builds that static-link Raccoon-G | See [RACCOON_G_BUILD.md](RACCOON_G_BUILD.md). Block-body zstd in the default node uses `klauspost/compress` (pure Go), not this C library. |
| A C compiler (gcc, clang, or MinGW) | same tag | CGO does not cross-compile this port reliably. Build on the same OS you ship. |

The Raccoon-G C sources are already in the tree at `pqcrypto/raccoon_g/native/`. They track [libdogecoin `src/raccoon_g` @ 0.1.5-dev](https://github.com/dogecoinfoundation/libdogecoin/tree/0.1.5-dev/src/raccoon_g) (author: Ed Tubbs). DogeGo does not link the rest of libdogecoin. Details: [RACCOON_G_BUILD.md](RACCOON_G_BUILD.md), [CREDITS.md](CREDITS.md).

## 4. Libraries loaded at runtime, not at compile time

| Library | Where it is needed | If it is missing |
|---------|--------------------|------------------|
| OpenCL (`OpenCL.dll` on Windows, plus a GPU driver) | `mining/opencl_dll_windows.go`, `mining/opencl_mine_windows.go`, kernel `mining/scrypt_kernel.cl` | Prefer GPU falls back to the in-tree CPU scrypt in `pow/scrypt_doge.go`. Mining still runs. |
| The operating system tray, registry, and shell-open APIs | `desktop/`, `autostart/`, `ui/open.go` | Headless `dogego node` does not need a tray. |

## 5. Online services

Nothing in this table is linked into the binary. A node with peers already listed in `addnode` or in the built-in seed list can sync without them. Each row is a feature that calls out.

| Service | Code | What it is for |
|---------|------|----------------|
| `proxy.golang.org` and `sum.golang.org` | Go toolchain while building | Download and verify modules. A vendored tree plus `GOPROXY=off` stops this. |
| `https://api.github.com/repos/dogego-org/dogego` | `version/updatecheck.go`, `version/update_sources.go` | Look for a newer DogeGo release. Set `DOGEGO_NO_UPDATE_CHECK=1` to skip it. |
| `https://raw.githubusercontent.com/dogego-org/dogego/main/core/extensions/catalog/catalog.json` | `extensions/catalog.go`, `extensions/catalog_sources.go` | Download the extension catalog. Packages already on disk keep working offline. |
| `https://fonts.googleapis.com` and `https://fonts.gstatic.com` | `ui/static/index.html`, `ui/static/setup.html`, and the public site `docs/index.html` | Inter (UI font) and Material Icons Round (the icon font). The dashboard hides icon glyphs until the font arrives. |
| DNS: `seed.dogego.org`, `seed.thedogego.org`, `seed.multidoge.org`, `seed2.multidoge.org`, `seed.dogecoin.org` | `chain/params.go` mainnet | Peer discovery. Fixed seed addresses are already compiled in (`chain/mainnet_seeds.go`). `"dnsseed_lookup": false` skips DNS. |
| DNS: `tseed.dogego.org`, `tseed.thedogego.org` | `chain/params.go` reboot testnet | Same, for testnet. Fixed seeds: `chain/testnet_seeds.go`. |
| Optional Dogecoin Core JSON-RPC | Settings `core_rpc_addr` | Parity probes only. |
| Optional external signer program | `signer_cmd` | An operator-installed signer (for example HWI). DogeGo does not embed it. |

## 6. Third-party files already stored in this repository

Fetching is already done. The copyright stays with the upstream authors (see `LICENSE` and [CREDITS.md](CREDITS.md)).

| Path | Upstream | Used for |
|------|----------|----------|
| `pqcrypto/raccoon_g/native/` | libdogecoin `src/raccoon_g` @ 0.1.5-dev, Ed Tubbs | Raccoon-G-44, compiled only with the CGO tag |
| `wallet/bip39_wordlist_en.txt` | BIP39 English wordlist | Mnemonic import and generation |
| `mining/scrypt_kernel.cl` | In-repo OpenCL port of Dogecoin scrypt | GPU mining on Windows |
| `desktop/materialicons/` | Material icon SVGs drawn into the tray | Tray menu pictures. The dashboard icon font is still downloaded (section 5). |
| `pow/scrypt_doge.go` | Dogecoin / Litecoin `scrypt_1024_1_1_256`, written in Go in this repo | CPU mining and header proof-of-work |

## 7. Indirect Go modules

DogeGo packages do not import these. They are in the `require` block with `// indirect` because a module in section 2 imports them. `go mod vendor` has to include them until that parent module is replaced or rewritten.

| Pulled in by | Modules |
|--------------|---------|
| Pebble | `github.com/cockroachdb/errors`, `fifo`, `redact`, `tokenbucket`, `logtags`; `github.com/prometheus/client_golang`, `client_model`, `common`, `procfs`; `github.com/golang/snappy`; `github.com/DataDog/zstd`; `github.com/cespare/xxhash/v2`; `github.com/getsentry/sentry-go`; `github.com/pkg/errors` |
| WebAuthn | `github.com/go-webauthn/x`; `github.com/fxamacker/cbor/v2`; `github.com/golang-jwt/jwt/v5`; `github.com/google/uuid`; `github.com/google/go-tpm`; `github.com/mitchellh/mapstructure`; `github.com/x448/float16` |
| btcd (DogeVM) | `github.com/btcsuite/btclog`, `go-socks`, `websocket`, `winsvc`; `github.com/decred/dcrd/crypto/blake256`; `github.com/decred/dcrd/lru` |
| quic-go and the `golang.org/x` modules | `golang.org/x/net`, `sync`, `exp`, `mod`, `tools` |
| systray on Linux | `github.com/godbus/dbus/v5` |
| ZeroMQ module graph | `github.com/go-zeromq/goczmq/v4` is recorded in `go.sum`. The default CGO-off build does not link libzmq. |

Modules that show up because upstream tests import them (`github.com/stretchr/testify`, `github.com/onsi/ginkgo/v2`, `github.com/davecgh/go-spew`, `github.com/pmezard/go-difflib`, `github.com/google/pprof`, `github.com/go-task/slim-sprig`, `go.uber.org/mock`, `gopkg.in/yaml.v3`) are not on the node hot path. A vendor directory still needs the ones `go.sum` records if you build with the upstream test files included.

## 8. Website repository

The public site in the parent `docs/` folder is static HTML plus Node scripts:

| Tool | Script | Role |
|------|--------|------|
| Node.js | `docs/scripts/sync-guide-md.js` | Copy these markdown files into the public guide and write `docs/guide/manifest.json`. |
| Node.js | `docs/scripts/build-locales.js` | Build the site language files. |

`dogego.exe` does not contain Node. Google Fonts on the public homepage are the same Inter and Material Icons URLs as the dashboard (section 5).

## 9. Sensible order if these move in-house

1. Vendor the Go module graph so compiles do not contact `proxy.golang.org`.
2. Ship Inter and Material Icons inside `ui/static/` so the dashboard and the website do not call Google.
3. Serve release metadata and `catalog.json` from infrastructure we control, and point `version/update_sources.go` and `extensions/catalog.go` at those URLs.
4. Keep the Decred secp256k1 module, `golang.org/x/crypto`, and Pebble as vendored modules until there is a reason to rewrite them. Replacing Pebble means a new chainstate and wallet database format.
5. Build GMP and MPFR locally only for the Raccoon-G tag. The C port is already in the tree.

When a module is added or removed, update this page, `go.mod`, and the Develop DogeGo entry in `docs/guide_menu.go` (kept in step with `docs/scripts/sync-guide-md.js` in the website repository).
