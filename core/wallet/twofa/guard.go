// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package twofa

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// FileName is the sidecar stored next to the default wallet.json.
const FileName = "wallet_2fa.json"

const (
	// RecoveryCodeCount is how many one-time recovery codes enrollment returns.
	RecoveryCodeCount = 10
	// DefaultSendThresholdKoinu requires a fresh code for sends above 1000 DOGE.
	DefaultSendThresholdKoinu int64 = 1000 * 100_000_000
	// ApprovalWindow is how long one verified code stays valid for the next send above the threshold.
	ApprovalWindow = 2 * time.Minute
	maxFailures    = 5
	lockoutPeriod  = 5 * time.Minute
)

// Purpose separates replay tracking so one code can unlock and then approve a send.
type Purpose string

const (
	PurposeUnlock Purpose = "unlock"
	PurposeSend   Purpose = "send"
	PurposeManage Purpose = "manage"
)

var (
	// ErrRequired means 2FA is enabled and no code was supplied.
	ErrRequired = errors.New("2FA code required")
	// ErrInvalidCode means the code did not match (or was already used).
	ErrInvalidCode = errors.New("invalid 2FA code")
	// ErrLockedOut means too many wrong codes; wait before retrying.
	ErrLockedOut = errors.New("too many wrong 2FA codes; try again in a few minutes")
	// ErrNotEnabled means no 2FA is configured.
	ErrNotEnabled = errors.New("2FA is not enabled")
	// ErrNoPendingEnroll means Confirm was called without Begin.
	ErrNoPendingEnroll = errors.New("start 2FA setup first")
)

type fileState struct {
	Version            int              `json:"version"`
	Secret             string           `json:"secret"`
	SendThresholdKoinu int64            `json:"send_threshold_koinu"`
	RecoveryHashes     []string         `json:"recovery_hashes"`
	LastStep           map[string]int64 `json:"last_step,omitempty"`
	CreatedAt          int64            `json:"created_at"`
}

// Guard holds the wallet 2FA state for one wallet file.
type Guard struct {
	mu            sync.Mutex
	path          string
	st            *fileState
	pendingSecret string
	failures      int
	lockedUntil   time.Time
	approvedUntil time.Time
	now           func() time.Time
}

// PathForWallet returns the sidecar path for a wallet.json path ("" for in-memory wallets).
func PathForWallet(walletPath string) string {
	if strings.TrimSpace(walletPath) == "" {
		return ""
	}
	base := strings.TrimSuffix(filepath.Base(walletPath), filepath.Ext(walletPath))
	return filepath.Join(filepath.Dir(walletPath), base+"_2fa.json")
}

// Load reads the sidecar; a missing file means 2FA is off.
func Load(path string) (*Guard, error) {
	g := &Guard{path: path, now: time.Now}
	if path == "" {
		return g, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return g, nil
	}
	if err != nil {
		return nil, err
	}
	var st fileState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("%s: %w", FileName, err)
	}
	if _, err := decodeSecret(st.Secret); err != nil {
		return nil, fmt.Errorf("%s: %w", FileName, err)
	}
	if st.LastStep == nil {
		st.LastStep = map[string]int64{}
	}
	g.st = &st
	return g, nil
}

// Enabled reports whether a confirmed TOTP secret exists.
func (g *Guard) Enabled() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.st != nil
}

// SendThresholdKoinu returns the outgoing amount that needs a fresh code (0 = 2FA off).
func (g *Guard) SendThresholdKoinu() int64 {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.st == nil {
		return 0
	}
	return g.st.SendThresholdKoinu
}

// BeginEnroll creates a pending secret; it is not saved until ConfirmEnroll.
func (g *Guard) BeginEnroll(issuer, account string) (secret, uri string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.st != nil {
		return "", "", errors.New("2FA is already enabled; disable it first")
	}
	secret, err = NewSecret()
	if err != nil {
		return "", "", err
	}
	g.pendingSecret = secret
	return secret, OTPAuthURI(secret, issuer, account), nil
}

// ConfirmEnroll checks a code from the pending secret, saves it and returns recovery codes.
func (g *Guard) ConfirmEnroll(code string, sendThresholdKoinu int64) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.st != nil {
		return nil, errors.New("2FA is already enabled")
	}
	if g.pendingSecret == "" {
		return nil, ErrNoPendingEnroll
	}
	if err := g.checkLockoutLocked(); err != nil {
		return nil, err
	}
	step, ok := MatchStep(g.pendingSecret, code, g.now())
	if !ok {
		g.failLocked()
		return nil, ErrInvalidCode
	}
	if sendThresholdKoinu <= 0 {
		sendThresholdKoinu = DefaultSendThresholdKoinu
	}
	codes, hashes, err := newRecoveryCodes()
	if err != nil {
		return nil, err
	}
	st := &fileState{
		Version:            1,
		Secret:             g.pendingSecret,
		SendThresholdKoinu: sendThresholdKoinu,
		RecoveryHashes:     hashes,
		LastStep:           map[string]int64{string(PurposeManage): step},
		CreatedAt:          g.now().Unix(),
	}
	if err := writeState(g.path, st); err != nil {
		return nil, err
	}
	g.st = st
	g.pendingSecret = ""
	g.failures = 0
	return codes, nil
}

// Verify accepts a TOTP code (not reused for this purpose) or a one-time recovery code.
func (g *Guard) Verify(code string, purpose Purpose) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.verifyLocked(code, purpose)
}

func (g *Guard) verifyLocked(code string, purpose Purpose) error {
	if g.st == nil {
		return ErrNotEnabled
	}
	if strings.TrimSpace(code) == "" {
		return ErrRequired
	}
	if err := g.checkLockoutLocked(); err != nil {
		return err
	}
	if step, ok := MatchStep(g.st.Secret, code, g.now()); ok {
		if step <= g.st.LastStep[string(purpose)] {
			g.failLocked()
			return ErrInvalidCode
		}
		g.st.LastStep[string(purpose)] = step
		g.failures = 0
		return writeState(g.path, g.st)
	}
	if idx := g.matchRecoveryLocked(code); idx >= 0 {
		g.st.RecoveryHashes = append(g.st.RecoveryHashes[:idx], g.st.RecoveryHashes[idx+1:]...)
		g.failures = 0
		return writeState(g.path, g.st)
	}
	g.failLocked()
	return ErrInvalidCode
}

// ApproveSend verifies code and approves sends above the threshold for ApprovalWindow.
func (g *Guard) ApproveSend(code string) (time.Time, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.verifyLocked(code, PurposeSend); err != nil {
		return time.Time{}, err
	}
	g.approvedUntil = g.now().Add(ApprovalWindow)
	return g.approvedUntil, nil
}

// SendAllowed reports whether an outgoing amount may be signed now.
func (g *Guard) SendAllowed(outgoingKoinu int64) bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.st == nil || outgoingKoinu <= g.st.SendThresholdKoinu {
		return true
	}
	return g.now().Before(g.approvedUntil)
}

// ConsumeSend is SendAllowed for the signing step: an approval covers exactly one
// transaction above the threshold, so a stolen RPC session cannot reuse it.
func (g *Guard) ConsumeSend(outgoingKoinu int64) bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.st == nil || outgoingKoinu <= g.st.SendThresholdKoinu {
		return true
	}
	if !g.now().Before(g.approvedUntil) {
		return false
	}
	g.approvedUntil = time.Time{}
	return true
}

// ClearApproval ends the send approval window (wallet lock).
func (g *Guard) ClearApproval() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.approvedUntil = time.Time{}
	g.mu.Unlock()
}

// SetSendThreshold changes the threshold after verifying a code.
func (g *Guard) SetSendThreshold(code string, koinu int64) error {
	if koinu <= 0 {
		return errors.New("send threshold must be positive")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.verifyLocked(code, PurposeManage); err != nil {
		return err
	}
	g.st.SendThresholdKoinu = koinu
	return writeState(g.path, g.st)
}

// Disable verifies a code (or recovery code) and removes the sidecar.
func (g *Guard) Disable(code string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.verifyLocked(code, PurposeManage); err != nil {
		return err
	}
	if err := os.Remove(g.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	g.st = nil
	g.approvedUntil = time.Time{}
	return nil
}

// Status is the public (secret-free) 2FA state for APIs.
type Status struct {
	Enabled            bool  `json:"enabled"`
	SendThresholdKoinu int64 `json:"send_threshold_koinu,omitempty"`
	RecoveryCodesLeft  int   `json:"recovery_codes_left,omitempty"`
	SendApprovedUntil  int64 `json:"send_approved_until,omitempty"`
	LockedOutUntil     int64 `json:"locked_out_until,omitempty"`
	EnrollPending      bool  `json:"enroll_pending,omitempty"`
}

// Status returns the current state without the secret.
func (g *Guard) Status() Status {
	if g == nil {
		return Status{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	s := Status{EnrollPending: g.pendingSecret != ""}
	if g.lockedUntil.After(now) {
		s.LockedOutUntil = g.lockedUntil.Unix()
	}
	if g.st == nil {
		return s
	}
	s.Enabled = true
	s.SendThresholdKoinu = g.st.SendThresholdKoinu
	s.RecoveryCodesLeft = len(g.st.RecoveryHashes)
	if g.approvedUntil.After(now) {
		s.SendApprovedUntil = g.approvedUntil.Unix()
	}
	return s
}

func (g *Guard) checkLockoutLocked() error {
	if g.lockedUntil.After(g.now()) {
		return ErrLockedOut
	}
	return nil
}

func (g *Guard) failLocked() {
	g.failures++
	if g.failures >= maxFailures {
		g.failures = 0
		g.lockedUntil = g.now().Add(lockoutPeriod)
	}
}

func (g *Guard) matchRecoveryLocked(code string) int {
	h := hashRecovery(code)
	found := -1
	for i, want := range g.st.RecoveryHashes {
		if subtle.ConstantTimeCompare([]byte(want), []byte(h)) == 1 {
			found = i
		}
	}
	return found
}

const recoveryAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func newRecoveryCodes() (codes, hashes []string, err error) {
	for i := 0; i < RecoveryCodeCount; i++ {
		buf := make([]byte, 10)
		if _, err := rand.Read(buf); err != nil {
			return nil, nil, err
		}
		var sb strings.Builder
		for j, b := range buf {
			if j == 5 {
				sb.WriteByte('-')
			}
			sb.WriteByte(recoveryAlphabet[int(b)%len(recoveryAlphabet)])
		}
		c := sb.String()
		codes = append(codes, c)
		hashes = append(hashes, hashRecovery(c))
	}
	return codes, hashes, nil
}

func hashRecovery(code string) string {
	sum := sha256.Sum256([]byte("dogego-wallet-2fa-recovery:" + NormalizeCode(code)))
	return hex.EncodeToString(sum[:])
}

func writeState(path string, st *fileState) error {
	if path == "" {
		return errors.New("wallet 2FA: wallet has no file path")
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
