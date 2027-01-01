// Calls models that speak the OpenAI chat format: the ones Gregale supplies,
// and OpenAI's own. The rest of the agent works with Claude's format, so this
// file has the same interface as the part of Anthropic's SDK that loop.js uses.
import { setTimeout as sleep } from "node:timers/promises";

const retries = 2;
const maxRetryWait = 5_000;

export class ModelError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

export function openAIFormatClient({ baseURL, apiKey, fetch = globalThis.fetch }) {
  const url = `${baseURL.replace(/\/+$/, "")}/chat/completions`;
  const stream = (params, options = {}) => {
    const listeners = [];
    return {
      on(event, listener) {
        if (event === "text") listeners.push(listener);
      },
      async finalMessage() {
        const res = await post(fetch, url, apiKey, toRequest(params), options);
        return readAnswer(res.body, (text) => listeners.forEach((listener) => listener(text)));
      },
    };
  };
  return { beta: { messages: { stream } } };
}

async function post(fetch, url, apiKey, body, { headers, signal }) {
  for (let attempt = 0; ; attempt++) {
    let res;
    try {
      res = await fetch(url, { method: "POST", signal, body: JSON.stringify(body),
        headers: { ...headers, "content-type": "application/json", authorization: `Bearer ${apiKey}` } });
    } catch (err) {
      if (signal?.aborted || attempt >= retries) throw err;
    }
    if (res?.ok) return res;
    const wait = Number(res?.headers.get("retry-after") ?? 0) * 1000 || 500 * 2 ** attempt;
    if (res) {
      const text = (await res.text()).slice(0, 500);
      // A limit for the day has a long wait, or none that this could keep.
      const again = res.status >= 500 || (res.status === 429 && res.headers.has("retry-after"));
      if (!again || attempt >= retries || !(wait <= maxRetryWait)) throw new ModelError(res.status, `the model answered ${res.status}: ${text}`);
    }
    await sleep(wait, null, { signal });
  }
}

// toRequest writes a request of Anthropic's Messages API in OpenAI's format.
export function toRequest({ model, max_tokens, system, tools, messages }) {
  return {
    model,
    max_completion_tokens: max_tokens,
    stream: true,
    messages: [{ role: "system", content: system }, ...messages.flatMap(toMessages)],
    ...(tools.length && { tools: tools.map(({ name, description, input_schema }) => ({ type: "function", function: { name, description, parameters: input_schema } })) }),
  };
}

function toMessages({ role, content }) {
  if (typeof content === "string") return [{ role, content }];
  if (role === "user") {
    return content.map((block) => block.type === "tool_result"
      ? { role: "tool", tool_call_id: block.tool_use_id, content: block.is_error ? `Error: ${block.content}` : block.content }
      : { role, content: block.text });
  }
  const text = content.filter((block) => block.type === "text").map((block) => block.text).join("");
  const calls = content.filter((block) => block.type === "tool_use")
    .map(({ id, name, input }) => ({ id, type: "function", function: { name, arguments: JSON.stringify(input) } }));
  return [{ role, content: text || null, ...(calls.length && { tool_calls: calls }) }];
}

const stopReasons = { stop: "end_turn", length: "max_tokens", tool_calls: "tool_use", content_filter: "refusal" };

// readAnswer reads the stream and returns the message as Anthropic's SDK does.
async function readAnswer(body, onText) {
  let text = "";
  let finish = null;
  let refused = false;
  const calls = [];
  for await (const data of events(body)) {
    if (data.error) throw new ModelError(data.error.status ?? 502, `the model stopped: ${String(data.error.message ?? "").slice(0, 500)}`);
    const choice = data.choices?.[0];
    if (!choice) continue;
    finish = choice.finish_reason ?? finish;
    const delta = choice.delta ?? {};
    if (delta.refusal) refused = true;
    if (delta.content) {
      text += delta.content;
      onText(delta.content);
    }
    for (const part of delta.tool_calls ?? []) {
      const call = (calls[part.index ?? 0] ??= { id: "", name: "", input: "" });
      call.id ||= part.id ?? "";
      call.name ||= part.function?.name ?? "";
      call.input += part.function?.arguments ?? "";
    }
  }
  if (!finish) throw new ModelError(502, "the model's answer was cut off");
  const uses = calls.filter(Boolean).map(({ id, name, input }) => ({ type: "tool_use", id, name, input: toInput(name, input) }));
  // Some hosts end an answer that calls tools with "stop".
  const reason = refused ? "refusal" : uses.length && finish === "stop" ? "tool_use" : (stopReasons[finish] ?? "end_turn");
  return { stop_reason: reason, content: [...(text ? [{ type: "text", text }] : []), ...(reason === "tool_use" ? uses : [])] };
}

function toInput(name, json) {
  try {
    const input = JSON.parse(json || "{}");
    if (input && typeof input === "object" && !Array.isArray(input)) return input;
  } catch {}
  throw new ModelError(502, `the model called ${name} with input that is not a JSON object`);
}

async function* events(body) {
  let buffer = "";
  for await (const chunk of body.pipeThrough(new TextDecoderStream())) {
    buffer += chunk;
    const lines = buffer.split("\n");
    buffer = lines.pop();
    for (const line of lines) {
      if (!line.startsWith("data:")) continue;
      const data = line.slice(5).trim();
      if (data === "[DONE]") return;
      if (data) yield JSON.parse(data);
    }
  }
}
