# Credits & acknowledgements

DogeGo is built by [Paulo Vidal](https://github.com/qlpqlp) ([@inevitable360](https://x.com/inevitable360)).

This page thanks the people and projects that shaped it: the Dogecoin Foundation community, **Dogecoin Core**, **Bitcoin Core**, and the libraries the node compiles. A full module list, with versions, is in [DEPENDENCIES.md](DEPENDENCIES.md). The same notice is in `LICENSE`.

DogeGo is an independent Go program. It is not an official [Dogecoin Foundation](https://github.com/dogecoinfoundation) release, and it is not a fork of the C++ Core trees. The thanks below are for research, review, and years of help learning how a blockchain works. They are not a claim that those people wrote DogeGo, or that the Foundation endorses it.

## Dogecoin Foundation

Many people at the Dogecoin Foundation helped, including the ones named here and many more on [github.com/dogecoinfoundation](https://github.com/dogecoinfoundation).

| Name | GitHub |
|------|--------|
| Ed Tubbs | [edtubbs](https://github.com/edtubbs) |
| Bluzr | [xanimo](https://github.com/xanimo) |
| Michi Lumin | [michilumin](https://github.com/michilumin) |
| Tim | [tjstebbing](https://github.com/tjstebbing) |
| Jens | [jwiechers](https://github.com/jwiechers) |
| Marshall | [marshallhayner](https://github.com/marshallhayner), Metallicus CEO |
| Andrew | [raffecat](https://github.com/raffecat) |
| Ross Nicoll | [rnicoll](https://github.com/rnicoll) |

Ed Tubbs also wrote the Raccoon-G-44 port this node compiles. That work is credited again in the post-quantum section below.

## Creators and more of the community

Dogecoin was created by Billy Markus and Jackson Palmer. Dogecoin Core, the wallets around it, and the wider community were carried by many other people. The names below are thanks for that work, direct and indirect. They did not write DogeGo, and this list is not a claim that the Foundation or Core endorses it, it just a thank.

| Name | Link |
|------|------|
| Billy Markus | [Dogecoin co-creator](https://x.com/BillyM2k) |
| Jackson Palmer | [Dogecoin co-creator](https://x.com/ummjackson) |
| Patrick Lodder | [patricklodder](https://github.com/patricklodder), Dogecoin Core maintainer |
| Gary Lachance | [garylachance.com](https://garylachance.com), Dogecoin Foundation |
| Billy Markus | [Dogecoin co-creator](https://x.com/BillyM2k) |
| Julia Love | [Dogecoin community](https://x.com/realjulialove) |
| Mishaboar | [Dogecoin community](https://x.com/mishaboar) |
| Oonabot | [Foundation Member](https://x.com/Oonabot), volunteer community liaison |
| Alex | [Dogecoin dev](https://x.com/MyDogeCTO), MyDoge Wallet and DogeOS |
| Jordan | [Dogecoin dev](https://x.com/MyDogeCEO), MyDoge Wallet and DogeOS |
| Langerhans | [Dogecoin Core maintainer](https://github.com/langerhans), MultiDoge and the Dogecoin wallet apps |

Many more people helped and are not named here.

Foundation research DogeGo follows for post-quantum carriers lives in [libdogecoin](https://github.com/dogecoinfoundation/libdogecoin), including the draft commitment spec and `src/raccoon_g`.

## Dogecoin Core and Bitcoin Core

Mainnet consensus follows **Dogecoin Core**.

| Project | Copyright | License |
|---------|-----------|---------|
| [Dogecoin Core](https://github.com/dogecoin/dogecoin) | Copyright (c) 2013-2024 The Dogecoin Core developers | MIT |
| [Bitcoin Core](https://github.com/bitcoin/bitcoin) | Copyright (c) 2009-2024 The Bitcoin Core developers | MIT |

Bitcoin was created by Satoshi Nakamoto. Later Bitcoin development is represented by the Bitcoin Core copyright above. Dogecoin builds on that design. DogeGo reimplements the node in Go. It copies neither C++ tree.

## Libraries and research code

Every direct module, C library, and vendored file is listed in [DEPENDENCIES.md](DEPENDENCIES.md). The pieces called out most often:

| Work | Used for |
|------|----------|
| [Falcon Project](https://falcon-sign.info/) and [algorand/falcon](https://github.com/algorand/falcon) | Classic Falcon-512, via the MIT port vendored at `third_party/go-falcon` ([nullun/go-falcon](https://github.com/nullun/go-falcon)). New FLC1 sends use the compressed form (header `0x39`). |
| [github.com/pornin/go-fn-dsa](https://github.com/pornin/go-fn-dsa) | Verifies older fixed 666-byte FN-DSA Falcon proofs. New sends do not create those. |
| [Cloudflare CIRCL](https://github.com/cloudflare/circl) | Dilithium2, and BLS12-381 inside the ZK L2 extension. |
| Ed Tubbs, [libdogecoin `src/raccoon_g`](https://github.com/dogecoinfoundation/libdogecoin/tree/0.1.5-dev/src/raccoon_g), [dogecoinfoundation/dogecoin#8](https://github.com/dogecoinfoundation/dogecoin/pull/8) | Raccoon-G-44. DogeGo compiles that C port with CGO. It does not reimplement Raccoon in Go. GMP and MPFR are linked only for that build. See [RACCOON_G_BUILD.md](RACCOON_G_BUILD.md). |
| [Decred secp256k1](https://github.com/decred/dcrd/tree/master/dcrec/secp256k1) | Wallet and script signatures in the default node. |
| [CockroachDB Pebble](https://github.com/cockroachdb/pebble) | On-disk chainstate, indexes, and `wallet.db`. |
| [BIP39](https://github.com/bitcoin/bips/blob/master/bip-0039.mediawiki) English wordlist | Mnemonic import and generation (`wallet/bip39_wordlist_en.txt`). |

## Post-quantum (Raccoon-G-44)

| | |
|--|--|
| **Ed Tubbs** | Author of the in-tree Raccoon-G-44 port |
| GitHub | [github.com/edtubbs](https://github.com/edtubbs) |
| X | [@EdTubbs](https://x.com/EdTubbs) |
| Upstream tree | [libdogecoin `src/raccoon_g`](https://github.com/dogecoinfoundation/libdogecoin/tree/0.1.5-dev/src/raccoon_g) |
| Core green PR | [dogecoinfoundation/dogecoin#8](https://github.com/dogecoinfoundation/dogecoin/pull/8) |

## How to be listed

If you contribute code, review, KATs, docs, DogeBox packaging, or research that DogeGo relies on, open a PR adding a short row here (name, role, links). Keep entries factual and opt-in.
