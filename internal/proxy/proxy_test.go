package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wsoham22/silent-truncation/internal/fault"
	"github.com/wsoham22/silent-truncation/internal/sse"
	"github.com/wsoham22/silent-truncation/internal/upstream"
)

// wireResult is what a fault actually put on the wire.
type wireResult struct {
	chunks     [][]byte // HTTP chunks, in order
	terminated bool     // saw the 0-length chunk
	body       []byte   // chunks joined
	elapsed    time.Duration
}

func (w wireResult) frames(t *testing.T) []sse.Frame {
	out := make(chan sse.Frame, 256)
	if err := sse.Read(context.Background(), bytes.NewReader(w.body), out); err != nil {
		t.Fatal(err)
	}
	var fs []sse.Frame
	for f := range out {
		fs = append(fs, f)
	}
	return fs
}

func (w wireResult) text(t *testing.T) string {
	var b strings.Builder
	for _, f := range w.frames(t) {
		var c sse.Chunk
		if json.Unmarshal(f.Data(), &c) == nil && len(c.Choices) > 0 && c.Choices[0].Delta.Content != nil {
			b.WriteString(*c.Choices[0].Delta.Content)
		}
	}
	return strings.TrimSpace(b.String())
}

func run(t *testing.T, headers map[string]string) wireResult {
	t.Helper()
	srv := httptest.NewServer(&Proxy{Source: upstream.Synthetic{Gap: time.Millisecond}})
	defer srv.Close()

	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := `{"model":"local","stream":true,"messages":[{"role":"user","content":"count"}]}`
	req := "POST /v1/chat/completions HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\n" +
		"Content-Length: " + strconv.Itoa(len(body)) + "\r\n"
	for k, v := range headers {
		req += k + ": " + v + "\r\n"
	}
	start := time.Now()
	if _, err := io.WriteString(conn, req+"\r\n"+body); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(conn)
	for { // headers
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("reading headers: %v", err)
		}
		if line == "\r\n" {
			break
		}
	}
	var res wireResult
	for {
		size, err := br.ReadString('\n')
		if err != nil {
			break // connection ended without a terminator
		}
		n, err := strconv.ParseInt(strings.TrimSpace(size), 16, 64)
		if err != nil {
			t.Fatalf("bad chunk size %q", size)
		}
		if n == 0 {
			res.terminated = true
			break
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(br, buf); err != nil {
			t.Fatalf("short chunk: %v", err)
		}
		res.chunks = append(res.chunks, buf[:n])
		res.body = append(res.body, buf[:n]...)
	}
	res.elapsed = time.Since(start)
	return res
}

const full = "one, two, three, four, five, six, seven, eight, nine, ten, eleven, twelve, " +
	"thirteen, fourteen, fifteen, sixteen, seventeen, eighteen, nineteen, twenty."

func hasDone(t *testing.T, r wireResult) bool {
	for _, f := range r.frames(t) {
		if f.IsDone() {
			return true
		}
	}
	return false
}

func TestControl(t *testing.T) {
	r := run(t, nil)
	if !r.terminated || !hasDone(t, r) || r.text(t) != full {
		t.Fatalf("control stream not intact: terminated=%v text=%q", r.terminated, r.text(t))
	}
}

func TestF01DisconnectEndsWithoutTerminator(t *testing.T) {
	r := run(t, map[string]string{"X-Fault": "F01", "X-Fault-After": "5"})
	if r.terminated {
		t.Fatal("F01 must not send the chunked terminator")
	}
	if got := r.text(t); got != "one, two, three, four, five," {
		t.Fatalf("text = %q", got)
	}
}

func TestF02TruncationEndsPolitely(t *testing.T) {
	r := run(t, map[string]string{"X-Fault": "F02", "X-Fault-After": "3"})
	if !r.terminated || hasDone(t, r) {
		t.Fatalf("terminated=%v done=%v; want terminator and no [DONE]", r.terminated, hasDone(t, r))
	}
	if got := r.text(t); got != "one, two, three," {
		t.Fatalf("text = %q", got)
	}
}

func TestF03SplitsCodepointAcrossChunks(t *testing.T) {
	r := run(t, map[string]string{"X-Fault": "F03", "X-Fault-After": "2"})
	split := false
	for _, c := range r.chunks {
		if len(c) > 0 && !bytes.HasSuffix(c, []byte("\n")) {
			tail := c[len(c)-2:]
			if bytes.Equal(tail, []byte("🙂")[:2]) {
				split = true
			}
		}
	}
	if !split {
		t.Fatal("no chunk ends inside the emoji")
	}
	if got := r.text(t); !strings.Contains(got, "two, café 🙂 three,") || !strings.HasSuffix(got, "twenty.") {
		t.Fatalf("reassembled text = %q", got)
	}
}

func TestF04WithholdsOnlyTheSentinel(t *testing.T) {
	r := run(t, map[string]string{"X-Fault": "F04"})
	if !r.terminated || hasDone(t, r) || r.text(t) != full {
		t.Fatalf("terminated=%v done=%v text=%q", r.terminated, hasDone(t, r), r.text(t))
	}
}

func TestF05BreaksDataPrefix(t *testing.T) {
	r := run(t, map[string]string{"X-Fault": "F05", "X-Fault-After": "4"})
	if !bytes.Contains(r.body, []byte("\ndata; ")) && !bytes.HasPrefix(r.body, []byte("data; ")) {
		t.Fatal("no broken data prefix on the wire")
	}
	if strings.Contains(r.text(t), "five,") {
		t.Fatal("the broken frame should not parse as content")
	}
}

func TestF06TruncatesOneFrameJSON(t *testing.T) {
	r := run(t, map[string]string{"X-Fault": "F06", "X-Fault-After": "4"})
	bad := 0
	for _, f := range r.frames(t) {
		if !f.IsDone() && !json.Valid(f.Data()) {
			bad++
		}
	}
	if bad != 1 || !r.terminated {
		t.Fatalf("invalid frames = %d, terminated = %v", bad, r.terminated)
	}
}

func TestF07SeversToolArguments(t *testing.T) {
	r := run(t, map[string]string{"X-Fault": "F07"})
	var args strings.Builder
	for _, f := range r.frames(t) {
		var c sse.Chunk
		if json.Unmarshal(f.Data(), &c) == nil && len(c.Choices) > 0 {
			for _, tc := range c.Choices[0].Delta.ToolCalls {
				if tc.Function != nil {
					args.WriteString(tc.Function.Arguments)
				}
			}
		}
	}
	got := args.String()
	if got == "" || !strings.HasPrefix(fault.ToolArgs, got) || json.Valid([]byte(got)) {
		t.Fatalf("arguments %q should be a non-empty, invalid prefix of %q", got, fault.ToolArgs)
	}
	if !r.terminated {
		t.Fatal("F07 ends the body politely")
	}
}

func TestF08StallsThenDrops(t *testing.T) {
	r := run(t, map[string]string{"X-Fault": "F08", "X-Fault-After": "2", "X-Fault-Duration": "400ms"})
	if r.elapsed < 400*time.Millisecond || r.terminated {
		t.Fatalf("elapsed=%v terminated=%v", r.elapsed, r.terminated)
	}
}

func TestF09DripsOneByteAtATime(t *testing.T) {
	r := run(t, map[string]string{"X-Fault": "F09", "X-Fault-After": "19", "X-Fault-Rate": "2000"})
	ones := 0
	for _, c := range r.chunks {
		if len(c) == 1 {
			ones++
		}
	}
	if ones < 50 || r.text(t) != full {
		t.Fatalf("one-byte chunks = %d, text = %q", ones, r.text(t))
	}
}

func TestF10SwapsTwoFrames(t *testing.T) {
	r := run(t, map[string]string{"X-Fault": "F10", "X-Fault-After": "2"})
	if got := r.text(t); !strings.HasPrefix(got, "one, two, four, three, five,") {
		t.Fatalf("text = %q", got)
	}
}

func TestCloseDelimitedFraming(t *testing.T) {
	srv := httptest.NewServer(&Proxy{Source: upstream.Synthetic{}})
	defer srv.Close()
	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := `{"stream":true}`
	io.WriteString(conn, "POST /v1/chat/completions HTTP/1.1\r\nHost: x\r\nX-Fault: F01\r\nX-Fault-After: 2\r\n"+
		"X-Fault-Framing: close\r\nContent-Length: "+strconv.Itoa(len(body))+"\r\n\r\n"+body)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	raw, _ := io.ReadAll(conn)
	if bytes.Contains(raw, []byte("Transfer-Encoding")) || !bytes.Contains(raw, []byte("Connection: close")) {
		t.Fatalf("headers wrong:\n%s", raw)
	}
}

func TestDefaultFaultAppliesWithoutHeader(t *testing.T) {
	srv := httptest.NewServer(&Proxy{Source: upstream.Synthetic{}, Fault: "F02", After: 2})
	defer srv.Close()
	resp, err := srv.Client().Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if bytes.Contains(body, []byte("[DONE]")) || !bytes.Contains(body, []byte("two,")) || bytes.Contains(body, []byte("three,")) {
		t.Fatalf("default F02 after 2 not applied:\n%s", body)
	}
}

func TestHeaderOverridesDefaultFault(t *testing.T) {
	r := run(t, map[string]string{"X-Fault": "none"}) // run() uses a proxy with no default
	if !hasDone(t, r) {
		t.Fatal("explicit none should pass through")
	}
	p := &Proxy{Source: upstream.Synthetic{}, Fault: "F02"}
	srv := httptest.NewServer(p)
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	req.Header.Set("X-Fault", "none")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if !bytes.Contains(body, []byte("[DONE]")) {
		t.Fatal("X-Fault: none must override the default fault")
	}
}

func TestUnknownFaultIsRejected(t *testing.T) {
	srv := httptest.NewServer(&Proxy{Source: upstream.Synthetic{}})
	defer srv.Close()
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	req.Header.Set("X-Fault", "F99")
	rec := httptest.NewRecorder()
	(&Proxy{Source: upstream.Synthetic{}}).ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("status = %d", rec.Code)
	}
}
