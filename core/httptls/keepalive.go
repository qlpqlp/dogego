// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package httptls

import (
	"net"
	"time"
)

// rpcTCPKeepAlive is short enough to refresh typical home-router NAT mappings
// so miner/exchange HTTP keep-alives are not dropped as idle.
const rpcTCPKeepAlive = 15 * time.Second

type keepAliveListener struct {
	net.Listener
}

func wrapKeepAlive(ln net.Listener) net.Listener {
	if ln == nil {
		return nil
	}
	return keepAliveListener{Listener: ln}
}

func (l keepAliveListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tuneKeepAlive(c)
	return c, nil
}

// TuneTCPKeepAlive enables TCP keep-alive and TCP_NODELAY on accepted or dialed sockets.
func TuneTCPKeepAlive(c net.Conn) {
	tuneKeepAlive(c)
}

func tuneKeepAlive(c net.Conn) {
	tc, ok := c.(*net.TCPConn)
	if !ok || tc == nil {
		return
	}
	_ = tc.SetKeepAlive(true)
	_ = tc.SetKeepAlivePeriod(rpcTCPKeepAlive)
	_ = tc.SetNoDelay(true)
}
