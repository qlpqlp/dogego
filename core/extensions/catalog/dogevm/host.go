// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package dogevm

import "encoding/json"

// Host is the minimal bridge the subprocess needs from DogeGo.
type Host interface {
	Log(line string)
	CallWalletRPC(method string, params []json.RawMessage) (interface{}, error)
	// ProvisionNewAddress unlocks the DogeGo wallet, creates one new address,
	// labels it for this extension, and returns only that address's WIF.
	ProvisionNewAddress(passphrase, label string) (address, wif string, err error)
}
