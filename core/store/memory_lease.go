// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// memoryLeaseStale is how long a peer may go without a heartbeat before it is
// dropped. An exited process is dropped at once through the PID check, so this
// only covers a hung one. At 20 seconds a running mainnet process on a busy
// 8 GiB host kept dropping out of the testnet process's view and coming back
// (its 5 s heartbeats arrived late), and each flip moved the testnet ceiling
// by hundreds of MiB.
const memoryLeaseStale = 60 * time.Second

// MemoryLease is one live DogeGo process sharing a machine RAM budget.
// Independent processes coordinate through this file. A package-level variable
// cannot, because mainnet and testnet are separate OS processes.
type MemoryLease struct {
	PID         int    `json:"pid"`
	Network     string `json:"network"`
	Claim       int64  `json:"claim"`
	RSS         int64  `json:"rss"`
	UpdatedUnix int64  `json:"updated_unix"`
}

type memoryLeaseFile struct {
	Instances []MemoryLease `json:"instances"`
}

// UpdateMemoryLeases records this process and drops registrations whose process
// has exited or whose heartbeat is older than memoryLeaseStale. The returned slice
// includes this process.
func UpdateMemoryLeases(dir string, self MemoryLease, now time.Time) ([]MemoryLease, error) {
	return updateMemoryLeases(dir, self, now, processPIDAlive)
}

// PeekMemoryLeases drops stale registrations and returns the rest without
// adding this process. Callers use it to size a claim before publishing one.
func PeekMemoryLeases(dir string, now time.Time) ([]MemoryLease, error) {
	return updateMemoryLeases(dir, MemoryLease{}, now, processPIDAlive)
}

func updateMemoryLeases(dir string, self MemoryLease, now time.Time, alive func(int) bool) ([]MemoryLease, error) {
	if dir == "" {
		return nil, os.ErrInvalid
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(dir, "dogego_membudget.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := lockProcessFile(f); err != nil {
		return nil, err
	}
	defer unlockProcessFile(f)

	path := filepath.Join(dir, "dogego_membudget.json")
	var doc memoryLeaseFile
	if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
		_ = json.Unmarshal(b, &doc)
	}
	if self.UpdatedUnix == 0 {
		self.UpdatedUnix = now.Unix()
	}
	kept := make([]MemoryLease, 0, len(doc.Instances)+1)
	replaced := false
	for _, l := range doc.Instances {
		if l.PID == self.PID {
			kept = append(kept, self)
			replaced = true
			continue
		}
		if !leaseFresh(l, now, alive) {
			continue
		}
		kept = append(kept, l)
	}
	if !replaced && self.PID > 0 {
		kept = append(kept, self)
	}
	doc.Instances = kept
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	return kept, nil
}

func leaseFresh(l MemoryLease, now time.Time, alive func(int) bool) bool {
	if l.PID <= 0 {
		return false
	}
	if l.UpdatedUnix <= 0 || now.Unix()-l.UpdatedUnix > int64(memoryLeaseStale/time.Second) {
		return false
	}
	if alive != nil && !alive(l.PID) {
		return false
	}
	return true
}
