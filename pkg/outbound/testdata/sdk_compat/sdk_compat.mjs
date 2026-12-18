// Drives the official provider SDKs through the AI gateway for
// TestOfficialSDKsThroughTheGateway (pkg/outbound/ai_sdk_compat_test.go).
// Each scenario prints one JSON line: {"name", "ok", "error", ...facts}.
// The Go test starts the gateway, points these base URLs at it and checks
// both what the SDK saw and what the provider stand-in received.
import Anthropic from "@anthropic-ai/sdk";
import { GoogleGenAI } from "@google/genai";
import OpenAI from "openai";

const env = (name) => {
  const value = process.env[name];
  if (!value) throw new Error(`${name} is not set`);
  return value;
};

// The app's own key: what an SDK in a deployed app would send. The gateway
// must replace it with the stored provider key.
const appKey = "sk-app-placeholder";
// A Gregale header an app may set; the provider must never see it.
const gregaleHeaders = { "X-Gregale-AI-User": "user-42" };

const openai = new OpenAI({ apiKey: appKey, baseURL: env("SDK_COMPAT_OPENAI_BASE"), defaultHeaders: gregaleHeaders });
const capped = new OpenAI({ apiKey: appKey, baseURL: env("SDK_COMPAT_OPENAI_CAPPED_BASE"), defaultHeaders: gregaleHeaders });
const anthropic = new Anthropic({ apiKey: appKey, baseURL: env("SDK_COMPAT_ANTHROPIC_BASE"), defaultHeaders: gregaleHeaders });
const gemini = new GoogleGenAI({
  apiKey: appKey,
  httpOptions: { baseUrl: env("SDK_COMPAT_GEMINI_BASE"), headers: gregaleHeaders },
});

const scenarios = {
  async openai_chat() {
    const r = await openai.chat.completions.create({
      model: "gpt-settle-2026-01-01",
      max_tokens: 1000,
      messages: [{ role: "user", content: "Capital of France?" }],
    });
    return { text: r.choices[0]?.message?.content ?? "", input: r.usage?.prompt_tokens, output: r.usage?.completion_tokens };
  },
  async openai_chat_stream() {
    const stream = await openai.chat.completions.create({
      model: "gpt-settle-2026-01-01",
      max_tokens: 1000,
      stream: true,
      // Streamed usage is opt-in: the gateway asks the provider for it
      // either way, but returns it only to a caller that asked.
      stream_options: { include_usage: true },
      messages: [{ role: "user", content: "Capital?" }],
    });
    let text = "";
    let usage;
    for await (const chunk of stream) {
      text += chunk.choices[0]?.delta?.content ?? "";
      if (chunk.usage) usage = chunk.usage;
    }
    return { text, input: usage?.prompt_tokens, output: usage?.completion_tokens };
  },
  async openai_responses() {
    const r = await openai.responses.create({ model: "gpt-settle-2026-01-01", max_output_tokens: 1000, input: "Capital of France?" });
    return { text: r.output_text ?? "", input: r.usage?.input_tokens, output: r.usage?.output_tokens };
  },
  async anthropic_message() {
    const r = await anthropic.messages.create({
      model: "claude-settle-5",
      max_tokens: 1000,
      messages: [{ role: "user", content: "Capital of France?" }],
    });
    const text = r.content.filter((b) => b.type === "text").map((b) => b.text).join("");
    return { text, input: r.usage?.input_tokens, output: r.usage?.output_tokens };
  },
  async anthropic_stream() {
    const stream = anthropic.messages.stream({
      model: "claude-settle-5",
      max_tokens: 1000,
      messages: [{ role: "user", content: "Capital?" }],
    });
    const r = await stream.finalMessage();
    const text = r.content.filter((b) => b.type === "text").map((b) => b.text).join("");
    return { text, input: r.usage?.input_tokens, output: r.usage?.output_tokens };
  },
  async gemini_generate() {
    const r = await gemini.models.generateContent({
      model: "gemini-settle-2.5",
      contents: "Capital?",
      config: { maxOutputTokens: 1000 },
    });
    return { text: r.text ?? "", input: r.usageMetadata?.promptTokenCount, output: r.usageMetadata?.candidatesTokenCount };
  },
  async gemini_stream() {
    const stream = await gemini.models.generateContentStream({
      model: "gemini-settle-2.5",
      contents: "Capital?",
      config: { maxOutputTokens: 1000 },
    });
    let text = "";
    let usage;
    for await (const chunk of stream) {
      text += chunk.text ?? "";
      if (chunk.usageMetadata) usage = chunk.usageMetadata;
    }
    return { text, input: usage?.promptTokenCount, output: usage?.candidatesTokenCount };
  },
  // No max_tokens under a daily cost cap: answered with a ceiling that fits
  // (ADR-20261128190000), read the way an app reads a response header.
  async openai_output_capped() {
    const { data, response } = await capped.chat.completions
      .create({ model: "gpt-settle-2026-01-01", messages: [{ role: "user", content: "Capital?" }] })
      .withResponse();
    return { capped: response.headers.get("x-gregale-ai-output-capped"), output: data.usage?.completion_tokens };
  },
  // A ceiling the budget cannot fit: refused. Reports how the SDK surfaces
  // the refusal and how long it spent retrying with its default policy.
  async openai_over_budget() {
    const started = Date.now();
    try {
      await capped.chat.completions.create({
        model: "gpt-settle-2026-01-01",
        max_tokens: 30000,
        messages: [{ role: "user", content: "Capital?" }],
      });
      return { refused: false };
    } catch (err) {
      return {
        refused: true,
        status: err.status,
        code: err.error?.code ?? err.code,
        message: err.message,
        elapsed_ms: Date.now() - started,
      };
    }
  },
};

const only = process.argv.slice(2);
for (const [name, run] of Object.entries(scenarios)) {
  if (only.length && !only.includes(name)) continue;
  try {
    console.log(JSON.stringify({ name, ok: true, ...(await run()) }));
  } catch (err) {
    console.log(JSON.stringify({ name, ok: false, error: String(err?.stack ?? err) }));
  }
}
