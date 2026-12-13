// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"strconv"
	"testing"

	"dogego/consensus"
)

// testOnlyRoomyFeeHistory is a test-only fixture: blocks with room, where 0.01 DOGE/kB
// confirms next block and one tx per block overpays at 50 DOGE/kB.
func testOnlyRoomyFeeHistory() *consensus.FeeHistory {
	h := consensus.NewFeeHistory(0)
	for b := 0; b < 40; b++ {
		h.NotifyBlockHeight(int64(1000 + b))
		samples := make([]consensus.MempoolConfirmSample, 0, 31)
		for i := 0; i < 30; i++ {
			samples = append(samples, consensus.MempoolConfirmSample{
				TxID:         "t" + strconv.Itoa(b) + "_" + strconv.Itoa(i),
				FeeratePerKB: 1_000_000,
				BlocksWaited: 1,
			})
		}
		samples = append(samples, consensus.MempoolConfirmSample{
			TxID:         "big" + strconv.Itoa(b),
			FeeratePerKB: 5_000_000_000,
			BlocksWaited: 1,
		})
		h.RecordMempoolConfirmedSamples(samples)
	}
	return h
}

func TestSmartFeeFollowsConfirmStatsNotMempoolMax(t *testing.T) {
	paths := &DataPaths{
		FeeHistory: testOnlyRoomyFeeHistory(),
		MempoolFeeEstimateConservative: func(int) uint64 {
			return 5_000_000_000
		},
	}
	for _, target := range []int{2, 6, 24} {
		for _, conservative := range []bool{true, false} {
			rate, blocks, errs := smartFeeKoinuPerKB(paths, target, conservative)
			if len(errs) != 0 || blocks <= 0 {
				t.Fatalf("target %d conservative=%v: blocks=%d errs=%v", target, conservative, blocks, errs)
			}
			if rate < 900_000 || rate > 1_100_000 {
				t.Fatalf("target %d conservative=%v: rate %d koinu/kB, want about 0.01 DOGE/kB", target, conservative, rate)
			}
		}
	}
}

func TestSmartFeeWithoutConfirmStatsReportsInsufficient(t *testing.T) {
	paths := &DataPaths{
		FeeHistory: consensus.NewFeeHistory(0),
		MempoolFeeEstimateConservative: func(int) uint64 {
			return 5_000_000_000
		},
	}
	rate, blocks, errs := smartFeeKoinuPerKB(paths, 6, true)
	if len(errs) == 0 || blocks != 0 || rate != consensus.MinRelayTxFeePerKB() {
		t.Fatalf("rate=%d blocks=%d errs=%v, want min relay with INSUFFICIENT_FEE", rate, blocks, errs)
	}
}
