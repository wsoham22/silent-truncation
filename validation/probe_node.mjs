// Drive openai-node through each fault and report what the app receives.
import { readFileSync } from "node:fs";
import OpenAI from "openai";

const version = JSON.parse(readFileSync(new URL("./node_modules/openai/package.json", import.meta.url))).version;
const FAULTS = ["none", "fin", "eof", "clean", "nodone", "badjson", "tool"];
const base = process.argv[2] ?? "http://127.0.0.1:8090/v1";

for (const fault of FAULTS) {
  const client = new OpenAI({
    baseURL: base, apiKey: "x", maxRetries: 0, timeout: 10_000,
    defaultHeaders: { "X-Fault": fault, "X-Fault-After": "5" },
  });
  let text = "", finish = null, args = "", err = null;
  try {
    const stream = await client.chat.completions.create({
      model: "local", stream: true,
      messages: [{ role: "user", content: "Count slowly to twenty." }],
    });
    for await (const ev of stream) {
      const c = ev.choices?.[0];
      if (!c) continue;
      text += c.delta?.content ?? "";
      for (const tc of c.delta?.tool_calls ?? []) args += tc.function?.arguments ?? "";
      finish = c.finish_reason ?? finish;
    }
  } catch (e) {
    err = `${e.constructor.name}: ${String(e.message).slice(0, 160)}`;
  }
  console.log(JSON.stringify({ client: `openai-node ${version}`, fault, raised: err,
    finish_reason: finish, text: text.trim(), tool_args: args }));
}
