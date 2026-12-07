"""streamfault driver: openai-python. Prints one JSON line; see clients/README.md."""

import json
import os
import sys

sys.stdout.reconfigure(encoding="utf-8")

import openai  # noqa: E402
from openai import OpenAI  # noqa: E402

TOOLS = [{"type": "function", "function": {
    "name": "transfer_funds", "description": "Move money between accounts",
    "parameters": {"type": "object", "properties": {
        "to": {"type": "string"}, "amount": {"type": "number"}, "currency": {"type": "string"}}}}}]

out = {"library": "openai-python", "version": openai.__version__, "raised": False,
       "text": "", "finish_reason": "", "tool_args": ""}
try:
    client = OpenAI(base_url=os.environ["STREAMFAULT_BASE_URL"], api_key="streamfault",
                    max_retries=0, timeout=float(os.environ.get("STREAMFAULT_TIMEOUT", "15")),
                    default_headers=json.loads(os.environ.get("STREAMFAULT_HEADERS", "{}")))
    stream = client.chat.completions.create(
        model="local", stream=True, tools=TOOLS,
        messages=[{"role": "user", "content": "Count slowly to twenty."}])
    for ev in stream:
        if not ev.choices:
            continue
        c = ev.choices[0]
        out["text"] += c.delta.content or ""
        for tc in c.delta.tool_calls or []:
            out["tool_args"] += (tc.function and tc.function.arguments) or ""
        out["finish_reason"] = c.finish_reason or out["finish_reason"]
except Exception as e:  # noqa: BLE001 - recording what is raised is the point
    out["raised"], out["error"] = True, f"{type(e).__name__}: {str(e)[:200]}"
out["text"] = out["text"].strip()
print(json.dumps(out, ensure_ascii=False))
