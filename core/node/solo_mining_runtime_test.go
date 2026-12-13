// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSoloMiningRuntimeNamesConfiguredPayout(t *testing.T) {
	rt := NewSoloMiningRuntime(SoloMiningRuntimeConfig{
		Parent:        context.Background(),
		PayoutAddress: "DTestMiningAddress",
		PayoutSource:  "miningaddress",
		Eligible: func() (bool, string) {
			return true, "ok"
		},
	})
	st := rt.ServiceStatus()
	if !strings.Contains(st.Detail, "coinbase pays configured miningaddress DTestMiningAddress") {
		t.Fatalf("detail=%q", st.Detail)
	}
}

func TestSoloMiningRuntimeServiceStatus(t *testing.T) {
	var active atomic.Bool
	rt := NewSoloMiningRuntime(SoloMiningRuntimeConfig{
		Parent:        context.Background(),
		Active:        &active,
		MineRequested: func() bool { return true },
		PayoutAddress: "nTestAddr",
		Eligible: func() (bool, string) {
			return true, "reboot testnet solo mining available"
		},
	})
	st := rt.ServiceStatus()
	if st.Running || len(st.Actions) != 1 || st.Actions[0] != "start" {
		t.Fatalf("stopped status %#v", st)
	}
	active.Store(true)
	st = rt.ServiceStatus()
	if !st.Running || len(st.Actions) != 2 || st.Actions[0] != "stop" {
		t.Fatalf("running status %#v", st)
	}
}

func TestSoloMiningRuntimeWaitsUntilTip(t *testing.T) {
	var active atomic.Bool
	rt := NewSoloMiningRuntime(SoloMiningRuntimeConfig{
		Parent: context.Background(),
		Active: &active,
		Eligible: func() (bool, string) {
			return true, "ok"
		},
	})
	rt.Configure(SoloMinerOpts{
		MiningAddr:    "nTestAddr",
		HeaderCatchUp: func() bool { return true },
	})
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	if active.Load() {
		t.Fatal("hasher must not start before the chain is at the tip")
	}
	st := rt.ServiceStatus()
	if st.Running || !st.CanStop || st.CanStart {
		t.Fatalf("waiting status %#v", st)
	}
	if !strings.HasPrefix(st.Detail, soloMiningWaitHeaders) {
		t.Fatalf("waiting detail=%q", st.Detail)
	}
	if err := rt.Stop(); err != nil {
		t.Fatal(err)
	}
	st = rt.ServiceStatus()
	if st.CanStop || !st.CanStart {
		t.Fatalf("after stop %#v", st)
	}
}

func TestSoloMiningRuntimeStopsWhenLeavingTip(t *testing.T) {
	var active atomic.Bool
	cancelled := false
	rt := NewSoloMiningRuntime(SoloMiningRuntimeConfig{
		Parent: context.Background(),
		Active: &active,
		Eligible: func() (bool, string) {
			return true, "ok"
		},
	})
	rt.Configure(SoloMinerOpts{
		MiningAddr:    "nTestAddr",
		HeaderCatchUp: func() bool { return true },
	})
	rt.desired.Store(true)
	active.Store(true)
	rt.mu.Lock()
	rt.cancel = func() {
		cancelled = true
		active.Store(false)
	}
	rt.mu.Unlock()
	rt.ReconcileTipGate()
	if !cancelled || active.Load() {
		t.Fatal("expected stop when mining while headers still trail the network")
	}
	if !strings.HasPrefix(rt.ServiceStatus().Detail, soloMiningWaitHeaders) {
		t.Fatalf("detail=%q", rt.ServiceStatus().Detail)
	}
}

func TestSoloMiningRuntimeIneligible(t *testing.T) {
	rt := NewSoloMiningRuntime(SoloMiningRuntimeConfig{
		Parent: context.Background(),
		Eligible: func() (bool, string) {
			return false, "background solo mining is reboot testnet only"
		},
	})
	st := rt.ServiceStatus()
	if len(st.Actions) != 0 {
		t.Fatalf("ineligible actions %#v", st.Actions)
	}
	if err := rt.Start(); err == nil {
		t.Fatal("expected start error when ineligible")
	}
}

func TestRuntimeServicesMiningActionUnknown(t *testing.T) {
	svc := NewRuntimeServices(RuntimeServicesConfig{Parent: context.Background()})
	svc.SetMining(NewSoloMiningRuntime(SoloMiningRuntimeConfig{Parent: context.Background()}))
	if err := svc.ApplyServiceAction("mining", "pause"); err == nil {
		t.Fatal("expected unknown action error")
	}
}

func TestRuntimeServicesAnalyticsActionsContextual(t *testing.T) {
	svc := NewRuntimeServices(RuntimeServicesConfig{Parent: context.Background()})
	st := svc.Status()
	var an ServiceStatus
	for _, row := range st {
		if row.ID == "analytics" {
			an = row
			break
		}
	}
	if len(an.Actions) != 1 || an.Actions[0] != "start" {
		t.Fatalf("stopped analytics actions %#v", an.Actions)
	}
}
