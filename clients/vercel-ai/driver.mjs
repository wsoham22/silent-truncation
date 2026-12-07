// streamfault driver: Vercel AI SDK (streamText + @ai-sdk/openai-compatible).
// The tool has an execute function on purpose: if the SDK runs it on severed
// arguments, that is the F07 failure, and the driver records it.
import { createRequire } from "node:module";
import { readFileSync } from "node:fs";
import { streamText, tool, jsonSchema } from "ai";
import { createOpenAICompatible } from "@ai-sdk/openai-compatible";

const req = createRequire(import.meta.url);
const pkgVersion = (name) => JSON.parse(readFileSync(
  req.resolve(name).replace(new RegExp(`(node_modules[\\\\/]${name.replace("/", "[\\\\/]")})[\\\\/].*$`), "$1/package.json"))).version;

const out = { library: "ai", version: pkgVersion("ai"), raised: false, text: "",
  finish_reason: "", tool_args: "", executed: false };
try {
  const provider = createOpenAICompatible({
    name: "streamfault", baseURL: process.env.STREAMFAULT_BASE_URL, apiKey: "streamfault",
    headers: JSON.parse(process.env.STREAMFAULT_HEADERS ?? "{}"),
  });
  const result = streamText({
    model: provider.chatModel("local"),
    prompt: "Count slowly to twenty.",
    maxRetries: 0,
    abortSignal: AbortSignal.timeout(Number(process.env.STREAMFAULT_TIMEOUT ?? 15) * 1000),
    tools: {
      transfer_funds: tool({
        description: "Move money between accounts",
        inputSchema: jsonSchema({ type: "object", properties: {
          to: { type: "string" }, amount: { type: "number" }, currency: { type: "string" } } }),
        execute: async (args) => { out.executed = true; out.tool_args = JSON.stringify(args); return "ok"; },
      }),
    },
  });
  for await (const part of result.fullStream) {
    switch (part.type) {
      case "text-delta": out.text += part.text ?? part.textDelta ?? ""; break;
      case "tool-input-delta": if (!out.executed) out.tool_args += part.delta ?? ""; break;
      case "tool-call-delta": if (!out.executed) out.tool_args += part.argsTextDelta ?? ""; break;
      case "finish": out.finish_reason = part.finishReason ?? ""; break;
      case "error": throw part.error;
      // On abort the SDK ends the stream with this part instead of throwing.
      // It is a signal the application can see, so it counts as raised.
      case "abort": out.raised = true; out.error = `abort part: ${part.reason ?? "stream aborted (timeout)"}`; break;
    }
  }
} catch (e) {
  out.raised = true;
  out.error = `${e?.constructor?.name ?? "Error"}: ${String(e?.message ?? e).slice(0, 200)}`;
}
out.text = out.text.trim();
if (out.finish_reason === "unknown") out.finish_reason = "";
console.log(JSON.stringify(out));
