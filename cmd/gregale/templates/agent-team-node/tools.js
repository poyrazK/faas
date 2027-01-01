// Gregale's agent tools. A call is acknowledged at once; its result arrives
// as the thread's next inbox message. The app's workload token authorizes
// it, so the app holds no API key.
export class GregaleTools {
  constructor({ platform }) { this.platform = platform; }

  async dispatch(threadID, call) {
    if (!call.tool.startsWith("gregale_")) throw new Error(`unknown tool ${call.tool}`);
    await this.platform.call("/v1/agent-tools/invoke", {
      operation: call.tool, group_id: threadID, id: call.id, call_id: call.id,
      arguments: call.input, callback_url: call.callback_url,
    });
  }
}

// calls lists the thread's tool calls so far, oldest first.
export function calls(history) {
  return history.filter((m) => m.role === "assistant" && m.content.tool_call).map((m) => m.content.tool_call);
}

// callID is the call a message answers: a result names it in id, an event in
// tool_call_id.
export function callID(message) {
  return message.content?.type === "subscription_event" ? message.content.tool_call_id : message.content?.id;
}

// answered matches a tool's answer or event to the call that asked for it.
// data is the tool's JSON; a refusal is plain text and has none.
export function answered(history, message) {
  const id = callID(message);
  const call = id && calls(history).find((c) => c.id === id);
  if (!call) return null;
  const text = String(message.content.text ?? "");
  let data = null;
  try {
    const value = JSON.parse(text);
    if (value && typeof value === "object") data = value;
  } catch { /* a refusal */ }
  return { tool: call.tool, input: call.input, event: message.content.type === "subscription_event", text, data };
}

// clip cuts text to at most max UTF-8 bytes. Tool arguments and results
// have small limits; pass larger content as files (gregale_save_artifact).
export function clip(text, max) {
  let out = String(text);
  while (Buffer.byteLength(out) > max) out = Array.from(out).slice(0, -1).join("");
  return out;
}
