// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

//go:build !windows

package rpc

func restrictCookieFile(path string) error { return nil }
