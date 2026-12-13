# Multisig

Multisig builds an n-of-m Dogecoin address from compressed public keys. This wallet watch-imports the address and the redeem script. Spending still needs enough of the cosigner keys. This page does not claim to collect signatures from other people.

Open it from the dashboard: **Wallet → Multisig**. Show or hide that menu under **Settings → Display & menu**.

## Create an address

1. **Name**: a label for your list (up to 64 characters).
2. **Signatures required**: how many keys must sign (`nrequired`), from 1 to 16.
3. **Public keys**: one compressed public key per line (66 hex characters, starting with `02` or `03`). You need at least as many keys as signatures required, and at most 16.

**Add my key** (wallet must be unlocked) derives a key on `m/44'/3'/0'/5/index` and pastes its compressed public key into the list. That path is not a receive address and not a family or check key. After the multisig address is created, download the wallet backup. Importing that file restores the address, the redeem script, and which cosigner key is this wallet's.

**Create multisig** calls JSON-RPC `createmultisig` with the required count and the keys, then watch-imports the P2SH address and redeem script (`SaveMultisig`). Share the address with anyone who should pay it. Share the redeem script with everyone who will sign.

`addmultisigaddress` is not the path this page uses. The node still reports that wallet method as not implemented.

## Pay the address

**Send to this address** opens the Send page with the multisig address filled in. That spend is a normal transaction to the P2SH address. It does not require the other cosigners. Spending coins that are already on the multisig address still needs enough signatures.

## Routes

Loopback only:

| Method | Path | What it does |
|--------|------|----------------|
| `GET` | `/api/wallet/multisig` | List multisig addresses this wallet watches |
| `POST` | `/api/wallet/multisig` | Create from `nrequired` and public keys, then watch-import |
| `DELETE` | `/api/wallet/multisig?id=` | Remove the list row. The watch script remains |
| `POST` | `/api/wallet/multisig/mykey` | Append a pubkey from this wallet. Requires unlock |

Related: [WALLET.md](WALLET.md), [RPC.md](RPC.md) (`createmultisig`), [WEB_UI.md](WEB_UI.md).
