// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import (
	"errors"
	"os"
	"testing"
)

func TestRelayReadTimeoutKeepsTipAnnouncementSession(t *testing.T) {
	if !keepRelaySessionAfterReadError(os.ErrDeadlineExceeded) {
		t.Fatal("quiet relay read deadline must be a poll tick, not a disconnect")
	}
	if keepRelaySessionAfterReadError(errors.New("connection reset")) {
		t.Fatal("non-timeout read failure must close the relay session")
	}
}
