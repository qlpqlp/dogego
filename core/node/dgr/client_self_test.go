// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package dgr

import (
	"context"
	"testing"
	"time"
)

// A relay reached at one of our own addresses presents this process's server
// certificate. The client must not register with itself.
func TestClientRefusesOwnRelay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	srv, err := startServer(ctx, ServerConfig{Listen: "127.0.0.1:0", Network: "mainnet", MaxClients: 4, P2PPort: 22556}, newMetrics())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.close()
	addr := srv.udpConn.LocalAddr().String()
	c := &relayClient{
		cfg:      ClientConfig{Network: "mainnet", P2PPort: 22556},
		metrics:  newMetrics(),
		sessions: make(map[string]*clientSession),
		pending:  make(map[uint32]chan p2pFrameResult),
	}
	if c.dialOne(ctx, addr) {
		t.Fatal("client registered with its own relay")
	}
	if _, ok := c.selfRelays.Load(addr); !ok {
		t.Fatal("own relay address not remembered")
	}
	srv.mu.Lock()
	n := len(srv.sessions)
	srv.mu.Unlock()
	if n != 0 {
		t.Fatalf("server holds %d self session(s)", n)
	}
}
