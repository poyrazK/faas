// Tools that run in the visitor's page (or in your own client) instead of
// here. The client describes them with each message; this file checks what it
// sent. A visitor can describe any tool, which only affects their own chat.
import { limits } from "./limits.js";

export class PageToolError extends Error {}

export function readPageTools(value, serverTools) {
  if (value == null) return [];
  if (!Array.isArray(value) || value.length > limits.pageTools) throw new PageToolError(`Send at most ${limits.pageTools} tools.`);
  const names = new Set(serverTools.map((tool) => tool.name));
  const tools = value.map((tool) => {
    const { name, description, input_schema: schema } = tool ?? {};
    if (typeof name !== "string" || !/^[a-zA-Z0-9_-]{1,64}$/.test(name)) throw new PageToolError("A tool's name may have up to 64 letters, digits, _ and -.");
    if (names.has(name)) throw new PageToolError(`Two tools are named ${name}.`);
    names.add(name);
    if (typeof description !== "string" || !description.trim()) throw new PageToolError(`Tool ${name} needs a description.`);
    if (schema?.type !== "object") throw new PageToolError(`Tool ${name} needs an input schema of type object.`);
    return { name, description, input_schema: schema };
  });
  if (JSON.stringify(tools).length > limits.pageToolChars) throw new PageToolError("The tools' descriptions are too long.");
  return tools.sort((a, b) => (a.name < b.name ? -1 : 1)); // a stable order keeps the prompt cache
}

// pageResults pairs what the client sent with the calls it was asked to run.
// A call without a result counts as failed, so the answer can always go on.
export function pageResults(calls, value) {
  const sent = Array.isArray(value) ? value : [];
  return calls.map(({ id }) => {
    const result = sent.find((r) => r?.id === id);
    const text = typeof result?.content === "string" ? result.content : "The page did not answer.";
    const content = text.length > limits.pageResultChars ? `${text.slice(0, limits.pageResultChars)}\n[cut]` : text;
    return { type: "tool_result", tool_use_id: id, content, ...(result && !result.is_error ? {} : { is_error: true }) };
  });
}
