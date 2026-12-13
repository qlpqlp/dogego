// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"

	"dogego/wire"
)

func TestNoteSendCmpctEphemeral(t *testing.T) {
	body, err := wire.EncodeSendCmpct(true, 1)
	if err != nil {
		t.Fatal(err)
	}
	announce, err := NoteSendCmpctEphemeral(body)
	if err != nil || !announce {
		t.Fatalf("announce %v err %v", announce, err)
	}
}
