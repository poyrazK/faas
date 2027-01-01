// One whole answer to a message from somewhere else than the website's chat.
import { randomBytes } from "node:crypto";
import { gatewayHeaders, visitorError } from "./http.js";
import { limits } from "./limits.js";
import { runTurn, TurnError } from "./loop.js";

// createAnswer returns a function that answers one message as text people may
// read, whatever happens. history holds what was said before, oldest first.
// With strict, a failure of the model is thrown instead.
export function createAnswer({ client, config, system, tools, gateway, limiter, log = console }) {
  // Whoever writes from there is not known to your site, and has no button to
  // approve a tool with.
  const offered = tools.filter((tool) => !tool.signedIn && !tool.approve);
  return async ({ message, history = [], who, surface, note, signal, strict = false }) => {
    if (message.length > limits.messageChars) return `Please keep messages under ${limits.messageChars} characters.`;
    const leave = limiter.enter(who);
    if (!leave) return "You're sending messages too quickly. Please wait a minute.";
    try {
      const { reply } = await runTurn({
        client, model: config.model, tools: offered, log, signal,
        system: [{ type: "text", text: system }, { type: "text", text: note }],
        turn: { messages: [...recent(history, message.length), { role: "user", content: message }], reply: "", calls: 0 },
        headers: gateway ? gatewayHeaders(config, who, `${surface}.${randomBytes(12).toString("hex")}`, surface) : {},
        user: null, onText() {}, onTool() {},
      });
      return reply;
    } catch (err) {
      if (strict && !(err instanceof TurnError)) throw err;
      return visitorError(err, log).message;
    } finally {
      leave();
    }
  };
}

// recent keeps the newest messages that fit. A model wants the first one to be
// a person's.
export function recent(history, used = 0) {
  const kept = [];
  for (const message of history.slice(-limits.turns).reverse()) {
    used += message.content.length;
    if (used > limits.historyChars) break;
    kept.unshift(message);
  }
  while (kept[0]?.role === "assistant") kept.shift();
  return kept;
}

// split cuts a long answer into messages of at most size characters, at the
// end of a line or a word where it can.
export function split(text, size) {
  const parts = [];
  let rest = text.trim();
  while (rest.length > size) {
    let at = rest.lastIndexOf("\n", size);
    if (at < size / 2) at = rest.lastIndexOf(" ", size);
    if (at < size / 2) at = /[\uD800-\uDBFF]/.test(rest[size - 1]) ? size - 1 : size;
    parts.push(rest.slice(0, at).trimEnd());
    rest = rest.slice(at).trimStart();
  }
  return rest || !parts.length ? [...parts, rest] : parts;
}
