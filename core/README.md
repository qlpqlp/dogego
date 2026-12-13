# DogeGo

Much Faster Full Dogecoin Node. **DogeGo Core** is the newer code inside this app. **original Dogecoin Core** is the older code inside the original software. Experimental Go implementation with mainnet IBD, reboot testnet, loopback web UI, and JSON-RPC shaped like original Dogecoin Core.

**Repository:** [github.com/dogego-org/dogego](https://github.com/dogego-org/dogego) (app lives in this `core/` directory; website at [dogego.org](https://dogego.org)).

## License

DogeGo is [MIT licensed](LICENSE). Copyright (c) 2026 Paulo Vidal.
Implementation is informed by [original Dogecoin Core](https://github.com/dogecoin/dogecoin) and [Bitcoin Core](https://github.com/bitcoin/bitcoin) (both MIT); see `LICENSE` for upstream attribution. Thanks to the Dogecoin Foundation community, and the library list, are in [docs/CREDITS.md](docs/CREDITS.md).

DogeGo Core is **not** a drop-in copy of original Dogecoin Core (storage is Go-native, separate from original Dogecoin Core `blocks/` + `chainstate/`). It is a **full Go node**: P2P sync, consensus validation, HD wallet, mempool, JSON-RPC, loopback web UI (HTTPS by default on new installs; `http://localhost:PORT` redirects to `https://` on the same port), and an optional Pebble analytics sidecar - see **`docs/OVERVIEW.md`** and **`ROADMAP.md`** for scope. Beta: please run it live and report gaps.

### Mainnet full node (experimental)

DogeGo Core targets a **standalone** mainnet full node (headers + bodies, P2P, RPC, web UI) with behavior aligned to original Dogecoin Core on consensus-critical paths where implemented. It is **not** production-certified - see **`docs/STANDALONE_FULLNODE_ACCEPTANCE.md`**. **Mainnet consensus follows original Dogecoin Core** (no protocol forks; see **`ROADMAP.md`** **Dogecoin protocol lock**). For exchange-grade deployments, still prefer **original Dogecoin Core** until the acceptance matrix is complete.

**Practical options today:**

- **DogeGo Core** mainnet IBD + operator tooling: **`docs/STANDALONE_NODE_QUICKSTART.md`**, **`docs/CORE_OPERATOR_RUNBOOK.md`**, `.\scripts\operator_workflow_cert.ps1`.
- **original Dogecoin Core** when you need full script corpus parity, `wallet.dat`, or established operator SLOs.
- **Automation in Go:** call **`dogecoin-cli`** / JSON-RPC from Go, or use DogeGo’s JSON-RPC where methods are implemented (`docs/RPC.md`).
## Long-term project (full node)

DogeGo is being grown **incrementally** toward a Dogecoin-compatible node in Go.

- **`ROADMAP.md`** - phased plan (P2P → serialization → sync → consensus → store → mempool → RPC, web, security, PQC alignment).
- **`docs/DEVELOPER_GUIDE.md`** - contributor map: where every package and config layer lives.
- **`docs/CHAIN_PARAMETERS.md`** - mainnet / reboot testnet / DNS seeds / fixed peers / genesis / checkpoints (not a single file; editing checklist).
- **`docs/STANDALONE_NODE_QUICKSTART.md`** - build, first run, post-aux upgrade checks, certification scripts.
- **`docs/DOCUMENTATION.md`** - documentation index (operator + integrator); sync with web **Docs** tab.
- **`docs/INTEGRATION.md`** - connect external apps (JSON-RPC, auth, examples).
- **`docs/RPC.md`** / **`docs/WALLET.md`** - workflow indexes (per-method cookbooks: ROADMAP Phase 12).
- **`docs/OVERVIEW.md`** - what DogeGo does today vs Core, analytics, honest scope (performance, wallet, PQ).
- **`docs/OPERATOR.md`** / **`docs/SECURITY.md`** - datadir, `dbcache` / `process_ram_mb`, IBD RAM throttle, P2P DoS and peer panic isolation.
- **`docs/WEB_UI.md`** - dashboard tabs including **Docs**, **Guide**, **Features**.
- **`docs/ARCHITECTURE.md`** - target package layout and design rules.
- **Reserved packages** - `node/`, `p2p/`, `consensus/`, `store/`, `rpc/` (skeleton `doc.go` only until each phase starts).

Use **`dogego node`** for a **minimal experimental process** (headers sync + optional RPC). It is **not** a safe replacement for Core on untrusted networks.

Running just `dogego` (or `dogego.exe`) is equivalent to `dogego node`.

```text
go run ./cmd/dogego genesis
go run ./cmd/dogego ping [-host H] [-port P]
go run ./cmd/dogego node -datadir DIR -peer HOST:PORT [-network mainnet|testnet] [-rpc 127.0.0.1:22555]
```

## Windows binary (testnet-oriented client)

From this directory:

```powershell
go build -o dogego.exe ./cmd/dogego
```

Cross-compile from Linux/macOS:

```text
GOOS=windows GOARCH=amd64 go build -o dogego.exe ./cmd/dogego
```

## Parameters

Reboot testnet params align with Dogecoin Core `CTestNetParams`: P2P magic `fd d4 dc e1`, default port **44556**, genesis **block hash** `d5d619f8…` (`GetHash()`), and Dogecoin-style **scrypt** (`GetPoWHash()`) on the 80-byte header. See [`docs/CHAIN_PARAMETERS.md`](docs/CHAIN_PARAMETERS.md) and [`chain/README.md`](chain/README.md).

**Custom ports (optional):** set `"port"` in `dogecoinconf.json` (or Setup wizard / Settings → P2P) for Core-style P2P TCP listen + advertise; set `dogego_relay_cgnat.relay_port` / `listen` for DGR QUIC UDP. Forward matching TCP/UDP on the router for inbound. Details: [`docs/OPERATOR.md`](docs/OPERATOR.md) § Custom P2P and DGR ports.

## Repository root

Clone the canonical repo and build from this directory:

```text
git clone https://github.com/dogego-org/dogego.git
cd dogego/core
go build -o dogego ./cmd/dogego    # or dogego.exe on Windows
```

Release checks use [github.com/dogego-org/dogego/releases](https://github.com/dogego-org/dogego/releases) only.
