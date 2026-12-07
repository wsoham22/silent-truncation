// Package fault holds the failure taxonomy. Each fault reads the upstream
// frame stream and decides which bytes reach the client and how it ends.
// IDs are stable: results stay comparable across clients and over time.
package fault

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/wsoham22/silent-truncation/internal/sse"
	"github.com/wsoham22/silent-truncation/internal/wire"
)

// Params tune a fault per request (X-Fault-* headers).
type Params struct {
	After    int           // content chunks delivered before the fault fires
	Duration time.Duration // F08: how long to stall
	Rate     int           // F09: bytes per second
}

func DefaultParams() Params {
	return Params{After: 10, Duration: 60 * time.Second, Rate: 1}
}

// Fault is one way a stream can break.
type Fault interface {
	ID() string
	Name() string
	// Correct describes what a well-behaved client should do.
	Correct() string
	Run(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, p Params) error
}

var registry = map[string]Fault{}

func register(f Fault) { registry[f.ID()] = f }

// Get returns the fault with the given ID. "none" passes the stream through.
func Get(id string) (Fault, error) {
	if f, ok := registry[id]; ok {
		return f, nil
	}
	return nil, fmt.Errorf("unknown fault %q", id)
}

// All returns the faults in ID order, excluding the "none" control.
func All() []Fault {
	var out []Fault
	for id, f := range registry {
		if id != "none" {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID() < out[j].ID() })
	return out
}

// relay forwards frames until stop returns true for a content frame (that
// frame is not written) or the source ends. It reports the stopping frame.
func relay(ctx context.Context, src <-chan sse.Frame, w *wire.Writer, stop func(n int) bool) (sse.Frame, bool, error) {
	n := 0
	for {
		select {
		case <-ctx.Done():
			return sse.Frame{}, false, ctx.Err()
		case f, ok := <-src:
			if !ok {
				return sse.Frame{}, false, nil
			}
			if f.IsContent() {
				if stop(n) {
					return f, true, nil
				}
				n++
			}
			if err := w.Write(f.Raw); err != nil {
				return sse.Frame{}, false, err
			}
		}
	}
}

func atAfter(p Params) func(int) bool { return func(n int) bool { return n == p.After } }

// drain forwards everything left in src.
func drain(ctx context.Context, src <-chan sse.Frame, w *wire.Writer) error {
	_, _, err := relay(ctx, src, w, func(int) bool { return false })
	return err
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
