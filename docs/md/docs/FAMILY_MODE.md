# Family Mode

Family Mode keeps a list of family members on this DogeGo node. Each member gets a key from this wallet. You show them a QR code. The [DogecoinWallet.org](https://dogecoinwallet.org) app scans that QR to turn the member on there. DogeGo keeps the member list.

Open it from the dashboard: **Wallet → Family Mode**. Show or hide that menu under **Settings → Display & menu**.

## Add a member

1. Unlock the wallet if it is encrypted.
2. Enter a name (up to 64 characters) and choose **Add member**.
3. DogeGo derives the next key on `m/44'/3'/0'/3/index`. Receive addresses use change index 0, change addresses use 1, the node-tip key uses 2, written checks use 4, and multisig cosigner keys use 5. A family key is not one of those.
4. Download the wallet backup when DogeGo asks. Importing that file restores the member list so you can show the QR again.

The member row stores the name and the HD index. It does not store the private key next to the member.

Each member shows the balance at that address. Those coins are locked. Send, coin control, and funding will not spend them. **Unlock UTXOs** (wallet must be unlocked) lets this wallet spend that member's coins. **Lock UTXOs** puts the lock back. New coins that arrive while the lock is on stay locked.

## Activation QR

**Show activation QR** is available only while the wallet is unlocked. DogeGo derives a Dogecoin BIP32 extended private key for that member and draws it as a QR code.

- Mainnet version bytes are `0x02fac398`, so the text starts with `dgpv`.
- Other networks use testnet version bytes `0x04358394`, so the text starts with `tprv`.
- DogecoinWallet.org imports that extended key as the member wallet.

Show the QR only to that person. It is a private key. DogeGo does not save the picture, and it does not write the extended key into `wallet.json`.

## Remove a member

**Remove** drops the name from this list. A phone that already scanned the QR still has the key. Removing the row does not move coins and does not revoke that key.

## Routes

Loopback only:

| Method | Path | What it does |
|--------|------|----------------|
| `GET` | `/api/wallet/family` | List members |
| `POST` | `/api/wallet/family` | Add a member. Body `{ "name": "..." }`. Requires unlock |
| `DELETE` | `/api/wallet/family?id=` | Remove a member from the list |
| `GET` | `/api/wallet/family/qr?id=` | Activation QR while unlocked |

Related: [WALLET.md](WALLET.md), [WEB_UI.md](WEB_UI.md).
