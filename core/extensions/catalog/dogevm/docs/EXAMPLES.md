# DogeVM HTTP examples

Base: `https://localhost:2013/api/ext/dogego.dogevm/v1` (adjust host/port/TLS).

## Status

```bash
curl -sk https://127.0.0.1:2013/api/ext/dogego.dogevm/v1/status
```

## DIP-21 payment URI

```bash
curl -sk "https://127.0.0.1:2013/api/ext/dogego.dogevm/v1/makepaymenturi?address=DYourAddress&amount=8.25&label=Shop&scheme=dogecoinvm"
```

```javascript
const q = new URLSearchParams({
  address: "DYourAddress",
  amount: "8.25",
  label: "Shop",
  scheme: "dogecoinvm",
});
const { uri } = await fetch(
  `https://127.0.0.1:2013/api/ext/dogego.dogevm/v1/makepaymenturi?${q}`
).then((r) => r.json());
// Show uri in a QR for DogecoinVM checkout
```

## Bridge deposit (RPC)

Unlock DogeGo wallet, unlock VM wallet, then:

```bash
dogego-cli dogego_ext_dogego_dogevm_depositaddress
dogego-cli dogego_ext_dogego_dogevm_deposit '{"amount":"10","preview":true}'
dogego-cli dogego_ext_dogego_dogevm_deposit '{"amount":"10"}'
```
