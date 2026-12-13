// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wire

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"sync"
)

// MaxMessagePayload is the largest P2P payload accepted on the wire (32 MiB).
const MaxMessagePayload = 32 * 1024 * 1024

// MsgReader reads framed P2P messages from one connection and survives read
// deadline timeouts. ReadMessage on a bare net.Conn loses the bytes io.ReadFull
// already consumed when the deadline fires mid-frame; every later read then starts
// inside the previous payload and fails with "bad magic". Live relay links poll
// with 200ms deadlines, so a block or a 2000-header batch rarely arrived inside one
// deadline and the peer that was delivering the tip was dropped. MsgReader keeps the
// partial header/payload across calls so the next call resumes the same frame.
//
// One MsgReader must own a connection's inbound byte stream. Calls are serialized
// so a reader woken early (deadline moved to now) and the next consumer never
// interleave inside a frame.
type MsgReader struct {
	mu   sync.Mutex
	r    io.Reader
	hdr  [headerLen]byte
	hdrN int
	// payload grows toward payLen as bytes arrive (header is validated first).
	payload    []byte
	payN       int
	payLen     int
	hasPayload bool
	// pending holds frames pushed back by a caller that read one message on
	// behalf of another consumer (extension negotiation, abandoned batch read).
	pending []pendingFrame
}

type pendingFrame struct {
	cmd string
	pl  []byte
}

// NewMsgReader wraps r. r is normally a net.Conn whose read deadline the caller sets.
func NewMsgReader(r io.Reader) *MsgReader {
	return &MsgReader{r: r}
}

// PushBack returns a fully read frame to the front of the stream so the next
// ReadMessage call delivers it first.
func (m *MsgReader) PushBack(cmd string, payload []byte) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.pending = append(m.pending, pendingFrame{cmd: cmd, pl: payload})
	m.mu.Unlock()
}

// Partial reports whether a frame is half read (diagnostics / tests).
func (m *MsgReader) Partial() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hdrN > 0
}

func (m *MsgReader) resetLocked() {
	m.hdrN = 0
	m.payload = nil
	m.payN = 0
	m.payLen = 0
	m.hasPayload = false
}

// ReadMessage returns the next frame. A timeout or other error from the
// underlying reader is returned as is; bytes consumed so far stay buffered and
// the frame completes on a later call. Framing errors (bad magic, oversized,
// checksum) discard the frame state because the stream position is unknown.
func (m *MsgReader) ReadMessage(magic [4]byte) (string, []byte, error) {
	if m == nil || m.r == nil {
		return "", nil, io.ErrUnexpectedEOF
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.pending) > 0 {
		f := m.pending[0]
		m.pending = m.pending[1:]
		return f.cmd, f.pl, nil
	}
	for m.hdrN < headerLen {
		n, err := m.r.Read(m.hdr[m.hdrN:])
		if n > 0 {
			m.hdrN += n
		}
		if err != nil {
			if m.hdrN >= headerLen {
				break
			}
			return "", nil, err
		}
	}
	if !m.hasPayload {
		if !bytes.Equal(m.hdr[0:4], magic[:]) {
			err := fmt.Errorf("bad magic %x, expected %x", m.hdr[0:4], magic[:])
			m.resetLocked()
			return "", nil, err
		}
		n := binary.LittleEndian.Uint32(m.hdr[16:20])
		if n > MaxMessagePayload {
			m.resetLocked()
			return "", nil, fmt.Errorf("oversized message %d", n)
		}
		m.payLen = int(n)
		first := m.payLen
		if first > payloadChunk {
			first = payloadChunk
		}
		m.payload = make([]byte, first)
		m.payN = 0
		m.hasPayload = true
	}
	for m.payN < m.payLen {
		if m.payN == len(m.payload) {
			grow := len(m.payload)
			if grow < payloadChunk {
				grow = payloadChunk
			}
			if m.payN+grow > m.payLen {
				grow = m.payLen - m.payN
			}
			m.payload = append(m.payload, make([]byte, grow)...)
		}
		n, err := m.r.Read(m.payload[m.payN:])
		if n > 0 {
			m.payN += n
		}
		if err != nil {
			if m.payN >= m.payLen {
				break
			}
			return "", nil, err
		}
	}
	cmd := string(bytes.TrimRight(m.hdr[4:16], "\x00"))
	payload := m.payload
	cs := checksum(payload)
	ok := bytes.Equal(m.hdr[20:24], cs[:])
	m.resetLocked()
	if !ok {
		return "", nil, fmt.Errorf("checksum mismatch for %s", cmd)
	}
	return cmd, payload, nil
}
