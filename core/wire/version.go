// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wire

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
)

// MaxUserAgentLen is the maximum accepted user-agent string length (Core-style cap).
const MaxUserAgentLen = 256

// DecodedVersion is the subset of the P2P "version" message body DogeGo decodes for RPC / logging.
type DecodedVersion struct {
	ProtocolVersion int32
	Services        uint64
	Timestamp       int64 // peer nTime from version (Unix seconds)
	UserAgent       string
	StartHeight     int32
	RelayTxes       bool   // BIP37 optional relay byte (default true when omitted)
	Nonce           uint64 // random per connection; matching one of ours means we dialed ourselves
	// AddrYou is the first address in the version message (sender's addr_recv):
	// on an inbound connection this is the address the peer dialed to reach us.
	AddrYouIP   net.IP
	AddrYouPort uint16
}

// TimeOffsetSeconds returns peer nTime minus now (Core getpeerinfo timeoffset).
func TimeOffsetSeconds(dv *DecodedVersion, nowUnix int64) int32 {
	if dv == nil || dv.Timestamp == 0 {
		return 0
	}
	if nowUnix <= 0 {
		nowUnix = 0
	}
	off := dv.Timestamp - nowUnix
	const max = int64(1<<31 - 1)
	const min = -int64(1 << 31)
	if off > max {
		return int32(max)
	}
	if off < min {
		return int32(min)
	}
	return int32(off)
}

// ParseVersionPayload decodes a standard post-INIT_PROTO_VERSION layout (version, services, time,
// addrYou, addrMe, nonce, user_agent, start_height, optional relay byte).
func ParseVersionPayload(pl []byte) (*DecodedVersion, error) {
	r := bytes.NewReader(pl)
	var ver int32
	if err := binary.Read(r, binary.LittleEndian, &ver); err != nil {
		return nil, fmt.Errorf("version field: %w", err)
	}
	var services uint64
	if err := binary.Read(r, binary.LittleEndian, &services); err != nil {
		return nil, fmt.Errorf("services: %w", err)
	}
	var ts int64
	if err := binary.Read(r, binary.LittleEndian, &ts); err != nil {
		return nil, fmt.Errorf("timestamp: %w", err)
	}
	addrYouIP, addrYouPort, err := readVersionAddr(r)
	if err != nil {
		return nil, fmt.Errorf("addrYou: %w", err)
	}
	if _, err := io.CopyN(io.Discard, r, 26); err != nil { // addrMe
		return nil, fmt.Errorf("addrMe: %w", err)
	}
	var nonce uint64
	if err := binary.Read(r, binary.LittleEndian, &nonce); err != nil {
		return nil, fmt.Errorf("nonce: %w", err)
	}
	n, err := ReadCompactSize(r)
	if err != nil {
		return nil, fmt.Errorf("user_agent length: %w", err)
	}
	if n > MaxUserAgentLen {
		return nil, fmt.Errorf("user_agent length %d exceeds max %d", n, MaxUserAgentLen)
	}
	ua := make([]byte, n)
	if _, err := io.ReadFull(r, ua); err != nil {
		return nil, fmt.Errorf("user_agent: %w", err)
	}
	var startH int32
	if err := binary.Read(r, binary.LittleEndian, &startH); err != nil {
		return nil, fmt.Errorf("start_height: %w", err)
	}
	relayTxes := true
	if r.Len() >= 1 {
		var relay byte
		if err := binary.Read(r, binary.LittleEndian, &relay); err != nil {
			return nil, fmt.Errorf("relay: %w", err)
		}
		relayTxes = relay != 0
	}
	return &DecodedVersion{
		ProtocolVersion: ver,
		Services:        services,
		Timestamp:       ts,
		UserAgent:       string(ua),
		StartHeight:     startH,
		RelayTxes:       relayTxes,
		Nonce:           nonce,
		AddrYouIP:       addrYouIP,
		AddrYouPort:     addrYouPort,
	}, nil
}

func readVersionAddr(r io.Reader) (net.IP, uint16, error) {
	var services uint64
	if err := binary.Read(r, binary.LittleEndian, &services); err != nil {
		return nil, 0, err
	}
	_ = services
	var ip16 [16]byte
	if _, err := io.ReadFull(r, ip16[:]); err != nil {
		return nil, 0, err
	}
	var port uint16
	if err := binary.Read(r, binary.BigEndian, &port); err != nil {
		return nil, 0, err
	}
	ip := net.IP(ip16[:])
	if v4 := ip.To4(); v4 != nil {
		ip = append(net.IP(nil), v4...)
	} else {
		ip = append(net.IP(nil), ip16[:]...)
	}
	return ip, port, nil
}
