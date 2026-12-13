// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

// Package pools attributes a stored Dogecoin block to the mining pool that found
// it. Dogecoin is merge-mined with Litecoin, so the pool signature is usually in
// the AuxPoW parent (Litecoin) coinbase scriptSig while the payout lands in the
// Dogecoin coinbase outputs. Both are read from the real block payload; nothing
// here is inferred from anything but on-chain bytes.
//
// Attribution is a heuristic: a payout address match is the strongest signal,
// a coinbase tag the second. Blocks that match neither stay "Unidentified".
package pools

import (
	"bytes"
	"strings"

	"dogego/chain"
	"dogego/wire"
)

// Attribution is how a block was attributed to a pool.
type Attribution struct {
	// Name is the pool display name, or "" when unidentified.
	Name string `json:"name,omitempty"`
	// Method is "address" (payout address table), "tag" (coinbase text), or "".
	Method string `json:"method,omitempty"`
	// Address is the first payout address in the Dogecoin coinbase (any type).
	Address string `json:"address,omitempty"`
	// Tag is the printable text found in the coinbase scriptSig that matched.
	Tag string `json:"tag,omitempty"`
	// CoinbaseText is the printable portion of the Dogecoin coinbase scriptSig.
	CoinbaseText string `json:"coinbase_text,omitempty"`
	// ParentCoinbaseText is the printable portion of the AuxPoW parent coinbase.
	ParentCoinbaseText string `json:"parent_coinbase_text,omitempty"`
	// AuxPoW is true when the block carried a merge-mining proof.
	AuxPoW bool `json:"auxpow"`
}

// Identified is true when a pool name was assigned.
func (a Attribution) Identified() bool { return a.Name != "" }

// Label returns the pool name or "Unidentified".
func (a Attribution) Label() string {
	if a.Name != "" {
		return a.Name
	}
	return Unidentified
}

// Unidentified is the label for blocks with no pool match.
const Unidentified = "Unidentified"

type tagRule struct {
	name string
	// tags are matched case-insensitively against the coinbase text.
	tags []string
}

// tagRules is checked in order; put more specific tags before generic ones.
var tagRules = []tagRule{
	{"F2Pool", []string{"/f2pool/", "f2pool", "\xf0\x9f\x90\x9f" /* 🐟 */, "七彩神仙鱼"}},
	{"ViaBTC", []string{"/viabtc/", "viabtc"}},
	{"AntPool", []string{"/antpool/", "mined by antpool", "antpool"}},
	{"Binance Pool", []string{"/binance/", "binance"}},
	{"Poolin", []string{"/poolin.com/", "/poolin/", "poolin"}},
	{"BTC.com", []string{"/btc.com/", "btccom", "btc.com"}},
	{"BTC.TOP", []string{"/btc.top/", "btc.top"}},
	{"Luxor", []string{"/luxor/", "luxor"}},
	{"litecoinpool.org", []string{"/litecoinpool.org/", "litecoinpool"}},
	{"LTC.TOP", []string{"/ltc.top/", "ltc.top"}},
	{"EMCD", []string{"/emcdpool/", "/emcd/", "emcd"}},
	{"KuPool", []string{"/kupool/", "kupool"}},
	{"Huobi Pool", []string{"/huobipool/", "/huobi/", "huobi"}},
	{"OKEx Pool", []string{"/okex/", "/okpool.top/", "okpool", "okex"}},
	{"Easy2Mine", []string{"/e2m/", "easy2mine", "e2m.ltd"}},
	{"Prohashing", []string{"/prohashing/", "prohashing"}},
	{"NiceHash", []string{"/nicehash/", "nicehash"}},
	{"zpool", []string{"zpool.ca", "zpool"}},
	{"Zergpool", []string{"zergpool"}},
	{"Mining-Dutch", []string{"mining-dutch", "miningdutch"}},
	{"Trustpool", []string{"/trustpool/", "trustpool"}},
	{"Hummerpool", []string{"/hummerpool/", "hummerpool"}},
	{"SBI Crypto", []string{"/sbicrypto/", "sbicrypto"}},
	{"SigmaPool", []string{"/sigmapool/", "sigmapool"}},
	{"SpiderPool", []string{"/spiderpool/", "spiderpool"}},
	{"LTC1BTC", []string{"ltc1btc"}},
	{"Rawpool", []string{"/rawpool/", "rawpool"}},
	{"BitDeer", []string{"/bitdeer/", "bitdeer"}},
	{"Foundry", []string{"/foundry/", "foundry"}},
	{"Mining Pool Hub", []string{"miningpoolhub"}},
	{"MultiPool", []string{"multipool.us", "multipool"}},
	{"Hashpool", []string{"hashpool"}},
	{"LTC.TOP", []string{"ltctop"}},
	{"1THash", []string{"1thash"}},
	{"58COIN", []string{"58coin"}},
	{"Lubian", []string{"lubian"}},
	{"BTCC", []string{"/btcc/"}},
	{"BW Pool", []string{"/bw pool/", "bw.com"}},
	{"DPOOL", []string{"/dpool.top/", "dpool"}},
	{"WAYI.CN", []string{"wayi.cn"}},
	{"Bixin", []string{"/bixin/", "bixin"}},
	{"BTPool", []string{"btpool"}},
	{"Solo CKPool", []string{"ckpool"}},
	{"TBDice", []string{"tbdice"}},
	{"CoinMine", []string{"coinmine.pl"}},
	{"Litecoin Pool (LTCPool)", []string{"ltcpool"}},
	{"GiveMeCoins", []string{"give-me-coins", "givemecoins"}},
	{"WeMineLTC", []string{"wemineltc"}},
	{"DogeChain Pool", []string{"dogechain"}},
	{"Dogehouse", []string{"dogehouse"}},
	{"AikaPool", []string{"aikapool"}},
	{"Fast-Pool", []string{"fast-pool"}},
	{"Hash-to-Coins", []string{"hash-to-coins", "hashtocoins"}},
	{"2Miners", []string{"2miners"}},
	{"Braiins", []string{"/braiins/", "braiins", "/slush/"}},
}

// payoutAddrs maps a known Dogecoin coinbase payout address to a pool. Addresses
// are mainnet base58 (P2PKH "D…", P2SH "A…" / "9…").
var payoutAddrs = map[string]string{
	// F2Pool
	"D8AXXiGEZeZnMKTKnC9AWB3YUU4jfMAmYU": "F2Pool",
	// ViaBTC
	"DSTdcK1wdUFnCoAaYhR2tDMQHU78u1ZoE6": "ViaBTC",
	"DHf4MrDg2ZFoxdc3KobndrF1iLV65KTAPa": "ViaBTC",
	"DKreTpCAHECHMdQPrbYJjPZ6No9UmSJpn1": "ViaBTC",
	"DNcn6yMegkfh13SgW5hWDmHJGmrB7f12Vv": "ViaBTC",
	"DCbLnMPJJeWsMVMBtPtcXEKgJ1SXZYwTFf": "ViaBTC",
	"DRxDNaUsjdvHqikZP4xvezH5PiSjrgRamm": "ViaBTC",
	// AntPool
	"DTZSTXecLmSXpRGSfht4tAMyqra1wsL7xb": "AntPool",
	// KuPool
	"A8x177ySgB3BMr3LXYHWp7dLKNAjxo4hGJ": "KuPool",
}

// KnownPools returns the pool names this package can attribute (sorted order not guaranteed).
func KnownPools() []string {
	seen := map[string]struct{}{}
	var out []string
	for _, r := range tagRules {
		if _, ok := seen[r.name]; ok {
			continue
		}
		seen[r.name] = struct{}{}
		out = append(out, r.name)
	}
	for _, n := range payoutAddrs {
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

// PoolForAddress returns the pool paid at a known payout address, or "".
func PoolForAddress(addr string) string {
	return payoutAddrs[addr]
}

// PoolForTag scans printable coinbase text for a known pool tag. It returns the
// pool name and the matched tag, or "", "".
func PoolForTag(text string) (name, tag string) {
	if text == "" {
		return "", ""
	}
	lower := strings.ToLower(text)
	for _, r := range tagRules {
		for _, t := range r.tags {
			if strings.Contains(lower, strings.ToLower(t)) {
				return r.name, t
			}
		}
	}
	return "", ""
}

// PrintableText keeps the human-readable runs of a coinbase scriptSig (letters,
// digits, punctuation, spaces and valid UTF-8 above ASCII), dropping the push
// opcodes, height encoding and extranonce bytes.
func PrintableText(script []byte) string {
	if len(script) == 0 {
		return ""
	}
	// Skip the BIP34 height push (OP_PUSH1..4 + little-endian height) so its
	// bytes do not glue onto the pool tag that usually follows.
	if n := int(script[0]); n >= 1 && n <= 4 && len(script) > n {
		script = script[n+1:]
	}
	var sb strings.Builder
	run := 0
	flush := func() {
		if run > 0 && run < 3 {
			// Drop tiny accidental runs ("a", "/1") that are just binary noise.
			s := sb.String()
			sb.Reset()
			sb.WriteString(s[:len(s)-run])
		}
		run = 0
	}
	for i := 0; i < len(script); {
		b := script[i]
		if b >= 0x20 && b < 0x7f {
			sb.WriteByte(b)
			run++
			i++
			continue
		}
		if b >= 0xc2 {
			// Accept a valid multi-byte UTF-8 sequence (pool emoji tags).
			if n := utf8Len(script[i:]); n > 0 {
				sb.Write(script[i : i+n])
				run += n
				i += n
				continue
			}
		}
		flush()
		if sb.Len() > 0 {
			s := sb.String()
			if !strings.HasSuffix(s, " ") {
				sb.WriteByte(' ')
			}
		}
		i++
	}
	flush()
	return strings.TrimSpace(sb.String())
}

func utf8Len(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	var n int
	switch {
	case b[0]&0xe0 == 0xc0:
		n = 2
	case b[0]&0xf0 == 0xe0:
		n = 3
	case b[0]&0xf8 == 0xf0:
		n = 4
	default:
		return 0
	}
	if len(b) < n {
		return 0
	}
	for i := 1; i < n; i++ {
		if b[i]&0xc0 != 0x80 {
			return 0
		}
	}
	return n
}

// IdentifyPayload attributes a full block payload (header [+AuxPoW] + txs).
func IdentifyPayload(payload []byte, pubVer, scriptVer byte) Attribution {
	var a Attribution
	if len(payload) < 80 {
		return a
	}
	cb, _, err := wire.ReadTxAtIndex(payload, 0)
	if err == nil {
		a = identifyFromCoinbase(cb, pubVer, scriptVer)
	}
	if _, aux, err := wire.BlockHeaderAuxFromPayload(payload); err == nil && aux != nil {
		a.AuxPoW = true
		if aux.Coinbase != nil && len(aux.Coinbase.Vin) > 0 {
			a.ParentCoinbaseText = PrintableText(aux.Coinbase.Vin[0].Script)
			if a.Name == "" {
				if n, t := PoolForTag(a.ParentCoinbaseText); n != "" {
					a.Name, a.Method, a.Tag = n, "tag", t
				}
			}
		}
	}
	return a
}

// IdentifyCoinbase attributes using only the Dogecoin coinbase transaction
// (no AuxPoW parent available).
func IdentifyCoinbase(cb *wire.Tx, pubVer, scriptVer byte) Attribution {
	return identifyFromCoinbase(cb, pubVer, scriptVer)
}

func identifyFromCoinbase(cb *wire.Tx, pubVer, scriptVer byte) Attribution {
	var a Attribution
	if cb == nil {
		return a
	}
	for _, o := range cb.Vout {
		addr := chain.ScriptPubKeyAddress(o.PkScript, pubVer, scriptVer)
		if addr == "" {
			continue
		}
		if a.Address == "" {
			a.Address = addr
		}
		if n := PoolForAddress(addr); n != "" {
			a.Name, a.Method = n, "address"
			a.Address = addr
			break
		}
	}
	if len(cb.Vin) > 0 {
		a.CoinbaseText = PrintableText(cb.Vin[0].Script)
		if a.Name == "" {
			if n, t := PoolForTag(a.CoinbaseText); n != "" {
				a.Name, a.Method, a.Tag = n, "tag", t
			}
		}
	}
	return a
}

// IsCoinbaseScriptMatch is a helper for tests and tooling: true when raw
// scriptSig bytes contain tag (case-sensitive byte match).
func IsCoinbaseScriptMatch(script []byte, tag string) bool {
	return bytes.Contains(script, []byte(tag))
}
