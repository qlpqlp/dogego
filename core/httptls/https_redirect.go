// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package httptls

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	tlsHandshakeRecord = 0x16
	httpRedirectMaxHdr = 8192
)

// httpsRedirectListener accepts plain TCP, completes TLS for ClientHello,
// and answers cleartext HTTP with a redirect to the same host and port on HTTPS.
type httpsRedirectListener struct {
	ln  net.Listener
	cfg *tls.Config
}

func newHTTPSRedirectListener(ln net.Listener, cfg *tls.Config) net.Listener {
	return &httpsRedirectListener{ln: ln, cfg: cfg}
}

// Accept never reads from the client: sniffing happens on the first Read inside
// the per-connection goroutine (under http.Server's TLS handshake deadline), so a
// slow or broken client cannot stall or stop the accept loop.
func (l *httpsRedirectListener) Accept() (net.Conn, error) {
	c, err := l.ln.Accept()
	if err != nil {
		return nil, err
	}
	return tls.Server(&sniffConn{Conn: c, br: bufio.NewReader(c)}, l.cfg), nil
}

func (l *httpsRedirectListener) Close() error { return l.ln.Close() }

func (l *httpsRedirectListener) Addr() net.Addr { return l.ln.Addr() }

var errPlainHTTPRedirected = errors.New("plain HTTP request answered with HTTPS redirect")

// sniffConn routes the first byte: TLS records pass through, cleartext HTTP gets a redirect.
type sniffConn struct {
	net.Conn
	br   *bufio.Reader
	once sync.Once
	err  error
}

func (c *sniffConn) Read(p []byte) (int, error) {
	c.once.Do(c.sniff)
	if c.err != nil {
		return 0, c.err
	}
	return c.br.Read(p)
}

func (c *sniffConn) sniff() {
	b, err := c.br.Peek(1)
	if err != nil {
		c.err = err
		return
	}
	if b[0] == tlsHandshakeRecord {
		return
	}
	_ = c.Conn.SetDeadline(time.Now().Add(8 * time.Second))
	serveHTTPRedirect(c.br, c.Conn)
	c.err = errPlainHTTPRedirected
}

func serveHTTPRedirect(br *bufio.Reader, c net.Conn) {
	hdr, err := readHTTPHead(br, httpRedirectMaxHdr)
	if err != nil {
		return
	}
	path := "/"
	host := ""
	lines := strings.Split(string(hdr), "\n")
	if len(lines) > 0 {
		parts := strings.Fields(strings.TrimSpace(lines[0]))
		if len(parts) >= 2 {
			path = parts[1]
			if path == "" {
				path = "/"
			}
		}
	}
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if len(line) >= 5 && strings.EqualFold(line[:5], "host:") {
			host = strings.TrimSpace(line[5:])
			break
		}
	}
	if host == "" || !safeRedirectHost(host) {
		host = c.LocalAddr().String()
	}
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "://") {
		path = "/"
	}
	loc := "https://" + host + path
	body := "Redirecting to HTTPS\n"
	resp := fmt.Sprintf(
		"HTTP/1.1 308 Permanent Redirect\r\n"+
			"Location: %s\r\n"+
			"Content-Type: text/plain; charset=utf-8\r\n"+
			"Content-Length: %d\r\n"+
			"Connection: close\r\n"+
			"\r\n%s",
		loc, len(body), body,
	)
	_, _ = io.WriteString(c, resp)
}

// safeRedirectHost allows only hostname / IP / port characters in the reflected Host.
func safeRedirectHost(h string) bool {
	if len(h) > 255 {
		return false
	}
	for i := 0; i < len(h); i++ {
		ch := h[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9':
		case ch == '.' || ch == '-' || ch == ':' || ch == '[' || ch == ']' || ch == '_':
		default:
			return false
		}
	}
	return true
}

func readHTTPHead(br *bufio.Reader, max int) ([]byte, error) {
	var buf bytes.Buffer
	for buf.Len() < max {
		b, err := br.ReadByte()
		if err != nil {
			return nil, err
		}
		buf.WriteByte(b)
		if buf.Len() >= 4 {
			p := buf.Bytes()
			if bytes.HasSuffix(p, []byte("\r\n\r\n")) || bytes.HasSuffix(p, []byte("\n\n")) {
				return p, nil
			}
		}
	}
	return nil, io.ErrUnexpectedEOF
}
