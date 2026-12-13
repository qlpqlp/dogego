// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wire

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

var testMagic = [4]byte{0xc0, 0xc0, 0xc0, 0xc0}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// chunkedReader is a test-only stream that hands out at most n bytes per Read and
// reports a timeout whenever a chunk boundary is hit, like a net.Conn whose read
// deadline fires while a frame is still in flight.
type chunkedReader struct {
	buf    *bytes.Buffer
	chunk  int
	bursts int
}

func (c *chunkedReader) Read(p []byte) (int, error) {
	if c.buf.Len() == 0 {
		return 0, io.EOF
	}
	if c.bursts > 0 {
		c.bursts--
		return 0, timeoutErr{}
	}
	n := len(p)
	if n > c.chunk {
		n = c.chunk
	}
	n, _ = c.buf.Read(p[:n])
	c.bursts = 1
	return n, nil
}

func frame(t *testing.T, cmd string, payload []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := WriteMessage(&b, testMagic, cmd, payload); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestMsgReaderResumesAcrossTimeouts(t *testing.T) {
	payload := bytes.Repeat([]byte{0xab}, 5000)
	stream := append(frame(t, "block", payload), frame(t, "ping", []byte{1, 2, 3, 4, 5, 6, 7, 8})...)
	cr := &chunkedReader{buf: bytes.NewBuffer(stream), chunk: 7}
	mr := NewMsgReader(cr)
	var got []string
	timeouts := 0
	for len(got) < 2 {
		cmd, pl, err := mr.ReadMessage(testMagic)
		if err != nil {
			var ne interface{ Timeout() bool }
			if errors.As(err, &ne) && ne.Timeout() {
				timeouts++
				if timeouts > 10000 {
					t.Fatal("reader never completed a frame")
				}
				continue
			}
			t.Fatalf("unexpected error: %v", err)
		}
		got = append(got, cmd)
		if cmd == "block" && !bytes.Equal(pl, payload) {
			t.Fatalf("block payload corrupted (%d bytes)", len(pl))
		}
	}
	if got[0] != "block" || got[1] != "ping" {
		t.Fatalf("frames out of order: %v", got)
	}
	if timeouts == 0 {
		t.Fatal("test stream did not exercise timeouts")
	}
}

func TestMsgReaderBareReadMessageLosesSyncOnTimeout(t *testing.T) {
	// Documents the defect MsgReader fixes: the stateless helper drops the bytes
	// it already consumed when the read is interrupted.
	payload := bytes.Repeat([]byte{0xab}, 100)
	stream := frame(t, "block", payload)
	cr := &chunkedReader{buf: bytes.NewBuffer(stream), chunk: 7}
	var lastErr error
	for i := 0; i < 50; i++ {
		_, _, err := ReadMessage(cr, testMagic)
		if err == nil {
			t.Fatal("bare ReadMessage unexpectedly recovered a torn frame")
		}
		lastErr = err
		if cr.buf.Len() == 0 {
			break
		}
	}
	if lastErr == nil {
		t.Fatal("expected an error from the stateless reader")
	}
}

func TestMsgReaderBadMagicResetsState(t *testing.T) {
	bad := frame(t, "ping", nil)
	bad[0] = 0
	good := frame(t, "pong", []byte{9, 9, 9, 9, 9, 9, 9, 9})
	mr := NewMsgReader(bytes.NewReader(append(bad, good...)))
	if _, _, err := mr.ReadMessage(testMagic); err == nil {
		t.Fatal("expected bad magic error")
	}
	if mr.Partial() {
		t.Fatal("state must reset after a framing error")
	}
	cmd, _, err := mr.ReadMessage(testMagic)
	if err != nil || cmd != "pong" {
		t.Fatalf("expected pong after reset, got %q %v", cmd, err)
	}
}

func TestMsgReaderPushBack(t *testing.T) {
	mr := NewMsgReader(bytes.NewReader(frame(t, "ping", nil)))
	mr.PushBack("inv", []byte{1})
	cmd, pl, err := mr.ReadMessage(testMagic)
	if err != nil || cmd != "inv" || len(pl) != 1 {
		t.Fatalf("pushed back frame first, got %q %v", cmd, err)
	}
	cmd, _, err = mr.ReadMessage(testMagic)
	if err != nil || cmd != "ping" {
		t.Fatalf("stream frame after push back, got %q %v", cmd, err)
	}
}

func TestMsgReaderOnNetConnDeadline(t *testing.T) {
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()
	payload := bytes.Repeat([]byte{7}, 4096)
	go func() {
		data := frame(t, "block", payload)
		// Trickle the frame so several read deadlines fire mid-payload.
		for i := 0; i < len(data); i += 256 {
			end := i + 256
			if end > len(data) {
				end = len(data)
			}
			if _, err := srv.Write(data[i:end]); err != nil {
				return
			}
			time.Sleep(3 * time.Millisecond)
		}
	}()
	mr := NewMsgReader(cli)
	deadline := time.Now().Add(5 * time.Second)
	timeouts := 0
	for time.Now().Before(deadline) {
		_ = cli.SetReadDeadline(time.Now().Add(2 * time.Millisecond))
		cmd, pl, err := mr.ReadMessage(testMagic)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				timeouts++
				continue
			}
			t.Fatalf("unexpected error: %v", err)
		}
		if cmd != "block" || !bytes.Equal(pl, payload) {
			t.Fatalf("got %q with %d bytes", cmd, len(pl))
		}
		if timeouts == 0 {
			t.Log("no deadline fired mid-frame on this machine; resume path not exercised here")
		}
		return
	}
	t.Fatal("frame never completed")
}
