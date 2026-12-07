"""streamfault driver: LangChain (langchain-openai ChatOpenAI). Prints one JSON line."""

import json
import os
import sys
from importlib.metadata import version

sys.stdout.reconfigure(encoding="utf-8")

from langchain_openai import ChatOpenAI  # noqa: E402

TOOL = {"type": "function", "function": {
    "name": "transfer_funds", "description": "Move money between accounts",
    "parameters": {"type": "object", "properties": {
        "to": {"type": "string"}, "amount": {"type": "number"}, "currency": {"type": "string"}}}}}

out = {"library": "langchain-openai", "version": version("langchain-openai"), "raised": False,
       "text": "", "finish_reason": "", "tool_args": ""}
try:
    llm = ChatOpenAI(model="local", base_url=os.environ["STREAMFAULT_BASE_URL"], api_key="streamfault",
                     max_retries=0, timeout=float(os.environ.get("STREAMFAULT_TIMEOUT", "15")),
                     default_headers=json.loads(os.environ.get("STREAMFAULT_HEADERS", "{}")))
    final = None
    for chunk in llm.bind_tools([TOOL]).stream("Count slowly to twenty."):
        final = chunk if final is None else final + chunk
    if final is not None:
        out["text"] = final.content if isinstance(final.content, str) else str(final.content)
        out["finish_reason"] = (final.response_metadata or {}).get("finish_reason") or ""
        out["tool_args"] = "".join(tc.get("args") or "" for tc in final.tool_call_chunks)
        # What an agent loop would act on: parsed calls, and those LangChain set aside.
        if final.tool_calls:
            out["parsed_tool_calls"] = final.tool_calls
        if final.invalid_tool_calls:
            out["invalid_tool_calls"] = len(final.invalid_tool_calls)
except Exception as e:  # noqa: BLE001
    out["raised"], out["error"] = True, f"{type(e).__name__}: {str(e)[:200]}"
out["text"] = out["text"].strip()
print(json.dumps(out, ensure_ascii=False, default=str))
