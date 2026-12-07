"""Drive openai-python through each fault and report what the app receives."""

import json
import sys

import openai
from openai import OpenAI

FAULTS = ["none", "fin", "eof", "clean", "nodone", "badjson", "tool"]
base = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:8090/v1"

for fault in FAULTS:
    client = OpenAI(base_url=base, api_key="x", max_retries=0, timeout=10,
                    default_headers={"X-Fault": fault, "X-Fault-After": "5"})
    text, finish, args, err = "", None, "", None
    try:
        stream = client.chat.completions.create(
            model="local", stream=True,
            messages=[{"role": "user", "content": "Count slowly to twenty."}])
        for ev in stream:
            if not ev.choices:
                continue
            c = ev.choices[0]
            text += c.delta.content or ""
            for tc in c.delta.tool_calls or []:
                args += (tc.function and tc.function.arguments) or ""
            finish = c.finish_reason or finish
    except Exception as e:  # noqa: BLE001 - the point is to see what is raised
        err = f"{type(e).__name__}: {str(e)[:160]}"
    print(json.dumps({"client": f"openai-python {openai.__version__}", "fault": fault,
                      "raised": err, "finish_reason": finish,
                      "text": text.strip(), "tool_args": args}))
