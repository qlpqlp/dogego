// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"net"
	"testing"

	"dogego/chain"
)

func TestNormalizeNodeAddr(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("127.0.0.1:%d", p.Port)
	got, err := NormalizeNodeAddr("127.0.0.1", int(p.Port))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	_, _, err = net.SplitHostPort(got)
	if err != nil {
		t.Fatal(err)
	}
}

func TestNormalizeNodeAddrRepairsPortInsideIPv6Brackets(t *testing.T) {
	got, err := NormalizeNodeAddr("[2001:818:e91b:3300:d461:1723:8e77:1a17:22556]:22556", 22556)
	if err != nil {
		t.Fatal(err)
	}
	if want := "[2001:818:e91b:3300:d461:1723:8e77:1a17]:22556"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got, err := NormalizeNodeAddr("[2001:db8::1]:22556", 22556); err != nil || got != "[2001:db8::1]:22556" {
		t.Fatalf("valid IPv6: got %q err %v", got, err)
	}
	if _, err := NormalizeNodeAddr("[not:a:host]:22556", 22556); err == nil {
		t.Fatal("colon hostname accepted")
	}
}

func TestAddedNodeStore(t *testing.T) {
	s := NewAddedNodeStore()
	s.Add("a:1")
	s.Add("b:2")
	if len(s.List()) != 2 {
		t.Fatalf("list %#v", s.List())
	}
	s.Remove("a:1")
	if len(s.List()) != 1 {
		t.Fatalf("after remove %#v", s.List())
	}
}
