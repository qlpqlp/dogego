# DogeVM (dogego.dogevm)

Connect [DogeGo](https://github.com/dogego-org/dogego) to **DogecoinVM** on Metalicus ([metaldoge.com](https://metaldoge.com)) for roughly **300x faster** payment finality, then bridge DOGE back to your DogeGo wallet when you want.

This extension does **not** change Dogecoin L1 consensus. The Metal node, peg, and indexers stay at metaldoge.com.

## Install

```bash
dogego-cli dogego_instextensionzip path/to/dogevm-universal.zip
dogego-cli dogego_enableextension dogego.dogevm
```

Or Settings → Extensions → install from catalog / zip, then Enable.

## Setup

1. Open **Extensions → DogeVM**.
2. On Wallet, enter your DogeGo wallet passphrase and choose **Unlock and create**. DogeGo unlocks the wallet, creates one new address, and notes it in the address book as `DogeVM (DogecoinVM) (dogego.dogevm)`. This extension stores only that new key. It cannot export any other key.
3. Use the same passphrase later to unlock the DogecoinVM session.

## Bridge

| Direction | What happens |
|-----------|----------------|
| **Deposit L1 → VM** | Extension verifies your personal P2SH deposit address, then DogeGo `sendtoaddress` pays it. After enough Dogecoin confirmations, VM is credited minus `vmFee`. |
| **Withdraw VM → L1** | Extension signs a DogecoinVM tx to the reserve with a `DVMO` payout tag. Bridge pays your L1 address minus `dogeFee`. |

Never send Dogecoin to your plain `D` address expecting a bridge credit. Only the verified deposit address bridges.

## DIP-21 payment URIs (extension only)

DogecoinVM receive/pay links use:

```
dogecoinvm:DYourAddress?amount=1.5&label=Shop
```

Dogecoin L1 in DogeGo continues to use `dogecoin:`. This extension never strips `dogecoinvm:` to pay L1. Bare addresses are not reinterpreted here.

Build/parse via RPC `makepaymenturi` / `parsepaymenturi` or HTTP:

```http
GET /api/ext/dogego.dogevm/v1/makepaymenturi?address=D…&amount=1.5&scheme=dogecoinvm
GET /api/ext/dogego.dogevm/v1/parsepaymenturi?uri=dogecoinvm%3AD…
```

## HTTP API for stores

Public (CORS `*`):

| Method | Path |
|--------|------|
| GET | `/api/ext/dogego.dogevm/v1/health` |
| GET | `/api/ext/dogego.dogevm/v1/status` |
| GET | `/api/ext/dogego.dogevm/v1/info` |
| GET | `/api/ext/dogego.dogevm/v1/makepaymenturi?…` |
| GET | `/api/ext/dogego.dogevm/v1/parsepaymenturi?uri=` |

Bridge send/deposit stay on extension RPC (dashboard unlock for spends).

## RPC (prefix `dogego_ext_dogego_dogevm_`)

`info`, `status`, `linkfromdogego`, `createwallet`, `importwif`, `unlock`, `lock`, `balances`, `depositaddress`, `deposit`, `withdraw`, `vmsend`, `confirm`, `makepaymenturi`, `parsepaymenturi`, `getconfig`, `setconfig`, `httphandle`.

## References

- [metaldoge.com](https://metaldoge.com)
- [Developer API](https://metaldoge.com/developers)
- [DIP-21 draft](https://github.com/MetalBlockchain/dogecoin-vm/blob/dogecoin/docs/dip-0021.md)
- Upstream client: [qlpqlp/DogeVM](https://github.com/qlpqlp/dogevm)
