// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build !windows

package store

import "github.com/cockroachdb/pebble/vfs"

func pebbleFS() vfs.FS { return vfs.Default }
