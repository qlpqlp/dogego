# Work for the next Dogecoin Core release

Checklist for DogeGo when a new Dogecoin Core release ships. Snapshot of [dogecoin/dogecoin master](https://github.com/dogecoin/dogecoin/commits/master/) through 9 November 2026, plus the larger patch set that was in test and was not on that master yet.

Do this after the release tag exists. Re-read the tag, not this note, before editing code. A commit that never lands does not need a port.

DogeGo does not read Core's LevelDB chainstate or undo files. Matching Core means P2P, consensus script results, and RPC fields. It does not mean copying C++ classes or on-disk coins files.

## Already done: do not rebuild

These are on current master, or already in DogeGo, and need no new feature work:

| Core change | DogeGo today |
|---|---|
| `getblock` verbosity 2 includes each transaction's `hex` ([71e4913](https://github.com/dogecoin/dogecoin/commit/71e4913)) | `txToRPCJSON` already sets `hex`, the same bytes `getrawtransaction` returns. |
| RPC `Authorization` scheme is case-insensitive (`Basic` or `basic`) ([f821423](https://github.com/dogecoin/dogecoin/commit/f821423)) | Go's HTTP parser already accepts any case of `Basic`. |
| Skip the unused SegWit check on startup ([4b1657a](https://github.com/dogecoin/dogecoin/commit/4b1657a)) | Witness transactions are rejected at admission. Startup does not rewind a SegWit chain. |
| Help-text corrections (`getaddednodeinfo`, `removeprunedfunds`, named arguments on `setmaxconnections`, `liststucktransactions`, `getblockheader`, `importprivkey`, `importaddress`) | The methods exist. DogeGo help is one line, and parameters are positional JSON arrays, so Core's named-argument wording has nothing to copy. |
| `-help-debug` exits without starting the node | `-h` already prints flags and exits. There is no `-help-debug` flag. |
| Qt block-explorer URLs, libevent, OpenSSL, GCC 15, depends retries, gitignore, CI SDK mirrors | Go build. None of that stack is used. |
| BIP157/158 filter serve, `getblockfilter`, `NODE_COMPACT_FILTERS`, one `getheaders` for the last unknown block in an `inv` | Already implemented. Re-check vectors only if Core freezes a Dogecoin-specific filter encoding (see below). |
| Separate transaction index and `getindexinfo` | `indexes/db`, `upgradetxindex`, `reindextx`. |
| Per-output UTXO set inside DogeGo | Chainstate is already keyed by txid plus output index. |

## Do when this master is released

One behavior is on master and is not in DogeGo yet.

**Refuse a 5th inbound connection from the same public subnet** ([268917d](https://github.com/dogecoin/dogecoin/commit/268917d)).

- IPv4 group is `/16`. IPv6 group is `/32`. Cap is 4 (`DEFAULT_MAX_INBOUND_PER_SUBNET`).
- Whitelisted peers and non-routable addresses are exempt.
- DogeGo already spreads outbound dials by `/16`, and when inbound slots are full it evicts from the most crowded `/16` (`node/peer_inbound_eviction.go`). It still accepts another inbound from that range while free slots remain.
- Add the check at accept time. Cover same-subnet counting, a different subnet, whitelist, outbound peers, non-routable addresses, and IPv6 `/32` grouping.

## Do only if the in-test patch set is in the release

That set (per-output coins view, `hash_serialized_2`, compact-filter index work, separate Core txindex) was not on master on 9 November 2026. If the release tag contains it, do the rows below. Skip a row if the tag does not contain that commit.

| If the release has this | DogeGo work |
|---|---|
| `gettxoutsetinfo` gains `disk_size` and `hash_serialized_2` | Add both fields. `hash_serialized_2` is one record per output. DogeGo's `hash_serialized` in `store/utxo_hash.go` is still the older form: one txid, then its outputs, then a zero. Side-by-side UTXO hashes will disagree until the new hash matches Core byte for byte. |
| `gettxout` stops returning `version` | Drop `version` from `rpc/gettxout.go` when Core's help text drops it. The coin record no longer stores the transaction version. |
| `getpeerinfo` adds the listen address on inbound connections | `addrlocal` is already the socket local address. Confirm the field name against the new help text. Do not add a second address table if the names match. |
| Service-flag names include `NODE_XTHIN` | Add `XTHIN` to `LocalServiceNames` in `rpc/network_services.go`. Today the list is `NETWORK`, `GETUTXO`, `BLOOM`, `WITNESS`, `COMPACT_FILTERS`, `NETWORK_LIMITED`. |
| Dogecoin pins BIP158/BIP157 bytes (empty filter, header chain, `cfcheckpt` cache sized for this chain, `-peerblockfilters`) | Re-run those vectors against the existing filter code. Build a new encoder only if a vector fails. |
| `subscript[0]` script fix in `validation.cpp` | Diff it against `consensus/script_eval.go`. If an empty subscript after `OP_CODESEPARATOR` changes which scripts are valid, match that result and add a test. |
| `getrawtransaction` waits until the tx index is caught up | Compare with DogeGo during index catch-up. The index already exists. This is only the wait-until-synced behavior. |

## Later: RPC leftover from discussion 4105

[Discussion 4105](https://github.com/dogecoin/dogecoin/discussions/4105) (14 November 2026, after the master snapshot above) proposes backporting Bitcoin's per-output chainstate (bitcoin#10195) and a multi-batch flush with crash replay (bitcoin#10148) onto a 1.15 line. A reply says the same coins layout is already on the compact-filter roadmap in [#4031](https://github.com/dogecoin/dogecoin/pull/4031), because Core builds basic filters from undo coins.

Do not port that database change. DogeGo already stores one coin per output (txid plus output index), writes a flush-undo file before coin batches, and does not read Core's LevelDB coins or undo files. Compact filters here are built from stored blocks, so they do not need Core's undo layout.

If that work ships in a Core release, add only the RPC shape it exposes. That is the first two rows in the table above:

- `gettxoutsetinfo`: add `disk_size` and `hash_serialized_2` (one record per output). Keep today's `hash_serialized` until Core drops it. The hash in `store/utxo_hash.go` is still one txid, then its outputs, then a zero, so the two hashes will not match byte for byte until `hash_serialized_2` is implemented.
- `gettxout`: drop `version` from `rpc/gettxout.go` when Core's help text drops it. The coin record no longer stores the transaction version.

## Do not port

- C++ cleanup: range-for, `READWRITE`, `std::shared_ptr`, `CScheduler`, `ConnectTrace` accessors, `CReserveKey`, move-only file splits, `FlatFileSeq`.
- Core's LevelDB coins migration (per-tx database to per-txout, undo metadata, ignoring tx version inside Core's coins files). DogeGo's chainstate is already per output and is a different file format.
- `ReadVarInt` overflow guard on Core's internal 7-bit integer. DogeGo's `ReadVarInt` is the P2P compact size and does not use that shift. Add it only if DogeGo starts decoding Core's coins or undo encoding.
- Wallet `BlockUntilSyncedToCurrentChain` and the validation-interface queue. DogeGo applies wallet updates on the connect path. There is no Core scheduler queue to drain.
