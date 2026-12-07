// Package proxy is the fault-injecting reverse proxy. It forwards each
// request untouched, then rewrites the streamed response according to the
// fault named in the request's X-Fault header.
package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wsoham22/silent-truncation/internal/fault"
	"github.com/wsoham22/silent-truncation/internal/upstream"
	"github.com/wsoham22/silent-truncation/internal/wire"
)

// Headers that select and tune the fault for one request.
const (
	HeaderFault    = "X-Fault"          // F01..F10, or none
	HeaderAfter    = "X-Fault-After"    // content chunks before the fault
	HeaderDuration = "X-Fault-Duration" // F08 stall, e.g. 60s
	HeaderRate     = "X-Fault-Rate"     // F09 bytes per second
	HeaderFraming  = "X-Fault-Framing"  // chunked (default) or close
)

type Proxy struct {
	Source upstream.Source
	Log    *log.Logger
	// Fault applies to requests without an X-Fault header, so an application
	// that cannot set headers can still be tested unchanged. Empty means none.
	Fault string
	// After overrides the default X-Fault-After when non-zero.
	After int
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	id := r.Header.Get(HeaderFault)
	if id == "" {
		id = p.Fault
	}
	if id == "" {
		id = "none"
	}
	f, err := fault.Get(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	params, framing, err := parseParams(r.Header)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if p.After > 0 && r.Header.Get(HeaderAfter) == "" {
		params.After = p.After
	}

	if !isStreamingChat(r, body) {
		// Nothing to break: models lists, non-streaming completions.
		_, resp, err := p.Source.Open(r.Context(), r, body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if resp != nil {
			upstream.Passthrough(w, resp)
			return
		}
		http.Error(w, "streamfault only faults streaming chat completions", http.StatusNotImplemented)
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel() // stops the upstream reader when the fault returns early
	src, resp, err := p.Source.Open(ctx, r, body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if resp != nil {
		upstream.Passthrough(w, resp)
		return
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "connection cannot be hijacked (HTTP/2?)", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	ww := wire.New(conn, rw.Writer, framing)
	defer ww.Close()

	start := time.Now()
	if err := ww.Head(); err == nil {
		err = f.Run(ctx, src, ww, params)
		if err != nil && p.Log != nil {
			p.Log.Printf("%s %s: %v", f.ID(), f.Name(), err)
		}
	}
	if p.Log != nil {
		p.Log.Printf("%s %-11s after=%d %s", f.ID(), f.Name(), params.After, time.Since(start).Round(time.Millisecond))
	}
}

func parseParams(h http.Header) (fault.Params, wire.Framing, error) {
	p := fault.DefaultParams()
	if v := h.Get(HeaderAfter); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return p, 0, fmt.Errorf("bad %s: %q", HeaderAfter, v)
		}
		p.After = n
	}
	if v := h.Get(HeaderDuration); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return p, 0, fmt.Errorf("bad %s: %q", HeaderDuration, v)
		}
		p.Duration = d
	}
	if v := h.Get(HeaderRate); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return p, 0, fmt.Errorf("bad %s: %q", HeaderRate, v)
		}
		p.Rate = n
	}
	framing := wire.Chunked
	switch strings.ToLower(h.Get(HeaderFraming)) {
	case "", "chunked":
	case "close":
		framing = wire.CloseDelimited
	default:
		return p, 0, fmt.Errorf("bad %s: want chunked or close", HeaderFraming)
	}
	return p, framing, nil
}

func isStreamingChat(r *http.Request, body []byte) bool {
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		return false
	}
	var req struct {
		Stream bool `json:"stream"`
	}
	return json.Unmarshal(body, &req) == nil && req.Stream
}
