// Package wire writes an HTTP/1.1 response directly onto a hijacked
// connection, so a fault can decide exactly which bytes reach the client and
// how the connection ends.
package wire

import (
	"bufio"
	"fmt"
	"net"
	"time"
)

// Framing is how the response body is delimited.
type Framing int

const (
	// Chunked uses Transfer-Encoding: chunked, as llama-server and OpenAI do.
	// A missing 0-length terminator is detectable at the HTTP layer.
	Chunked Framing = iota
	// CloseDelimited sends no length at all; end of body is the TCP close,
	// so a disconnect is indistinguishable from completion at the HTTP layer.
	CloseDelimited
)

// Writer owns the client connection for the lifetime of one faulted response.
type Writer struct {
	conn    net.Conn
	bw      *bufio.Writer
	framing Framing
}

func New(conn net.Conn, bw *bufio.Writer, framing Framing) *Writer {
	return &Writer{conn: conn, bw: bw, framing: framing}
}

// Head writes the status line and SSE headers.
func (w *Writer) Head() error {
	h := "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nCache-Control: no-cache\r\n"
	if w.framing == Chunked {
		h += "Transfer-Encoding: chunked\r\n"
	} else {
		h += "Connection: close\r\n"
	}
	if _, err := w.bw.WriteString(h + "\r\n"); err != nil {
		return err
	}
	return w.bw.Flush()
}

// Write sends b as one unit: one HTTP chunk when chunked, raw bytes otherwise.
func (w *Writer) Write(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	if w.framing == Chunked {
		if _, err := fmt.Fprintf(w.bw, "%x\r\n", len(b)); err != nil {
			return err
		}
	}
	if _, err := w.bw.Write(b); err != nil {
		return err
	}
	if w.framing == Chunked {
		if _, err := w.bw.WriteString("\r\n"); err != nil {
			return err
		}
	}
	return w.bw.Flush()
}

// End finishes the body politely: the 0-length chunk, then a graceful close.
// To the HTTP layer this is a complete, successful response.
func (w *Writer) End() error {
	if w.framing == Chunked {
		if _, err := w.bw.WriteString("0\r\n\r\n"); err != nil {
			return err
		}
	}
	if err := w.bw.Flush(); err != nil {
		return err
	}
	return w.closeWrite()
}

// Abort sends a TCP FIN mid-body, without the chunked terminator.
func (w *Writer) Abort() error {
	_ = w.bw.Flush()
	return w.closeWrite()
}

// Close releases the connection.
func (w *Writer) Close() error { return w.conn.Close() }

func (w *Writer) closeWrite() error {
	if tc, ok := w.conn.(interface{ CloseWrite() error }); ok {
		err := tc.CloseWrite()
		// Let the client drain before the read side goes away too.
		_ = w.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _ = w.conn.Read(make([]byte, 1))
		return err
	}
	return w.conn.Close()
}
