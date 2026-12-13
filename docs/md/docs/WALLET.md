# DogeGo built-in wallet guide

DogeGo ships a **built-in HD wallet** (`wallet.json` per network). It is **not** Core `wallet.dat` format, but **`dogego_importwalletdat`** can migrate keys from a Core `wallet.dat` - natively (unencrypted, or encrypted with `options.passphrase`) or via Core `dumpwallet` when `core_rpc_addr` is set.

**External signers:** configure `signer_cmd` (HWI-compatible stdin/stdout JSON) for `enumeratesigners`, `signerdisplayaddress`, and automatic PSBT signing in `walletprocesspsbt`. `getwalletinfo` and `GET /api/wallet` expose **`signer_cmd_configured`** when set (not the command string).

**Web UI:** Send, Receive, History, Write a Check, Family Mode, Reports, and Multisig when the wallet is enabled. Each of those menus can be shown or hidden under Settings → Display & menu.

**RPC catalog:** Docs tab (Features section) or `help` - wallet methods are listed in [RPC.md](RPC.md).

## Enable / disable

- Default: wallet on for mainnet and testnet unless `-nowallet` or config disables it.
- File: `<datadir>/<network>/wallet.json` (BIP44 coin type **3**).
- Encryption: `encryptwallet`, `walletpassphrase`, `walletlock` - format is DogeGo-specific ([OPERATOR.md](OPERATOR.md)).
- Optional two-factor authentication (TOTP) on top of the passphrase: see [Two-factor authentication](#two-factor-authentication-totp) below.

## Two-factor authentication (TOTP)

DogeGo can ask for a 6-digit code from an authenticator app (Aegis, Google Authenticator, 1Password, and others) in addition to the wallet passphrase. This is a DogeGo extension; Dogecoin Core has no equivalent.

**Set up:** Settings → Wallet → **Two-factor authentication (TOTP)**. The wallet file must be encrypted and unlocked. Scan the QR code (or type the key), enter the code the app shows, and set **Ask code for transactions above** (default **1000 DOGE**). DogeGo then shows **10 one-time recovery codes** once. Save them; they are not shown again.

**When a code is needed:**

| Action | What to enter |
|--------|---------------|
| Unlock (web unlock dialog) | Passphrase and code |
| Unlock (RPC) | `walletpassphrase "passphrase" 600 "123456"`. Core-style two-argument calls get error **-13** while 2FA is on |
| Transaction above the amount (web) | The Send tab asks for a code before signing |
| Transaction above the amount (RPC) | Run `dogego_walletotp "123456"` first. It approves **one** larger transaction within the next **2 minutes** (call it again for each one), then `sendtoaddress`, `sendmany`, `signrawtransactionwithwallet`, `walletprocesspsbt`, `bumpfee` work as usual. Without it they return **-13** |
| Export keys | `dumpprivkey`, `dumpwallet`, and `backupwallet` need the same `dogego_walletotp` approval, because the copy can include spend keys or the authenticator |
| Change the amount or turn 2FA off | Settings card with a current code (turning off also needs the wallet unlocked) |

The amount counts what leaves the wallet: outputs to addresses this wallet does not own. Change and the fee are not counted. Transactions at or below the amount only need the wallet unlocked, as before.

**Code rules:** RFC 6238 (HMAC-SHA1, 6 digits, 30-second step). DogeGo accepts one step of clock drift either way, so keep the PC clock synced. Each code works once per action type (unlock, send approval, settings), so the same code can unlock and then approve one send. Five wrong codes block further tries for 5 minutes. A recovery code works anywhere a normal code does, once.

**Storage:** the TOTP secret, the amount, and SHA-256 hashes of the recovery codes live in `wallet_2fa.json` next to `wallet.json` (file mode 0600). A wallet backup (`backupwallet`, or the Receive / Settings download) includes that file as `dogego_twofa` when 2FA is on, so a restore on a new computer brings the authenticator back. After load, DogeGo writes it to `wallet_2fa.json` again and does not leave the secret inside `wallet.json`. A backup saved before this field existed restores the wallet with 2FA off. `backupwallet` of an unencrypted mainnet wallet is refused. If `wallet_2fa.json` is unreadable or corrupt, unlock is refused instead of skipping 2FA.

**Limits:** 2FA is an access check inside DogeGo. It is not part of the wallet encryption. It stops someone who learns your passphrase from unlocking or making large sends through the dashboard or RPC. A backup that includes the authenticator should be kept as private as `wallet.json`. It does not stop someone who has both your wallet file and passphrase from decrypting the file with other tools, and anyone with write access to the datadir can delete `wallet_2fa.json`. Keep the passphrase strong and the datadir private.

**Lost phone:** use a recovery code. If you have no codes left, stop DogeGo and delete `wallet_2fa.json`; the wallet then unlocks with the passphrase only and you can set up 2FA again. The setup wizard's backup step for an existing encrypted wallet unlocks with the passphrase only, so it reports a 2FA error while 2FA is on; use Settings backup instead.

## Common workflows

| Goal | RPC / UI | Notes |
|------|----------|--------|
| New receive address | Automatic after a payment, or `getnewaddress`, Receive tab, `POST /api/wallet/address/new` | The Receive QR is the first unused HD receive key (`m/44'/3'/0'/0/0` until it is paid). A detected payment, including one still in the mempool, retires that key and shows the next derived address. A Dogecoin address hides its public key until that coin is spent, so the next payment lands on a key that is not yet on the chain. That narrows what a future quantum computer could attack. It is not a post-quantum signature. Those are the optional commitments on Send. **Generate** still issues one on demand. |
| Address labels | `setlabel`, `getaddressesbylabel`, Receive → Address book | Core-shaped `getaddressesbylabel` object keyed by address (`purpose`: `receive` or `send` for change); web inline edit via `POST /api/wallet/address/label` |
| List tracked addresses | `dogego_listwalletaddresses`, `GET /api/wallet/addresses` | Sorted receive → change → watch/cosigner/import |
| Balance | `getbalance`, `getbalances`, Overview | UTXO cache at chainActive |
| Send | `sendtoaddress`, `sendfrom`, `sendmany`, Send tab | Optional fee `options` object. Web Send has a **network fee picker** (Slow, Normal, Fast, Custom); see [Network fee on Send](#network-fee-on-send). On a fee-policy rejection it shows the node's reject reason plus a higher suggested rate. The smallest amount you can send is the **discard threshold** (default 0.01 DOGE, Core `-discardthreshold`); change below it goes to the fee. See [OPERATOR.md](OPERATOR.md) § Dust policy |
| Plain send (no PQ) | Send tab **Post-quantum** switch off, `POST /api/wallet/send` with **`pq_mode: "none"`** | Skips PQ Send, PQ Reveal, and the OP_RETURN commitment for that one send, even when PQ wallet flags are on |
| Coin control | Send tab → Advanced, `fundrawtransaction` `inputs` | Web `/api/wallet/utxos` lists wallet spend scripts: HD receive and change, plus keys imported from `wallet.dat` |
| PQ commitment output | `setwalletflag pq_commitments true` then `sendtoaddress` options `pqcommit` | Phase-1 OP_RETURN tag (`FLC1` / `DIL2` / `RCG4`) + 32-byte commitment; or `createrawtransaction` without wallet. Offline cert: **`dogego cert pq`** (format/carrier only; no production PQ safety claim) |
| PQ Send and PQ Reveal | `setwalletflag pq_carrier true` then `dogego_sendpqcarrier` or Send tab **PQ Send and PQ Reveal** | PQ Send moves the DOGE and locks coins in a script. PQ Reveal publishes the proof and returns those coins, minus a small fee. Sighash uses the **authorized input prevout** (BIP). Requires **`pq_carrier_enabled`**. Web: Settings → Wallet toggle; `POST /api/wallet/send` with **`pq_mode: "carrier"`**. Live probe: **`GET /api/core-pq-probe`**. Details: [PQ_CARRIER.md](PQ_CARRIER.md) |
| List coins | `listunspent` | `include_unsafe`, `avoid_reuse`, watch-only flags |
| Import WIF | `importprivkey` | Optional rescan |
| Watch address | `importaddress`, `importpubkey` | P2PKH / P2SH with redeem |
| Descriptors | `importdescriptors`, `listdescriptors`, `getdescriptorinfo` | Subset: pkh, sh(pkh/multi), cltv/csv sh |
| Fund raw tx | `fundrawtransaction` | Smart fee, change, lock unspents |
| Sign | `signrawtransactionwithwallet`, `signrawtransaction` | Unlock if encrypted. A locked wallet returns **-13** (`walletpassphrase` first), including for keys imported from `wallet.dat`. With 2FA on, transactions above the 2FA amount need `dogego_walletotp` first |
| Bump fee | `bumpfee`, `psbtbumpfee` | BIP125; auto from change or PSBT |
| PSBT | `walletcreatefundedpsbt`, `walletprocesspsbt` | BIP32 deriv paths; optional external signer via `signer_cmd` |
| Core migration | `dogego_importwalletdat` | Native BDB (unencrypted or encrypted via `passphrase`); returns pool metadata + **`keypool_hint`** + **`pool_unmatched_hint`** + **`keypool_refill_size`** when pool-only rows remain + **`pool_indices_replayed`** when HD replay succeeds; Core `dumpwallet` fallback; text dump import |
| Inspect before import | `dogego_probewalletdat` | Dry-run: `encrypted`, `encrypted_keys`, `pool_count`, `pool_pubkeys`, `pool_entries` (index+pubkey + `spends_key_matched`), `pool_keys_matched`, `pool_keys_unmatched`, `pool_unmatched_entries`, `pool_unmatched_hint`, `pool_index_min`/`pool_index_max`, `pool_indices_replayed` (false on probe; true after import when matched HD pubkeys replay), `needs_passphrase`, key/watch counts, `can_import` |
| External signer | `enumeratesigners`, `signerdisplayaddress` | Requires `signer_cmd` in config (e.g. HWI `--stdin`) |
| Rescan | `rescan` | SyncUtxo + block scan for scripts |
| Backup | `backupwallet`, Receive / Settings download | Copies `wallet.json`, including family, checks, multisig, and the authenticator when 2FA is on. Restore loads that file immediately; restart so balances rescan. `dumpwallet` is a separate WIF text dump |
| Simulate | `simulaterawtransaction` | Balance delta for raw hex txs |
| Write a Check | Wallet → Write a Check, `POST /api/wallet/checks` | Time-locked P2SH. Funding uses Send (`POST /api/wallet/send`), then `POST /api/wallet/checks/fund` stores the txid. Cash-out WIF stays with wallet secrets |
| Family Mode | Wallet → Family Mode, `GET /api/wallet/family/qr` | Member on `m/44'/3'/0'/3/index`. QR is a Dogecoin xprv for DogecoinWallet.org, derived only while unlocked |
| Accounting report | Wallet → Reports | Date range over `GET /api/wallet/txs`. Each row shows date, time, and timezone. Export CSV, JSON, or print |
| Multisig | Wallet → Multisig, `createmultisig`, `POST /api/wallet/multisig` | n-of-m P2SH, watch-imported. **Add my key** uses a receive pubkey from this wallet |

## Wallet tools

These four pages are in the dashboard Wallet group. Settings → Display & menu can show or hide each menu (`localStorage` key `dogego_nav_hidden`). Each has its own guide:

- **[Family Mode](FAMILY_MODE.md)** stores the member name and HD index only. The activation QR is a Dogecoin xprv (`dgpv` on mainnet) for DogecoinWallet.org, derived from `m/44'/3'/0'/3/index` while the wallet is unlocked.
- **[Write a Check](WRITE_A_CHECK.md)** creates a CLTV P2SH address (optional expiry returns the coins to this wallet). Creating it does not broadcast. Funding uses the normal Send path. The cash-out key is sealed with the other wallet secrets when the file is encrypted.
- **[Multisig](MULTISIG.md)** calls `createmultisig`, watch-imports the redeem script, and can jump to Send with that address. Spending still needs enough cosigner keys.
- **[Reports](REPORTS.md)** reads existing wallet history for a date range and exports CSV, JSON, or a printable page.

Shorter dashboard notes are also in [WEB_UI.md](WEB_UI.md).

## Network fee on Send

The Send tab (**New transaction**) has a fee picker under the amount. Slow, Normal, and Fast are fixed miner fees:

| Option | Miner fee |
|--------|-----------|
| **Slow** | 0.001 DOGE |
| **Normal** (default) | 0.01 DOGE |
| **Fast** | 0.1 DOGE |
| **Custom** | your own rate, from the node minimum up to 1 DOGE/kB |

- These three presets do not call `estimatesmartfee`. The wallet turns the chosen DOGE amount into a DOGE/kB rate for the estimated size, so the miner fee stays on that amount.
- The lowest allowed rate is this node's min relay fee (0.001 DOGE/kB on mainnet). A very large transaction cannot go under that rate, so Slow can be a little higher than 0.001 DOGE. The wallet maximum stays **1 DOGE/kB**. Custom uses a log scale between those two.
- The separate post-quantum reveal fee (0.01 DOGE) is not part of Slow, Normal, or Fast. The Send page notes it on its own when PQ Send is on.
- The chosen rate is sent as `fee_rate` (DOGE/kB) on `POST /api/wallet/send` for that transaction only. The wallet default (`settxfee`) does not change. The node refuses rates outside the minimum to maximum range with code **-8** before anything is signed.
- `GET /api/wallet/fee-options` returns the presets (`tiers` with `fee_doge`), `min_fee_rate`, `max_fee_rate`, `step_fee_rate`, and `min_relay_fee_rate` (dashboard PIN gate applies).
- On a fee-policy rejection (`mempool min fee not met`, `rate limited free transaction`, `insufficient fee` for a replacement), the error keeps the node's reject reason and suggests a rate above the one that failed, with a one-click **send again**. Other rejects (for example `absurdly-high-fee` or `txn-mempool-conflict`) show the reason only. Insufficient funds (**-6**) never suggests raising the fee.

## UTXO model

Balances and coin selection use the node’s **in-memory UTXO cache** synced to **chainActive**, not a separate wallet chain index. After long IBD or `invalidateblock`, run **`rescan`** if imports lag.

**Background history catch-up:** once contiguous stored bodies cover the header tip (or the remaining header gap is small), a loop indexes **`wallet.db`** over already-downloaded blocks in **4096-height** chunks (`StartWalletCatchUpLoop`). It does **not** wait for UTXO `ConnectBlock` catch-up: that is the Core/btcd/ltcd order (wallet first, then optional txindex/filters). It still yields while body download is far behind headers. Progress is **`wallet_index_height`** / **`MaxScanned`** (Overview Sync progress **Wallet** bar; light live summary keeps the field fresh during IBD). Manual **`rescan`** / **`POST /api/wallet/rescan`** still works for full or from-height rebuilds.

**Solo mining / many coinbases:** the web dashboard reads balance, history, and **Send coin control** from the UTXO cache (`/api/wallet`, `/api/wallet/txs`, `/api/wallet/utxos`) so it stays fast with hundreds of immature coinbases. Coin control matches all HD **SpendScripts**, not only the default address. The background solo miner (`mine=true`) includes mempool txs in each block so sends confirm without manual `generatetoaddress`. JSON-RPC **`getwalletinfo`**, **`getbalance`**, **`listunspent`**, **`listtransactions`**, and **`gettransaction`** use the UTXO-cache fast path; when **`wallet.db`** is indexed through the chain tip (**`dogego_wallet_scan_index_ok`** on **`getwalletinfo`**), **`listtransactions`** reads history from the scan index instead of walking every UTXO. When receive rows exist but the index lags tip, **`dogego_wallet_history_fast_path`** is set (history stays fast; rescan backfills fee/hex). Fresh wallets without scan rows expose **`dogego_wallet_listtransactions_utxo_walk`** until the first rescan builds **`wallet.db`** receive history (slow with many solo-miner coinbases); **`dogego_wallet_listtransactions_scan_pending`** is set while rescan runs before the first receive rows, and the History tab defers heavy **`listtransactions`** until the index is ready (>64 UTXOs). **`dogego_wallet_history_deferred`** and **`dogego_wallet_history_defer_reason`** on **`getwalletinfo`** mirror **`GET /api/wallet/txs`** defer (`ibd_active`, `connect_lag`, `scan_building`). Confirmed send **`fee`** and **`hex`** are stored in **`wallet.db`** at broadcast and block scan (compact tx index). Run **`rescan`** (JSON-RPC) or **`POST /api/wallet/rescan`** (Settings → Wallet) to backfill older history; **`getwalletinfo`** reports **`wallet_index_height`**, **`needs_rescan`**, and **`scanning`** when scan metadata is wired. See [OPERATOR.md](OPERATOR.md) § Sync speed & validation and [WEB_UI.md](WEB_UI.md) § Overview. The Docs tab Features section wallet probe surfaces `spendable_utxo_count`, index lag, and rescan hints from `getwalletinfo` when RPC is wired.

## PSBT

- Legacy transactions only (no witness in mempool admission).
- HD keys include **BIP32 derivation paths** in PSBT fields (`walletcreatefundedpsbt` / `walletprocesspsbt`).
- When `signer_cmd` is set, `walletprocesspsbt` with `sign=true` also forwards the PSBT to the external signer after local signing (signer failures return RPC errors; HWI subprocess respects a 120s timeout). The wallet probe may complete the PSBT with local keys and set **`hardware_psbt_hint`** noting that HWI `signpsbt` was not exercised.
- **Receive keypool:** `keypoolrefill` fills receive+change **up to** `newsize`. The address on Receive is the first unpaid receive key. A payment to it (mempool or a confirmed coin) retires that key and the page shows the next derived address. `getaccountaddress` still peeks without issuing. A confirmed receive to a still-pooled address removes that index and may top up via the half-target watermark. Reusing one address forever is avoided on purpose. A Dogecoin address hides its public key until that coin is spent, so each new receive address keeps the next payment on a key that is not yet on the chain. That narrows what a future quantum computer could attack. It is not a post-quantum signature.
- `descriptorprocesspsbt` is an alias for `walletprocesspsbt`.

## External signer config

```json
{
  "signer_cmd": "python hwi.py --chain dogecoin --stdin",
  "core_rpc_addr": "127.0.0.1:22555",
  "core_rpc_user": "rpcuser",
  "core_rpc_password": "rpcpass"
}
```

Unlock the Core wallet before `dogego_importwalletdat` with `via_core_rpc`.

## Core wallet.dat migration

1. **Probe** (no import): `dogego_probewalletdat /path/to/wallet.dat` - returns `is_bdb`, `encrypted`, `key_count`, `encrypted_keys`, `watch_count`, `pool_count`, `pool_pubkeys`, `pool_entries` (with `spends_key_matched` when applicable), `pool_keys_matched`, `pool_keys_unmatched`, `pool_unmatched_entries`, `pool_unmatched_hint`, `pool_index_min`/`pool_index_max`, `pool_indices_replayed`, `needs_passphrase`, `can_import`, `hint`. When a built-in HD wallet is wired, also returns **`hd_keypool_core_index`** and **`pool_core_indices_stored`** from `wallet.json`.
2. **Import** (auto): `dogego_importwalletdat /path/to/wallet.dat` - tries native BDB read first, then Core `dumpwallet` when `core_rpc_addr` is set. Native import may return **`pool_count`**, **`pool_entries`**, **`pool_keys_matched`/`pool_keys_unmatched`**, **`pool_unmatched_entries`**, **`pool_unmatched_hint`**, **`pool_indices_replayed`** (true when `wallet/pool_replay.go` reserves matched HD receive pubkeys, scanning up to 2000 BIP44 indices), **`pool_core_indices_stored`**, **`keypool_refill_size`**, **`keypool_hint`**, and **`pool_index_min`/`pool_index_max`** when Core keypool entries are present; spend keys import via `ckey`/`key` and HD wallets run **`keypoolrefill`** (Core pool indices persist in **`hd_keypool_core_index`**).
3. **Force native:** `dogego_importwalletdat wallet.dat '{"native_bdb":true}'`
4. **Encrypted native:** `dogego_importwalletdat wallet.dat '{"passphrase":"…"}'` - decrypts **`ckey`** and **`walletdescriptorckey`** records with the wallet passphrase (Core `CCrypter` scheme: SHA512 master-key derivation + AES-256-CBC). No Core process required.
5. **Force Core:** `dogego_importwalletdat wallet.dat '{"via_core_rpc":true}'`
6. **Web UI:** Receive tab → **Core wallet.dat** card - path, optional **wallet passphrase** (encrypted files), probe + import (`POST /api/wallet/probe-walletdat`, `POST /api/wallet/import` with `type: "walletdat"`, optional `passphrase`).

Spend keys from that file are stored in this wallet. `dumpprivkey` on one of those addresses works after `walletpassphrase`. While the wallet is encrypted and locked, `dumpprivkey`, `signrawtransactionwithwallet`, and `sendtoaddress` return **-13** and the text `Error: Please enter the wallet passphrase with walletpassphrase first.` They do not claim the key is missing. A Core pool pubkey that never had a spend key still has no private key to show or spend.

Offline certification: `dogego cert wallet-migration` (wallet.dat only) or **`dogego cert wallet-import`** (BIP39/BIP38 + signer + wallet.dat; mirrors `scripts/wallet_import_cert.ps1`). `scripts/wallet_migration_cert.ps1` is included in the import cert bundle. Optional live file probe/import: `-wallet-dat PATH` / `DOGEGO_WALLET_DAT`, `-passphrase` / `DOGEGO_WALLET_DAT_PASSPHRASE`, and `-live-import` against a running DogeGo JSON-RPC node. Weekly dogego-live readiness can require this fixture with `dogego cert weekly -require-wallet-dat` or `DOGEGO_WALLET_DAT_REQUIRED=1`; the weekly gate runs the RPC import path. Offline go tests also build synthetic Core-shaped `wallet.dat` fixtures (`wallet/bdb/fixture.go`, `wallet/corewallet/fixture.go`) for probe → extract → import E2E without Core installed.

### Pool-only rows (`pool_keys_unmatched`)

Core may keep pubkeys in the BDB **pool** before they are issued as spend keys. DogeGo’s native reader imports spend keys from `ckey`/`key` records only. When a pool pubkey has **no** matching spend key in wallet.dat, it appears as **`pool_keys_unmatched`** with **`pool_unmatched_entries`** and **`pool_unmatched_hint`** on probe/import - a pool row holds only the public key, so neither DogeGo nor Core can recover the private key from it. Native import may return **`keypool_refill_size`** when pool-only rows remain (tops up HD receive keys via **`keypoolrefill`**). Matched pool rows whose pubkeys map to your HD receive chain may set **`pool_indices_replayed: true`** on import via `wallet/pool_replay.go`. After migration, run **`keypoolrefill`** on an HD wallet to top up fresh receive keys. **`getaddressinfo`** and **`validateaddress`** report **`iskeypool`** for unused HD receive keypool entries and **`hd_keypool_core_index`** when a Core pool index was stored for that address; **`dogego_listwalletaddresses`** and the Receive address book expose the same fields.

## Post-quantum wallet flags

Two optional flags on the built-in wallet (persisted in `wallet.json`, exposed on **`getwalletinfo`** and **`GET /api/wallet`**):

| Flag | RPC | Web UI | Purpose |
|------|-----|--------|---------|
| **`pq_commitments`** | `setwalletflag pq_commitments true/false` | Settings → Wallet; **`POST /api/wallet/flags`** `{ "pq_commitments_enabled": true }` | Attach FLC1/DIL2/RCG4 OP_RETURN commitment on sends (`sendtoaddress` `pqcommit` option) |
| **`pq_carrier`** | `setwalletflag pq_carrier true/false` | Settings → Wallet; **`POST /api/wallet/flags`** `{ "pq_carrier_enabled": true }` | Enable PQ Send and PQ Reveal (`dogego_createpqcarrier`, `dogego_sendpqcarrier`) and the Send tab mode of the same name |

Verifier-side: **`dogego_verifypqcommitment`**, **`dogego_verifypqcarrier`** (TX_C + TX_R; `pk_script_hex` optional when prevout is on this node), offline **`dogego cert pq`**, live **`GET /api/core-pq-probe`**. History and BlockStep classify OP_RETURN and carrier sends (Quantum filter / PQ chips). **Not consensus-enforced**; no production PQ safety claim. See [PQ_CARRIER.md](PQ_CARRIER.md).

## Roadmap

Full workflow pages with examples: **ROADMAP.md → Phase 12**. Encrypted `wallet.dat` (legacy **`ckey`** and descriptor-only **`walletdescriptorckey`**) imports natively when you pass `options.passphrase`; `via_core_rpc` remains available as a fallback when Core is running side-by-side.
