// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package dgr

import (
	"bytes"
	"errors"
	"net"
	"strconv"

	"dogego/wire"
)

// maxTunnelConnsPerSession bounds TCP sockets one relay client can make the
// operator hold open at once.
const maxTunnelConnsPerSession = 16

var (
	errProxyTarget = errors.New("dgr: proxy target not allowed")
	errProxyFrame  = errors.New("dgr: proxy payload is not an allowed P2P frame")
)

var cgnatSharedSpace = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// proxyAllowedCommands are the P2P messages a tunnelled Dogecoin session needs.
var proxyAllowedCommands = map[string]bool{
	"version": true, "verack": true, "ping": true, "pong": true,
	"getheaders": true, "headers": true, "getblocks": true, "getdata": true,
	"inv": true, "notfound": true, "tx": true, "block": true,
	"getaddr": true, "addr": true, "sendheaders": true, "sendcmpct": true,
	"cmpctblock": true, "getblocktxn": true, "blocktxn": true,
	"feefilter": true, "reject": true, "mempool": true,
	"wtxidrelay": true, "sendaddrv2": true, "addrv2": true,
}

// checkProxyTarget allows public IP literals, plus this operator's own P2P
// listener on loopback. Hostnames, private/LAN, link-local, CGNAT shared space
// and multicast targets are refused so the relay cannot be used to reach or
// scan the operator's local network.
func checkProxyTarget(peer string, ownP2PPort int) error {
	host, portStr, err := net.SplitHostPort(peer)
	if err != nil {
		return errProxyTarget
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return errProxyTarget
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return errProxyTarget
	}
	if ip.IsLoopback() {
		if ownP2PPort > 0 && port == ownP2PPort {
			return nil
		}
		return errProxyTarget
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return errProxyTarget
	}
	if v4 := ip.To4(); v4 != nil && cgnatSharedSpace.Contains(v4) {
		return errProxyTarget
	}
	return nil
}

// checkProxyFrame requires exactly one well-formed P2P frame (network magic,
// checksum, length) carrying an allowed command.
func checkProxyFrame(wireMsg []byte, magic [4]byte) error {
	r := bytes.NewReader(wireMsg)
	cmd, _, err := wire.ReadMessageMax(r, magic, maxP2PFrameWire)
	if err != nil || r.Len() != 0 || !proxyAllowedCommands[cmd] {
		return errProxyFrame
	}
	return nil
}
