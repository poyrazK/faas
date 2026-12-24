// The agent loop: call the model, run the tools it asks for, call it again.
// Text is streamed as it is written.
import { limits } from "./limits.js";

export class TurnError extends Error {
  constructor(code, message) {
    super(message);
    this.code = code;
  }
}

// runTurn answers one visitor message and returns the reply's text.
export async function runTurn({ client, model, system, tools, history, message, headers, signal, onText, onTool, log = console }) {
  const messages = [...history, { role: "user", content: message }];
  let reply = "";
  for (let call = 0; call < limits.modelCallsPerMessage; call++) {
    const stream = client.beta.messages.stream({
      model,
      max_tokens: limits.outputTokensPerCall,
      output_config: { effort: "low" },
      cache_control: { type: "ephemeral" },
      // A request the model declines is answered by Anthropic's fallback model.
      betas: ["server-side-fallback-2026-07-01"],
      fallbacks: "default",
      system,
      tools: tools.map(({ name, description, input_schema }) => ({ name, description, input_schema })),
      messages,
    }, { headers, signal });
    let wrote = false;
    stream.on("text", (delta) => {
      // Separate text written before a tool call from text after it.
      const text = !wrote && reply ? `\n\n${delta}` : delta;
      wrote = true;
      reply += text;
      onText(text);
    });
    const result = await stream.finalMessage();
    if (result.stop_reason === "tool_use") {
      // Sent back unchanged: thinking blocks are tied to this conversation.
      messages.push({ role: "assistant", content: result.content });
      const uses = result.content.filter((block) => block.type === "tool_use");
      uses.forEach((use) => onTool(use.name));
      messages.push({ role: "user", content: await Promise.all(uses.map((use) => runTool(tools, use, signal, log))) });
      continue;
    }
    if (result.stop_reason === "refusal") throw new TurnError("refused", "I can't help with that.");
    if (!reply) throw new TurnError("empty", "I couldn't answer that. Please try asking in another way.");
    return reply;
  }
  throw new TurnError("too_many_steps", "That took too many steps. Please try a simpler question.");
}

async function runTool(tools, use, signal, log) {
  const result = { type: "tool_result", tool_use_id: use.id };
  try {
    const tool = tools.find((t) => t.name === use.name);
    if (!tool) throw new Error(`unknown tool ${use.name}`);
    const out = await tool.run(use.input, { signal });
    return { ...result, content: typeof out === "string" ? out : JSON.stringify(out ?? null) };
  } catch (err) {
    log.error("tool failed:", use.name, err?.message ?? err);
    return { ...result, is_error: true, content: String(err?.message ?? err).slice(0, 500) };
  }
}
