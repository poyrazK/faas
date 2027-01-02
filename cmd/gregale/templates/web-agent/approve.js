// Goes on with an answer that waited for the visitor: puts what their page
// returned, and what the tools they approved did, next to the results of the
// tools that ran before.
import { createHmac } from "node:crypto";
import { runTool } from "./loop.js";
import { pageResults } from "./page-tools.js";

// What approved calls returned. A browser may send an approval twice.
const acted = new Map();

// The same for a repeated request, wherever it arrives.
const keyOf = (secret, turn, call) => createHmac("sha256", secret).update(`call\0${turn.trace}\0${turn.calls}\0${call.id}`).digest("hex").slice(0, 32);

// did in the turn it returns is what became of each call. The model must know
// it even if this answer never ends, or it may do the same again.
export async function carryOn({ results, waiting, messages, ...turn }, sent, { secret, tools, user, visitor, conversation, log }) {
  // These results are in already; only the model's answer to them failed.
  if (!waiting.length) return { ...turn, messages };
  const all = new Map([...results, ...pageResults(waiting.filter((call) => !call.approve), sent)].map((result) => [result.tool_use_id, result]));
  const did = [...(turn.did ?? [])];
  let team; // where a person took the chat over
  // One after the other: a second action may depend on the first.
  for (const call of waiting) {
    const denied = call.approve && !(Array.isArray(sent) && sent.some((r) => r?.id === call.id && r.approved === true));
    if (denied) {
      all.set(call.id, { type: "tool_result", tool_use_id: call.id, is_error: true, content: "The visitor did not allow this. It was not done." });
    } else if (call.approve) {
      const key = keyOf(secret, turn, call);
      // Without the visitor's signal: closing the page must not stop it halfway.
      if (!acted.has(key)) acted.set(key, runTool(tools, call, { user, visitor, key, conversation }, log));
      if (acted.size > 1_000) acted.delete(acted.keys().next().value);
      const { team: joined, ...result } = await acted.get(key);
      team = joined ?? team;
      all.set(call.id, result);
    }
    did.push({ name: call.name, input: call.input, outcome: denied ? "the visitor did not allow it, so it was not done" : outcomeOf(all.get(call.id)) });
  }
  const uses = messages.at(-1).content.filter((block) => block.type === "tool_use");
  return { ...turn, did, team, messages: [...messages, { role: "user", content: uses.map((use) => all.get(use.id)) }] };
}

const outcomeOf = (result) => (!result ? "it is not known whether it was done" : result.is_error ? "it failed, or may not have finished" : "it was done");

// abandon keeps what is known of an answer the visitor did not wait for. The
// visitor can read this, so it leaves out what a tool returned.
export async function abandon(secret, state, turn) {
  const did = [...(turn.did ?? [])];
  for (const call of turn.waiting) did.push({ ...call, outcome: outcomeOf(await acted.get(keyOf(secret, turn, call))) });
  const note = `[This answer was interrupted. What it had asked for: ${did.map(({ name, input, outcome }) => `${name} ${JSON.stringify(input)}: ${outcome}`).join("; ")}. Do not repeat what was done unless the visitor asks for it again.]`;
  state.messages = [...state.messages, { role: "user", content: turn.message }, { role: "assistant", content: turn.reply ? `${turn.reply}\n\n${note}` : note }];
  state.turns++;
}
