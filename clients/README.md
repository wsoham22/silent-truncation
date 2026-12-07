# Client drivers

One driver per client library. `streamfault test --client NAME` starts a
proxy, then runs the driver once per fault, in a fresh process each time, so
a client that hangs costs one cell rather than the whole row.

## Contract

The driver reads three environment variables:

| Variable | Meaning |
|---|---|
| `STREAMFAULT_BASE_URL` | OpenAI-compatible base URL, ending in `/v1` |
| `STREAMFAULT_HEADERS` | JSON object of headers to send (`X-Fault`, `X-Fault-After`, …) |
| `STREAMFAULT_TIMEOUT` | Seconds; pass to the library as its own timeout |

It sends one streaming chat request (`"Count slowly to twenty."`, with a
`transfer_funds` tool declared), consumes the stream the way an application
would, and prints **one JSON line** describing what the application received:

```json
{"library": "openai-python", "version": "3.65.0", "raised": false,
 "error": "", "text": "one, two, three,", "finish_reason": "",
 "tool_args": "", "executed": false, "parsed_tool_calls": null}
```

- `raised`: the library surfaced an error the application could catch,
  including an error event on a stream it reads.
- `executed`: the driver's tool function actually ran (only libraries that run
  tools themselves).
- `parsed_tool_calls`: calls the library parsed into runnable form.

The driver never decides the verdict. Classification lives in one place,
`internal/runner`, so every client is judged by the same rules.

Retries are turned off in every driver (`max_retries=0` or equivalent): the
question is what one broken stream does, not whether a retry hides it.

## Adding a client

1. Add `clients/<name>/driver.py` or `driver.mjs` following the contract.
2. Add the dependency to `requirements.txt` or `package.json`.
3. Register the name in `runner.Clients` and `driverFor`.
4. Add it to the CI matrix in `.github/workflows/ci.yml`.

## Setup

```sh
python3 -m venv .venv && .venv/bin/pip install -r clients/requirements.txt
cd clients && npm ci
```
