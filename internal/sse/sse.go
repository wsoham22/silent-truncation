// Package sse models an OpenAI-compatible server-sent event stream as a
// sequence of frames, so faults can be applied at frame granularity and then
// written out byte by byte.
package sse

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
)

// Frame is one event: everything up to and including its blank-line separator.
type Frame struct {
	Raw []byte // exact bytes as they go on the wire, normalised to "\n" endings
}

var (
	dataPrefix = []byte("data:")
	doneData   = []byte("[DONE]")
)

// Data returns the payload of the frame's data line(s), joined per the SSE spec.
func (f Frame) Data() []byte {
	var out [][]byte
	for _, line := range bytes.Split(bytes.TrimRight(f.Raw, "\n"), []byte("\n")) {
		if bytes.HasPrefix(line, dataPrefix) {
			out = append(out, bytes.TrimPrefix(bytes.TrimPrefix(line, dataPrefix), []byte(" ")))
		}
	}
	return bytes.Join(out, []byte("\n"))
}

// IsDone reports whether this is the terminal "data: [DONE]" sentinel.
func (f Frame) IsDone() bool { return bytes.Equal(bytes.TrimSpace(f.Data()), doneData) }

// Chunk is the subset of chat.completion.chunk the proxy needs to inspect.
type Chunk struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
}

type Choice struct {
	Index        int     `json:"index"`
	Delta        Delta   `json:"delta"`
	FinishReason *string `json:"finish_reason"`
}

type Delta struct {
	Role      string     `json:"role,omitempty"`
	Content   *string    `json:"content,omitempty"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
}

type ToolCall struct {
	Index    int           `json:"index"`
	ID       string        `json:"id,omitempty"`
	Type     string        `json:"type,omitempty"`
	Function *FunctionCall `json:"function,omitempty"`
}

type FunctionCall struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments"`
}

// IsContent reports whether the frame carries non-empty assistant text.
// Faults count these when deciding where "after N chunks" falls.
func (f Frame) IsContent() bool {
	var c Chunk
	if json.Unmarshal(f.Data(), &c) != nil {
		return false
	}
	for _, ch := range c.Choices {
		if ch.Delta.Content != nil && *ch.Delta.Content != "" {
			return true
		}
	}
	return false
}

// New builds a frame carrying one chunk.
func New(c Chunk) Frame {
	b, _ := json.Marshal(c) // Chunk has no unmarshalable fields
	return Raw(b)
}

// Raw builds a frame around an arbitrary data payload.
func Raw(data []byte) Frame {
	return Frame{Raw: append(append([]byte("data: "), data...), '\n', '\n')}
}

// Done is the terminal sentinel frame.
func Done() Frame { return Raw(doneData) }

// ContentChunk is a chunk whose delta is a piece of assistant text.
func ContentChunk(text string) Chunk {
	return Chunk{ID: "chatcmpl-streamfault", Object: "chat.completion.chunk", Model: "local",
		Choices: []Choice{{Delta: Delta{Content: &text}}}}
}

// Read splits r into frames and sends them on out until EOF, an error or ctx
// is done. It closes out when it returns.
func Read(ctx context.Context, r io.Reader, out chan<- Frame) error {
	defer close(out)
	br := bufio.NewReader(r)
	var buf bytes.Buffer
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			line = bytes.TrimRight(line, "\r\n")
			if len(line) == 0 {
				if buf.Len() > 0 {
					buf.WriteByte('\n')
					if !send(ctx, out, Frame{Raw: bytes.Clone(buf.Bytes())}) {
						return ctx.Err()
					}
					buf.Reset()
				}
			} else {
				buf.Write(line)
				buf.WriteByte('\n')
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func send(ctx context.Context, out chan<- Frame, f Frame) bool {
	select {
	case out <- f:
		return true
	case <-ctx.Done():
		return false
	}
}
