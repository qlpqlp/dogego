// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/wire"
)

const (
	// handshakeTotalTimeout bounds version/verack even when the peer keeps the
	// per-read deadline alive with filler messages.
	handshakeTotalTimeout = 60 * time.Second
	// handshakeMaxPayload caps frames before verack; version is a few hundred bytes.
	handshakeMaxPayload = 64 * 1024
	handshakeMaxIgnored = 32
)

// handshakeNonces holds the version nonces of our handshakes still in progress
// (Core CheckIncomingNonce). Both ends of a self-connection are in this process,
// so each side sees the other's nonce here before either sends verack. A node
// reachable at its own LAN address otherwise served itself headers and counted
// its own tip as a peer in fork elections.
var handshakeNonces sync.Map // uint64 -> net.Conn carrying that handshake

// inboundHandshakeConns marks accepted connections so a self-connection records
// the dialing side's address, not the inbound side's ephemeral source port.
var inboundHandshakeConns sync.Map // net.Conn -> struct{}

// dialedConnAddrs keeps the host:port string a dial used (a hostname such as an
// addnode DNS name) so it is remembered as self, not only the resolved IP.
var dialedConnAddrs sync.Map // net.Conn -> string

// ErrConnectedToSelf means the peer's version nonce is one of ours.
var ErrConnectedToSelf = errors.New("connected to self (version nonce matches our own)")

// selfAddrs are host:port strings that answered with our own nonce. Gossip and
// DGR hints keep re-offering our address, so dials skip them for the process lifetime.
var selfAddrs sync.Map // string -> struct{}

// IsSelfAddr reports whether addr was seen to be this node.
func IsSelfAddr(addr string) bool {
	_, ok := selfAddrs.Load(addr)
	return ok
}

// noteSelfConnection records the outbound end of a self-connection. Either end
// may detect it first, so both connections are examined.
func noteSelfConnection(ends ...net.Conn) {
	for _, c := range ends {
		if c == nil {
			continue
		}
		if _, inbound := inboundHandshakeConns.Load(c); inbound {
			continue
		}
		addrs := []string{c.RemoteAddr().String()}
		if d, ok := dialedConnAddrs.Load(c); ok && d.(string) != addrs[0] {
			addrs = append(addrs, d.(string))
		}
		for _, addr := range addrs {
			if _, loaded := selfAddrs.LoadOrStore(addr, struct{}{}); !loaded {
				applog.Line("net", "connected to self via "+addr+"; no longer dialing that address")
			}
		}
	}
}

// markInboundHandshake flags an accepted connection for the duration of its handshake.
func markInboundHandshake(conn net.Conn) func() {
	inboundHandshakeConns.Store(conn, struct{}{})
	return func() { inboundHandshakeConns.Delete(conn) }
}

func noteDialedConnAddr(conn net.Conn, addr string) {
	if conn != nil && addr != "" {
		dialedConnAddrs.Store(conn, addr)
	}
}

// Handshake completes version/verack with a peer using chain params.
// On success returns a decoded copy of the peer's first "version" message (for getpeerinfo / logs).
// Handshake completes version/verack. localServices is NODE_* bits (0 → p.NodeNetwork only).
func Handshake(ctx context.Context, conn net.Conn, p chain.Params, userAgent string, localServices uint64) (*wire.DecodedVersion, error) {
	return handshake(ctx, conn, p, userAgent, localServices, true)
}

// HandshakeDownloadOnly is MemeBlocks-style: services=0, relay=false, no sendcmpct.
// Used for block-assist peers so they do not push tx/inv chatter during body IBD.
func HandshakeDownloadOnly(ctx context.Context, conn net.Conn, p chain.Params, userAgent string) (*wire.DecodedVersion, error) {
	return handshake(ctx, conn, p, userAgent, 0, false)
}

func handshake(ctx context.Context, conn net.Conn, p chain.Params, userAgent string, localServices uint64, relay bool) (*wire.DecodedVersion, error) {
	tcpAddr, ok := conn.RemoteAddr().(*net.TCPAddr)
	if !ok {
		return nil, fmt.Errorf("expected TCP remote address")
	}
	var nonceBuf [8]byte
	if _, err := rand.Read(nonceBuf[:]); err != nil {
		return nil, err
	}
	nonce := binary.LittleEndian.Uint64(nonceBuf[:])
	handshakeNonces.Store(nonce, conn)
	defer handshakeNonces.Delete(nonce)
	defer dialedConnAddrs.Delete(conn)
	if localServices == 0 && relay {
		localServices = p.NodeNetwork
	}
	localIP, localPort := AdvertisedLocal()
	payload := wire.BuildVersionPayloadWithLocal(p.ProtocolVersion, localServices, tcpAddr.IP, uint16(tcpAddr.Port), localIP, localPort, nonce, userAgent, AdvertisedVersionStartHeight(), relay)
	if err := wire.WriteMessage(conn, p.Magic, "version", payload); err != nil {
		return nil, err
	}
	gotVer := false
	var peer *wire.DecodedVersion
	overall := time.Now().Add(handshakeTotalTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(overall) {
		overall = dl
	}
	ignored := 0
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		now := time.Now()
		if !now.Before(overall) {
			return nil, fmt.Errorf("handshake timed out")
		}
		readBy := now.Add(20 * time.Second)
		if readBy.After(overall) {
			readBy = overall
		}
		_ = conn.SetReadDeadline(readBy)
		cmd, pl, err := wire.ReadMessageMax(conn, p.Magic, handshakeMaxPayload)
		if err != nil {
			return nil, err
		}
		switch cmd {
		case "version":
			if !gotVer {
				gotVer = true
				dv, err := wire.ParseVersionPayload(pl)
				if err != nil {
					return nil, fmt.Errorf("peer version: %w", err)
				}
				if owner, self := handshakeNonces.Load(dv.Nonce); self && dv.Nonce != 0 {
					noteSelfConnection(conn, owner.(net.Conn))
					return nil, ErrConnectedToSelf
				}
				peer = dv
				if err := wire.WriteMessage(conn, p.Magic, "verack", nil); err != nil {
					return nil, err
				}
			}
		case "verack":
			if !gotVer {
				return nil, fmt.Errorf("verack before version")
			}
			if err := wire.WriteMessage(conn, p.Magic, "sendheaders", nil); err != nil {
				return nil, err
			}
			if relay {
				if body, err := wire.DefaultSendCmpctDecline(); err == nil {
					_ = wire.WriteMessage(conn, p.Magic, "sendcmpct", body)
				}
			}
			return peer, nil
		case "reject":
			rj, err := wire.DecodeRejectPayload(pl)
			if err != nil {
				return nil, fmt.Errorf("peer reject (unparseable): %w", err)
			}
			return nil, fmt.Errorf("peer sent reject: %s", rj.String())
		default:
			// ignore sendheaders, wtxidrelay, sendaddrv2, etc.
			ignored++
			if ignored > handshakeMaxIgnored {
				return nil, fmt.Errorf("too many messages before verack")
			}
		}
	}
}
