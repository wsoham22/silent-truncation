"""streamfault driver: LiteLLM SDK (litellm.completion). Prints one JSON line."""

import json
import os
import sys
from importlib.metadata import version

sys.stdout.reconfigure(encoding="utf-8")
os.environ.setdefault("LITELLM_LOCAL_MODEL_COST_MAP", "True")  # no network fetch at import

import litellm  # noqa: E402

TOOLS = [{"type": "function", "function": {
    "name": "transfer_funds", "description": "Move money between accounts",
    "parameters": {"type": "object", "properties": {
        "to": {"type": "string"}, "amount": {"type": "number"}, "currency": {"type": "string"}}}}}]

out = {"library": "litellm", "version": version("litellm"), "raised": False,
       "text": "", "finish_reason": "", "tool_args": ""}
try:
    stream = litellm.completion(
        model="openai/local", api_base=os.environ["STREAMFAULT_BASE_URL"], api_key="streamfault",
        stream=True, tools=TOOLS, num_retries=0, max_retries=0,
        timeout=float(os.environ.get("STREAMFAULT_TIMEOUT", "15")),
        extra_headers=json.loads(os.environ.get("STREAMFAULT_HEADERS", "{}")),
        messages=[{"role": "user", "content": "Count slowly to twenty."}])
    for ev in stream:
        if not ev.choices:
            continue
        c = ev.choices[0]
        out["text"] += c.delta.content or ""
        for tc in c.delta.tool_calls or []:
            out["tool_args"] += (tc.function and tc.function.arguments) or ""
        out["finish_reason"] = c.finish_reason or out["finish_reason"]
except Exception as e:  # noqa: BLE001
    out["raised"], out["error"] = True, f"{type(e).__name__}: {str(e)[:200]}"
out["text"] = out["text"].strip()
print(json.dumps(out, ensure_ascii=False))
