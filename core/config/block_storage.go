// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package config

import (
	"os"
	"path/filepath"
	"strings"

	"dogego/store"
)

// ApplyRecommendedStorageDefaults sets bundled blk*.dat and compact tx index (offset-only)
// for new full-node installs. Zstd stays off by default so IBD persist stays Core-like
// (compress offline / after catch-up); operators can still set block_zstd in config.
func ApplyRecommendedStorageDefaults(f *File) {
	if f == nil {
		return
	}
	if strings.ToLower(strings.TrimSpace(f.NodeMode)) == "spv" {
		return
	}
	f.BlockStorageLayout = store.BlockLayoutBundled
	f.BlockZstd = false
	embedOff := false
	f.TxIndexEmbedTx = &embedOff
}

// SetupWizardSeed returns wizard defaults merged onto any CLI/file seed.
func SetupWizardSeed(base File) File {
	out := base
	ApplyRecommendedStorageDefaults(&out)
	ApplyRecommendedNetworkDefaults(&out)
	ApplyRecommendedSecurityDefaults(&out)
	ApplyRecommendedLoggingDefaults(&out)
	if out.NoTLS {
		DisableLocalTLS(&out)
	}
	if strings.TrimSpace(out.DataDir) == "" {
		out.DataDir = defaultWizardDataDir()
	}
	if abs, err := ResolveDataDir(out.DataDir); err == nil && abs != "" {
		out.DataDir = abs
	}
	return out
}

// defaultWizardDataDir keeps ./dogedata for portable runs, but installed copies
// start in a read-only working directory (Program Files, Finder's "/", /usr/bin),
// so those default to dogedata in the user's home folder instead.
func defaultWizardDataDir() string {
	const name = "dogedata"
	wd, err := os.Getwd()
	if err == nil && dirWritable(wd) {
		return name
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, name)
	}
	return name
}

func dirWritable(dir string) bool {
	if st, err := os.Stat(filepath.Join(dir, "dogedata")); err == nil && st.IsDir() {
		dir = filepath.Join(dir, "dogedata")
	}
	f, err := os.CreateTemp(dir, ".dogego-write-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// EffectiveBlockStorageOpts maps dogecoinconf.json fields to store layout options.
func (f File) EffectiveBlockStorageOpts() store.BlockStorageOpts {
	return store.NormalizeBlockStorageOpts(store.BlockStorageOpts{
		Layout: f.BlockStorageLayout,
		Zstd:   f.BlockZstd,
	})
}

// EffectiveTxIndexEmbedTx reports whether indexes/tx should embed serialized tx bytes (v2).
func (f File) EffectiveTxIndexEmbedTx() bool {
	if f.TxIndexEmbedTx != nil && !*f.TxIndexEmbedTx {
		return false
	}
	return true
}

// EffectiveBlockStorageOpts for merged runtime config.
func (m Merged) EffectiveBlockStorageOpts() store.BlockStorageOpts {
	return store.NormalizeBlockStorageOpts(store.BlockStorageOpts{
		Layout: m.BlockStorageLayout,
		Zstd:   m.BlockZstd,
	})
}

// EffectiveTxIndexEmbedTx for merged runtime config.
func (m Merged) EffectiveTxIndexEmbedTx() bool {
	if !m.TxIndexEmbedTx {
		return false
	}
	return true
}
