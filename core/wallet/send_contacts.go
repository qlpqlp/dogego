// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"fmt"
	"sort"
	"strings"
)

// SendContact is one pay-to entry in the send address book.
type SendContact struct {
	Address string `json:"address"`
	Label   string `json:"label"`
}

// SetSendContact stores a pay-to name. An empty label removes the address.
func (w *Disk) SetSendContact(addr, label string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fmt.Errorf("empty address")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sendContacts == nil {
		w.sendContacts = make(map[string]string)
	}
	label = strings.TrimSpace(label)
	if label == "" {
		delete(w.sendContacts, addr)
		return w.saveLocked()
	}
	w.sendContacts[addr] = label
	return w.saveLocked()
}

// ListSendContacts returns pay-to names sorted by label, then address.
func (w *Disk) ListSendContacts() []SendContact {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.sendContacts) == 0 {
		return nil
	}
	out := make([]SendContact, 0, len(w.sendContacts))
	for addr, lbl := range w.sendContacts {
		addr = strings.TrimSpace(addr)
		lbl = strings.TrimSpace(lbl)
		if addr == "" || lbl == "" {
			continue
		}
		out = append(out, SendContact{Address: addr, Label: lbl})
	}
	sort.Slice(out, func(i, j int) bool {
		li := strings.ToLower(out[i].Label)
		lj := strings.ToLower(out[j].Label)
		if li != lj {
			return li < lj
		}
		return out[i].Address < out[j].Address
	})
	return out
}

func (w *Disk) loadSendContacts(m map[string]string) {
	w.sendContacts = nil
	if len(m) == 0 {
		return
	}
	w.sendContacts = make(map[string]string, len(m))
	for addr, lbl := range m {
		addr = strings.TrimSpace(addr)
		lbl = strings.TrimSpace(lbl)
		if addr == "" || lbl == "" {
			continue
		}
		w.sendContacts[addr] = lbl
	}
}
