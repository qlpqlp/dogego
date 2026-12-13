# DogeGo critical-path audit

Date: 20 November 2026. Updated the same day after the medium and low fixes.

This report covers the paths that keep the node on the Dogecoin chain and the paths that hold spend keys: header and block validation, AuxPoW checks, solo and template mining, send and receive (including post-quantum carrier), wallet backup and restore, wallet security, and deployment notes for Windows, macOS, and Linux.

It is a read of the current tree plus the fixes applied from that read. It is not a line-by-line pass of every package, and it is not wired into the in-app docs or the website menu. Digishield integer formulas, checkpoint hashes, and the script interpreter were not re-derived against Dogecoin Core source in this pass. The duplicate tree `DogeGo - Copy` was not reviewed.

## Verdict

Header validation, AuxPoW proof checks, and wallet encryption remain in good shape for following the public chain and for keeping keys sealed. The three high items from the 19 November 2026 audit stay fixed. The medium and low items from the 20 November read are fixed in this tree, except the policies under "Left intentionally".

Default node builds are `CGO_ENABLED=0` and are meant to run on Windows, macOS, and Linux. GPU OpenCL mining stays Windows-only and is documented in Settings. macOS tray still needs a separate CGO build.

## Status of the 19 November high findings

All three remain addressed in code:

1. **Downloaded bodies.** `StageDownloadedBlockAtHeight` runs `consensus.CheckBlockPayload` when height is known (`node/blockstore.go`). Connect runs it again. `structuralBlockReject` removes a body that fails structure so the height is fetched again (`node/blockstore_coverage.go`). `storeValidatedBlock` now runs `CheckBlockPayload` even when connect is deferred for body download.
2. **Miner / template version.** `blockVersionForConsensus` uses base 4 from BIP65, base 3 from BIP66, else 1 (`consensus/versionbits.go`). AuxPoW still sets the aux bit and chain ID 98. Version-bits top bits are not mixed into AuxPoW when `!AllowLegacyBlocks`. Solo, generate, createauxblock, and getblocktemplate use `ComputeBlockVersion` / `blockTimeAboveMTP`.
3. **Core import dumps.** Generated `dogego_native_import_*.dump` and `dogego_core_import_*.dump` are removed on return from `dogego_importwalletdat` (`rpc/wallet_import_core.go`). Startup also deletes leftovers from a hard kill (`SweepGeneratedImportDumps`). An operator-supplied dump path is left alone.

Also still fixed from that pass: coinbase sigops counted; encrypted backup requires nonce and passphrase unlock before replace; HD unlock accepts 16 to 64 byte seeds; PQ public enable flags kept after seal; fork work unavailable fails closed; aux / GBT time stamped strictly above MTP; aux solo follows the active chain height. Coinbase outputs above `MaxMoney` are rejected in `CheckTransaction` before connect sums values in an `int64`.

## Fixed in the 20 November pass

**Dual `addnode` ports.** `buildDualInstanceConfigs` no longer copies a mainnet `:22556` peer into the testnet config, or a testnet `:44556` peer into mainnet (`ui/setup_dual.go`). Host-only names and custom ports stay. That stops a testnet process dialing mainnet with magic `fdd4dce1`.

**Dual RAM budget.** When `process_ram_mb` is unset and `instances.json` lists two or more processes, each process takes a share of the solo auto ceiling (`config.AutoProcessRAMMBShared`, `node/process_ram.go`). An explicit `process_ram_mb` stays a per-process ceiling. If that explicit ceiling times the peer count is above host RAM, the log says so.

**Post-quantum fallback.** `pqCarrierSendFallback` returns true only for proof-hold and funding failures (`-6` / `-8` with not-enough, insufficient, cannot-cover, or hold wording). Unknown `pq_tag`, a change-address clash, and other build errors stay errors. A successful plain fallback logs a note and the web send returns `pq_note`. The note uses the tag's part count (Falcon 2, Dilithium 3, Raccoon 24). Explicit `dogego_sendpqcarrier` still does not fall back.

**TX_R after TX_C.** If the reveal broadcast fails after TX_C is accepted, the error includes `txr_hex` and the txid, and the send does not fall back to a second plain payment.

**Restore and 2FA.** Restore still replaces `wallet.json` only. An existing `wallet_2fa.json` is copied to `wallet_2fa.json.before-restore-<stamp>` and removed from the live path, and the response names that file. The authenticator secret is still not inside the sealed backup (see Left intentionally).

**Backup unlock.** `CheckBackupUnlock` decrypts the blob and checks the private key, HD seed, and imported keys before the file replaces `wallet.json`.

**Sigops under assumevalid.** Connect counts block sigop cost even when script execution is skipped. `CheckBlockPayload` counts legacy sigops before the body is stored. Script execution on buried blocks is still skipped.

**`preciousblock`.** A marked block is preferred only when incoming chain work equals the displaced work. A lighter fork is rejected (`node/headers_apply.go`).

**`getdata served` lines.** Block and filtered serves stay on the operator log. Tx-only serves are debug (`node/getdata_serve.go`).

**Low-disk copy.** Docs match the code: pause at 4 GiB free, shutdown at 2 GiB, Continue cannot bypass the 4 GiB floor (`docs/INTENTIONAL_DIFFERENCES.md`, `docs/OPERATOR.md`, `docs/WEB_UI.md`).

**macOS memory.** `hw.memsize` and vm page counters size auto `process_ram_mb` and dbcache (`node/sysmem_darwin.go`). The governor uses Go accounted memory because default macOS builds do not link libproc (`mempressure/sys_darwin.go`).

**Platform notes.** Settings and `docs/OPERATOR.md` say OpenCL mining is Windows-only, macOS tray needs CGO, Raccoon needs CGO plus `-tags raccoon_g`, and macOS Application Firewall does not open a TCP port by itself.

## Findings

### High

None open.

### Medium

None open. See "Fixed in the 20 November pass" and "Left intentionally".

### Low

None open beyond the intentional policies below.

The Falcon proof still reserves up to 2 DOGE (one 1 DOGE output per part, a small keep, and a 0.01 DOGE reveal fee). Classic Falcon usually needs one part. A longer signature needs two. That is the carrier design. A smaller balance sends the payment without the proof, and the UI says post-quantum is off.

## Left intentionally

These stay as policy. Changing them would fork from the network, reject wallets that already unlock, or weaken a safety cap.

- Time-too-new uses the later of peer-adjusted time and the wall clock, plus 2 hours. A negative peer offset cannot tighten the window. Bounded by the peer-offset cap.
- `checkAuxPow` is stricter than Core on some parent-field cases (zero parent version / prev / time / nBits / merkle; parent coinbase shape; branch length; parent id equal to child). Real Litecoin parents in the field do not hit these.
- Passphrase policy is any non-empty string. Scrypt N=32768, r=8, p=1 is fixed with no KDF version field. Existing wallets must keep unlocking.
- 32-block body rewind cap. Stops a peer from wiping a long download. Also limits how deep a body reorg can go under contiguous stored bodies.
- 2FA TOTP secret stays in `wallet_2fa.json` (mode 0600), outside the encrypted `wallet.json` seal and outside the backup download. Spending still needs the wallet passphrase. Restore now sets that sidecar aside so a different wallet does not inherit it. Folding the secret into the sealed blob would need a migration and was not done.
- Assumevalid still skips script execution on buried blocks. Sigop cost is counted.

## Headers and blocks

What is in place:

- Headers are decoded, checked, then appended. Duplicate windows already on chain are not treated as a reorg.
- Each header: length, legacy vs AuxPoW by height, chain ID 98 when strict, prev link, checkpoints, PoW, Digishield nBits, MTP, time-too-new, BIP66/BIP65 base version.
- Lighter or equal forks are rejected when work sums succeed. Equal work is accepted when the operator marked the incoming block with `preciousblock`. Unavailable work fails closed.
- Downloaded bodies go through `CheckBlockPayload` when height is known, including the deferred-connect store path. Structural rejects remove the body.
- Connect checks journal header match, duplicate txids, coinbase rules, sigop cost, inputs, scripts (subject to assumevalid), coinbase value cap.
- SPV does not invent bodies. Merkle blocks require a journal header.
- Header checkpoints through height 5050000 can rewind a bad tip, with a cap so a mismatch cannot wipe a long body download.

## AuxPoW and mining

What is in place:

- Merge-mining checks that matter for mainnet: parent chain ID, coinbase merkle index 0, `fabe mm` commitment, tree size and nonce, parent scrypt vs child `nBits`.
- In-process solo AuxPoW builds a throwaway parent. No Litecoin node required.
- Activation: mainnet AuxPoW from 371337 (strict chain ID 98); reboot testnet from 158100 (strict off).
- Mining payout accepts a configured P2PKH only for the live network version byte.
- Templates use BIP66/BIP65 base versions and `blockTimeAboveMTP`.
- OpenCL GPU hashing is Windows-only. macOS and Linux use the CPU hasher. Settings says so.

## Send, receive, and post-quantum

What is in place:

- BIP44 coin type 3; 32-byte create seed; receive/change pools.
- UI send: loopback, dashboard PIN when set, locked-wallet refuse, mainnet encryption required.
- Build: fund, sign, `sendrawtransaction`. Fee order: request, wallet rate, min relay.
- PQ carrier (default when commitments/carrier enabled): `PlacePQCarrierPayerFirst` keeps the recipient output whole; proof coins come from the sender; reveal fee 0.01 DOGE; appended-byte miner fee taken from the sender output; low-balance hold fails over to a plain send only for funding failures; the skip note names the real hold (2, 3, or 24 DOGE); UI badge when proof is off for balance; confirm fee shows a post-quantum fee note when the proof is included.
- If TX_R fails after TX_C is accepted, the error returns `txr_hex` for a retry and does not send a second plain payment.
- Display history skips carrier P2SH / commitment outputs for the payment amount and destination.
- Falcon / Dilithium default PQ send does not need CGO. Raccoon remains opt-in CGO.

## Backup, restore, and wallet security

What is in place:

- Encrypted backup: salt, nonce, ciphertext required. Restore prompts for passphrase and calls `CheckBackupUnlock`, which decrypts and checks spend-key material before replace. Safety copy `wallet.json.before-restore-<stamp>`.
- A live `wallet_2fa.json` is set aside on restore (`wallet_2fa.json.before-restore-<stamp>`).
- Plaintext backup may hold imported keys / imported HD seeds; garbage-length privkey refused.
- Scrypt + AES-256-GCM; mode 0600 save via temp and rename.
- Lock zeroes HD seed, session key, and PQ commit seed bytes.
- Mainnet spend/export require encryption. Default RPC loopback. Dump paths need unlock and 2FA when enabled.
- Optional TOTP for large sends. Secret stays in the sidecar (see Left intentionally).

## Cross-platform (Windows, macOS, Linux)

DogeGo is meant to ship on all three. Consensus, P2P, RPC, wallet, and the web UI are shared Go code. Differences live behind `//go:build` files.

### Works on all three

- Full and SPV node, dual mainnet+testnet launch, dashboard, wallet, RPC, headers/blocks, mempool.
- Autostart helpers exist for Windows, Linux, and Darwin (`autostart/`).
- Firewall helpers: Windows (`netfw/ensure_windows.go`), Linux (ufw/firewalld), Darwin (`socketfilterfw`). macOS Application Firewall does not open a TCP port in `pf` by itself.
- Disk free space for the datadir volume: Windows and Unix (macOS included via `analytics/diskfree_unix.go`).
- Process lock / alive checks: Windows and Unix variants. The Darwin single-instance lock in `cmd/dogego` still needs CGO.
- Restart spawn: Windows and Unix.
- Host RAM for auto `process_ram_mb`: Windows, Linux (including cgroup clamps), and macOS (`hw.memsize`).
- Dual-run auto RAM is split across the processes in `instances.json`.
- `CGO_ENABLED=0` `go build ./...` succeeded for linux/darwin/windows × amd64/arm64 in the earlier pass of this audit (tray on macOS still needs a separate CGO build for the AppKit path).

### Windows-specific

- OpenCL GPU mining is implemented only for Windows (`mining/gpu_windows.go`). `mining/gpu_stub.go` (`!windows`) always reports no GPU hasher. Settings and `docs/OPERATOR.md` say so.
- Host RAM and process private usage are measured (`node/sysmem_windows.go`, `mempressure/sys_windows.go`). Soft/hard pressure can trim caches and flush the UTXO working set.
- Tray, session end, console shutdown, netsh firewall (often needs admin), and usage dialog have Windows-focused paths.
- Pebble FS uses a Windows reader pool (`store/pebble_fs_windows.go`) for locked `ReadAt` performance. Not a macOS/Linux defect.

### macOS

- Total RAM comes from `hw.memsize`. Free RAM uses free, inactive, and speculative page counts when those sysctls read as uint64.
- The memory governor's process figure is Go `/memory/classes/total:bytes`, not mach resident size. Default builds do not link libproc. If that read fails, the governor still pins the Go heap from host RAM.
- Tray needs CGO (`desktop/tray_run.go` is `darwin && cgo`). A pure `CGO_ENABLED=0` macOS build has no system tray.
- Single-instance lock: `cmd/dogego/main_lock_darwin.go` is `darwin && cgo`.
- Disk free works via `analytics/diskfree_unix.go`.
- Firewall: Application Firewall add/unblock via `socketfilterfw`. Inbound from the internet may still need System Settings or a manual pf rule.

### Linux

- Sysmem and mempressure have Linux implementations, including cgroup `memory.high` / `memory.max` clamping where present.
- Tray builds without the Darwin CGO gate. A desktop session / systray libs may still be required at runtime.
- Firewall: ufw or firewalld when active; otherwise the operator configures ports manually.
- Autostart: systemd user unit preferred, XDG `.desktop` fallback. Headless may need `loginctl enable-linger`.
- GPU OpenCL mining is stubbed (same as macOS).

### Shared PQ / crypto build note

- Falcon / Dilithium paths used for default PQ send do not require CGO.
- Raccoon-G (`pqcrypto/raccoon_*.go`) requires `CGO_ENABLED=1` and `-tags raccoon_g` plus libgmp/libmpfr. Default release builds leave Raccoon unavailable on all platforms. `docs/OPERATOR.md` says so.

## Not re-checked line by line

The 11 December 2026 section below covers Digishield vectors, the checkpoint list, the script-corpus gate, `checkAuxPow`, the header/aux write order, the extension RPC deny list, and the installer workflow. Still unchecked after that read:

- A fresh diff of today's Dogecoin Core `dogecoin.cpp`, `chainparams.cpp`, and `CAuxPow::check` (those trees are not in this repo).
- Full mempool `policy.cpp` beyond the 58-template corpus.
- Every RPC method beyond the operator error-code corpus and the mining/wallet probes.
- Fuzzing the extension host, and running the Inno, dmg, and nFPM installers in this pass.
- Stale comments in `node/fetch.go` that still say Stage defers full validation (structural checks now run at Stage).
- OpenCL or Metal/Vulkan mining on macOS and Linux. The product note is that GPU mine is Windows-only. Porting a hasher was not part of this pass.

## 11 December 2026 read

This pass covers the items the 20 November report left unchecked, plus the live mainnet connect stall and the dashboard restart that left the node stopped. Upstream Dogecoin Core source is not in this repo, so Digishield, checkpoints, scripts, and AuxPoW are judged from DogeGo's code and the Core vectors committed here.

### Digishield

`calculateDogecoinNextWorkRequired` in `consensus/difficulty.go` follows the Core retarget. After Digishield the interval is one block. The timespan moves one eighth of the way from the target span toward the actual spacing, then clamps to three quarters through three halves of the target span. Before Digishield the window stays 2016 blocks, with the 1/16, 1/8, and 1/4 clamps by height. `consensus/difficulty_test.go` ports the Core `dogecoin_tests.cpp` vectors: pre-Digishield height 9599, Digishield 145000, modulated upper 145107, modulated lower 149423, and rounding 145001.

### Checkpoints

`chain/checkpoints.go` lists 23 mainnet heights through 5050000 and the reboot-testnet genesis, commented as Core `chainparams.cpp` `mapCheckpoints`. `chain/checkpoints_test.go` checks both genesis hashes. No test in this tree re-reads a Core checkout and compares every hash.

### Script interpreter

`TestCoreScriptTestsRunnerSubset` replays Core `script_tests.json` when that file sits at `src/test/data/script_tests.json` next to this repo. It requires at least 1055 passing legacy rows and skips witness rows. The JSON is not vendored here, so a checkout without Dogecoin Core skips the test. The interpreter is `consensus/script_eval*.go`.

### AuxPoW

`checkAuxPow` in `consensus/headers_validate.go` checks merkle index 0, parent chain id, a single null-input coinbase, branch length, `fabe mm` placement, size and nonce, the expected chain index, and parent scrypt against the child `nBits`. Comments record the Core checks this function does not add, because real mainnet parents fail them: parent script length over 100 bytes, parent time versus the child, and `hashBlock` versus the parent header hash. Zero parent version, prev hash, time, `nBits`, and merkle root are still rejected. Committed field proofs from height 371337 live in `consensus/testdata/mainnet_field_auxpow.json`.

### Mempool policy

Unchanged from [docs/CORE_PARITY_GAPS.md](docs/CORE_PARITY_GAPS.md): 58 standardness templates, package relay, ancestor and descendant limits, and BIP125 rules 2 and 5. This pass did not diff Core `policy.cpp`.

### RPC

The operator golden suite recorded there has 1568 error-code subtests for the methods it includes. Mining `getblocktemplate` and aux templates are marked done in that file. Wallet RPC stays partial.

### Header and AuxPoW writes

They are two commits. `ApplyHeaderBatch` in `node/headers_apply.go` syncs the header batch, then appends `headers_aux.bin`. A crash between those writes leaves headers ahead of aux records. Startup `autoRecoverSweep` pads the aux journal with `EnsureRecordCount`. `repairAuxFromStoredBodies` can rebuild aux from stored bodies when validation fails. Empty padding is not a real AuxPoW proof, so a crash in the auxpow era before those bodies are on disk still needs a later backfill. `node/crash_header_aux_test.go` covers a torn aux tail.

### Extension host

`extensions/wallet_rpc.go` allowlists read and sign calls. It refuses `dumpprivkey`, `dumpwallet`, `importprivkey`, passphrase changes, and `backupwallet`. `ProvisionNewAddress` returns a WIF only for an address it just created. Panels are JSON widgets. Extension ids are checked before install, and downloads only follow `https` redirects. Catalog zips are built by `scripts/build_extensions_catalog.sh`. This pass did not fuzz the host.

### Installers

`.github/workflows/release.yml` builds them only on a version tag: Windows Inno Setup, macOS dmg, and Linux deb, rpm, and AppImage, for amd64 and arm64. This pass did not run those installers. Windows login autostart is a Task Scheduler task named "DogeGo Node". Settings, Startup apps lists the Run key, which is only the fallback when `schtasks` is denied.

### Fixed the same day

**Near-tip UTXO connect.** `connectHoldBulkReplay` keeps one bulk-replay section while stored bodies lead `chainActive` by more than 64 blocks. The per-block `dbcache` flush no longer runs for a 2,000-block tail. The tip still flushes once the lag is 64 blocks or less. Age spills inside bulk replay stay at 15 minutes.

**Dashboard restart.** The replacement waits `RestartReplacementWait` (graceful shutdown plus the 3 minute chainstate flush plus 3 minutes). It does not start a second writer if the parent is still alive. The datadir lock retry uses that same budget. Replacement stdout and stderr append to `dogego_restart.log` in the datadir.

**Shared RAM budget.** Mainnet and testnet stay separate processes. They publish ceilings in `dogego_membudget.json` under the shared data folder (`store/memory_lease.go`, `node/memory_budget.go`). A dead pid or a heartbeat older than 20 seconds is dropped. Soft pressure keeps the UTXO cache while connect lags by more than 64 blocks (`mempressure.applyLevel`). Hard pressure still flushes, as a single background flight (`node/utxo_flush.go`). Hosts at or under 12 GB stay on the 35% ceiling. This does not change consensus rules.

### Mempool and RPC

Mempool admission uses Dogecoin Core's published defaults: max standard weight 400,000, datacarrier 83 bytes, hard dust 0.001 DOGE, min relay fee 0.001 DOGE/KB, ancestor and descendant caps 25 transactions and 101 KB, BIP125 rules 2 and 5, package min-relay. Those live in `consensus/standard.go`, `consensus/feerate.go`, and `consensus/mempool_limits.go`, with the 58-template corpus and the differential harness. The "partial" row in the parity doc is the live 24/24 soak against a running Core node, not a missing rule in this tree.

RPC help covers the operator surface used by wallets, miners, and explorers (`getblockchaininfo`, `getblock`, `getrawtransaction`, `sendrawtransaction`, `getrawmempool`, `estimatesmartfee`, `getblocktemplate`, aux templates, wallet send and import). The 1568 golden subtests check error codes for that surface. Methods Core still has that this node does not advertise remain in the parity doc as soak and side-by-side work. This pass did not add a second implementation of every Core RPC.

## Suggested follow-ups

The 20 November medium and low list stays closed. The 11 December connect stall and restart race are fixed in this tree.

Optional later work, only if you want to change policy or add a feature:

1. Fold the 2FA secret into the sealed backup blob (migration and restore UX).
2. Port OpenCL, Metal, or Vulkan mining for macOS and Linux.
3. Link libproc on macOS CGO builds so the governor sees true resident size.
4. Add a KDF version field if passphrase policy ever changes. Existing wallets must keep unlocking with the current scrypt parameters.
5. Run the live Core side-by-side soak (`dogego cert weekly-live`) before calling the mempool and RPC surfaces fully certified.
