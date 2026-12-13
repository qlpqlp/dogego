# DogeGo documentation index

Goal: **every operator and integrator** can learn how DogeGo works, how to run it, how to call JSON-RPC, and how to connect external applications - from the **web dashboard** and from this `docs/` folder.

## Dogecoin Core

DogeGo Core follows Dogecoin Core mainnet consensus rules (no protocol forks). Read [INTENTIONAL_DIFFERENCES.md](INTENTIONAL_DIFFERENCES.md) before assuming Dogecoin Core behavior or file formats. See [ROADMAP.md](../ROADMAP.md) **Dogecoin protocol lock**.

## Web dashboard

Open **Docs** in the dashboard (`http://localhost:2013/` by default), or read the same guides online at [dogego.org/guide/](https://dogego.org/guide/) (no install). Pick a section for your role (new operator, integrator, or contributor), click a file link, then follow links inside the document. They stay in the viewer. Optional Dogecoin Core compare is never required for solo operation.

## Status

| Area | In `docs/` | Web dashboard | Notes |
|------|------------|---------------|--------|
| **Protocol lock** | [ROADMAP.md](../ROADMAP.md), [SECURITY.md](SECURITY.md) | Guide + Features | No mainnet consensus forks; Dogecoin Core is the reference |
| Operator setup | [OPERATOR.md](OPERATOR.md) | Guide + Docs tabs | Datadir, networks, **custom `"port"` / DGR `relay_port`**, security, **`ibd_optimize`** / **`dbcache`** / **`process_ram_mb`**, RAM-pressure IBD throttle, connect-lag index/wallet deferrals, Core-style **`debug.log`** (`-debug` / `debuglevel`) |
| Mainnet / testnet runbook | [CORE_OPERATOR_RUNBOOK.md](CORE_OPERATOR_RUNBOOK.md) | Docs tab | IBD, immediate getheaders on start, header recovery, mining, indexes |
| **Mining (any PC)** | [OPERATOR.md](OPERATOR.md) § Mining, [CORE_OPERATOR_RUNBOOK.md](CORE_OPERATOR_RUNBOOK.md) § Mining | Settings → Mining / Services | Built-in scrypt (CPU or Windows OpenCL GPU); no extra miner; testnet finds blocks; mainnet solo uses AuxPoW |
| Web UI | [WEB_UI.md](WEB_UI.md) | Docs tab | Tabs, Overview Sync progress (Headers/Blocks/Wallet), collapsible nav, APIs, setup wizard (optional P2P/DGR ports) |
| DGR / CGNAT relay | [DOGEGO_RELAY_CGNAT.md](DOGEGO_RELAY_CGNAT.md) | Settings → P2P | QUIC UDP relay; custom `relay_port` / `listen`; port-forward for operators |
| External apps | [INTEGRATION.md](INTEGRATION.md) | Docs tab | JSON-RPC, auth, examples |
| RPC workflows | [RPC.md](RPC.md), [RPC_CONSOLE_TUTORIAL.md](RPC_CONSOLE_TUTORIAL.md) | Console + Docs tab (Features section) | Full cookbook: `GET /api/rpc/cookbook` |
| Wallet | [WALLET.md](WALLET.md) | Guide + Send/Receive/Check/Family/Reports/Multisig | PSBT, import, bumpfee, PQ commitments/carrier, background `wallet.db` catch-up. Menus show or hide under Settings → Display & menu |
| Family Mode | [FAMILY_MODE.md](FAMILY_MODE.md) | Wallet → Family Mode | Member list and activation QR for DogecoinWallet.org |
| Write a Check | [WRITE_A_CHECK.md](WRITE_A_CHECK.md) | Wallet → Write a Check | Time-locked P2SH. Fund it through Send |
| Multisig | [MULTISIG.md](MULTISIG.md) | Wallet → Multisig | n-of-m address from public keys, watch-imported |
| Reports | [REPORTS.md](REPORTS.md) | Wallet → Reports | Received, sent, and net. Export CSV, JSON, or print |
| **Post-quantum** | **[PQ_CARRIER.md](PQ_CARRIER.md)**, [WALLET.md](WALLET.md) § PQ flags, [WEB_UI.md](WEB_UI.md), [RACCOON_G_BUILD.md](RACCOON_G_BUILD.md), [CREDITS.md](CREDITS.md) | Features → PQ probe | BIP Phase-1 carrier + external verify; Raccoon-G = in-tree port by [Ed Tubbs](https://github.com/edtubbs); Releases use **native** CGO runners; `dogego cert pq` |
| **Plain HTTP / DogeBox** | [WEB_UI.md](WEB_UI.md) § `-notls`, [SECURITY.md](SECURITY.md), [OPERATOR.md](OPERATOR.md) | Settings → Local HTTPS | `-notls` / `DOGEGO_NO_TLS=1` skips cert + CA install |
| Architecture | [ARCHITECTURE.md](ARCHITECTURE.md) | Docs tab | Packages, data flow |
| **Contributors** | **[DEVELOPER_GUIDE.md](DEVELOPER_GUIDE.md)** | Docs tab | Repo map, how to add RPC/consensus |
| **Third-party dependencies** | **[DEPENDENCIES.md](DEPENDENCIES.md)** | Docs tab + website guide | Go modules, C libraries, fonts, GitHub, and DNS, and where each one is used |
| **Chain / networks** | **[CHAIN_PARAMETERS.md](CHAIN_PARAMETERS.md)** | Docs tab | Mainnet, testnet, seeds, genesis, checkpoints |
| Native storage | [OPERATOR.md](OPERATOR.md) § Data layout | Overview / Guide | header journal, `rawblocks/`, `indexes/db/` |
| Security | [SECURITY.md](SECURITY.md) | Guide | Threat model, P2P DoS caps, peer panic isolation, local HTTPS |
| Parity / gaps | [ROADMAP.md](../ROADMAP.md), [CORE_PARITY_GAPS.md](CORE_PARITY_GAPS.md) | Docs tab (Features section) | Engineering checklist + Core backlog |
| Standalone readiness | [STANDALONE_FULLNODE_ACCEPTANCE.md](STANDALONE_FULLNODE_ACCEPTANCE.md) | - | Checklist vs Core |
| Quick standalone start | [STANDALONE_NODE_QUICKSTART.md](STANDALONE_NODE_QUICKSTART.md) | - | Build, post-aux upgrade, scripts |
| **Install / packaging** | [PACKAGING.md](PACKAGING.md) | Docs tab | Windows Setup, macOS `.dmg`, Linux `.deb` / `.rpm` / AppImage, start at sign-in, `dogego autostart`, checksums + manifest, signing |
| **Upgrades** | **[UPGRADES.md](UPGRADES.md)**, [OPERATOR.md](OPERATOR.md) § Auto-update | Docs tab + Settings → Software updates | GitHub Releases, banner/tray/OS notify, manual Download + Install (Setup or binary); no license |
| **Offline certification** | [DEVELOPER_GUIDE.md](DEVELOPER_GUIDE.md) § Offline | Features → Certification | `dogego cert offline`, `wallet-import`, `operator`, `pq` |
| **Extensions** | [EXTENSIONS.md](EXTENSIONS.md), catalog USER_GUIDEs | Extensions sidebar + Docs tab + website guide | ZK L2, Doginals, RadioDoge, BBPoW; wasm/subprocess |

Track documentation work in **ROADMAP.md → Phase 12 - Documentation & integrator UX**.

## Quick links

- **Foundations:** [BITCOIN_WHITEPAPER.md](BITCOIN_WHITEPAPER.md) - Satoshi Nakamoto (2008); also in Docs tab → Bitcoin white paper
- **Chain / networks:** [CHAIN_PARAMETERS.md](CHAIN_PARAMETERS.md) - mainnet, reboot testnet, seeds (**`seed.dogego.org`** and **`seed.thedogego.org`** on mainnet, **`tseed.dogego.org`** and **`tseed.thedogego.org`** on reboot testnet), genesis
- **Install:** [PACKAGING.md](PACKAGING.md) - Windows Setup, macOS `.dmg`, Linux packages, start at sign-in
- **Upgrades:** [UPGRADES.md](UPGRADES.md) - GitHub update notify → download → install (Setup / binary / DMG / deb)
- **First run:** [OPERATOR.md](OPERATOR.md) + setup wizard (`dogego node` without datadir)
- **Standalone mainnet (Beta):** [STANDALONE_NODE_QUICKSTART.md](STANDALONE_NODE_QUICKSTART.md) - build, sync, `dogego cert` (Windows / Linux / macOS)
- **Operator runbook (mainnet / reboot testnet):** [CORE_OPERATOR_RUNBOOK.md](CORE_OPERATOR_RUNBOOK.md)
- **Dashboard:** [WEB_UI.md](WEB_UI.md) - default `http://localhost:2013/`
- **Mainnet + reboot testnet:** [MAINNET_TESTNET_OPERATIONAL.md](MAINNET_TESTNET_OPERATIONAL.md) - `dogego cert operational`, dual-run, founder checklist; mainnet queries **`seed.dogego.org` and `seed.thedogego.org` first**, reboot testnet queries **`tseed.dogego.org` and `tseed.thedogego.org` first**
- **Scripts (all OS):** [scripts/README.md](../scripts/README.md) - prefer `dogego cert`; `.sh` / `.ps1` when needed
- **Connect your app:** [INTEGRATION.md](INTEGRATION.md)
- **RPC reference (live):** dashboard **Console** (cookbook + run) or **Docs** tab Features section; `GET /api/rpc/cookbook`
- **RPC tutorial:** [RPC_CONSOLE_TUTORIAL.md](RPC_CONSOLE_TUTORIAL.md) - Console, curl, shell examples, all methods
- **Protocol lock:** mainnet consensus follows Dogecoin Core; no protocol forks ([ROADMAP.md](../ROADMAP.md))
- **What we do not do:** [INTENTIONAL_DIFFERENCES.md](INTENTIONAL_DIFFERENCES.md)
- **Core parity gaps:** [CORE_PARITY_GAPS.md](CORE_PARITY_GAPS.md)
- **Next Core release checklist:** [CORE_NEXT_RELEASE.md](CORE_NEXT_RELEASE.md)
- **Extensions:** [EXTENSIONS.md](EXTENSIONS.md), [zkl2](../extensions/catalog/zkl2/docs/USER_GUIDE.md), [doginals](../extensions/catalog/doginals/docs/USER_GUIDE.md), [radiodoge](../extensions/catalog/radiodoge/docs/USER_GUIDE.md), [bbpow](../extensions/catalog/bbpow/docs/USER_GUIDE.md), [catalog README](../extensions/catalog/README.md)
- **Offline certification:** `go run ./cmd/dogego cert offline` (CI gate); `dogego cert wallet-import`; `dogego cert operator` (deep Milestone E); `dogego cert pq` (PQ format/carrier) - [DEVELOPER_GUIDE.md](DEVELOPER_GUIDE.md) § Offline certification

## For contributors

- **[CREDITS.md](CREDITS.md)** - Dogecoin Foundation thanks, Dogecoin Core, Bitcoin Core, and the libraries DogeGo uses
- **[DEVELOPER_GUIDE.md](DEVELOPER_GUIDE.md)** - repo layout, packages, tests, how to add RPC/consensus
- **[DEPENDENCIES.md](DEPENDENCIES.md)** - third-party modules, C libraries, and online services, and which package needs each one
- **[CHAIN_PARAMETERS.md](CHAIN_PARAMETERS.md)** - mainnet / reboot testnet / seeds / DNS / genesis (not one file; full map)

When you add or change behavior:

1. Update **`rpc/help.go`** one-line help for new RPCs.
2. Register the method in **`rpc/dispatch.go`** (`SupportedMethods`).
3. Add a **ROADMAP** checkbox when MVP-complete.
4. Add or extend a section in **RPC.md** / **WALLET.md** with an example `curl` or CLI call.
5. Extend **`ui/docs_index.go`** (served as `GET /api/docs`) so the **Docs** tab stays in sync.
