# Write a Check

Write a Check makes a time-locked Dogecoin address (P2SH). Creating the check does not move coins and does not broadcast a transaction. You fund it later from Send. After the unlock date, the recipient can cash it with the cash-out key and the redeem script. An optional expiry lets this wallet reclaim the coins.

Open it from the dashboard: **Wallet → Write a Check**. Show or hide that menu under **Settings → Display & menu**.

## Create a check

1. **Recipient**: the recipient name (up to 64 characters). This is a label, not a Dogecoin address.
2. **Amount (DOGE)**: how much you plan to fund. Must be zero or greater. The amount is recorded on the check. Coins move only when you fund it.
3. **Unlock date**: the first time the recipient can spend. The unix time must be at least 500000000 (about 1985). The dashboard date picker stays in that range.
4. **Expiry date** (optional): must be after the unlock date. After expiry, this wallet's key can reclaim the coins.
5. **Memo** (optional, up to 140 characters).

**Create check** asks for the wallet passphrase when the wallet is encrypted, builds a CLTV redeem script, hashes it to a P2SH address, and watch-imports both into this wallet. Nothing is broadcast. The cash-out key is derived on `m/44'/3'/0'/4/index`, which is not a receive address and not a family key (`.../3/index`). After it is created, the dashboard asks you to download a wallet backup before you continue. That file restores the check, including one that has expired and has not been swept.

If you set an expiry, the redeem script is `OP_IF` (recipient key, unlock time) `OP_ELSE` (this wallet's key, expiry time) `OP_ENDIF`. Without an expiry, only the recipient branch exists.

## Cash-out key

The recipient needs the cash-out private key (WIF) and the redeem script after the unlock date.

- While the wallet file is encrypted, that key lives with the other sealed wallet secrets. It is not written in plaintext on the check record. Creating a check on an encrypted wallet requires unlock so the key can be sealed.
- While the wallet is locked, the list omits the WIF and marks the check `cashout_locked`.
- An unencrypted wallet stores `cashout_key_hex` on the check record in `wallet.json`.

## Fund a check

**Create and fund** or **Fund this check** uses the normal Send path:

1. Unlock the wallet if it is locked.
2. `POST /api/wallet/send` pays the check's P2SH address.
3. `POST /api/wallet/checks/fund` stores the txid on the check. Status moves from `open` to `funded`.

Funding is a real spend. Confirm the amount and the address on the Send preview the same way you would for any transaction. Removing a check drops the list row and the stored key. The watch script remains.

## Routes

Loopback only:

| Method | Path | What it does |
|--------|------|----------------|
| `GET` | `/api/wallet/checks` | List checks. WIF is omitted while encrypted and locked |
| `POST` | `/api/wallet/checks` | Create a check. Does not broadcast |
| `DELETE` | `/api/wallet/checks?id=` | Remove the list row |
| `POST` | `/api/wallet/checks/fund` | Record the funding txid after Send |

Related: [WALLET.md](WALLET.md), [WEB_UI.md](WEB_UI.md).
