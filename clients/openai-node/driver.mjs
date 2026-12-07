// streamfault driver: openai-node. Prints one JSON line; see clients/README.md.
import { createRequire } from "node:module";
import { readFileSync } from "node:fs";
import OpenAI from "openai";

const pkg = createRequire(import.meta.url).resolve("openai").replace(/(node_modules[\\/]openai)[\\/].*$/, "$1/package.json");
const TOOLS = [{ type: "function", function: {
  name: "transfer_funds", description: "Move money between accounts",
  parameters: { type: "object", properties: { to: { type: "string" }, amount: { type: "number" }, currency: { type: "string" } } } } }];

const out = { library: "openai-node", version: JSON.parse(readFileSync(pkg)).version,
  raised: false, text: "", finish_reason: "", tool_args: "" };
try {
  const client = new OpenAI({
    baseURL: process.env.STREAMFAULT_BASE_URL, apiKey: "streamfault", maxRetries: 0,
    timeout: Number(process.env.STREAMFAULT_TIMEOUT ?? 15) * 1000,
    defaultHeaders: JSON.parse(process.env.STREAMFAULT_HEADERS ?? "{}"),
  });
  const stream = await client.chat.completions.create({
    model: "local", stream: true, tools: TOOLS,
    messages: [{ role: "user", content: "Count slowly to twenty." }],
  });
  for await (const ev of stream) {
    const c = ev.choices?.[0];
    if (!c) continue;
    out.text += c.delta?.content ?? "";
    for (const tc of c.delta?.tool_calls ?? []) out.tool_args += tc.function?.arguments ?? "";
    out.finish_reason = c.finish_reason ?? out.finish_reason;
  }
} catch (e) {
  out.raised = true;
  out.error = `${e?.constructor?.name ?? "Error"}: ${String(e?.message ?? e).slice(0, 200)}`;
}
out.text = out.text.trim();
console.log(JSON.stringify(out));
