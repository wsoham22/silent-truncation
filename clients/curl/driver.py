"""streamfault driver: raw curl. The baseline: what the transport alone reports.

curl knows HTTP, not SSE: a non-zero exit is its only way to raise. The text
is reassembled from the SSE it printed, as a shell pipeline would.
"""

import json
import os
import shutil
import subprocess
import sys

sys.stdout.reconfigure(encoding="utf-8")

curl = shutil.which("curl") or "curl"
ver = subprocess.run([curl, "--version"], capture_output=True, text=True).stdout.split()[1]
out = {"library": "curl", "version": ver, "raised": False, "text": "", "finish_reason": "", "tool_args": ""}

cmd = [curl, "-sS", "-N", "--max-time", os.environ.get("STREAMFAULT_TIMEOUT", "15"),
       "-H", "Content-Type: application/json"]
for k, v in json.loads(os.environ.get("STREAMFAULT_HEADERS", "{}")).items():
    cmd += ["-H", f"{k}: {v}"]
cmd += ["-d", json.dumps({"model": "local", "stream": True,
                          "messages": [{"role": "user", "content": "Count slowly to twenty."}]}),
        os.environ["STREAMFAULT_BASE_URL"] + "/chat/completions"]

p = subprocess.run(cmd, capture_output=True)
if p.returncode != 0:
    out["raised"], out["error"] = True, f"exit {p.returncode}: {p.stderr.decode(errors='replace').strip()[:200]}"
for line in p.stdout.decode("utf-8", errors="replace").splitlines():
    if not line.startswith("data:"):
        continue
    data = line[5:].strip()
    if data == "[DONE]":
        continue
    try:
        c = json.loads(data)["choices"][0]
    except (ValueError, KeyError, IndexError):
        continue  # a shell pipeline would skip it too
    d = c.get("delta") or {}
    out["text"] += d.get("content") or ""
    for tc in d.get("tool_calls") or []:
        out["tool_args"] += (tc.get("function") or {}).get("arguments") or ""
    out["finish_reason"] = c.get("finish_reason") or out["finish_reason"]
out["text"] = out["text"].strip()
print(json.dumps(out, ensure_ascii=False))
