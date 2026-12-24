// A worker does one queued job. The pool (roles/lead.js) starts a fresh
// thread per job and holds the job's lease for it; a job whose worker stops
// answering is given to a new thread.
import { answered, clip } from "../tools.js";
import { queue } from "./lead.js";

export function worker(history, message) {
  if (message.role === "user") return { call: { tool: "gregale_claim_work", input: { queue } } };
  const answer = answered(history, message);
  if (!answer) return { wait: true };
  if (answer.tool === "gregale_claim_work" && answer.data?.status === "claimed") {
    return { call: { tool: "gregale_complete_work", input: { queue, claim_id: answer.data.claim_id, result: work(answer.data.payload) } } };
  }
  return { text: answer.data ? `job ${answer.data.status}` : answer.text, final: true };
}

// work is the job itself: replace it. The payload is untrusted input, and a
// retried job runs again, so repeat-safe work only. The result is at most
// 1,024 bytes; share files for more (docs/agent-work-queues.md).
export function work(payload) {
  const item = String(payload?.item ?? "");
  return { item: clip(item, 240), words: item.split(/\s+/).filter(Boolean).length };
}
