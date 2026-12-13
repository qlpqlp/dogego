# DogeGo operator notes

DogeGo is beta node software. Please run it live on testnet or mainnet, try the workflows you care about, and report what needs tuning so we can improve it together. Mainnet consensus rules follow Dogecoin Core (no protocol forks).

## Data layout

Per network under your datadir:

| Path | Purpose |
|------|---------|
| `mainnet/` or `testnet/` | Chain-specific data |
| `headers/` + `headers_sync.json` | Header journal (segment layout: `headers/seg/*.bin`, `headers/manifest.json`; legacy `headers.bin` migrates on open) |
| `headers_aux.bin` | AuxPoW sidecar (when used) |
| `rawblocks/` | Downloaded block payloads |
| `banlist.json` | Persistent `setban` entries |
| `misbehavior_scores.json` | Pre-ban misbehavior scores |
| `learned_addrs.json` | Addrbook v2 |
| `block_peer_scores.json` | Block download peer scoring |
| `debug.log` | Optional Core-style detailed log (`-debug` / `debuglevel`; rotates to `debug.log.1`) |
| `dogecoinconf.json` | Merged config (includes persisted `addnode`, RPC, sync knobs) |
| `indexes/db/` | Shared Pebble index (tx / addr / compact filters). Optional; disable tx index with `no_tx_index`. Legacy `indexes/tx/` files are upgraded into this DB. |

DogeGo uses **native storage only** - it does not read Dogecoin Core `blocks/` or `chainstate/`. Migrate by syncing from the network (or copy DogeGo’s own `headers.bin` / `rawblocks/` trees between machines).

## Mainnet

| Topic | Guidance |
|--------|----------|
| Network | `"network": "mainnet"` (or `-network mainnet`). Inbound P2P **22556** (override with `"port"`), JSON-RPC **22555**, magic `c0 c0 c0 c0`. |
| Discovery | DNS seeds **`seed.dogego.org` and `seed.thedogego.org` first**, then `seed.multidoge.org`, `seed2.multidoge.org`, `seed.dogecoin.org`, plus fixed seeds from Core `chainparamsseeds.h`. If DNS lookup fails (common on some networks), DogeGo continues with fixed seeds only. CLI **`-dnsseed=0`** or `"dnsseed_lookup": false` skips DNS entirely (Core `-dnsseed`). |
| Wallet | Built-in `wallet.json` under `mainnet/` (BIP44 `m/44'/3'/…`, same as Core). Use `-nowallet` to disable. |
| Sync | Full node needs `rawblocks/` + optional tx index; wallet balances use the in-memory **UTXO cache** (`rescan` calls `SyncUtxo`). |

## SPV mode

- Profile **SPV + wallet** (or `-mode spv` / `FullNode=false`): headers sync without storing `rawblocks/`.
- With wallet enabled, DogeGo builds a **BIP37 bloom filter** from watched scripts, sends `filterload` to `NODE_BLOOM` peers, requests `MSG_FILTERED_BLOCK`, and ingests matched txs into wallet history. Peers without bloom still work for headers; BIP157 compact filters are preferred when advertised.
- Full-node DogeGo advertises `NODE_BLOOM` so libdogecoin / Core SPV clients can sync against it the same way.

## Wallet encryption

- `encryptwallet "passphrase"` - encrypts spend keys in `wallet.json` and locks the wallet.
- After encrypting, restart and run `walletpassphrase "passphrase" 600` before `sendtoaddress` / `dumpprivkey`. That includes keys imported from a Core `wallet.dat`. A locked wallet returns error **-13** and asks for `walletpassphrase` first.
- Optional wallet 2FA (TOTP, Settings → Wallet): unlock becomes `walletpassphrase "passphrase" 600 "123456"`, and transactions above the 2FA amount (plus `dumpprivkey` / `dumpwallet` / `backupwallet`) need `dogego_walletotp "123456"` within the previous 2 minutes (one approval per transaction). State is `<datadir>/<network>/wallet_2fa.json`; a backup download includes it when 2FA is on. Deleting the sidecar with the node stopped turns 2FA off. See [WALLET.md](WALLET.md#two-factor-authentication-totp).
- `walletlock` clears keys from memory; timeout auto-locks in the background.
- Format is **not** Core `wallet.dat` on disk; back up `wallet.json` on encrypted media.
- **Receive tab backup reminder:** the dashboard prompts you to download `wallet.json` when no backup was saved in this browser for **30 days** (`localStorage` key **`dogego_backup_last_download`**). **Dismiss 30 days** snoozes the banner. Download and restore live on **Receive → Backup** (next to Address book) and **Settings → Wallet → Backup & restore**. The file is sent only to this browser and is not shown on screen. It includes family members, checks, multisig, and the authenticator when 2FA is on. Restore loads that wallet immediately and keeps a safety copy; restart so balances rescan. Encrypt with Settings → Wallet or `encryptwallet`.
- **Migrating from Core:** probe with `dogego_probewalletdat` (includes `pool_count`, `pool_pubkeys`, `pool_entries` with `spends_key_matched`, `pool_keys_matched`/`pool_keys_unmatched`, `pool_unmatched_entries`, `pool_unmatched_hint`, `pool_index_min`/`pool_index_max`, `pool_indices_replayed` for Core keypool entries), import with `dogego_importwalletdat` (native BDB; returns **`keypool_hint`**, **`keypool_refill_size`** when pool-only rows remain, and **`pool_indices_replayed`** when matched HD receive pubkeys replay on import; encrypted wallets accept `options.passphrase`). Configure `core_rpc_addr` in Settings → Advanced for Core `dumpwallet` fallback. See [WALLET.md](WALLET.md), **Core wallet.dat keypool** below, and `dogego cert wallet-migration`.

## Core wallet.dat keypool (migration)

Core Berkeley DB `wallet.dat` files may contain pre-generated **pool** pubkeys (separate from issued spend keys). DogeGo reports pool metadata on probe and import; HD keypool lives in `wallet.json`, not Core’s on-disk pool file.

| Field | Meaning |
|-------|---------|
| `pool_keys_matched` | Pool pubkey also appears as a spend key (`ckey`/`key`) in wallet.dat - imports with the key |
| `pool_keys_unmatched` | **Pool-only** pubkeys with no spend key in wallet.dat - private key material is not in the BDB extract; DogeGo cannot recover these keys |
| `pool_unmatched_entries` / `pool_unmatched_hint` | The pool-only rows and operator guidance shown on probe/import |
| `pool_indices_replayed` | `true` after native import when `wallet/pool_replay.go` reserved matched BIP44 receive pubkeys into `hd_keypool` (always `false` on probe-only) |
| `pool_core_indices_stored` / `hd_keypool_core_index` | Core pool index numbers stored for matched HD receive keys in `wallet.json` |
| `pool_index_min` / `pool_index_max` | Core pool index range from BDB |
| `keypool_refill_size` | Import requested this HD `keypoolrefill` size because pool-only rows remained |
| `keypool_hint` | Operator guidance when pool entries are present |
| `iskeypool` / `hd_keypool_core_index` | Per-address keypool metadata on **`getaddressinfo`**, **`validateaddress`**, and **`dogego_listwalletaddresses`** (Receive address book); **`GET /api/core-wallet-probe`** reports **`address_book_keypool_count`** / **`address_book_core_pool_indices_stored`** |

**Recommended workflow:** probe first (`dogego_probewalletdat`, Receive tab, or `GET /api/core-wallet-probe` when `DOGEGO_WALLET_DAT` is set), then `dogego_importwalletdat`. If `pool_keys_unmatched` > 0, follow `pool_unmatched_hint`; import will top up fresh HD receive keys and may return **`keypool_refill_size`**. Pool-only rows are expected and do not mean import failed. Certification: **`dogego cert wallet-import`** (offline superset) or **`dogego cert wallet-migration`** (`-offline-only` for fixtures only; `-wallet-dat`, optional `-live-probe` / `-live-import` on dogego-live).

## Mining

DogeGo mines **inside the node**. You do not install a separate miner. The same `dogego` binary hashes Dogecoin **scrypt(1024,1,1)** on this PC.

### How to turn it on

1. Wizard or **Settings → Mining**: enable `mine`. Reboot testnet defaults on; mainnet is opt-in.
2. A valid `miningaddress` (P2PKH for this network) is the coinbase payout, including when the wallet is enabled. Leave it empty to pay the built-in wallet receive address. The console log and the Mining card name which address is in use.
3. Optional **Prefer GPU** (`gpuminer`): Windows uses OpenCL when `OpenCL.dll` is present; otherwise every CPU core hashes. The GPU work buffers (about 512 MB at 2048 threads) are created once and kept until the node exits. An integrated GPU takes them from system RAM, where they count against the node's RAM ceiling. macOS and Linux builds do not include in-process OpenCL mining. The switch still runs the CPU hasher there.
4. Start or stop mining for this run from **Settings → Services (this run)** (no restart). Save **Enable mining** in Settings → Mining to keep it after restart.

### How it works

About every 15 seconds (or when a wallet send hits the mempool) the node builds a block template: coinbase plus mempool transactions, same selection as `getblocktemplate`.

- **Reboot testnet** (and early pre-AuxPoW heights): it mines the Dogecoin header directly. Min-difficulty means a normal PC finds blocks and can confirm its own sends.
- **Mainnet** (height 371,337 and after): Dogecoin requires **AuxPoW**. DogeGo still solos on this PC. It builds a throwaway parent header whose coinbase commits to the Dogecoin block (`fabe'mm'` merge-mining tag), hashes that parent with scrypt against the Dogecoin target, and submits a valid AuxPoW. No Litecoin node and no extra miner. Pools can still use `createauxblock` / `submitauxblock` if you point external merge-mining software at RPC.

Mining stays **off** until the node has downloaded the full chain and is at the network tip (same idea as Core refusing templates during download). If mining is already running and the node falls behind the tip, it **stops**. **Settings → Services** shows *waiting* until sync finishes, then hashing starts on its own.

`generatetoaddress` is CPU-only and only for legacy (pre-AuxPoW) heights. Use `mine` for day-to-day solo.

### Windows, macOS, and Linux builds

Default node builds use `CGO_ENABLED=0` and run on all three.

- macOS system tray and the single-instance lock use AppKit, so those builds need CGO. A `CGO_ENABLED=0` macOS binary still runs the node and dashboard, without a tray.
- Raccoon-G (`RCG4`) needs `CGO_ENABLED=1` and `-tags raccoon_g` plus libgmp and libmpfr. Falcon and Dilithium, used for the default post-quantum send, stay pure Go. Falcon is classic compressed Falcon-512, the encoding the explorer checks. See [PQ_CARRIER.md](PQ_CARRIER.md).
- Auto `process_ram_mb` reads host RAM on Windows, Linux, and macOS. On macOS the memory governor uses the Go runtime's accounted memory. True resident size needs libproc, which the default CGO-off build does not link.
- Dual mainnet + testnet drops `addnode` entries whose port is the other network's default (22556 vs 44556). The two processes are separate OS processes. They share one machine RAM budget through `dogego_membudget.json` in the data folder. A stopped process drops out as soon as it exits (a hung one after about a minute), and the one still running can use the spare. An explicit `process_ram_mb` is still the ceiling you asked for, and it is lowered when the live processes together would pass the machine budget. It is never lowered under what a process needs to keep working: the memory it cannot spill to disk (everything except the coin cache and block bodies waiting to be written; for example the Pebble block cache and GPU mining buffers) plus a quarter of working room. On an 8 GB machine two nodes can therefore use more than the 35% budget together. The log then says the process is `held above its share`.

### Using mined coins

- History shows mining rewards. On testnet, coinbase outputs need about **240 confirmations** before they are spendable (immature balance is on the Send card).
- Each mined block includes mempool transactions, so wallet sends confirm without calling `generatetoaddress`.
- Wallet balance and Send coin control read the in-memory UTXO cache. If History looks empty after a long mining run, use **Settings → Wallet → Rescan**. See [WALLET.md](WALLET.md) and [WEB_UI.md](WEB_UI.md).

**External signer (HWI):** set `signer_cmd` in `dogecoinconf.json`. Native USB/HID without HWI is not supported. See [WALLET.md](WALLET.md).

## Web dashboard & setup wizard

- Default dashboard: **`http://localhost:2013/`** (`webui` in config) - use **`localhost`** (not `127.0.0.1`) when you want optional **device biometrics / WebAuthn**. `"webui": "127.0.0.1:2013"` still works without biometrics; local HTTPS certs include both names.
- First run without `datadir`: **setup wizard** on the same port - last step has **Save** and **Save & start node** (green); starting the node opens the dashboard **in the same browser tab**, not a new window.
- **Login autostart:** set `"autostart": "login"` in `dogecoinconf.json` (or enable on the wizard finish step / **Settings → Interface**). DogeGo registers per-user OS sign-in startup without a privileged install: Windows Task Scheduler (HKCU Run fallback), Linux `systemctl --user` (XDG `.desktop` fallback), macOS LaunchAgent. Runs `dogego node -nobrowser` with your saved config - chain data stays in `datadir`. Headless Linux may need `loginctl enable-linger $USER`. Status: `GET /api/autostart`, Settings hint line, or **`dogego cert autostart`** (add `-json` for machine-readable output; `-conf PATH` to check a specific config file).
- Tab reference (Overview, Send, Explorer, Mempool, Settings, …): **[WEB_UI.md](WEB_UI.md)**.

## RPC and web UI security

- Bind RPC to **loopback** (`127.0.0.1`) and the web dashboard to **`localhost`** (default) or `127.0.0.1` unless you deliberately expose them.
- Enable `rpc_user` / `rpc_password` or `rpc_cookie` in `dogecoinconf.json`.
- For **remote** JSON-RPC (miners, LAN tools): set both a non-loopback bind **and** allowlist, same as Core `-rpcbind` + `-rpcallowip`. Example: `"rpc": "0.0.0.0:22555"` plus `"rpcallowip": ["192.168.1.0/24"]` (and auth). `rpcallowip` alone does **not** rebind off loopback.
- Add `rpcallowip` entries (JSON array) only if RPC must accept non-loopback clients, e.g. `"rpcallowip": ["192.168.1.0/24"]`. Loopback is always allowed.
- Optional `rpcwhitelist` limits callable methods when set, e.g. `"rpcwhitelist": ["getblockchaininfo", "getpeerinfo", "getmempoolinfo"]` (`ping` / `help` / `uptime` / `getrpcinfo` always allowed).
- Optional `"rpclimit": 600` caps JSON-RPC POSTs per client IP per minute; `"rpcauthmaxfail": 30` limits failed Basic auth attempts (default **30** when auth is enabled; use **-1** to disable the auth-fail cap only).
- Do not expose unauthenticated RPC to the internet.

### TLS

**Optional native TLS** (TLS 1.2+) in `dogecoinconf.json` - set **both** paths for each listener you want encrypted:

| Keys | Listener |
|------|----------|
| `rpc_tls_cert`, `rpc_tls_key` | JSON-RPC (`rpc` address) |
| `webui_tls_cert`, `webui_tls_key` | Web dashboard (`webui` address) |

Use PEM files (e.g. from Let’s Encrypt). The dashboard opens `https://…` when `webui_tls_*` is set. Cleartext HTTP on the same port is redirected to HTTPS (308).

**Auto-generated local HTTPS** (development / loopback): set `webui_tls_local` and/or `rpc_tls_local` to generate a local CA and leaf certs under `{datadir}/tls/`. HTTP remains the default when these are off. To avoid browser warnings, set `local_tls_trust_ca=true` on startup or run `dogego tls trust-ca` (also available from Settings → Interface → Local HTTPS). See [SECURITY.md](SECURITY.md#local-https-optional).

**Disable TLS entirely** (DogeBox / first install without cert support): `dogego node -notls` or `DOGEGO_NO_TLS=1`. Skips wizard HTTPS, cert generation, and OS CA install.

**Recommended for production:** still run `dogego` on localhost and put **nginx**, **Caddy**, or **Traefik** in front with TLS, auth, and IP restrictions.

Example nginx location (illustrative):

```nginx
location / {
    proxy_pass http://127.0.0.1:22555/;
    proxy_set_header Authorization $http_authorization;
}
```

## Reboot testnet (first node / small network)

DogeGo’s default **`network": "testnet"`** is the **rebooted** chain from parent `CTestNetParams` (new genesis, P2P magic `fd d4 dc e1`, port **44556** - same port number as legacy testnet3, **different chain**).

| Topic | Guidance |
|--------|----------|
| First node | `mine=true`, wallet or `miningaddress`, `p2p_connectivity=both`. Node enters **solo founder** mode if seeds time out, mines locally, and still runs **listen + outbound** when multi-peer mode is enabled. |
| Second node | `"addnode": ["FOUNDER_HOST:44556"]` in `dogecoinconf.json` (or `peer=` for one-shot). Founder should forward **44556** if on the public internet. |
| Discovery | Built-in DNS seeds **`tseed.dogego.org` and `tseed.thedogego.org` first** (DogeGo reboot-testnet full nodes, for quick peer discovery), then optional extra **`dnsseed`** hostnames in `dogecoinconf.json`, then Core fixed seeds from `chainparamsseeds.h`. Growth is also **addnode**, inbound connect, and **`getaddr`**. |
| Datadir | Use a **fresh** `testnet/` folder; do not reuse old testnet3 `blocks/` / `chainstate/`. After **consensus param** changes (Digishield/min-diff/subsidy from block 1), wipe `testnet/` or peers must run the same build. |

### Founder checklist (solo first node)

Use this when you are the **first** operator on reboot testnet (no peers yet) or when standing up a small private test network.

1. **Fresh datadir** - empty `testnet/` under your `datadir` (or let the setup wizard create one). Never point at legacy testnet3 chain folders.
2. **Config** - `network=testnet`, `mine=true`, wallet enabled (wizard default), `p2p_connectivity=both` so the node listens on **44556** and still makes outbound attempts. The setup wizard **Finish** step runs the same founder checks as `dogego cert founder` (`POST /api/setup/founder-preflight`).
3. **Start** - `dogego node` (wizard **Save & start node**) or `dogego node -datadir DIR -nobrowser`. Logs should show **solo founder** / local mining when seeds time out.
4. **Verify** - `getblockchaininfo`: `blocks` increases; dashboard **Overview** shows tip advancing. Mining rewards credit the built-in wallet (History → Mining). Features → **Founder probe** or `GET /api/core-founder-probe` when the node is running.
5. **Share peer** - give joiners your reachable host as `HOST:44556` (forward TCP **44556** on routers/firewalls for public founders).
6. **Joiners** - they usually need no manual peer: DNS hits **`tseed.dogego.org` and `tseed.thedogego.org` first**, then Core fixed seeds. For a private founder, still use `"addnode": ["HOST:44556"]` (or one-shot `-peer HOST:44556`). Growth is also inbound connects and **`getaddr`**.
7. **Optional extra DNS seed** - publish A/AAAA for your own hostname and set `"dnsseed": ["seed.example.com"]` (appended after `tseed.dogego.org` and `tseed.thedogego.org`) so installs can discover your founder without addnode.
8. **Optional autostart** - `"autostart": "login"` (wizard / Settings) so the node resumes after OS sign-in; verify with **`dogego cert autostart`** or Features → **OS login autostart** cert gate.
9. **After consensus upgrades** - wipe `testnet/` on every node or ensure all peers run the **same DogeGo build** (Digishield, min-diff, subsidy params must match).

**Example founder `dogecoinconf.json` (minimal):**

```json
{
  "network": "testnet",
  "datadir": "C:\\Users\\you\\dogego-data",
  "mine": true,
  "p2p_connectivity": "both",
  "rpc_cookie": true,
  "webui": "localhost:2013"
}
```

**Example joiner snippet:**

```json
{
  "network": "testnet",
  "datadir": "C:\\Users\\you\\dogego-joiner",
  "addnode": ["founder.example.com:44556"],
  "p2p_connectivity": "both"
}
```

**Certification** - offline gates: `dogego cert offline` (`scripts/ci_offline_gate.{ps1,sh}`). Milestone E standalone operator cert: **`dogego cert operator`** (consensus/store/node/rpc + field-evidence + wallet-import; `scripts/operator_workflow_cert.{ps1,sh}`). Wallet import (BIP39/BIP38 + signer + wallet.dat): **`dogego cert wallet-import`** (`scripts/wallet_import_cert.{ps1,sh}`). PQ format/carrier (optional): **`dogego cert pq`** (no production PQ safety claim; `scripts/pq_cert.{ps1,sh}`). Milestone A field evidence: **`dogego cert field-evidence`** (`scripts/field_evidence_cert.{ps1,sh}`; regen/auxpow export flags on PS1). Founder preflight: **`dogego cert founder`** (optional `-conf` / `-datadir`). Core **wallet.dat** live probe/import: **`dogego cert wallet-migration`** (optional `-offline-only` for fixtures; `-wallet-dat` / `-passphrase`; `-live-probe` / `-live-import` for RPC on a running node; `scripts/wallet_migration_cert.{ps1,sh}`; env `DOGEGO_WALLET_DAT` / `DOGEGO_WALLET_DAT_PASSPHRASE`). **dogego-live runner:** **`dogego cert provision`**, **`dogego cert preflight`**, **`dogego cert weekly`**, then **`dogego cert enable-weekly -require-wallet-dat`** (sets `DOGEGO_SCHEDULED_WEEKLY_LIVE` and optional `DOGEGO_WALLET_DAT_REQUIRED` via `gh`). One-shot bootstrap: **`dogego cert provision -preflight -run-setup -mine-bootstrap`** (or `ci_runner_provision_checklist.ps1 -RunPreflight -RunSetup`). Reboot testnet Core parity bootstrap (Milestone D): **`dogego cert setup-parity`** (optional `-mine-bootstrap`; mirrors `scripts/setup_reboottestnet_core_parity.ps1`). Prepared runners can run `dogego cert weekly -require-wallet-dat` or dispatch `dogego.yml` with `require_wallet_dat=true`. Full scheduled weekly bundle: **`dogego cert weekly-live`** (mirrors `ci_scheduled_weekly_live.ps1`; optional `-include-long-soak`; **`-skip-scripts`** for preflight-only smoke). Milestone B multi-hour soak: **`dogego cert live-soak`** (mirrors `ci_milestone_b_full_gate.ps1`). Reboot testnet E2E (optional): `scripts/core_e2e_reboottestnet_runbook.ps1` (includes **BIP152 HB** via `core_bip152_probe.ps1`) when Core is side-by-side. Full dogego-live sequence: [CORE_SIDE_BY_SIDE_WORKFLOWS.md](CORE_SIDE_BY_SIDE_WORKFLOWS.md) workflow 10.

## P2P connectivity

- **`p2p_connectivity`**: `both` (default), `classic` (inbound listen + outbound), or `cgnat` (outbound-only).
- **`maxoutbound`**: default **12** (includes primary sync peer); raise for faster block download (cap 32). **`block_sync_workers`**: parallel block-assist TCP sessions (0 = derive from `maxoutbound`, max 24).
- Use **`addnode`** for known-good peers when header sync stalls on dead scored peers.

## Custom P2P and DGR ports

Same idea as Dogecoin Core **`-port`**: you may change the TCP port DogeGo **listens on** and **advertises** to peers. Outbound dials still go to **each peer's advertised port** (usually the network default from DNS seeds / addr gossip).

| Setting | Config key | Default | Where to set |
|---------|------------|---------|--------------|
| Dogecoin P2P TCP | `"port"` | **22556** mainnet / **44556** testnet | Setup wizard → Network → Optional ports; Settings → P2P; `dogecoinconf.json` |
| Public IP to advertise | `"externalip"` | (none) | Settings → P2P; pair with a router forward of **your** P2P TCP port |
| DGR QUIC UDP | `"dogego_relay_cgnat.relay_port"` + `"listen"` | **24433** / `:24433` | Setup wizard → Optional ports; Settings → P2P → DogeGo relay; `dogecoinconf.json` |

**Example** (listen on TCP 23456, advertise a manual public IP, DGR on UDP 25000):

```json
{
  "port": 23456,
  "externalip": "203.0.113.10",
  "p2p_connectivity": "both",
  "upnp": "auto",
  "dogego_relay_cgnat": {
    "enabled": true,
    "inbound_relay": true,
    "listen": ":25000",
    "relay_port": 25000
  }
}
```

**Port forward checklist**

1. **P2P inbound:** forward **TCP** `port` (or the network default) on the router to this machine. With `"upnp": "auto"` DogeGo tries UPnP/NAT-PMP for that TCP port.
2. **Tell peers your address:** set `"externalip"` when you already forwarded manually, or rely on UPnP/`version`/`addr` gossip. Peers store `IP:port` from your advertise messages - they do **not** assume 22556 if you announced another port.
3. **DNS seeds** still return hosts expected on the **network default** port. A custom-port node is found via gossip, `addnode`, or LAN pairing - not seed defaults.
4. **DGR operator:** forward **UDP** `relay_port` (and keep `listen` as `:<relay_port>` unless you bind a specific interface). Clients dial that UDP port; no inbound forward needed on CGNAT clients.
5. **Restart** after changing ports. Firewall rules (`firewall=auto`) follow the configured P2P TCP port and DGR UDP port.

See also [DOGEGO_RELAY_CGNAT.md](DOGEGO_RELAY_CGNAT.md) and Settings help text for `port` / DGR fields.

## Pair two PCs on the same home LAN

DNS seeds and public IP port-forwarding **do not** reliably discover two DogeGo nodes on the **same router** (both PCs share one public IP). Use each machine's **LAN IPv4** and **this node's P2P port** (Settings → P2P → `port`, or network default):

| Network | Default P2P port (override with `"port"`) |
|---------|----------|
| Reboot testnet (`network=testnet`) | **44556** |
| Mainnet | **22556** |

**On each PC:**

1. Open **Settings → P2P → Pair with another PC on your LAN** (or `GET /api/lan-peer-hint` / `scripts/lan_peer_pair.ps1 -ShowHint`).
2. Copy **Share this target** (e.g. `192.168.1.10:44556`) and give it to the other operator.
3. On the other PC, enter that PC's LAN IP in **Other PC LAN IP** and click **Add peer now** (runs `addnode HOST:PORT add`), or use Console:

```json
{"method":"addnode","params":["192.168.1.10:44556","add"]}
```

4. **Mutual pairing** - repeat on the first PC with the second PC's LAN target so both nodes dial each other.
5. Verify with `getconnectioncount` / `getpeerinfo` or Overview → Network.

**PowerShell helper:** `scripts/lan_peer_pair.ps1 -OtherHost 192.168.1.214` (adds default port from config). `-Mutual` prints the reverse command for the other machine.

**Firewall:** allow inbound TCP on the P2P port on each PC (Windows Defender Firewall → allow `dogego.exe` or the port).

**Remote dashboard (optional):** to view Analytics from another PC on your LAN, set `"webui": "0.0.0.0:2013"`, enable **`webui_remote_auth`** and a dashboard PIN in Settings → Interface, then open `http://LAN_IP:2013` and unlock.

**Do not** use the router's public IP as `addnode` when both nodes are on the LAN - the forward rule typically reaches only one host.
- Optional **`dnsseed`**: JSON array of hostnames (A/AAAA → default network port), e.g. `"dnsseed": ["seed.mytestnet.example"]` for a founder-run DNS seed on reboot testnet.
- **`maxorphantx`**: orphan pool cap (default 100, max 1000).
- **BIP152 compact blocks (v1):** `sendcmpct` negotiates high-bandwidth mode with up to **3** persistent peers; `getpeerinfo` exposes **`bip152_hb_to`** / **`bip152_hb_from`**. AuxPoW blocks (all current mainnet blocks) use `cmpctblock` as well; the header carries the `CAuxPow` blob exactly as Core serializes `CBlockHeader`. Probe: `.\scripts\core_bip152_probe.ps1` or Features → BIP152 card (`GET /api/core-bip152-probe`). Offline AuxPoW/cmpct edges: **`dogego cert bip152-soak`** (default `-skip-live`). Optional live timed soak: `dogego cert bip152-soak -skip-live=false` (Windows) or `.\scripts\bip152_live_soak_gate.ps1` / `$env:DOGEGO_BIP152_LIVE_SOAK = "1"` in `core_operator_workflow_cert.ps1` (optional `-RequireRelayActivity` / `DOGEGO_BIP152_SOAK_REQUIRE_RELAY=1`). Go probe is soft on peers-without-HB (notes only); PS1 soak may require HB when not IBD.
- **Protocol lock (solo):** DogeGo does not require Dogecoin Core. Verify buried/BIP9 deployment active-state and getblockchaininfo softforks at tip with `.\scripts\core_protocol_lock_probe.ps1` or `GET /api/core-compare` (`deployment.protocol_lock`). Runs automatically in `core_end_to_end_workflow.ps1` and when `$env:DOGEGO_IBD_SOAK = "1"` in `core_operator_workflow_cert.ps1`. Side-by-side vs Core uses the same checks when `core_rpc_addr` is set.
- **`maxmempool`**: mempool byte cap in MB (default 300; Core `-maxmempool`).
- **`dbcache`**: UTXO / chainstate working-set budget in MB (Core `-dbcache`; **0 = auto** from free RAM, also capped by a Linux cgroup memory limit). See [Sync speed & validation](#sync-speed--validation-mainnet).
- **`ibd_optimize`**: when not `false`, prioritizes headers/bodies during IBD (default on). See [Sync speed & validation](#sync-speed--validation-mainnet).
- **`mempoolexpiry`**: max transaction age in hours (default 24; Core `-mempoolexpiry`).
- **`persistmempool`**: when `false`, skip auto load/save of `dogego_mempool.json` (default `true`; `savemempool` / `loadmempool` RPC still work).
- **Dust policy** (same three options as Dogecoin Core 1.14.6+; see [Dust policy](#dust-policy)):
  - **`harddustlimit`**: outputs below this are non-standard and never relayed (koinu in JSON, default **100000** = 0.001 DOGE; CLI `-harddustlimit=0.001` in DOGE).
  - **`dustlimit`**: soft dust limit. Every spendable output below it adds this amount to the minimum relay fee (koinu in JSON, default **1000000** = 0.01 DOGE; CLI `-dustlimit=0.01`).
  - **`discardthreshold`**: wallet only. Sends below it are refused and smaller change is added to the fee (koinu in JSON, default **1000000** = 0.01 DOGE; CLI `-discardthreshold=0.01`). Must be at least `dustlimit`; startup fails otherwise, like Core.
- **`-reindex-chainstate`** (CLI only, full node): wipe the UTXO chainstate and rebuild it from the stored block bodies on disk, keeping blocks, headers and indexes (Core `-reindex-chainstate`). It is one-shot: an in-app restart does not repeat it. Without CLI access, create an empty file named `reindex-chainstate` in `<datadir>/<network>/` and restart.
- **`alertnotify`**: shell command when chain warnings change (Core `-alertnotify`). `%s` is replaced with the warning text, e.g. `"alertnotify": "powershell -Command \"Add-Content -Path alerts.log -Value %s\""` on Windows or `"alertnotify": "echo %s >> /var/log/dogego-alert.log"` on Unix. Notifications are suppressed during forward block IBD (same idea as Core skipping alerts until initial sync).

## Dust policy

DogeGo follows Dogecoin Core's dust rules, not Bitcoin Core's fee-based `-dustrelayfee` (Dogecoin Core has no such option).

| Option | CLI (DOGE) | `dogecoinconf.json` (koinu) | Default | Effect |
|--------|------------|-----------------------------|---------|--------|
| Hard dust limit | `-harddustlimit=0.001` | `"harddustlimit": 100000` | 0.001 DOGE | A spendable output below this makes the tx non-standard: reject `dust` (code -26). |
| Soft dust limit | `-dustlimit=0.01` | `"dustlimit": 1000000` | 0.01 DOGE | Each spendable output below this adds the limit to the required fee. A tx that pays less is rejected as `rate limited free transaction`. |
| Discard threshold | `-discardthreshold=0.01` | `"discardthreshold": 1000000` | 0.01 DOGE | Wallet only: `sendtoaddress` / `fundrawtransaction` refuse outputs below it (`Transaction amount too small`) and give smaller change to the fee instead of creating it. |

OP_RETURN outputs (including PQ commitments) are never dust. Example: sending **0.005 DOGE** is refused by the wallet; a hand-built tx with a 0.005 DOGE output must pay at least min relay fee + 0.01 DOGE to relay. CLI flags override the file. The same three fields are in **Settings → Mempool relay policy**; restart after saving.

## Live soak residue (operator-owned)

Offline Core-parity slices for BIP152, P2P eclipse-pressure, mempool DAG packages, BIP125 PaysForRBF descendant conflict fees, **submitpackage CPFP**, utxo.cache crash quarantine, keypool fill-to-target, operator-cert e2e (incl. PQ), and HWI mocksigner are **code-complete**. Remaining green gates need `dogego-live` or a long local soak:

| Gate | Command / script |
|------|------------------|
| BIP152 live HB | `dogego cert bip152-soak -skip-live=false` or `scripts/bip152_live_soak_gate.ps1` |
| Milestone D weekly-live 24/24 | `dogego cert weekly-live` (Core side-by-side on reboottestnet) |
| Milestone B multi-hour soak | `dogego cert live-soak` / `DOGEGO_SCHEDULED_LIVE_SOAK=1` |
| Workflow 10 | `dogego cert workflow10` (enable-weekly → provision → weekly-live → optional live-soak) |
| Disruptive mainnet reindex | Manual sign-off via operator reindex/prune scripts |

See [CORE_SIDE_BY_SIDE_WORKFLOWS.md](CORE_SIDE_BY_SIDE_WORKFLOWS.md) workflow 10 and [CORE_PARITY_GAPS.md](CORE_PARITY_GAPS.md).

## Sync speed & validation (mainnet)

DogeGo uses **headers-first IBD** like Core: headers in `headers.bin`, full blocks in `rawblocks/`, **chainActive** = contiguous bodies from genesis. On start, the node dials **fixed seeds immediately** and sends `getheaders` on the first handshake (DNS seeds resolve in the background). As soon as the header tip is ahead of stored bodies, a full node **getdata**s those blocks in parallel (MemeBlocks maybeFetch). After that, every live peer keeps polling `getheaders` about every 2 seconds (write-only, replies on the normal read loop) and unknown block `inv` triggers another `getheaders` so mining always sees the latest headers. Near-tip announced blocks are fetched immediately; far-ahead IBD hashes still fill from the contiguous hole. SPV stays headers-only. Mining stays off until the node is at the network tip, but header and body fetch stay live so that happens as fast as possible.

| Setting | Effect |
|---------|--------|
| **`assumevalid`** | Core `-assumevalid` analogue. Empty = mainnet default block at height **6,205,500** (`7e14298a8eb27f7ab35b5c2855efe329a4e11f5b5b5f07b27fda656781b26537`, block time 2026-05-13 23:58:06 UTC). Script checks are skipped on older buried blocks. Dogecoin Core 1.14.9 stops at height 5,050,000; DogeGo's default is later because DogeGo shipped in 2026. `"0"` = verify every script (slowest, safest). Custom hash = trust that block and ancestors on your header chain. |
| **`checkpoints`** | Core `-checkpoints` analogue (default **on**). Verifies block hashes at Core `mapCheckpoints` heights during header sync (genesis, 104679, 145000, …). Set `"checkpoints": false` only for debugging. |
| **`ibd_optimize`** | Default **on**. Core-style IBD focus: more assist peers, assumevalid script skip when resolved, fewer UTXO flushes, defers analytics sidecar until bodies catch headers, and softens stall handling so download is not peer-churned. Set `"ibd_optimize": false` only for debugging. Restart required. |

## Debug logging (Core-style)

When IBD or P2P looks wrong, enable a persistent **`debug.log`** under the network datadir (same idea as Dogecoin Core `debug.log`).

| Knob | CLI | `dogecoinconf.json` | Meaning |
|------|-----|---------------------|---------|
| Categories | `-debug=all` or `-debug=net,ibd,netmsg,peer,index` | `"debug": "all"` | What subsystems to detail (Core `-debug`) |
| Level | `-debuglevel=trace` | `"debuglevel": "trace"` | `info` (default) · `debug` · `trace` (**max**: every handshake, wire msg, IBD boost, indexing) |
| File | `-debuglogfile=PATH` | `"debuglogfile": "debug.log"` | Default: `<datadir>/<network>/debug.log` when debug is on |
| Console | `-printtoconsole` | `"printtoconsole": false` (default) | Optional stderr mirror; leave off for normal sync. Not the web Console tab |

Examples:

```bash
dogego node -datadir /data/dogego -network mainnet -debug=all -debuglevel=trace
```

```json
{
  "debug": "net,ibd,netmsg,peer,index",
  "debuglevel": "trace",
  "printtoconsole": false
}
```

Open the file directly on disk while the node runs. Status: `GET /api/debuglog` returns path + level. **Web UI:** Settings → Interface → **Developer options**: turn on `debug.log` only when diagnosing; pick **Info / Debug / Trace** (one card), then topics (`all` or `net,ibd,peer`). **printtoconsole** stays off by default (OS stderr only; can stall IBD if the pipe backs up). Save and restart for file logging. The web **Console** tab captures the in-memory activity ring only while that tab is open (or Overview → Show sync logs); leaving it stops capture so sync stays fast. `debug.log` is the durable trail (rotates at ~100 MiB to `debug.log.1`).

**IBD note:** throughput boost uses a **height-adaptive** stored/min target (not a fixed 2000 blk/min). Boost races the hole and trims far-ahead claims; it no longer hard-caps every peer budget at 32 (that caused multi-day download collapse as bodies grew).
| **`dbcache`** | Core `-dbcache` analogue (MB). UTXO working-set budget before flushing `utxo.cache`. **`0` / omitted = auto** (~80% of free RAM after a 2 GB OS reserve, min 256 MB, cap 16 GB). On Linux, free RAM is also capped by the cgroup (`memory.high` / `memory.max`, systemd `MemoryHigh` / `MemoryMax`). Larger values speed connect catch-up and reduce disk flushes. Restart required. |
| **`process_ram_mb`** | Process RAM ceiling (Go heap + RAM governor). **`0` / omitted = auto**: about 35% of host RAM on machines up to 12 GB, about 62% above that, or the cgroup limit when that is lower. Hosts around 16 GB and 32 GB aim near 10.5 GB and 22 GB for every DogeGo process together. An explicit value above the machine budget is lowered, including when mainnet and testnet are both running. Restart required. |
| **`maxoutbound` / `block_sync_workers`** | More peers and parallel `getdata` lanes → faster **download**. |

**RAM pressure during IBD:** When process RSS approaches the process ceiling, the memory governor raises soft then hard pressure. Soft pressure shrinks per-peer body `getdata` in-flight from 256 to **64** (near tip uses the slower floor). Free RAM from the OS does not include memory DogeGo already holds, so the budget adds that back. Otherwise the cap falls under the working set and soft pressure trims on every poll. A soft trim runs when pressure starts or the catch-up set changes, not again every few seconds while that pressure stays. While UTXO connect is more than 64 blocks behind the stored tip, soft pressure keeps the UTXO cache instead of trimming it. Block-download buffering stays up while bodies are behind and connect has already caught up. Hard pressure still spills the chainstate so the host does not run out of memory. That flush is one background job. Hard pressure needs something to spill: the ceiling stays above the memory that cannot be flushed, so a node with a small coin cache does not sit at hard. The Go memory limit also stays a quarter above the live heap. A limit under the live heap frees nothing and only keeps the garbage collector busy. If an explicit `process_ram_mb` is under what the node needs, the log says so and asks for a higher value. The dashboard does not show a memory banner. `GET /api/summary` still includes `dogego_ram_pressure` for diagnostics. The raw-block write-behind queue never blocks the P2P read path: when the byte budget or job queue is full it returns immediately, drops the staged body, and the height is re-requested later. That keeps UI + peer ping alive under disk backlog instead of freezing the primary session. See [SECURITY.md](SECURITY.md) for peer panic isolation and `getheaders` DoS caps.

**Crash recovery (UTXO / chainActive):** Like Core, only the last **durable** chainstate tip survives a kill. DogeGo flushes Pebble `chainstate/` on a cadence (about every 5 minutes near tip; every 15 minutes or ~65k connected heights during deep connect catch-up) and writes `chain_active.manifest.json` only after that flush commits. A force-kill or panic can lose at most that unflushed window; on restart the node reconnects stored bodies from the durable tip (headers/bodies are not re-downloaded). An optimistic manifest tip above the flushed tip is clamped on startup.

**Download rate on the dashboard:** `blocks_per_minute` is a **recent ~10 minute** window (not the lifetime mean since IBD started). Lifetime average is exposed as `dogego_blocks_per_minute_lifetime` / `blocks_per_minute_lifetime` on raw sync snapshots. Effective auto `dbcache` appears as `dogego_dbcache_mb` once the node has started.

**Low disk space (full node):** DogeGo polls free space on the datadir volume about every 30 seconds. When free space is **4 GiB or less**, the Overview shows a warning banner, an optional tray/desktop notification fires, and **full block body download pauses**. Headers can still advance. Download resumes automatically once more than 4 GiB is free (after freeing space, enlarging a VM/virtual disk, or upgrading the drive). Continue cannot resume body download while free space is still at or below 4 GiB. At **2 GiB or less** the node shuts down so the chainstate is not damaged. Status: `dogego_disk_pressure` on `GET /api/summary` / `GET /api/live`, and `GET /api/disk/status`.

**Header / body resume:** On restart, DogeGo soft-seeds from `rawblocks_sync.json` immediately so P2P can dial. Tip spot-check / walk-back (at most 256 heights) and `locators.jnl` load run in the **background** - the first body check used to load a multi-100 MB locator journal on the startup thread and block peer connections for minutes.

**Background indexes:** With tx index (and BIP158 filters) enabled, catch-up workers index stored bodies from height 0 in small batches. They **yield** while getdata is in-flight, while the local wallet has not indexed stored bodies, or while UTXO connect lag is high, so download/wallet/connect stay ahead of full-node indexes. Put-path indexing stays deferred during deep IBD. While **`ConnectCatchUpLag` > 512** (bodies stored ahead of chainActive), per-block txindex writes and fee-history **`SaveFile`** on connect are also deferred so connect throughput is not collapsed by file-per-txid I/O; the txindex catch-up worker fills the gap once the wallet is indexed and lag drains.

**Background wallet history:** After bodies catch the header tip, `StartWalletCatchUpLoop` indexes **`wallet.db`** in 4096-height chunks. It does **not** wait for connect lag (wallet-first, like Core/btcd/ltcd). txindex and filter catch-up yield until `wallet_index_height` covers stored bodies. Body download still has priority while headers are far ahead of bodies. See [WALLET.md](WALLET.md) § UTXO model.

**Header sync recovery:** After a force-kill, DogeGo repairs torn segment tails and drops stale `headers/seg/*.bin.tmp` on startup (legacy `headers.bin` monolith is repaired the same way when present). If peer header timestamps jump far ahead of your local tip (partial mainnet sync), DogeGo **auto-rewinds** to the last 240-block boundary and retries `getheaders`. If you see `bad nBits` at a retarget height, let that rewind run or delete `mainnet/headers.bin` and resync. Reboot **testnet** is the path DogeGo exercises most.

**Dashboard:** Overview **Chain tip** is contiguous stored bodies; the **Sync progress** chart shows Headers / Blocks / Wallet. Overview + **Sync** tab also show body-sync %, blocks behind, blk/min, estimated time left, mempool count, and a one-line status (same data as `GET /api/summary`). See [WEB_UI.md](WEB_UI.md).

**RPC:** `getblockchaininfo` includes `dogego_assumevalid`, `dogego_assumevalid_height`, `dogego_sync_eta`, `dogego_sync_status`, and body-sync fields. `verificationprogress` is **block-body coverage vs header tip**; `dogego_tx_verification_progress` mirrors Core’s tx-count estimate on mainnet when indexed. `initialblockdownload` also respects Core **`-maxtipage`** (default 86400 s; config `"maxtipage"` or CLI `-maxtipage`). Header diagnostics: `dogego_header_tip_time`, `dogego_header_tip_age_sec`, `dogego_headers_ahead_of_chainactive`, `dogego_header_sync_recovery` (stale `headers.bin` / `bad nBits` hints). Operator recovery: **`dogego_recoverheaders`** (no args) or web **`POST /api/chain/recover-headers`** (Overview button when the recovery hint is shown). Destructive rewind of all chain data to a height: **`truncatetoheight <height>`**. The web **`/api/summary`** exposes the same header diagnostic fields; the Overview banner shows `dogego_header_sync_recovery` when set. The **Console** tab can run JSON-RPC in-process via **`POST /api/rpc`** (loopback only; presets for chain info, mining, header recovery).

**Header sync recovery (mainnet `bad nBits` ~4080 / 10080):** On startup, DogeGo may rewind `headers.bin` when the current difficulty period has unrealistically tight block times (partial sync). During P2P sync it also rewinds on large peer `nTime` jumps or `bad nBits` at retarget, then retries `getheaders`. If sync still stalls, delete `headers.bin` (and optionally `headers_aux.bin` / `rawblocks/`) or use `invalidateblock` when RPC is up.

Run **`verifychain`** (level 4) to force full script verification over a height range regardless of `-assumevalid`.

**Tx index maintenance (shared Pebble `indexes/db`):**

| RPC | Purpose |
|-----|---------|
| **`reindextx`** `[clear]` | Rebuild the tx index from `rawblocks/` into `indexes/db`. Optional `true` clears the index first. |
| **`upgradetxindex`** `[max_files]` | Absorb leftover legacy `indexes/tx/` files into the Pebble DB (default 10 000 per call). |

CLI equivalent: `dogego indexer reindex-tx [-clear]`.

## Certification and upgrade scripts

Prefer **`dogego cert …`** on every OS ([scripts/README.md](../scripts/README.md)). Main offline gates have `.sh` and `.ps1` twins. Many IBD helpers are PowerShell-first; on Linux/macOS use the dashboard, `curl`, and `dogego cert ibd-convergence`.

Offline regression gates (no running node):

```bash
cd core
go run ./cmd/dogego cert operator
# Linux/macOS: ./scripts/operator_workflow_cert.sh
# Windows:     .\scripts\operator_workflow_cert.ps1
```

Live mainnet health (node running):

```bash
curl -sS "http://localhost:2013/api/core-operator-cert?refresh=1"
# Windows helper: DOGEGO_IBD_SOAK=1 .\scripts\ibd_soak_cert.ps1
```

**Post-aux header stall (~510k / ~8% UI):** after upgrading from builds that rejected valid aux parent chain IDs, restart with a current `dogego` binary - no `headers/` wipe required. See [CORE_OPERATOR_RUNBOOK.md](CORE_OPERATOR_RUNBOOK.md) and [CORE_SIDE_BY_SIDE_WORKFLOWS.md](CORE_SIDE_BY_SIDE_WORKFLOWS.md) workflow 4b.

| Tool | Purpose |
|------|---------|
| `dogego cert …` | Cross-platform certs (offline, operator, mining, ibd-convergence, …) |
| `dogego_rpc.ps1` | Windows HTTP JSON-RPC helper (use **curl** on Linux/macOS) |
| `upgrade_post_aux_verify.ps1` | Windows: auxpow parent chain ID parity (or Features mining probe) |
| `check_header_progress.ps1` | Windows: exit 0 when `headers` ≥ 510000 (or Console `getblockchaininfo`) |
| `watch_sync.ps1` | Windows: poll RPC during IBD (or Overview sync dock) |
| `log_ibd_progress.ps1` | Windows: CSV soak log (`-DiskOnly` when RPC off) |
| `sync_status.ps1` | One-shot disk checkpoints + optional RPC (`-Json` for scripts) |
| `node_health.ps1` | One-shot health gate (RPC, auxpow parity, connect lag, process lock) |
| `restart_node.ps1` | Windows: stop all `dogego`, optional `-Rebuild`, start one instance |
| `check_update.ps1` / `check_update.sh` | Query GitHub for a newer release |
| `schedule_update_check.ps1` / `.sh` | Daily update check (Task Scheduler or cron) |
| `ibd_convergence_check.ps1` | Windows timed IBD window (`dogego cert ibd-convergence` on any OS) |
| `GET /api/core-ibd-convergence-probe` | Single IBD progress snapshot (headers, contiguous bodies, connect boost); timed window via `ibd_convergence_check.ps1` |
| `GET /api/core-addrman-probe` | Partial Core addrman snapshot (`getaddrmaninfo` + chaininfo cross-check); **16th** live operator-cert gate; mirrors `scripts/core_addrman_workflow.ps1` |
| `GET /api/wallet/txs` | Paginated history; returns **`deferred`** + **`defer_reason`** during IBD, connect lag, or scan index build (>64 UTXOs); same codes on **`GET /api/wallet`**, **`GET /api/summary`**, and **`getwalletinfo`** (`wallet_history_defer_reason` / **`dogego_wallet_history_defer_reason`**) |
| `dogego cert ibd-convergence` | Cross-platform IBD progress check (mirrors `ibd_convergence_check.ps1`; `-json`, `-interval-sec`, `-disk-only`) |
| `ibd_monitor.ps1` | Health + sync status; optional `-ConvergeSec 120` progress proof |
| `ibd_snapshot.ps1` | One CSV row for Task Scheduler (pairs with `ibd_progress.csv`) |
| `ibd_progress_report.ps1` | Summarize deltas from `ibd_progress.csv` |
| `resume_node.ps1` | Start `dogego` when RPC is down (refuses if already running) |

Operator scripts call **JSON-RPC over HTTP** (same as `curl` / `dogecoin-cli`), not `dogego` subcommands. The node must be running with RPC enabled (default `http://127.0.0.1:22555/`).

`getblockchaininfo` fields: `dogego_auxpow_parent_chain_id_core_parity`, `dogego_post_aux_era_header_stall`, `dogego_header_sync_recovery`, `dogego_stored_bodies_ahead_connect`, `dogego_connect_lag`, `dogego_connect_blocks_per_minute`, `dogego_raw_blocks_ahead_of_contiguous`, `dogego_raw_sync.blocks_per_minute`, `warnings` (Core-shaped).

## Auto-update

Step-by-step user guide (Windows Setup, portable, macOS DMG, Linux packages): **[UPGRADES.md](UPGRADES.md)**.

DogeGo checks [GitHub Releases on dogego-org/dogego](https://github.com/dogego-org/dogego/releases) only (default: every **24 hours**; manual check from the system tray, Settings → Software updates, or `dogego version` when online). Open source: **no license key**.

| Control | Where |
|---------|--------|
| Overview banner | **Release notes**, **Download Setup/binary**, **Install update**, **Dismiss** |
| Settings → Software updates | Check now / download / install / force / dismiss |
| System tray | Check / download / install / dismiss (desktop builds) |
| OS notification | Once per new version (Windows balloon, macOS Notification Center, Linux `notify-send`) |
| Disable checks | `DOGEGO_NO_UPDATE_CHECK=1` (or `true` / `yes`) |

Nothing installs until you click. There is no silent background Setup run on detect.

**Download:** `POST /api/update/download` (loopback) saves the matching asset under `<datadir>/updates/`. Windows Setup installs pick `DogeGo-*-Setup-x64.exe`; portable installs pick the raw `dogego-<os>-<arch>` binary. When the release publishes a **`.sha256`** sidecar, DogeGo verifies the file before keeping it.

**Install update:** `POST /api/update/apply` downloads if needed, verifies SHA256 when published, then:

- **Windows Setup install** (`unins000.exe` beside `dogego.exe`): runs the new Setup silently (`/SILENT /UPDATE=1`). Setup waits for the node flush (`DogeGoNodeRunning`), upgrades Program Files, and starts DogeGo again.
- **Portable / writable binary**: spawns the new binary with **`-waitpid=<current>`**, stops this process, replaces the file (**`-replacetarget`**), and restarts.
- **Package-managed paths** (`.deb`/`.rpm` under `/usr`): in-app apply is refused; install the new package manually (see [UPGRADES.md](UPGRADES.md)).

Use **Settings → Services → Restart node** for config-only restarts without upgrading.

**Publishing releases:** push a tag `v*` (for example `v0.1.1-beta`). GitHub Actions **`.github/workflows/release.yml`** builds installers, packages, raw binaries, and `.sha256` files (see [PACKAGING.md](PACKAGING.md)).

After any upgrade, hard-refresh the browser (**Ctrl+Shift+R**) so the dashboard loads new static assets.

**CLI:** `dogego version` prints build info and may note an available release. `dogego version -check` queries GitHub now (exit **2** when an update exists). `dogego version -json` prints machine-readable version + update fields. **`scripts/check_update.ps1`** / **`check_update.sh`** wrap the same check for Task Scheduler or cron. **`scripts/schedule_update_check.ps1 -Register`** (Windows) or **`scripts/schedule_update_check.sh --install-cron`** (prints a cron line) schedule a daily check when the node is not running 24/7.

## dogego-live workflow 10 (scheduled CI)

One-shot orchestration for the self-hosted **`dogego-live`** runner (mirrors [CORE_SIDE_BY_SIDE_WORKFLOWS.md](CORE_SIDE_BY_SIDE_WORKFLOWS.md) workflow 10):

```powershell
# Preflight only (no scripts)
dogego cert workflow10 -skip-scripts

# Enable GitHub repo vars for weekly + optional soak (requires gh CLI)
dogego cert enable-weekly -repo owner/dogego

# Full sequence on the runner (provision → setup-parity → weekly-live → optional live-soak)
dogego cert workflow10 -mine-bootstrap
```

Web UI: **Features → CI runner readiness** (`GET /api/core-runner-probes`) and **Workflow 10 preflight** (`GET /api/core-workflow10-probe`). Set repo variables `DOGEGO_SCHEDULED_WEEKLY_LIVE=1` and optionally `DOGEGO_SCHEDULED_LIVE_SOAK=1` after `dogego cert enable-weekly`.

## JSON-RPC

- Single requests and **batch arrays** are supported on `POST /`.
- `stop` triggers graceful shutdown when wired from `dogego node`.
- WebUI / systray / `stop` cancel the node immediately, flush on a short budget (~20s), then force-exit if still stuck. An unclean exit leaves `.dogego-unclean-shutdown` under the chain datadir; the next start runs a synchronous repair pass over headers/UTXO/indexes.
