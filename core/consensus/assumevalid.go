// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"fmt"
	"strings"
	"sync"

	"dogego/pow"
)

// AssumeValidTipWindow is how many blocks below the header tip still get full script checks
// when at or below the assume-valid height (Core uses ~2 weeks of work-equivalent time).
const AssumeValidTipWindow int64 = 20160

// DefaultAssumeValidHex returns Core chainparams defaultAssumeValid for the network ("" = verify all).
func DefaultAssumeValidHex(network string) string {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "mainnet", "":
		// Dogecoin Core 1.14.9 defaultAssumeValid is height 5,050,000.
		// DogeGo shipped in 2026, so a new node skips script checks through
		// height 6,205,500 (block time 2026-05-13 23:58:06 UTC).
		return "7e14298a8eb27f7ab35b5c2855efe329a4e11f5b5b5f07b27fda656781b26537"
	case "testnet":
		return ""
	default:
		return ""
	}
}

// DefaultAssumeValidHeight returns the chain height of DefaultAssumeValidHex when known (0 = none).
func DefaultAssumeValidHeight(network string) int64 {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "mainnet", "":
		return 6_205_500
	default:
		return 0
	}
}

// AssumeValidHeightForHash returns the known height for a default assumevalid hash (0 = unknown).
func AssumeValidHeightForHash(hashHex string) int64 {
	hashHex = strings.TrimSpace(strings.ToLower(hashHex))
	if hashHex == "" {
		return 0
	}
	if hashHex == strings.ToLower(DefaultAssumeValidHex("mainnet")) {
		return DefaultAssumeValidHeight("mainnet")
	}
	return 0
}

// AssumeValid tracks Core -assumevalid: skip ECDSA/script verification on buried blocks in the best chain.
type AssumeValid struct {
	mu        sync.RWMutex
	hashHex   string
	height    int64 // resolved on best chain; -1 = unknown or verify all
	forceAll  bool  // user set 0 / empty disable
	headerTip int64 // updated by node for tip-window checks
}

// NewAssumeValid builds policy from user hex (empty = network default; "0" = verify all scripts).
func NewAssumeValid(network, userHex string) *AssumeValid {
	a := &AssumeValid{height: -1, headerTip: -1}
	userHex = strings.TrimSpace(strings.ToLower(userHex))
	if userHex == "0" {
		a.forceAll = true
		return a
	}
	if userHex == "" {
		userHex = strings.TrimSpace(strings.ToLower(DefaultAssumeValidHex(network)))
	}
	if userHex == "" || userHex == "0" {
		a.forceAll = true
		return a
	}
	a.hashHex = userHex
	return a
}

// HashHex returns the configured assume-valid block hash (display / RPC order).
func (a *AssumeValid) HashHex() string {
	if a == nil {
		return ""
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.hashHex
}

// Height returns the resolved height on the header chain (-1 if unset).
func (a *AssumeValid) Height() int64 {
	if a == nil {
		return -1
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.height
}

// Resolved reports whether the assume-valid hash was found on the local header chain.
func (a *AssumeValid) Resolved() bool {
	return a != nil && a.Height() >= 0
}

// SetHeaderTip updates the journal tip for Core-style tip-window script checks.
func (a *AssumeValid) SetHeaderTip(tip int64) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.headerTip = tip
	a.mu.Unlock()
}

// PinResolvedHeight records assume-valid height without a journal lookup (used when the node already resolved the hash).
func (a *AssumeValid) PinResolvedHeight(height int64) {
	if a == nil || a.forceAll || height < 0 {
		return
	}
	a.mu.Lock()
	a.height = height
	a.mu.Unlock()
}

// ClearResolution drops a cached assume-valid height (e.g. after header chain rewind).
func (a *AssumeValid) ClearResolution() {
	if a == nil || a.forceAll {
		return
	}
	a.mu.Lock()
	a.height = -1
	a.mu.Unlock()
}

// TryResolve resolves assume-valid on the header journal when not yet found; reports newly resolved.
func (a *AssumeValid) TryResolve(journal HeaderChain) (justResolved bool) {
	if a == nil || journal == nil || a.forceAll || a.hashHex == "" || a.Resolved() {
		return false
	}
	if err := a.Resolve(journal); err != nil {
		return false
	}
	return a.Resolved()
}

// assumeValidScanMu keeps a custom-hash chain walk from stacking. The default
// mainnet hash never takes this lock: PinKnownHeight reads one header.
var assumeValidScanMu sync.Mutex

// PinKnownHeight records assume-valid when the header at the published height
// matches the configured hash. One ReadHeaderAt. It does not walk the chain.
func (a *AssumeValid) PinKnownHeight(journal HeaderChain) bool {
	if a == nil || journal == nil || a.forceAll || a.Resolved() {
		return a != nil && a.Resolved()
	}
	h := AssumeValidHeightForHash(a.HashHex())
	if h <= 0 {
		return false
	}
	return a.pinHeaderAt(journal, h)
}

// pinHeaderAt pins height when that header's block hash matches.
func (a *AssumeValid) pinHeaderAt(journal HeaderChain, height int64) bool {
	if a == nil || journal == nil || height < 0 || a.forceAll {
		return false
	}
	hdr, err := journal.ReadHeaderAt(height)
	if err != nil || len(hdr) < 80 {
		return false
	}
	if !strings.EqualFold(pow.BlockHashHex(hdr), a.HashHex()) {
		return false
	}
	a.PinResolvedHeight(height)
	return true
}

// Resolve finds assume-valid height on the header journal (best chain only).
func (a *AssumeValid) Resolve(journal HeaderChain) error {
	if a == nil || journal == nil || a.forceAll || a.hashHex == "" {
		return nil
	}
	if a.Resolved() || a.PinKnownHeight(journal) {
		return nil
	}
	// One walk at a time. A second caller waits, then uses the result.
	assumeValidScanMu.Lock()
	defer assumeValidScanMu.Unlock()
	if a.Resolved() || a.PinKnownHeight(journal) {
		return nil
	}
	h, err := journal.HeightByDisplayHash(a.hashHex)
	if err != nil {
		a.mu.Lock()
		a.height = -1
		a.mu.Unlock()
		return fmt.Errorf("assumevalid block %s… not in header chain: %w", a.hashHex[:12], err)
	}
	a.mu.Lock()
	a.height = h
	a.mu.Unlock()
	return nil
}

// ScriptChecksEnabled reports whether ConnectBlock should run ECDSA/script verification at blockHeight.
func (a *AssumeValid) ScriptChecksEnabled(blockHeight int64) bool {
	if a == nil || a.forceAll || a.hashHex == "" {
		return true
	}
	a.mu.RLock()
	avH := a.height
	tip := a.headerTip
	a.mu.RUnlock()
	if avH < 0 {
		return true
	}
	if blockHeight > avH {
		return true
	}
	if tip >= 0 && tip-blockHeight < AssumeValidTipWindow {
		return true
	}
	return false
}

// globalAssumeValid is set by the node during Run (nil = verify all).
var globalAssumeValid *AssumeValid

// SetGlobalAssumeValid installs active assume-valid policy for ConnectBlock.
func SetGlobalAssumeValid(a *AssumeValid) {
	globalAssumeValid = a
}

// ScriptChecksEnabledAtHeight uses the global assume-valid policy.
func ScriptChecksEnabledAtHeight(blockHeight int64) bool {
	if globalAssumeValid == nil {
		return true
	}
	return globalAssumeValid.ScriptChecksEnabled(blockHeight)
}

// WithFullScriptVerification runs fn with all script checks enabled (verifychain / reindex).
func WithFullScriptVerification(fn func() error) error {
	prev := globalAssumeValid
	globalAssumeValid = NewAssumeValid("mainnet", "0")
	defer func() { globalAssumeValid = prev }()
	return fn()
}

// GlobalAssumeValidSummary returns Core-shaped RPC fields for getblockchaininfo.
func GlobalAssumeValidSummary() map[string]interface{} {
	if globalAssumeValid == nil {
		return nil
	}
	out := map[string]interface{}{
		"dogego_assumevalid": globalAssumeValid.HashHex(),
	}
	if h := globalAssumeValid.Height(); h >= 0 {
		out["dogego_assumevalid_height"] = h
	}
	return out
}
