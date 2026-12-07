"""Print validation/results.jsonl as a readable table."""

import json
import sys

sys.stdout.reconfigure(encoding="utf-8")
path = sys.argv[1] if len(sys.argv) > 1 else "validation/results.jsonl"
for line in open(path, encoding="utf-8"):
    r = json.loads(line)
    x = r["result"]
    verdict = "RAISED" if x["raised"] else ("REPAIRED" if x.get("parsed_tool_calls") else "no error")
    detail = x.get("error") or x.get("tool_args") or x["text"]
    print(f"{r['probe_fault']:8} {r['client']:14} {verdict:9} "
          f"finish={x.get('finish_reason') or 'null':5} {detail[:72]}")
