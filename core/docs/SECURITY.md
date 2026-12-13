# DogeGo security notes

DogeGo is **beta** software. Please test it and report issues. Storage and crash recovery differ from Dogecoin Core’s LevelDB layout; use the Features self-cert probes if you want long-haul soak evidence.

## Protocol fidelity

DogeGo Core follows **Dogecoin Core mainnet consensus rules**. It does not introduce protocol forks, new activations, or alternate block acceptance on mainnet. Gaps versus Dogecoin Core are implementation and operator-surface differences (see [INTENTIONAL_DIFFERENCES.md](INTENTIONAL_DIFFERENCES.md)), verified by offline differential tests and an optional side-by-side compare on `dogego-live`.

## Operational findings (11 December 2026)

The full read is `CODE_AUDIT.md` in the core module. That file is not copied into this guide. Two defects found that day are fixed in this tree. Neither changed which blocks are valid.

- **Restart.** The replacement now waits through the chainstate flush (about 6 minutes) and refuses to open the datadir while the old process is still alive. A failed start is written to `dogego_restart.log`.
- **UTXO connect near the tip.** Connect skips the per-block cache flush while stored blocks lead `chainActive` by more than 64. The tip is flushed once the gap is that small.

## Threat model (summary)

| Asset | Risk | Mitigation |
|-------|------|------------|
| RPC / web UI | Unauthorized control of node or wallet | Bind to loopback; **`rpc_cookie`** or strong `rpc_user`/`rpc_password`; DogeGo **auto-enables `rpc_cookie`** when `rpcallowip` or non-loopback RPC bind would expose JSON-RPC without credentials; optional `rpcwhitelist`, `rpclimit`, `rpcauthmaxfail` |
| P2P | Eclipse, DoS, invalid data | Header/body validation; misbehavior scoring; `setban` + persistent `banlist.json` |
| Wallet (`wallet.json`) | Key theft | **scrypt + AES-GCM encryption** (`encryptwallet` / UI encrypt); **mainnet spend/export blocked until encrypted**; file mode **0600**; PQ carrier keys stored inside the encrypted secrets blob |
| Wallet passphrase | Leaked passphrase used through the dashboard or RPC | Optional **TOTP 2FA** ([WALLET.md](WALLET.md#two-factor-authentication-totp)): code on unlock, again for each transaction above a set amount (one approval covers one transaction) and for `dumpprivkey` / `dumpwallet` / `backupwallet`; 5 wrong codes lock tries for 5 minutes; 10 hashed one-time recovery codes. It is an access check, not encryption: the secret is in `wallet_2fa.json` beside the wallet, and a backup download includes it when 2FA is on, so file + passphrase still decrypt offline |
| Web UI remote reads | Balance/history leak over LAN | Wallet read APIs (`/api/wallet`, txs, utxos, addresses) are **loopback-only** by default; optional 6-digit PIN + WebAuthn for other dashboard reads when `webui_remote_auth` is on. **`DOGEGO_TRUST_PRIVATE_CLIENTS=1`** (DogeBox) treats RFC1918/link-local `RemoteAddr` as local for **all** loopback-gated UI routes  -  only enable behind Dogebox’s gateway with webui bound to the pup IP |

| Datadir | Tampering | OS file permissions; separate user account for the node process |

## Built-in hardening against remote abuse

**P2P (anyone on the internet can connect):**
- Every count read from the wire (inputs, outputs, witness items, transactions per block, compact-block short IDs, merkle hashes, filter elements, PSBT fields) is checked against the bytes actually left in the message before memory is reserved. A short message claiming millions of items is rejected, not allocated.
- Message payloads are read in 256 KiB steps as bytes arrive, so a 24-byte header that claims 32 MiB does not reserve 32 MiB.
- Inbound handshakes have a 60 second total deadline, a 64 KiB payload cap and a limit on ignored messages. At most 64 handshakes run at once (4 per IP), and eviction of an existing peer only happens after the newcomer completes the handshake.
- A panic while handling one peer's data (inbound accept, relay session, or the primary outbound session) drops and bans that peer instead of stopping the node.
- Identical `getheaders` answers from the same IP are suppressed for 30 seconds (keyed by host, not ephemeral port) so reconnect spam cannot burn CPU re-encoding 2000-header payloads. The suppress map has a hard cap (~1024 keys) and trims under that when full.
- `getdata` lookups, `inv` scans and BIP157 filter builds are capped per message. Compact blocks are only reconstructed when the parent is a recent header and the block is not already stored; the mempool is matched through a txid index instead of decoding every transaction.
- `filteradd` elements are limited to 520 bytes (Core `MAX_SCRIPT_ELEMENT_SIZE`).

**DGR relay (QUIC, UDP 24433):** proxy targets must be public IP literals (or this node's own P2P port on loopback), and each frame must be one valid P2P message from an allowlist. Registration has a 10 second deadline and frame cap. Relayed transactions and blocks pass the same mempool admission and block validation as P2P before being forwarded, and peer hints can pin at most 4 addnodes.

**Web dashboard and JSON-RPC (browser attacks):**
- The dashboard refuses state-changing requests whose `Origin` does not match the page (CSRF), and refuses "local" requests whose `Host` is a public DNS name (DNS rebinding). If you reach the dashboard through your own reverse-proxy name, list it in `DOGEGO_WEB_ALLOWED_HOSTS` (comma-separated).
- JSON-RPC refuses any request a browser sends (`Origin` or cross-site `Sec-Fetch-Site`), so a web page cannot call `127.0.0.1:22555` even when RPC has no password. Scripts, miners and `dogecoin-cli`-style clients are unaffected.
- With the dashboard PIN enabled, the Console (`/api/rpc`), config save and the Core/signer probes require an unlocked session, like the wallet pages.
- After `rpcauthmaxfail` wrong passwords from an IP, further attempts get HTTP 429 before the password is checked.
- `backupwallet` refuses network (UNC) and device paths, non-file destinations, and an unencrypted mainnet wallet. When 2FA is on it needs a fresh code, and the copy includes the authenticator. The `.cookie` file is removed when the node stops. On Windows that file is limited to the current user.
- Extension ids are validated (reverse-DNS, no path separators) before any install, enable, disable, uninstall or HTTP gateway call, and extension downloads only follow `https` redirects.

## Operator checklist

- [ ] Run RPC and web UI on `127.0.0.1` unless you use a TLS reverse proxy with auth ([OPERATOR.md](OPERATOR.md)).
- [ ] Enable HTTP Basic auth (`rpc_cookie` recommended, or `rpc_user` / `rpc_password`).
- [ ] If RPC listens beyond loopback, set `rpcallowip` to explicit subnets (loopback is always allowed). DogeGo refuses unauthenticated remote RPC and may auto-enable `rpc_cookie`.
- [ ] On **mainnet**, run **`encryptwallet`** (or Settings → Wallet encrypt) **before** depositing funds. Plaintext new wallets are for testnet convenience only.
- [ ] Do not use `allow_unverified_mempool` on any network with real value.
- [ ] Keep `dogego` updated via GitHub Releases; set `DOGEGO_NO_UPDATE_CHECK=1` to disable polling. Review [INTENTIONAL_DIFFERENCES.md](INTENTIONAL_DIFFERENCES.md) vs Core before relying on behavior.
- [ ] Back up encrypted `wallet.json` on encrypted media; store the passphrase separately.
- [ ] Optional: turn on wallet 2FA (Settings → Wallet → Two-factor authentication) and store the recovery codes away from the PC.
- [ ] Use `webui_tls_cert/key` or a TLS reverse proxy when the dashboard is not loopback-only; session cookies set **`Secure`** when TLS is enabled.
- [ ] Optional local HTTPS: `webui_tls_local` / `rpc_tls_local` auto-generate certs under `datadir/tls/`; `local_tls_trust_ca` or `dogego tls trust-ca` installs the local CA into your OS user trust store (best-effort; Firefox may need manual import).

## Local HTTPS (optional)

DogeGo defaults to **HTTPS on loopback** for new wizard installs (`webui_tls_local` + `local_tls_trust_ca`). Plain HTTP remains available when those flags are off, or when you start with **`-notls`** / **`DOGEGO_NO_TLS=1`** (skips cert generation and OS CA install  -  use this on DogeBox and other hosts without TLS).

1. Set `webui_tls_local=true` and/or `rpc_tls_local=true` in `dogecoinconf.json` (or Settings → Interface → Local HTTPS).
2. Restart the node. PEM files are created under `{datadir}/tls/` (`local-ca.crt`, `webui.crt`, `rpc.crt`).
3. Open the dashboard with `https://localhost:2013` (or your configured bind). Cleartext `http://` on that same port redirects to HTTPS (308).
4. To avoid browser warnings, set `local_tls_trust_ca=true` or run `dogego tls trust-ca` (loopback-only API: POST `/api/tls/trust-ca` from Settings).

**DogeBox / plain HTTP:** `dogego node -notls` (or `DOGEGO_NO_TLS=1`). The setup wizard then serves `http://` and does not install a local CA.

**DogeBox / private proxy clients:** Dogebox’s reverse proxy connects from a private container IP, so `isLoopback` would otherwise return 403 on wallet backup, send, config writes, etc. Set **`DOGEGO_TRUST_PRIVATE_CLIENTS=1`** (pup entrypoint does this). That expands “local” to RFC1918 + link-local **`RemoteAddr` only** (no `X-Forwarded-For`). Public IPs stay forbidden. Do **not** enable this on a host where untrusted LAN users can TCP to the web UI port directly.

| OS | Trust install |
|----|----------------|
| Windows | `certutil -addstore -user Root` |
| macOS | `security add-trusted-cert` (login keychain) |
| Linux | NSS `~/.pki/nssdb` via `certutil` (install `libnss3-tools` for Chrome/Chromium) |

Firefox does not use the OS/NSS store on all platforms; import `datadir/tls/local-ca.crt` in Firefox certificate settings if needed.

Explicit operator PEM paths (`webui_tls_cert`/`webui_tls_key`, `rpc_tls_cert`/`rpc_tls_key`) override auto-generation when both cert and key are set.

## Compared to Dogecoin Core

| Topic | Core | DogeGo |
|-------|------|--------|
| Wallet encryption | Supported | **Supported** (scrypt N=32768, AES-GCM); mainnet spend blocked until encrypted |
| Wallet 2FA | None | Optional TOTP on unlock and on transactions above a set amount (`walletpassphrase` 3rd argument, `dogego_walletotp`) |
| Addrman / eclipse resistance | Partial | Bucketed addrman + inbound eviction (addnode/HB protect, /16 preference); offline eclipse-pressure soak. Live eclipse soak + Core minping/novel-tx protect still open. |
| Chainstate integrity | LevelDB + assumevalid | Native `rawblocks/` + in-memory UTXO; **`-assumevalid`** skips scripts on buried blocks (mainnet default); **`verifychain`** level 4 forces full script checks |
| RPC surface | Full + hardened defaults | Subset; see `help`; remote RPC requires auth |

## Reporting issues

Security-sensitive bugs in DogeGo should be reported through your project's usual channel (private disclosure preferred). This document is not a formal audit.
