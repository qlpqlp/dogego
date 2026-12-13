// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bytes"
	"encoding/json"
	"os"
)

// SegmentManifestSnapshot is the on-disk headers/manifest.json fields used by dashboard/RPC.
type SegmentManifestSnapshot struct {
	TipHeight  int64
	TipHashHex string
}

func readSegmentManifestFile(chainDir string) (SegmentManifestSnapshot, bool) {
	if chainDir == "" {
		return SegmentManifestSnapshot{}, false
	}
	b, err := os.ReadFile(headerManifestPath(chainDir))
	if err != nil {
		return SegmentManifestSnapshot{}, false
	}
	m, err := decodeHeaderManifest(b)
	if err != nil || m.TipHeight < 0 {
		return SegmentManifestSnapshot{}, false
	}
	return SegmentManifestSnapshot{TipHeight: m.TipHeight, TipHashHex: m.TipHashHex}, true
}

// decodeHeaderManifest accepts a normal manifest and one torn by a crash:
// leading NUL bytes, a UTF-16 copy, or junk before the JSON object.
func decodeHeaderManifest(b []byte) (headerManifest, error) {
	var m headerManifest
	raw := b
	if u, ok := utf16ASCIIManifest(b); ok {
		raw = u
	}
	raw = bytes.TrimLeft(raw, "\x00")
	raw = bytes.TrimSpace(raw)
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	if i := bytes.IndexByte(raw, '{'); i > 0 {
		raw = raw[i:]
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return headerManifest{}, err
	}
	return m, nil
}

func headerManifestBytesClean(b []byte) bool {
	var m headerManifest
	return json.Unmarshal(b, &m) == nil
}

// utf16ASCIIManifest converts a UTF-16 ASCII JSON document to UTF-8.
// A big-endian file starts with a NUL, which encoding/json reports as
// invalid character '\x00' looking for beginning of value.
func utf16ASCIIManifest(b []byte) ([]byte, bool) {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		b = b[2:]
		return utf16LEASCII(b)
	}
	if len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF {
		b = b[2:]
		return utf16BEASCII(b)
	}
	if len(b) >= 4 && b[0] == 0 && b[1] == '{' && b[2] == 0 {
		return utf16BEASCII(b)
	}
	if len(b) >= 4 && b[0] == '{' && b[1] == 0 && b[3] == 0 {
		return utf16LEASCII(b)
	}
	return nil, false
}

func utf16BEASCII(b []byte) ([]byte, bool) {
	if len(b)%2 != 0 {
		return nil, false
	}
	out := make([]byte, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		if b[i] != 0 {
			return nil, false
		}
		out = append(out, b[i+1])
	}
	return out, true
}

func utf16LEASCII(b []byte) ([]byte, bool) {
	if len(b)%2 != 0 {
		return nil, false
	}
	out := make([]byte, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		if b[i+1] != 0 {
			return nil, false
		}
		out = append(out, b[i])
	}
	return out, true
}

// ReadSegmentManifestTip reads headers/manifest.json tip height (0 if missing/empty).
func ReadSegmentManifestTip(chainDir string) (tip int64, ok bool) {
	m, ok := readSegmentManifestFile(chainDir)
	if !ok {
		return 0, false
	}
	return m.TipHeight, true
}

// ReadSegmentManifest reads tip height and hash from headers/manifest.json without journal locks.
func ReadSegmentManifest(chainDir string) (SegmentManifestSnapshot, bool) {
	return readSegmentManifestFile(chainDir)
}
