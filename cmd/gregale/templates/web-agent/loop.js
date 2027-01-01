// The agent loop: call the model, run the tools it asks for, call it again.
// Text is streamed as it is written. When the model asks for a tool that runs
// in the visitor's page, or one the visitor has to approve first, the loop
// stops and returns what it needs to go on.
import { limits } from "./limits.js";

export class TurnError extends Error {
  constructor(code, message) {
    super(message);
    this.code = code;
  }
}

// Handover is what the tool returns when the team takes the chat over: text
// for the model, and where the team is.
export class Handover {
  constructor(text, team) {
    Object.assign(this, { text, team });
  }
}

// runTurn works on one visitor message. turn holds its progress:
//   messages  everything sent to the model so far
//   reply     the text written so far
//   calls     how many model calls it took
// It returns { reply }, or { paused } with the calls that wait for the visitor
// and the results of the tools that ran here.
export async function runTurn({ client, model, system, tools, pageTools = [], turn, headers, signal, user, conversation, onText, onTool, log = console }) {
  const { messages } = turn;
  let { reply, calls } = turn;
  while (calls < limits.modelCallsPerMessage) {
    calls++;
    const stream = client.beta.messages.stream({
      model,
      max_tokens: limits.outputTokensPerCall,
      output_config: { effort: "low" },
      cache_control: { type: "ephemeral" },
      // A request the model declines is answered by Anthropic's fallback model.
      betas: ["server-side-fallback-2026-07-01"],
      fallbacks: "default",
      system,
      tools: [...tools, ...pageTools].map(({ name, description, input_schema }) => ({ name, description, input_schema })),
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
      // Nobody would be left to say what these did, so they do not run.
      if (calls >= limits.modelCallsPerMessage) break;
      // Sent back unchanged: thinking blocks are tied to this conversation.
      messages.push({ role: "assistant", content: result.content });
      const uses = result.content.filter((block) => block.type === "tool_use");
      const asks = (use) => tools.find((tool) => tool.name === use.name && tool.approve);
      const waits = (use) => asks(use) || pageTools.some((tool) => tool.name === use.name);
      const here = uses.filter((use) => !waits(use));
      here.forEach((use) => onTool(use.name));
      const results = await Promise.all(here.map((use) => runTool(tools, use, { signal, user, conversation }, log)));
      const waiting = uses.filter(waits).map((use) => ({ id: use.id, name: use.name, input: use.input, ...(asks(use) && { approve: true, title: asks(use).title ?? use.name }) }));
      if (waiting.length) return { paused: { messages, reply, calls, results, waiting } };
      messages.push({ role: "user", content: results });
      continue;
    }
    if (result.stop_reason === "refusal") throw new TurnError("refused", "I can't help with that.");
    if (!reply) throw new TurnError("empty", "I couldn't answer that. Please try asking in another way.");
    return { reply };
  }
  throw new TurnError("too_many_steps", "That took too many steps. Please try a simpler question.");
}

export async function runTool(tools, use, context, log) {
  const result = { type: "tool_result", tool_use_id: use.id };
  try {
    const tool = tools.find((t) => t.name === use.name);
    if (!tool) throw new Error(`unknown tool ${use.name}`);
    const out = await tool.run(use.input, context);
    if (out instanceof Handover) return { ...result, content: out.text, team: out.team };
    return { ...result, content: typeof out === "string" ? out : JSON.stringify(out ?? null) };
  } catch (err) {
    log.error("tool failed:", use.name, err?.message ?? err);
    return { ...result, is_error: true, content: String(err?.message ?? err).slice(0, 500) };
  }
}
