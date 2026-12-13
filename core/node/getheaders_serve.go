// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"dogego/applog"
	"dogego/store"
	"dogego/wire"
)

// GetHeadersServeEnv holds the header chain served to peers.
type GetHeadersServeEnv struct {
	Journal    *store.HeaderJournal
	Aux        *store.HeaderAuxJournal
	BlockStore *BlockStoreCtx
}

// getHeadersRepeatWindow is how long an identical getheaders from one peer is
// dropped. Live mainnet: two peers re-sent a genesis-only locator ~10 times a
// second each, and re-encoding 2000 headers per request took ~12% of CPU on a
// small host during chainstate connect.
const getHeadersRepeatWindow = 30 * time.Second
const getHeadersServedMaxKeys = 1024
const getHeadersServedTrimTo = 768

type getHeadersServed struct {
	fork int64
	stop [32]byte
	tip  int64
	at   time.Time
}

var getHeadersServedMu sync.Mutex
var getHeadersServedBy = map[string]getHeadersServed{}

// getHeadersPeerKey collapses ephemeral inbound ports to the host so reconnect
// spam cannot grow the suppress map without bound.
func getHeadersPeerKey(peer string) string {
	peer = strings.TrimSpace(peer)
	if peer == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(peer)
	if err != nil || host == "" {
		return peer
	}
	return host
}

// getHeadersRepeat reports whether peer already got this exact answer (same fork,
// stop hash, and local tip) within getHeadersRepeatWindow, and records it if not.
func getHeadersRepeat(peer string, fork int64, stop [32]byte, tip int64, now time.Time) bool {
	key := getHeadersPeerKey(peer)
	if key == "" {
		return false
	}
	getHeadersServedMu.Lock()
	defer getHeadersServedMu.Unlock()
	if last, ok := getHeadersServedBy[key]; ok && last.fork == fork && last.stop == stop &&
		last.tip == tip && now.Sub(last.at) < getHeadersRepeatWindow {
		return true
	}
	if len(getHeadersServedBy) >= getHeadersServedMaxKeys {
		for k, v := range getHeadersServedBy {
			if now.Sub(v.at) >= getHeadersRepeatWindow {
				delete(getHeadersServedBy, k)
			}
		}
		// Still over the hard cap (fresh keys under the TTL): drop arbitrary extras.
		for len(getHeadersServedBy) >= getHeadersServedTrimTo {
			for k := range getHeadersServedBy {
				delete(getHeadersServedBy, k)
				break
			}
		}
	}
	getHeadersServedBy[key] = getHeadersServed{fork: fork, stop: stop, tip: tip, at: now}
	return false
}

// HandleInboundGetHeaders answers getheaders with a headers message (Core ProcessGetHeaders subset).
func HandleInboundGetHeaders(ctx context.Context, mw *MsgWriter, env GetHeadersServeEnv, payload []byte) error {
	if mw == nil || env.Journal == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if ShouldDeferConnectForBodyDownload(env.BlockStore) {
		pl, err := wire.EncodeHeadersPayload(nil)
		if err != nil {
			return err
		}
		return mw.Write("headers", pl)
	}
	req, err := wire.DecodeGetHeaders(payload)
	if err != nil {
		return err
	}
	_ = req.Version // accepted for wire compatibility; we serve our best chain regardless
	fork, err := store.FindLocatorForkHeight(env.Journal, req.Locator)
	if err != nil {
		return err
	}
	tip, _ := env.Journal.TipHeight()
	peer := mw.PeerAddr
	if getHeadersRepeat(peer, fork, req.HashStop, tip, time.Now()) {
		return nil
	}
	headers, err := store.HeadersAfterFork(env.Journal, env.Aux, fork, req.HashStop, store.MaxHeadersPerMessage)
	if err != nil {
		return err
	}
	if len(headers) == 0 {
		pl, err := wire.EncodeHeadersPayload(nil)
		if err != nil {
			return err
		}
		return mw.Write("headers", pl)
	}
	pl, err := wire.EncodeHeadersPayload(headers)
	if err != nil {
		return err
	}
	if err := mw.Write("headers", pl); err != nil {
		return err
	}
	applog.Line("headers", fmt.Sprintf("served getheaders to %s: %d header(s) (locator fork %d, local tip %d)", peer, len(headers), fork, tip))
	return nil
}
