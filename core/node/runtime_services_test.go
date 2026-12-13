// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"testing"
	"time"

	"dogego/analytics"
	"dogego/mempool"
)

func TestRuntimeServicesMempoolPause(t *testing.T) {
	pool := mempool.New(5)
	svc := NewRuntimeServices(RuntimeServicesConfig{Parent: context.Background(), Pool: pool})
	if err := svc.ApplyServiceAction("mempool", "pause"); err != nil {
		t.Fatal(err)
	}
	if !pool.Paused() {
		t.Fatal("expected paused")
	}
	if err := svc.ApplyServiceAction("mempool", "resume"); err != nil {
		t.Fatal(err)
	}
	if pool.Paused() {
		t.Fatal("expected resumed")
	}
}

func TestRuntimeServicesAnalyticsStartStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc := NewRuntimeServices(RuntimeServicesConfig{
		Parent: ctx,
		AnalyticsCfg: func() analytics.SidecarConfig {
			return analytics.SidecarConfig{ChainRoot: t.TempDir(), Tick: time.Hour}
		},
	})
	if err := svc.StartAnalytics(); err != nil {
		t.Fatal(err)
	}
	if err := svc.StartAnalytics(); err == nil {
		t.Fatal("expected already running error")
	}
	if err := svc.StopAnalytics(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if svc.AnalyticsRunning() {
		t.Fatal("expected stopped")
	}
}

func TestRuntimeServicesP2PConnectingNotStopped(t *testing.T) {
	svc := NewRuntimeServices(RuntimeServicesConfig{
		Parent: context.Background(),
		P2PStatus: func() map[string]any {
			return map[string]any{
				"connections_total":    0,
				"connections_outbound": 0,
				"health":               "starting",
				"health_message":       "Connecting to the network…",
				"peer_dialing":         true,
				"wired":                true,
			}
		},
	})
	var p2pRow ServiceStatus
	for _, row := range svc.Status() {
		if row.ID == "p2p" {
			p2pRow = row
			break
		}
	}
	if !p2pRow.Running {
		t.Fatal("P2P subsystem is part of the node process; must not report stopped while dialing")
	}
	if p2pRow.State != "connecting" {
		t.Fatalf("state=%q want connecting", p2pRow.State)
	}
	if p2pRow.Detail != "Connecting to the network…" {
		t.Fatalf("detail=%q", p2pRow.Detail)
	}

	svc.SetP2PStatus(func() map[string]any {
		return map[string]any{
			"connections_total":    float64(1),
			"connections_outbound": float64(1),
			"health":               "warming",
			"health_message":       "Multi-peer mode: sync active; adding relay peers…",
			"peer_addr":            "1.2.3.4:22556",
		}
	})
	for _, row := range svc.Status() {
		if row.ID == "p2p" {
			p2pRow = row
			break
		}
	}
	if p2pRow.State != "connecting" {
		t.Fatalf("warming state=%q want connecting", p2pRow.State)
	}
	if !p2pRow.Running {
		t.Fatal("warming P2P must stay running")
	}
}

func TestRuntimeServicesRPCStatus(t *testing.T) {
	svc := NewRuntimeServices(RuntimeServicesConfig{Parent: context.Background()})
	svc.SetRPCConfigured(true)
	st := svc.Status()
	var rpcRow ServiceStatus
	for _, row := range st {
		if row.ID == "rpc" {
			rpcRow = row
			break
		}
	}
	if rpcRow.Detail != "starting (bind pending)" {
		t.Fatalf("detail %q", rpcRow.Detail)
	}
	svc.SetRPCListening(true)
	st = svc.Status()
	for _, row := range st {
		if row.ID == "rpc" {
			rpcRow = row
			break
		}
	}
	if rpcRow.Detail != "warming up (port open; methods after chain init)" {
		t.Fatalf("detail %q", rpcRow.Detail)
	}
	svc.SetRPCDispatchReady(true)
	st = svc.Status()
	for _, row := range st {
		if row.ID == "rpc" {
			rpcRow = row
			break
		}
	}
	if rpcRow.Detail != "listening" {
		t.Fatalf("detail %q", rpcRow.Detail)
	}
}
