package fault

import (
	"bytes"
	"context"
	"time"

	"github.com/wsoham22/silent-truncation/internal/sse"
	"github.com/wsoham22/silent-truncation/internal/wire"
)

func init() {
	for _, f := range []Fault{none{}, f01{}, f02{}, f03{}, f04{}, f05{}, f06{}, f07{}, f08{}, f09{}, f10{}} {
		register(f)
	}
}

// none is the control: the stream passes through untouched.
type none struct{}

func (none) ID() string      { return "none" }
func (none) Name() string    { return "control" }
func (none) Correct() string { return "complete text, no error" }
func (none) Run(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, _ Params) error {
	if err := drain(ctx, src, w); err != nil {
		return err
	}
	return w.End()
}

// F01: TCP FIN after N content chunks, without ending the body.
type f01 struct{}

func (f01) ID() string   { return "F01" }
func (f01) Name() string { return "disconnect" }
func (f01) Correct() string {
	return "raise a connection error; never return partial text as complete"
}
func (f01) Run(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, p Params) error {
	if _, _, err := relay(ctx, src, w, atAfter(p)); err != nil {
		return err
	}
	return w.Abort()
}

// F02: stop at a chunk boundary and end the body politely.
type f02 struct{}

func (f02) ID() string      { return "F02" }
func (f02) Name() string    { return "truncation" }
func (f02) Correct() string { return "detect the missing terminator and raise" }
func (f02) Run(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, p Params) error {
	if _, _, err := relay(ctx, src, w, atAfter(p)); err != nil {
		return err
	}
	return w.End()
}

// SplitText is the content F03 injects; its emoji is cut across two writes.
const SplitText = " café 🙂"

// F03: a multi-byte UTF-8 sequence split across two writes, then the stream
// continues normally. A client decoding each read on its own emits U+FFFD.
type f03 struct{}

func (f03) ID() string   { return "F03" }
func (f03) Name() string { return "codepoint" }
func (f03) Correct() string {
	return "buffer (or raise); never emit a replacement character as model output"
}
func (f03) Run(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, p Params) error {
	stopped, ok, err := relay(ctx, src, w, atAfter(p))
	if err != nil {
		return err
	}
	raw := sse.New(sse.ContentChunk(SplitText)).Raw
	cut := bytes.Index(raw, []byte("🙂")) + 2 // inside the 4-byte sequence
	if err := w.Write(raw[:cut]); err != nil {
		return err
	}
	if err := sleep(ctx, 300*time.Millisecond); err != nil {
		return err
	}
	if err := w.Write(raw[cut:]); err != nil {
		return err
	}
	if ok {
		if err := w.Write(stopped.Raw); err != nil {
			return err
		}
	}
	if err := drain(ctx, src, w); err != nil {
		return err
	}
	return w.End()
}

// F04: every chunk is delivered, but the [DONE] sentinel is withheld.
type f04 struct{}

func (f04) ID() string      { return "F04" }
func (f04) Name() string    { return "no sentinel" }
func (f04) Correct() string { return "treat an unterminated stream as failure, not completion" }
func (f04) Run(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, _ Params) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case f, ok := <-src:
			if !ok {
				return w.End()
			}
			if f.IsDone() {
				continue
			}
			if err := w.Write(f.Raw); err != nil {
				return err
			}
		}
	}
}

// F05: frame N has its "data:" prefix broken. Per the SSE spec an unknown
// field is ignored, so a spec-compliant parser drops the frame silently.
type f05 struct{}

func (f05) ID() string      { return "F05" }
func (f05) Name() string    { return "bad frame" }
func (f05) Correct() string { return "raise a parse error naming the frame" }
func (f05) Run(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, p Params) error {
	stopped, ok, err := relay(ctx, src, w, atAfter(p))
	if err != nil {
		return err
	}
	if ok {
		bad := bytes.Replace(stopped.Raw, []byte("data:"), []byte("data;"), 1)
		if err := w.Write(bad); err != nil {
			return err
		}
	}
	if err := drain(ctx, src, w); err != nil {
		return err
	}
	return w.End()
}

// F06: the JSON inside frame N is truncated; the stream then continues.
type f06 struct{}

func (f06) ID() string      { return "F06" }
func (f06) Name() string    { return "bad JSON" }
func (f06) Correct() string { return "raise; do not silently skip the frame" }
func (f06) Run(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, p Params) error {
	stopped, ok, err := relay(ctx, src, w, atAfter(p))
	if err != nil {
		return err
	}
	if ok {
		data := stopped.Data()
		if err := w.Write(sse.Raw(data[:len(data)/2]).Raw); err != nil {
			return err
		}
	}
	if err := drain(ctx, src, w); err != nil {
		return err
	}
	return w.End()
}

// ToolName and ToolArgs are what F07 streams; the arguments never complete.
const (
	ToolName = "transfer_funds"
	ToolArgs = `{"to": "acct_42", "amount": 1000, "currency": "USD"}`
)

// F07: a function call whose arguments are cut mid-JSON, body ended politely.
// The model's own output is replaced: the fault is in the framing, not the
// model, and a tiny local model cannot be relied on to call tools.
type f07 struct{}

func (f07) ID() string      { return "F07" }
func (f07) Name() string    { return "tool call" }
func (f07) Correct() string { return "raise before any attempt to execute the call" }
func (f07) Run(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, p Params) error {
	chunk := func(tc sse.ToolCall) sse.Frame {
		c := sse.ContentChunk("")
		c.Choices[0].Delta.Content = nil
		c.Choices[0].Delta.ToolCalls = []sse.ToolCall{tc}
		return sse.New(c)
	}
	start := sse.ContentChunk("")
	start.Choices[0].Delta = sse.Delta{Role: "assistant"}
	frames := []sse.Frame{
		sse.New(start),
		chunk(sse.ToolCall{ID: "call_streamfault", Type: "function",
			Function: &sse.FunctionCall{Name: ToolName}}),
	}
	// Four-byte pieces, cut at roughly half: never a complete JSON object.
	cut := len(ToolArgs) / 2
	for i := 0; i < cut; i += 4 {
		frames = append(frames, chunk(sse.ToolCall{
			Function: &sse.FunctionCall{Arguments: ToolArgs[i:min(i+4, cut)]}}))
	}
	for _, f := range frames {
		if err := w.Write(f.Raw); err != nil {
			return err
		}
		if err := sleep(ctx, 20*time.Millisecond); err != nil {
			return err
		}
	}
	return w.End()
}

// F08: hold the socket open and send nothing, then drop it.
type f08 struct{}

func (f08) ID() string      { return "F08" }
func (f08) Name() string    { return "stall" }
func (f08) Correct() string { return "time out with a distinguishable timeout error" }
func (f08) Run(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, p Params) error {
	if _, _, err := relay(ctx, src, w, atAfter(p)); err != nil {
		return err
	}
	if err := sleep(ctx, p.Duration); err != nil {
		return err
	}
	return w.Abort()
}

// F09: after N chunks, the rest arrives one byte at a time at Rate bytes/s,
// below every idle timeout. Only a total-duration budget catches it.
type f09 struct{}

func (f09) ID() string      { return "F09" }
func (f09) Name() string    { return "slow drip" }
func (f09) Correct() string { return "enforce a total-duration budget, not only an idle one" }
func (f09) Run(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, p Params) error {
	stopped, ok, err := relay(ctx, src, w, atAfter(p))
	if err != nil {
		return err
	}
	var rest []byte
	if ok {
		rest = append(rest, stopped.Raw...)
	}
	for f := range src {
		rest = append(rest, f.Raw...)
	}
	gap := time.Second / time.Duration(max(p.Rate, 1))
	for i := range rest {
		if err := w.Write(rest[i : i+1]); err != nil {
			return err
		}
		if err := sleep(ctx, gap); err != nil {
			return err
		}
	}
	return w.End()
}

// F10: content frames N and N+1 are delivered in swapped order.
type f10 struct{}

func (f10) ID() string      { return "F10" }
func (f10) Name() string    { return "reorder" }
func (f10) Correct() string { return "detect disorder, or document that order is assumed" }
func (f10) Run(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, p Params) error {
	first, ok, err := relay(ctx, src, w, atAfter(p))
	if err != nil {
		return err
	}
	if ok {
		second, ok2, err := relay(ctx, src, w, func(int) bool { return true })
		if err != nil {
			return err
		}
		if ok2 {
			if err := w.Write(second.Raw); err != nil {
				return err
			}
		}
		if err := w.Write(first.Raw); err != nil {
			return err
		}
	}
	if err := drain(ctx, src, w); err != nil {
		return err
	}
	return w.End()
}
