// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import (
	"context"
	"sync"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/config"
	"dogego/node/dgr"
)

// bothModeAutoPreferDGRFirst is the dial order for both/classic after the
// auto-client switch. False means TCP first and DGR only when TCP fails.
// A missing inbound peer is normal NAT, not a reason to black-hole clearnet.
func bothModeAutoPreferDGRFirst() bool { return false }

// dgrNoInboundGrace is how long a listening node may wait with zero inbound peers
// before enabling outbound DGR client mode. Custom listen ports count the same as 22556.
const dgrNoInboundGrace = 10 * time.Minute

const (
	maxDGRHintsPerMessage = 16
	maxDGRPinnedHints     = 4
)

// bootDGR starts DGR when enabled and configures global P2P tunnel dialing.
// onOperatorAdvertise updates NODE_DOGEGO_RELAY_CGNAT on new handshakes when
// both-mode auto-enables the inbound operator.
func bootDGR(
	ctx context.Context,
	cfg Config,
	p2pMode string,
	netSlug string,
	p2pPort int,
	p chain.Params,
	addedNodes *AddedNodeStore,
	dgrAdvertiseP2P *string,
	peerSource dgr.P2PPeerSource,
	peerMgr **PeerMgr,
	chainRoot string,
	confFile *config.File,
	onOperatorAdvertise func(operator bool),
) *dgr.Manager {
	if !cfg.DogeGoRelayCGNAT.Enabled {
		return nil
	}
	hooks := &dgr.P2PHooks{Magic: p.Magic}
	hooks.LearnedDir = chainRoot
	hooks.OnSeedsMerge = func(seeds []string) {
		if confFile == nil || cfg.ConfSavePath == "" {
			return
		}
		if err := PersistDGRRelaySeeds(cfg.ConfSavePath, confFile, seeds); err != nil {
			applog.Line("dgr", "persist relay_seeds: "+err.Error())
			return
		}
		applog.Line("dgr", "updated Public relay addresses (relay_seeds) from DGR operators")
	}
	var hintMu sync.Mutex
	hintPinned := make(map[string]bool)
	hooks.OnPeerHints = func(hints []string) {
		if len(hints) > maxDGRHintsPerMessage {
			hints = hints[:maxDGRHintsPerMessage]
		}
		for i, h := range hints {
			addr, err := NormalizeNodeAddr(h, p2pPort)
			if err != nil {
				continue
			}
			if peerMgr != nil && *peerMgr != nil {
				(*peerMgr).NoteAddr(addr)
			}
			// A relay is unauthenticated: only its own advertised P2P address
			// (first hint) may become a preferred addnode, and only a few in total,
			// so one relay cannot fill every outbound slot with its own peers.
			if i > 0 || IsSelfAddr(addr) {
				continue
			}
			hintMu.Lock()
			pin := hintPinned[addr] || len(hintPinned) < maxDGRPinnedHints
			if pin {
				hintPinned[addr] = true
			}
			hintMu.Unlock()
			if !pin {
				continue
			}
			addedNodes.Add(addr)
			if peerMgr != nil && *peerMgr != nil {
				(*peerMgr).SetPreferredPeers(addedNodes.List())
			}
			applog.Line("dgr", "peer hint addnode "+addr)
		}
	}
	hooks.PeerHints = func() []string {
		out := make([]string, 0, 4+len(addedNodes.List()))
		if dgrAdvertiseP2P != nil && *dgrAdvertiseP2P != "" {
			out = append(out, *dgrAdvertiseP2P)
		}
		out = append(out, addedNodes.List()...)
		return out
	}
	hooks.RelayBook = func() dgr.RelayAddrBook {
		return peerMgrRelayBook(peerMgr)
	}
	hooks.OnTunnelPush = DeliverTunnelPush
	// Only map relay seeds into addnode when this node is already an outbound
	// DGR client (cgnat, or outbound_relay). Manual addnode / LAN pairing must
	// not look like "DGR started" just because seeds exist in conf.
	if cfg.DogeGoRelayCGNAT.RoleOutbound(p2pMode) {
		for _, addr := range relaySeedHostP2PAddrs(cfg.DogeGoRelayCGNAT.RelaySeeds, p2pPort) {
			addedNodes.Add(addr)
			if peerMgr != nil && *peerMgr != nil {
				(*peerMgr).NoteAddr(addr)
				(*peerMgr).SetPreferredPeers(addedNodes.List())
			}
			applog.Line("dgr", "relay seed addnode "+addr)
		}
	}
	mgr, err := dgr.Start(ctx, cfg.DogeGoRelayCGNAT, p2pMode, netSlug, p2pPort, peerSource, hooks)
	if err != nil {
		applog.Line("dgr", "start: "+err.Error())
		return nil
	}
	// DGR-first only in cgnat mode. both/classic stay TCP-first until auto-client.
	preferFirst := p2pMode == P2PModeCGNAT
	ConfigureDGRTunnelDial(mgr.RelayP2PFrame, mgr.UsingRelay, preferFirst, p.Magic)
	if preferFirst {
		applog.Line("dgr", "outbound relay client: prefer DGR tunnel before TCP for outbound P2P dials")
	} else if cfg.DogeGoRelayCGNAT.RoleOutbound(p2pMode) {
		applog.Line("dgr", "outbound relay client: TCP first, DGR tunnel fallback")
	} else if p2pMode == P2PModeBoth || p2pMode == P2PModeClassic {
		applog.Line("dgr", "both/classic: auto DGR roles from inbound (operator if reachable, client if not)")
	}
	go watchBothModeAutoDGR(ctx, mgr, peerMgr, p2pMode, p.Magic, onOperatorAdvertise)
	return mgr
}

// watchBothModeAutoDGR picks DGR roles from classic reachability:
//   - any inbound peer on the listen port (default or custom) → operator (help others)
//   - no inbound after grace → outbound DGR client as a TCP fallback
//
// both/classic never dial the tunnel before TCP. Manual addnode alone does not
// force either role. CGNAT mode is DGR-first from startup and does not use this loop.
func watchBothModeAutoDGR(ctx context.Context, mgr *dgr.Manager, peerMgr **PeerMgr, p2pMode string, magic [4]byte, onOperatorAdvertise func(operator bool)) {
	if mgr == nil {
		return
	}
	if p2pMode == P2PModeCGNAT {
		return
	}
	startedAt := time.Now()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	operatorOn := mgr.InboundRelay()
	clientOn := false
	preferDGR := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if peerMgr == nil || *peerMgr == nil {
			continue
		}
		total, inbound, outboundRelay := (*peerMgr).ConnectionBreakdown()
		outPeers := outboundRelay
		if outPeers < 1 {
			outPeers = total - inbound
		}
		if inbound > 0 {
			if !operatorOn && mgr.EnsureInboundOperator() {
				operatorOn = true
				if onOperatorAdvertise != nil {
					onOperatorAdvertise(true)
				}
			}
			if preferDGR {
				ConfigureDGRTunnelDial(mgr.RelayP2PFrame, mgr.UsingRelay, bothModeAutoPreferDGRFirst(), magic)
				preferDGR = false
				applog.Line("dgr", "inbound peer on listen port: operator mode; TCP first (classic + help CGNAT peers)")
			} else if operatorOn {
				// Keep advertising operator while inbound works.
			}
			continue
		}
		// No classic inbound yet.
		if time.Since(startedAt) < dgrNoInboundGrace {
			continue
		}
		if outPeers < 1 {
			continue
		}
		if !clientOn && mgr.EnsureOutboundClient() {
			clientOn = true
			// TCP stays first. No inbound on the listen port is normal NAT: outbound
			// TCP still reaches the mesh. DGR-first returned a tunnel conn before any
			// byte flowed, so a quiet relay made every probe wait out the proxy
			// timeout and the header tip froze (live: tip stuck, "0 connected",
			// "dgr: p2p proxy timeout"). DGR remains the fallback when TCP itself fails.
			ConfigureDGRTunnelDial(mgr.RelayP2PFrame, mgr.UsingRelay, bothModeAutoPreferDGRFirst(), magic)
			preferDGR = false
			if operatorOn && onOperatorAdvertise != nil {
				// Still listening, but stop claiming operator reachability until inbound returns.
				onOperatorAdvertise(false)
			}
			applog.Line("dgr", "no inbound after grace: DGR client ready, outbound dials stay TCP first")
		} else if clientOn && preferDGR {
			ConfigureDGRTunnelDial(mgr.RelayP2PFrame, mgr.UsingRelay, bothModeAutoPreferDGRFirst(), magic)
			preferDGR = false
			applog.Line("dgr", "inbound lost: outbound dials stay TCP first, DGR only if TCP fails")
		}
	}
}
