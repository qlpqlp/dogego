// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

// Command pkgtool supports the release packaging scripts in packaging/:
//
//	pkgtool version [-numeric]           print the release version (0.1.1-beta, or 0.1.1)
//	pkgtool images -out DIR [-logo PNG]  render installer artwork, icons and dogego.ico
//	pkgtool manifest -dist DIR           write .sha256 sidecars, checksums.txt and manifest.json
//
// It is a build tool only; nothing here is linked into dogego.
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "version":
		err = runVersion(os.Args[2:])
	case "images":
		err = runImages(os.Args[2:])
	case "manifest":
		err = runManifest(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "pkgtool:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: pkgtool version [-numeric] | images -out DIR [-logo PNG] | manifest -dist DIR")
	os.Exit(2)
}

func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	fs.SetOutput(os.Stderr)
	return fs
}
