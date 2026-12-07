// Command streamfault is a fault-injection proxy for streaming LLM responses,
// and the test harness that measures what clients do when a stream breaks.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/wsoham22/silent-truncation/internal/fault"
	"github.com/wsoham22/silent-truncation/internal/matrix"
	"github.com/wsoham22/silent-truncation/internal/proxy"
	"github.com/wsoham22/silent-truncation/internal/runner"
	"github.com/wsoham22/silent-truncation/internal/upstream"
)

var version = "dev" // set by -ldflags "-X main.version=..."

const usage = `streamfault: break LLM token streams on purpose, and record what clients do.

Usage:
  streamfault proxy  [--listen :9099] [--upstream http://localhost:8080 | synthetic]
  streamfault test   --client NAME [--out results/NAME.json] [--faults F01,F02,...]
  streamfault matrix results/*.json [--notes]
  streamfault faults
  streamfault version

Clients: ` + "openai-python, openai-node, langchain, litellm, vercel-ai, curl" + `
Per-request headers on the proxy: X-Fault, X-Fault-After, X-Fault-Duration,
X-Fault-Rate, X-Fault-Framing (chunked | close).
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	log.SetFlags(0)
	var err error
	switch os.Args[1] {
	case "proxy":
		err = cmdProxy(os.Args[2:])
	case "test":
		err = cmdTest(os.Args[2:])
	case "matrix":
		err = cmdMatrix(os.Args[2:])
	case "faults":
		for _, f := range fault.All() {
			fmt.Printf("%s  %-12s %s\n", f.ID(), f.Name(), f.Correct())
		}
	case "version":
		fmt.Println(version)
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		log.Fatal("streamfault: ", err)
	}
}

func cmdProxy(args []string) error {
	fs := flag.NewFlagSet("proxy", flag.ExitOnError)
	listen := fs.String("listen", envOr("STREAMFAULT_LISTEN", ":9099"), "address to listen on")
	up := fs.String("upstream", envOr("STREAMFAULT_UPSTREAM", "http://localhost:8080"),
		"OpenAI-compatible base URL (llama-server), or \"synthetic\"")
	def := fs.String("fault", envOr("STREAMFAULT_FAULT", ""),
		"fault for requests without an X-Fault header (default: none)")
	after := fs.Int("after", 0, "content chunks before the fault, when X-Fault-After is absent (default 10)")
	fs.Parse(args)
	if *def != "" {
		if _, err := fault.Get(*def); err != nil {
			return err
		}
	}

	var src upstream.Source = upstream.HTTP{Base: *up}
	if *up == "synthetic" {
		src = upstream.Synthetic{Gap: 20 * time.Millisecond}
	}
	logger := log.New(os.Stderr, "", log.Ltime)
	logger.Printf("streamfault %s proxying %s on %s (default fault: %s)", version, *up, *listen, orNone(*def))
	return http.ListenAndServe(*listen, &proxy.Proxy{Source: src, Log: logger, Fault: *def, After: *after})
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func cmdTest(args []string) error {
	fs := flag.NewFlagSet("test", flag.ExitOnError)
	client := fs.String("client", "", "client to drive: "+strings.Join(runner.Clients, ", "))
	out := fs.String("out", "", "report path (default results/<client>.json)")
	faults := fs.String("faults", "", "comma-separated fault IDs (default all)")
	up := fs.String("upstream", "synthetic", "\"synthetic\" (reproducible) or a llama-server base URL")
	after := fs.Int("after", 10, "content chunks delivered before each fault fires")
	timeout := fs.Duration("client-timeout", 15*time.Second, "timeout each driver asks its library for")
	stall := fs.Duration("stall", 60*time.Second, "F08 stall length")
	wall := fs.Duration("wall", 45*time.Second, "runner gives up on a case after this: HANG")
	clients := fs.String("clients-dir", "clients", "directory holding the client drivers")
	python := fs.String("python", envOr("STREAMFAULT_PYTHON", defaultPython()), "python interpreter for Python drivers")
	node := fs.String("node", envOr("STREAMFAULT_NODE", "node"), "node binary for JavaScript drivers")
	fs.Parse(args)
	if *client == "" {
		return fmt.Errorf("--client is required (one of %s)", strings.Join(runner.Clients, ", "))
	}
	ids := []string{}
	if *faults == "" {
		for _, f := range fault.All() {
			ids = append(ids, f.ID())
		}
	} else {
		for _, id := range strings.Split(*faults, ",") {
			if _, err := fault.Get(strings.TrimSpace(id)); err != nil {
				return err
			}
			ids = append(ids, strings.TrimSpace(id))
		}
	}
	if *out == "" {
		*out = filepath.Join("results", *client+".json")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	rep, err := runner.Run(ctx, runner.Config{
		Client: *client, Upstream: *up, Faults: ids, After: *after,
		ClientTimeout: *timeout, Stall: *stall, Wall: *wall,
		ClientsDir: *clients, Python: *python, Node: *node, Version: version,
		Log: log.New(os.Stderr, *client+"  ", 0),
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(rep, "", "  ")
	if err := os.WriteFile(*out, append(b, '\n'), 0o644); err != nil {
		return err
	}
	log.Printf("wrote %s", *out)
	return nil
}

func cmdMatrix(args []string) error {
	fs := flag.NewFlagSet("matrix", flag.ExitOnError)
	notes := fs.Bool("notes", false, "append per-cell evidence")
	inject := fs.String("inject", "", "also write the matrix into this file, between "+
		matrix.StartMarker+" and "+matrix.EndMarker)
	htmlOut := fs.String("html", "", "also write the matrix as a standalone HTML page to this path")
	// flag stops at the first positional argument; accept flags after the globs too.
	var patterns []string
	for len(args) > 0 {
		fs.Parse(args)
		args = fs.Args()
		if len(args) > 0 {
			patterns = append(patterns, args[0])
			args = args[1:]
		}
	}
	var reports []*runner.Report
	for _, pattern := range patterns {
		paths, err := filepath.Glob(pattern) // Windows shells do not expand globs
		if err != nil {
			return err
		}
		for _, p := range paths {
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			rep, err := runner.Load(f)
			f.Close()
			if err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			reports = append(reports, rep)
		}
	}
	if len(reports) == 0 {
		return fmt.Errorf("no reports matched %v", patterns)
	}
	if err := matrix.Render(os.Stdout, reports); err != nil {
		return err
	}
	if *inject != "" {
		if err := matrix.Inject(*inject, reports); err != nil {
			return err
		}
	}
	if *htmlOut != "" {
		if err := os.MkdirAll(filepath.Dir(*htmlOut), 0o755); err != nil {
			return err
		}
		f, err := os.Create(*htmlOut)
		if err != nil {
			return err
		}
		if err := matrix.HTML(f, reports); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	if *notes {
		return matrix.Notes(os.Stdout, reports)
	}
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func defaultPython() string {
	if _, err := os.Stat(".venv"); err == nil {
		if p, err := filepath.Abs(filepath.Join(".venv", "bin", "python")); err == nil {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		if p, err := filepath.Abs(filepath.Join(".venv", "Scripts", "python.exe")); err == nil {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return "python3"
}
