// Package upstream produces the healthy frame stream that a fault then breaks:
// either a real OpenAI-compatible server (llama-server) or a built-in
// synthetic one, which makes every run byte-for-byte reproducible.
package upstream

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/wsoham22/silent-truncation/internal/sse"
)

// Source opens one healthy stream for a request.
type Source interface {
	// Open starts the stream. On a non-streaming upstream reply it returns
	// the response for the proxy to pass through unchanged.
	Open(ctx context.Context, r *http.Request, body []byte) (<-chan sse.Frame, *http.Response, error)
}

// Words is the synthetic model's reply: it counts to twenty.
var Words = strings.Fields("one, two, three, four, five, six, seven, eight, nine, ten, " +
	"eleven, twelve, thirteen, fourteen, fifteen, sixteen, seventeen, eighteen, nineteen, twenty.")

// Synthetic streams Words, then finish_reason=stop and [DONE].
type Synthetic struct{ Gap time.Duration }

func (s Synthetic) Open(ctx context.Context, _ *http.Request, _ []byte) (<-chan sse.Frame, *http.Response, error) {
	out := make(chan sse.Frame)
	go func() {
		defer close(out)
		role := sse.ContentChunk("")
		role.Choices[0].Delta = sse.Delta{Role: "assistant"}
		frames := []sse.Frame{sse.New(role)}
		for _, w := range Words {
			frames = append(frames, sse.New(sse.ContentChunk(" "+w)))
		}
		stop := "stop"
		end := sse.ContentChunk("")
		end.Choices[0].Delta = sse.Delta{}
		end.Choices[0].FinishReason = &stop
		frames = append(frames, sse.New(end), sse.Done())
		for _, f := range frames {
			select {
			case out <- f:
			case <-ctx.Done():
				return
			}
			select {
			case <-time.After(s.Gap):
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil, nil
}

// HTTP forwards the request untouched to a real server such as llama-server.
type HTTP struct {
	Base   string // e.g. http://localhost:8080
	Client *http.Client
}

func (h HTTP) Open(ctx context.Context, r *http.Request, body []byte) (<-chan sse.Frame, *http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, r.Method, strings.TrimRight(h.Base, "/")+r.URL.RequestURI(), bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	for k, vs := range r.Header {
		if strings.HasPrefix(strings.ToLower(k), "x-fault") {
			continue
		}
		req.Header[k] = vs
	}
	req.Header.Del("Accept-Encoding") // frames must arrive uncompressed
	c := h.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("upstream: %w", err)
	}
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return nil, resp, nil
	}
	out := make(chan sse.Frame)
	go func() {
		defer resp.Body.Close()
		_ = sse.Read(ctx, resp.Body, out)
	}()
	return out, nil, nil
}

// Passthrough copies a non-streaming upstream response to w.
func Passthrough(w http.ResponseWriter, resp *http.Response) {
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		w.Header()[k] = vs
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
