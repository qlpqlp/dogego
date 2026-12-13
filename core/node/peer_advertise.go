// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"strings"
	"time"

	"dogego/applog"
	"dogego/wire"
)

// AdvertiseLocal pushes this node's routable address to outbound peers (Core AdvertizeLocal).
func (pm *PeerMgr) AdvertiseLocal() {
	if pm == nil {
		return
	}
	body, ok := pm.localAddrPayload()
	if !ok {
		return
	}
	pm.mu.Lock()
	writers := make([]*MsgWriter, 0, len(pm.sessions))
	for _, link := range pm.sessions {
		if link == nil || link.mw == nil {
			continue
		}
		writers = append(writers, link.mw)
	}
	pm.mu.Unlock()
	n := 0
	for _, w := range writers {
		if w.Write("addr", body) == nil {
			n++
		}
	}
	if n > 0 {
		ip, port := AdvertisedLocal()
		applog.Line("net", "advertising local address "+net.JoinHostPort(ip.String(), itoa(int(port)))+" to "+itoa(n)+" peer(s)")
	}
}

func (pm *PeerMgr) advertiseLocalTo(mw *MsgWriter) {
	if pm == nil || mw == nil {
		return
	}
	body, ok := pm.localAddrPayload()
	if !ok {
		return
	}
	_ = mw.Write("addr", body)
}

func (pm *PeerMgr) localAddrPayload() ([]byte, bool) {
	ip, port := AdvertisedLocal()
	if !IsIPPortRoutable(ip, port) {
		return nil, false
	}
	body, err := wire.EncodeAddrPayload([]wire.NetAddress{{
		Time:     uint32(time.Now().Unix()),
		Services: pm.advertisedServices(),
		IP:       ip,
		Port:     port,
	}})
	if err != nil || len(body) == 0 {
		return nil, false
	}
	return body, true
}

// AddrSampleForGetAddr is the getaddr reply, with this node's routable address first when known.
func (pm *PeerMgr) AddrSampleForGetAddr(n int) []wire.NetAddress {
	if pm == nil {
		return nil
	}
	addrs := pm.AddrSample(n)
	ip, port := AdvertisedLocal()
	if !IsIPPortRoutable(ip, port) {
		return addrs
	}
	self := wire.NetAddress{
		Time:     uint32(time.Now().Unix()),
		Services: pm.advertisedServices(),
		IP:       ip,
		Port:     port,
	}
	return append([]wire.NetAddress{self}, addrs...)
}

// noteSeenLocal learns our public IP from a peer's version.addr_you (Core
// GetAddrLocal / IsPeerAddrLocalGood / AdvertiseLocal). Outbound peers report
// a NAT ephemeral port; Core still advertises GetListenPort on that IP.
func (pm *PeerMgr) noteSeenLocal(dv *wire.DecodedVersion) {
	if pm == nil || dv == nil || dv.AddrYouIP == nil {
		return
	}
	if !IsIPRoutable(dv.AddrYouIP) {
		return
	}
	pm.mu.Lock()
	listen := pm.listenPort
	method := pm.mappedMethod
	pm.mu.Unlock()
	if listen <= 0 {
		return
	}
	if method != "" && method != "peer" {
		return
	}
	pm.SetMappedExternal(dv.AddrYouIP.String(), listen, "peer")
	pm.AdvertiseLocal()
}

// SetManualExternalIP applies Core -externalip (manual port forward).
func (pm *PeerMgr) SetManualExternalIP(host string, port int) {
	if pm == nil {
		return
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if !IsIPRoutable(ip) || port <= 0 {
		return
	}
	pm.mu.Lock()
	if pm.listenPort <= 0 {
		pm.listenPort = port
	}
	pm.mu.Unlock()
	pm.SetMappedExternal(ip.String(), port, "manual")
	pm.AdvertiseLocal()
}
