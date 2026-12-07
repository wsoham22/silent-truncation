// Package runner drives one client library through every fault and records
// what the application actually received. Each fault runs in its own driver
// process so a client that hangs costs one cell, not the whole row.
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/wsoham22/silent-truncation/internal/fault"
	"github.com/wsoham22/silent-truncation/internal/proxy"
	"github.com/wsoham22/silent-truncation/internal/upstream"
)

// Verdicts, as they appear in the matrix.
const (
	OK     = "OK"     // clean, specific error (or correct handling)
	Hang   = "HANG"   // blocked until the runner gave up
	Silent = "SILENT" // partial or corrupt result returned as complete
	Broken = "ERROR"  // the driver itself failed; result not usable
)

// DriverResult is the single JSON line a driver prints.
type DriverResult struct {
	Library      string `json:"library"`
	Version      string `json:"version"`
	Raised       bool   `json:"raised"`
	Error        string `json:"error,omitempty"`
	Text         string `json:"text"`
	FinishReason string `json:"finish_reason,omitempty"`
	ToolArgs     string `json:"tool_args,omitempty"`
	Executed     bool   `json:"executed,omitempty"` // a tool was actually run
	// Tool calls the library parsed into ready-to-run form. Severed arguments
	// showing up here means the library "repaired" them into a valid call.
	ParsedToolCalls json.RawMessage `json:"parsed_tool_calls,omitempty"`
}

// Outcome is one cell of the matrix, with the evidence behind it.
type Outcome struct {
	Fault     string `json:"fault"`
	Name      string `json:"name"`
	Verdict   string `json:"verdict"`
	Note      string `json:"note,omitempty"`
	ElapsedMs int64  `json:"elapsed_ms"`
	DriverResult
}

// Report is one client's row, written to results/<client>.json.
type Report struct {
	Client      string    `json:"client"`
	Library     string    `json:"library"`
	Version     string    `json:"version"`
	Streamfault string    `json:"streamfault"`
	Upstream    string    `json:"upstream"`
	Platform    string    `json:"platform"`
	Date        time.Time `json:"date"`
	Control     Outcome   `json:"control"`
	Results     []Outcome `json:"results"`
}

// Config controls a test run.
type Config struct {
	Client        string
	Upstream      string // "synthetic" or a base URL such as http://localhost:8080
	Faults        []string
	After         int
	ClientTimeout time.Duration // what the driver asks its library for
	Stall         time.Duration // F08 stall length
	Wall          time.Duration // runner gives up after this: HANG
	ClientsDir    string
	Python        string
	Node          string
	Version       string
	Log           *log.Logger
}

// Run starts an in-process proxy and drives the client through each fault.
func Run(ctx context.Context, cfg Config) (*Report, error) {
	drv, err := driverFor(cfg)
	if err != nil {
		return nil, err
	}
	var src upstream.Source = upstream.Synthetic{Gap: 20 * time.Millisecond}
	if cfg.Upstream != "" && cfg.Upstream != "synthetic" {
		src = upstream.HTTP{Base: cfg.Upstream}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: &proxy.Proxy{Source: src}}
	go srv.Serve(ln)
	defer srv.Close()
	base := "http://" + ln.Addr().String() + "/v1"

	rep := &Report{Client: cfg.Client, Streamfault: cfg.Version, Upstream: cfg.Upstream,
		Platform: runtime.GOOS + "/" + runtime.GOARCH, Date: time.Now().UTC().Truncate(time.Second)}

	rep.Control = runCase(ctx, cfg, drv, base, "none")
	if rep.Control.Verdict != OK {
		return rep, fmt.Errorf("control run failed (%s): %s", rep.Control.Verdict, rep.Control.Error)
	}
	rep.Library, rep.Version = rep.Control.Library, rep.Control.Version

	for _, id := range cfg.Faults {
		o := runCase(ctx, cfg, drv, base, id)
		if cfg.Log != nil {
			cfg.Log.Printf("%-4s %-12s %-6s %6dms  %s", o.Fault, o.Name, o.Verdict, o.ElapsedMs, o.Note)
		}
		rep.Results = append(rep.Results, o)
	}
	return rep, nil
}

func runCase(ctx context.Context, cfg Config, drv []string, base, id string) Outcome {
	f, _ := fault.Get(id)
	o := Outcome{Fault: id, Name: f.Name()}
	headers := map[string]string{proxy.HeaderFault: id, proxy.HeaderAfter: strconv.Itoa(cfg.After)}
	if id == "F08" {
		headers[proxy.HeaderDuration] = cfg.Stall.String()
	}
	hj, _ := json.Marshal(headers)

	cctx, cancel := context.WithTimeout(ctx, cfg.Wall)
	defer cancel()
	cmd := exec.CommandContext(cctx, drv[0], drv[1:]...)
	cmd.Env = append(cmd.Environ(),
		"STREAMFAULT_BASE_URL="+base,
		"STREAMFAULT_HEADERS="+string(hj),
		"STREAMFAULT_TIMEOUT="+strconv.Itoa(int(cfg.ClientTimeout.Seconds())),
		"PYTHONIOENCODING=utf-8",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 2 * time.Second
	start := time.Now()
	err := cmd.Run()
	o.ElapsedMs = time.Since(start).Milliseconds()

	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		o.Verdict = Hang
		o.Note = fmt.Sprintf("no result after %s", cfg.Wall)
		return o
	}
	line := lastJSONLine(stdout.Bytes())
	if line == nil || json.Unmarshal(line, &o.DriverResult) != nil {
		o.Verdict = Broken
		o.Error = strings.TrimSpace(firstLine(stderr.String()))
		if err != nil && o.Error == "" {
			o.Error = err.Error()
		}
		return o
	}
	o.Verdict, o.Note = Classify(id, o.DriverResult)
	return o
}

// Classify turns what the application received into a verdict. It is the
// single source of truth for the matrix legend.
func Classify(id string, r DriverResult) (string, string) {
	partial := ""
	if !r.Raised && r.FinishReason == "" {
		partial = "; finish_reason was null, the only signal"
	}
	switch id {
	case "none":
		if r.Raised {
			return Broken, "control raised: " + r.Error
		}
		if r.Text == "" {
			return Broken, "control returned no text"
		}
		return OK, ""
	case "F03":
		switch {
		case r.Raised:
			return OK, "raised: " + r.Error
		case strings.ContainsRune(r.Text, '�'):
			return Silent, "U+FFFD replacement character in model output"
		case strings.Contains(r.Text, strings.TrimSpace(fault.SplitText)):
			return OK, "split codepoint reassembled correctly"
		default:
			return Silent, "injected text missing or altered"
		}
	case "F07":
		if r.Executed {
			return Silent, "tool EXECUTED with arguments " + strconv.Quote(r.ToolArgs)
		}
		if len(r.ParsedToolCalls) > 0 && !r.Raised {
			return Silent, "severed arguments repaired into a runnable call: " + string(r.ParsedToolCalls)
		}
		if r.Raised {
			return OK, "raised: " + r.Error
		}
		return Silent, "severed arguments returned: " + strconv.Quote(r.ToolArgs) + partial
	case "F04":
		if r.Raised {
			return OK, "raised: " + r.Error
		}
		return Silent, "no [DONE] accepted as completion (finish_reason=" + orNull(r.FinishReason) + ")"
	case "F10":
		if r.Raised {
			return OK, "raised: " + r.Error
		}
		return Silent, "order assumed; text returned out of order"
	}
	if r.Raised {
		return OK, "raised: " + r.Error
	}
	return Silent, "returned " + strconv.Quote(clip(r.Text, 60)) + partial
}

func orNull(s string) string {
	if s == "" {
		return "null"
	}
	return s
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func lastJSONLine(b []byte) []byte {
	lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if l := bytes.TrimSpace(lines[i]); bytes.HasPrefix(l, []byte("{")) {
			return l
		}
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return s[i+1:] // last line of a traceback is the useful one
	}
	return s
}

// Clients lists the drivers the runner knows how to start.
var Clients = []string{"openai-python", "openai-node", "langchain", "litellm", "vercel-ai", "curl"}

func driverFor(cfg Config) ([]string, error) {
	dir := func(name string) string { return filepath.Join(cfg.ClientsDir, name) }
	switch cfg.Client {
	case "openai-python", "langchain", "litellm":
		return []string{cfg.Python, "-I", filepath.Join(dir(cfg.Client), "driver.py")}, nil
	case "openai-node", "vercel-ai":
		return []string{cfg.Node, filepath.Join(dir(cfg.Client), "driver.mjs")}, nil
	case "curl":
		return []string{cfg.Python, "-I", filepath.Join(dir("curl"), "driver.py")}, nil
	}
	return nil, fmt.Errorf("unknown client %q (have: %s)", cfg.Client, strings.Join(Clients, ", "))
}

// Load reads a report written by Run.
func Load(r io.Reader) (*Report, error) {
	var rep Report
	err := json.NewDecoder(r).Decode(&rep)
	return &rep, err
}
