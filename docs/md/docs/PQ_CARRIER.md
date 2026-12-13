# Post-quantum signature commitments (Phase 1)

DogeGo implements the draft BIP *Post-Quantum Signature Commitments* used by libdogecoin’s carrier branch:

https://github.com/dogecoinfoundation/libdogecoin/blob/0.1.5-dev/doc/spec/bip-post-quantum-signature-commitments.mediawiki

This is **verifier-side / Phase 1**. secp256k1 + standard script still authorize spends. PQ material is an extra commitment + optional on-chain reveal so other wallets can check a PQ proof bound to the payment.

## Wire format (BIP match)

| Piece | Encoding |
|-------|----------|
| OP_RETURN | `OP_RETURN 0x24` + tag `FLC1` / `DIL2` / `RCG4` + 32-byte commitment |
| Commitment | `SHA256(public_key \|\| signature)` |
| Carrier P2SH | `HASH160(redeem) EQUAL` with redeem `5×OP_DROP + OP_TRUE` |
| Reveal | TX_R spends carrier outputs; scriptSig = TAG8 + HDR8 + up to 3×520-byte chunks + redeem |
| TAG8 | `FLC1FULL` / `DIL2FULL` / `RCG4FULL` |
| Falcon parts | **1** when `pk\|\|sig` fits in 1560 bytes (the usual classic compressed signature). **2** when it does not. Always trust HDR `part_total`. |
| Dilithium parts | **3** |
| Raccoon-G parts | **24** |

## Transaction binding (required for external verify)

```text
message32 = legacy SigHashAll(TX_BASE, scriptPubKey, input_index)
signature = PQ_SIGN(sk, message32)   # raw 32-byte digest; Falcon: classic compressed Falcon-512 (header 0x39, 40-byte nonce)
commitment32 = SHA256(pk || signature)
```

- **TX_BASE** is the payment before OP_RETURN / carrier outs are appended.
- **scriptPubKey** is the **prevout script of the authorized input** (`TX_BASE.vin[input_index]`), not an arbitrary wallet “primary” script and not the payment output.
- Reconstruct TX_BASE from TX_C by stripping the OP_RETURN commitment and carrier P2SH outs and **adding their value back to vout[0]**.
- Default wallet/RPC path uses `input_index = 0` and `SIGHASH_ALL`.

DogeGo wallet send and `dogego_sendpqcarrier` resolve that prevout from the UTXO set (or txindex). External verifiers should do the same.

## External wallet verify checklist

Given only TX_C + TX_R (and chain state for prevouts):

1. Parse OP_RETURN tag + commitment from TX_C.
2. Parse TX_R carrier scriptSigs; reassemble `pk || sig` from HDR8 `part_index` / `part_total` / `full_len`.
3. Check `SHA256(pk||sig)` equals the OP_RETURN commitment.
4. Reconstruct TX_BASE from TX_C.
5. Look up `scriptPubKey = prevout(TX_BASE.vin[input_index])`.
6. Compute legacy SigHashAll digest; verify the PQ signature over that 32-byte digest.

RPC helpers:

- `dogego_createpqcarrier` - returns `tx_base_hex`, `sighash32`, `pk_hex`, `sig_hex`, `pk_script_hex`, `input_index`, `hash_type` for offline cross-checks.
- `dogego_verifypqcarrier` - `{txc_hex, txr_hex}`; `pk_script_hex` optional when the node can resolve the prevout.

## Algorithms / backends

| Tag | Scheme | Parts | Backend | libdogecoin byte-compat |
|-----|--------|-------|---------|-------------------------|
| FLC1 | Falcon-512 compressed | 1, or 2 if the signature is long | vendored classic Falcon (`third_party/go-falcon`) | Yes. Header `0x39`, 40-byte nonce, variable-length signature. Public key is 897 bytes. This is the encoding libdogecoin verifies with liboqs and the encoding dogechain.com checks. |
| DIL2 | Dilithium2 / ML-DSA-44 sizes | 3 | circl mode2 | No (same sizes; verify with Circl/ML-DSA-44 stack) |
| RCG4 | Raccoon-G-44 | 24 | in-tree C (`-tags raccoon_g`) | Yes when linked |

Older DogeGo FLC1 proofs used fixed 666-byte FN-DSA signatures. DogeGo still verifies those. New sends use classic compressed Falcon-512 only.

OP_RETURN-only wallet flag `pq_commitments` still publishes a deterministic `SHA256(seed||counter)` marker. That path is **not** a BIP `SHA256(pk||sig)` proof. Use **`pq_carrier`** / PQ Send + Reveal for real proofs.

## Cert / probe

- Offline: `dogego cert pq` / `scripts/pq_cert.{ps1,sh}`
- Live UI: Features → `GET /api/core-pq-probe`

## Related docs

- [WALLET.md](WALLET.md) - flags and Send UI
- [OVERVIEW.md](OVERVIEW.md) - product status
- [RACCOON_G_BUILD.md](RACCOON_G_BUILD.md) - CGO build for RCG4
- [RPC.md](RPC.md) - method index (see also `help` strings)
