// A thread's role follows from how Gregale named it. These are scripted, so
// the starter runs with no model key; replace a role's decisions with your
// model loop and keep its tool calls. Send your model calls through the AI
// gateway with the header `X-Gregale-AI-Tags: <ai_tag>`, the ai_tag
// gregale_get_mission returns, to count them against the mission's budget.
import { lead } from "./lead.js";
import { reviewer } from "./reviewer.js";
import { worker } from "./worker.js";

export function roleOf(threadID) {
  if (threadID.startsWith("handoff-")) return reviewer;
  if (threadID.startsWith("pool-worker-")) return worker;
  return lead;
}

// nextStep returns one of:
//   { call: { tool, input } }     dispatch one tool call
//   { wait: true }                keep the thread open for a later message
//   { text, final, result }       write a turn; final ends the thread
export function nextStep(threadID, history, message) {
  return roleOf(threadID)(history, message);
}
