// Goes on with an answer that waited for the visitor: puts what their page
// returned, and what the tools they approved did, next to the results of the
// tools that ran before.
import { createHmac } from "node:crypto";
import { runTool } from "./loop.js";
import { pageResults } from "./page-tools.js";

// What approved calls returned. A browser may send an approval twice.
const acted = new Map();

export async function carryOn({ results, waiting, messages, ...turn }, sent, { secret, tools, user, conversation, log }) {
  const all = new Map([...results, ...pageResults(waiting.filter((call) => !call.approve), sent)].map((result) => [result.tool_use_id, result]));
  // One after the other: a second action may depend on the first.
  for (const call of waiting.filter(({ approve }) => approve)) {
    if (!(Array.isArray(sent) && sent.some((r) => r?.id === call.id && r.approved === true))) {
      all.set(call.id, { type: "tool_result", tool_use_id: call.id, is_error: true, content: "The visitor did not allow this. It was not done." });
      continue;
    }
    // The same for a repeated request, wherever it arrives.
    const key = createHmac("sha256", secret).update(`call\0${turn.trace}\0${turn.calls}\0${call.id}`).digest("hex").slice(0, 32);
    // Without the visitor's signal: closing the page must not stop it halfway.
    if (!acted.has(key)) acted.set(key, runTool(tools, call, { user, key, conversation }, log));
    if (acted.size > 1_000) acted.delete(acted.keys().next().value);
    all.set(call.id, await acted.get(key));
  }
  const uses = messages.at(-1).content.filter((block) => block.type === "tool_use");
  return { ...turn, messages: [...messages, { role: "user", content: uses.map((use) => all.get(use.id)) }] };
}
