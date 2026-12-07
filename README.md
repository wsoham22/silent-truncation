# Silent Truncation

[![ci](https://github.com/wsoham22/silent-truncation/actions/workflows/ci.yml/badge.svg)](https://github.com/wsoham22/silent-truncation/actions/workflows/ci.yml)

**What does your LLM client do when the token stream breaks halfway through?**
Often: it hands your application half an answer and reports success.

`streamfault` is a fault-injection proxy for streaming LLM responses. This
repo holds it and the compatibility matrix that measures what popular clients
do with ten distinct stream failures.

## The finding so far

Measured with the section-02 validation harness (`validation/`), against a
scripted OpenAI-compatible server, retries off. Raw output is in
[`validation/results.jsonl`](validation/results.jsonl).

| What broke | openai-python 3.65.0 | openai-node 7.71.0 | langchain-openai 1.8.7 | Vercel AI SDK 7.1.1 | curl 8.22.0 |
|---|---|---|---|---|---|
| Disconnect, chunked body | OK | OK | OK | OK | OK |
| Disconnect, close-delimited body | **SILENT** | **SILENT** | **SILENT** | OK | **SILENT** |
| Body ended cleanly mid-answer (no finish, no `[DONE]`) | **SILENT** | **SILENT** | **SILENT** | OK | **SILENT** |
| One frame with broken JSON | OK | OK | OK | OK | **SILENT** |
| Tool-call arguments cut mid-JSON | **SILENT** | **SILENT** | **SILENT, repaired** | OK | **SILENT** |

**OK** clean, specific error · **SILENT** partial returned as complete

What SILENT looks like from the application's side: no exception, no error
field, and a response that reads `"one, two, three, four, five,"` where the
model was counting to twenty. The only clue is `finish_reason: null`, and only
for code that thinks to check it.

The tool-call row is the one that matters most. Given arguments cut off at
`{"to": "acct_42", "amo`:

- openai-python and openai-node return the fragment as the call's arguments,
  with no error.
- **LangChain repairs it.** Its partial-JSON parser closes the object and
  returns a valid, ready-to-run call, `transfer_funds(to="acct_42")`, with
  `amount` silently gone. An agent loop would execute it.
- The Vercel AI SDK refuses: `Response stream ended without a finish reason.`

LiteLLM is in the suite but not in this table: it could not load on the
Windows machine used for validation (an OS policy blocked a native
dependency). CI runs it on Linux.

## The matrix

All ten faults × six clients, regenerated from test output on every CI run
and committed by CI, never edited by hand: **[MATRIX.md](MATRIX.md)**, with
the raw per-client reports in [`results/`](results/).

```sh
streamfault test --client openai-python      # writes results/openai-python.json
streamfault matrix 'results/*.json' --notes > MATRIX.md
```

## Faults

IDs are stable, so results stay comparable across clients and over time.

| ID | Fault | What the proxy does | Correct client behaviour |
|---|---|---|---|
| F01 | disconnect | TCP FIN after N content chunks, body unterminated | raise a connection error |
| F02 | truncation | stop at a chunk boundary, end the body politely | detect the missing terminator and raise |
| F03 | codepoint | split a multi-byte UTF-8 sequence across two writes | buffer (or raise); never emit U+FFFD |
| F04 | no sentinel | deliver every chunk, withhold `[DONE]` | treat an unterminated stream as failure |
| F05 | bad frame | break the `data:` prefix of one frame | raise a parse error naming the frame |
| F06 | bad JSON | truncate the JSON inside one frame | raise; do not silently skip the frame |
| F07 | tool call | cut function-call arguments mid-JSON | raise before any attempt to execute |
| F08 | stall | hold the socket open, send nothing (60 s) | time out with a distinguishable error |
| F09 | slow drip | one byte per second, below idle timeouts | enforce a total-duration budget |
| F10 | reorder | swap two frames | detect disorder, or document the assumption |

Two of these are deliberately arguable, and the matrix says so rather than
hiding it. F04 delivers the full answer including `finish_reason: "stop"`, so
accepting it is harmless in practice. F05 exploits a rule of the SSE spec
itself: a line with an unknown field name is ignored, so a spec-compliant
parser drops the frame without complaint.

## Use the proxy directly

```sh
docker compose up        # llama-server (Qwen2.5 0.5B, CPU) + streamfault on :9099

curl -N localhost:9099/v1/chat/completions \
  -H 'X-Fault: F07' -H 'Content-Type: application/json' \
  -d '{"model":"local","stream":true,"messages":[{"role":"user","content":"Count to twenty."}]}'
```

Or without Docker: `go install github.com/wsoham22/silent-truncation/cmd/streamfault@latest`,
then `streamfault proxy --upstream http://localhost:8080` (or `--upstream synthetic`
for a built-in, fully reproducible stream that needs no model).

Per-request headers:

| Header | Default | Meaning |
|---|---|---|
| `X-Fault` | `none` | F01–F10 |
| `X-Fault-After` | `10` | content chunks delivered before the fault |
| `X-Fault-Duration` | `60s` | F08 stall length |
| `X-Fault-Rate` | `1` | F09 bytes per second |
| `X-Fault-Framing` | `chunked` | `close` for a close-delimited body (no `Transfer-Encoding`) |

## How it works

A reverse proxy forwards each request untouched to the upstream, splits the
response into SSE frames, and hands them to the selected fault. The fault
writes to a hijacked connection through a small wire writer that controls each
HTTP chunk, the chunked terminator, and whether the connection ends with a
polite close or a FIN mid-body. Go is used for exactly that control, one
goroutine per stream, and a single static binary.

`streamfault test` starts the proxy in-process and runs the client's driver
(`clients/<name>/`) once per fault, each in its own process with a wall-clock
limit, so a hang costs one cell. Drivers only report what the application
received; one function in `internal/runner` decides every verdict.

## Prior art

[Toxiproxy](https://github.com/Shopify/toxiproxy) (Shopify, Go) injects
generic TCP faults: latency, bandwidth limits, connection cuts. It is the
closest tool, and you should use it for those. It knows nothing about
server-sent events, chunk framing, token boundaries or tool-call payloads,
which is the gap this fills. Chaos Mesh and Gremlin work at the cluster and
host level, below the protocol semantics that matter here.

Nothing here claims novelty for chaos engineering. It applies a known
technique to a layer nobody had measured, and publishes what it found.

## Open questions

- Which real infrastructure produces each failure? A chunked disconnect is
  caught everywhere; the silent cases need a clean end or a close-delimited
  body. Next experiment: kill llama-server mid-generation behind common
  proxies (nginx, Envoy, a cloud load balancer) and record which shape
  reaches the client.
- Streaming through the OpenAI Responses API and Anthropic's SSE format.

## Development

```sh
go test ./...                                   # wire-level fault tests
python3 -m venv .venv && .venv/bin/pip install -r clients/requirements.txt
(cd clients && npm ci)
go run ./cmd/streamfault test --client openai-node
```
