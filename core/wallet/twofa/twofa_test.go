// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package twofa

import (
	"encoding/base32"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// RFC 6238 Appendix B SHA1 vectors (8 digits), truncated to the last 6 digits.
func TestCodeAtRFC6238Vectors(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
	}
	for _, c := range cases {
		got, err := CodeAt(secret, Step(time.Unix(c.unix, 0)))
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Fatalf("t=%d got %s want %s", c.unix, got, c.want)
		}
	}
}

func enrolledGuard(t *testing.T) (*Guard, *time.Time, []string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wallet_2fa.json")
	g, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	g.now = func() time.Time { return now }
	secret, uri, err := g.BeginEnroll("DogeGo", "test wallet")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, "otpauth://totp/") || !strings.Contains(uri, "secret="+secret) {
		t.Fatalf("uri %q", uri)
	}
	code, _ := CodeAt(secret, Step(now))
	codes, err := g.ConfirmEnroll(code, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != RecoveryCodeCount {
		t.Fatalf("recovery codes %d", len(codes))
	}
	return g, &now, codes
}

func codeNow(t *testing.T, g *Guard, now time.Time) string {
	t.Helper()
	c, err := CodeAt(g.st.Secret, Step(now))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestGuardPersistsAndReloads(t *testing.T) {
	g, _, _ := enrolledGuard(t)
	if !g.Enabled() || g.SendThresholdKoinu() != DefaultSendThresholdKoinu {
		t.Fatalf("status %+v", g.Status())
	}
	b, err := os.ReadFile(g.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "recovery_codes\"") {
		t.Fatal("plaintext recovery codes on disk")
	}
	g2, err := Load(g.path)
	if err != nil || !g2.Enabled() {
		t.Fatalf("reload enabled=%v err=%v", g2.Enabled(), err)
	}
}

func TestVerifyRejectsReplaySamePurpose(t *testing.T) {
	g, now, _ := enrolledGuard(t)
	*now = now.Add(time.Minute)
	c := codeNow(t, g, *now)
	if err := g.Verify(c, PurposeUnlock); err != nil {
		t.Fatal(err)
	}
	if err := g.Verify(c, PurposeUnlock); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("replay err=%v", err)
	}
	if err := g.Verify(c, PurposeSend); err != nil {
		t.Fatalf("other purpose err=%v", err)
	}
	if err := g.Verify("", PurposeUnlock); !errors.Is(err, ErrRequired) {
		t.Fatalf("empty err=%v", err)
	}
}

func TestLockoutAfterFailures(t *testing.T) {
	g, now, _ := enrolledGuard(t)
	for i := 0; i < maxFailures; i++ {
		_ = g.Verify("000000", PurposeUnlock)
	}
	*now = now.Add(time.Minute)
	if err := g.Verify(codeNow(t, g, *now), PurposeUnlock); !errors.Is(err, ErrLockedOut) {
		t.Fatalf("want lockout, got %v", err)
	}
	*now = now.Add(lockoutPeriod)
	if err := g.Verify(codeNow(t, g, *now), PurposeUnlock); err != nil {
		t.Fatalf("after lockout err=%v", err)
	}
}

func TestRecoveryCodeSingleUse(t *testing.T) {
	g, _, codes := enrolledGuard(t)
	if err := g.Verify(strings.ToLower(codes[3]), PurposeUnlock); err != nil {
		t.Fatal(err)
	}
	if err := g.Verify(codes[3], PurposeUnlock); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("reused recovery err=%v", err)
	}
	if left := g.Status().RecoveryCodesLeft; left != RecoveryCodeCount-1 {
		t.Fatalf("left %d", left)
	}
}

func TestSendApprovalWindow(t *testing.T) {
	g, now, _ := enrolledGuard(t)
	over := DefaultSendThresholdKoinu + 1
	if !g.SendAllowed(DefaultSendThresholdKoinu) || g.SendAllowed(over) {
		t.Fatal("threshold check")
	}
	*now = now.Add(time.Minute)
	if _, err := g.ApproveSend(codeNow(t, g, *now)); err != nil {
		t.Fatal(err)
	}
	if !g.SendAllowed(DefaultSendThresholdKoinu * 10) {
		t.Fatal("approved send refused")
	}
	if !g.ConsumeSend(over) || g.ConsumeSend(over) {
		t.Fatal("approval must cover exactly one send above the threshold")
	}
	if !g.ConsumeSend(DefaultSendThresholdKoinu) {
		t.Fatal("send at threshold needs no approval")
	}
	g.ClearApproval()
	if g.SendAllowed(over) {
		t.Fatal("approval survived ClearApproval")
	}
	if _, err := g.ApproveSend(codeNow(t, g, *now)); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("send replay err=%v", err)
	}
	*now = now.Add(time.Minute)
	if _, err := g.ApproveSend(codeNow(t, g, *now)); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(ApprovalWindow + time.Second)
	if g.SendAllowed(over) {
		t.Fatal("approval outlived window")
	}
}

func TestDisableRemovesSidecar(t *testing.T) {
	g, now, _ := enrolledGuard(t)
	*now = now.Add(time.Minute)
	if err := g.Disable(codeNow(t, g, *now)); err != nil {
		t.Fatal(err)
	}
	if g.Enabled() {
		t.Fatal("still enabled")
	}
	if _, err := os.Stat(g.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sidecar stat err=%v", err)
	}
}
