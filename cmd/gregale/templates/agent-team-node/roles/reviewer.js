// A reviewer takes one handoff from another app: accept it, decide, answer.
// Offers come only from agents of your own account and organization, unless
// you list the app for others; the task and context are still untrusted.
import { answered } from "../tools.js";

export function reviewer(history, message) {
  if (message.role === "user") {
    const id = message.content?.handoff_id;
    return id ? { call: { tool: "gregale_accept_handoff", input: { handoff_id: id } } } : { text: "not a handoff", final: true };
  }
  const answer = answered(history, message);
  if (!answer) return { wait: true };
  if (answer.event) {
    // The sender cancelled, or the deadline passed.
    return answer.data?.state === "accepted" ? { wait: true } : { text: `handoff ${answer.data?.state}`, final: true };
  }
  if (!answer.data) return { text: answer.text, final: true };
  const id = answer.data.handoff_id;
  if (answer.tool === "gregale_accept_handoff") {
    return { call: { tool: "gregale_complete_handoff", input: { handoff_id: id, result: review(answer.data.context) } } };
  }
  if (answer.data.completed === false) {
    // The result does not match the skill's output schema in gregale.yaml.
    return { call: { tool: "gregale_decline_handoff", input: { handoff_id: id, reason: "the review could not be delivered" } } };
  }
  return { text: `handoff ${answer.data.state}`, final: true };
}

// review is the decision itself: replace it.
export function review(context) {
  const findings = Array.isArray(context?.findings) ? context.findings : [];
  const empty = findings.filter((f) => !(f?.words > 0)).length;
  const failed = context?.failed ?? 0; // items whose job failed
  return { approved: findings.length > 0 && empty === 0 && failed === 0,
    notes: `${findings.length} findings, ${empty} empty, ${failed} failed` };
}
