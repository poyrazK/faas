// The lead runs one task as a mission: queue a job per item, wait for the
// workers, have another app review the findings, finish the mission. The
// mission bounds all of it: every job and handoff counts against its limits
// and budget, and `gregale agent mission cancel` stops everything at once.
import { answered, callID, calls, clip } from "../tools.js";

export const queue = "jobs";
export const workerInbox = "worker-jobs";
export const maxItems = 8;
export const maxItemBytes = 240;
const defaultBudgetCents = 100;
const reviewSkill = "review";

const call = (tool, input) => ({ call: { tool, input } });
const last = (history, tool) => calls(history).findLast((c) => c.tool === tool);

// The pool lives as long as the mission: jobs queued late, for example after
// a budget raise, still get a worker.
const missionHours = 2;

// stop ends the mission, which cancels its open jobs and handoffs. The
// mission does not end its worker pool, and a closed mission's thread cannot
// delete one, so the pool goes first.
const stop = (history) => deletePool(history) ?? call("gregale_cancel_mission", {});

// deletePool is the call that deletes the pool, once, or null.
function deletePool(history) {
  const id = resultOf(history, "gregale_create_worker_pool").pool_id;
  return id && !last(history, "gregale_delete_worker_pool") ? call("gregale_delete_worker_pool", { pool_id: id }) : null;
}

const findReviewer = (after) => call("gregale_find_agent", process.env.REVIEW_AGENT ? { agent: process.env.REVIEW_AGENT }
  : { query: reviewSkill, ...(after && { after }) });

// Each entry decides what follows one tool's answer.
const after = {
  gregale_start_mission: (history) => call("gregale_create_worker_pool", { queue, worker: workerInbox, max_workers: 2,
    max_jobs: 3 * task(history).items.length, ttl_seconds: missionHours * 3600 }),
  gregale_create_worker_pool: (history) => call("gregale_enqueue_batch", { queue, items: task(history).items.map((item) => ({ item })) }),
  gregale_enqueue_batch: (_history, { data }) => waitForJobs(data.batch_id),
  gregale_wait_for_results: (_history, { data, input }) => data.status === "ready"
    ? call("gregale_get_batch", { queue, batch_id: input.batch_id }) : waitForJobs(input.batch_id),
  // A page holds what fits in one answer.
  gregale_get_batch: (history, { data, input }) => {
    if (data.next_after !== undefined) return call("gregale_get_batch", { ...input, after: data.next_after });
    return outcome(history).findings.length === 0 ? stop(history) : findReviewer();
  },
  gregale_find_agent: (history, { data }) => {
    // The directory also lists other accounts' agents. Only REVIEW_AGENT may
    // send the findings to one.
    const reviewer = (data.agents ?? [data]).find((a) => (process.env.REVIEW_AGENT || !a.other_account) &&
      a.skills?.some((s) => s.id === reviewSkill));
    if (!reviewer) return data.next_after ? findReviewer(data.next_after) : stop(history);
    return call("gregale_handoff", { agent: reviewer.agent, skill: reviewSkill, task: "Review these findings.",
      context: reviewContext(history), expires_in: "1h" });
  },
  // The offer's own answer. The reviewer's decision comes later, as events.
  gregale_handoff: (history, { data, event }) => {
    if (!event || data.state === "accepted" || last(history, "gregale_delete_worker_pool")) return { wait: true };
    return deletePool(history);
  },
  // Deleted after the review, or on the way to stop.
  gregale_delete_worker_pool: (history) => reviewOf(history).state === "unknown" ? stop(history) : call("gregale_finish_mission", {}),
  gregale_finish_mission: (history) => {
    const review = reviewOf(history);
    const { findings, failed } = outcome(history);
    const result = { mission_id: resultOf(history, "gregale_start_mission").mission_id, findings, failed, review };
    const verdict = review.state !== "completed" ? `not reviewed (${review.state})` : review.result?.approved ? "approved" : "rejected";
    const count = `${findings.length} findings${failed.length > 0 ? `, ${failed.length} failed` : ""}`;
    return { text: `${task(history).title}: ${count}, ${verdict}`, result, final: true };
  },
};

export function lead(history, message) {
  if (message.role === "user") {
    if (history.length > 0) return { text: "This thread already has a task. Start a new thread for another one." };
    const { title, items } = readTask(message.content);
    if (!title || items.length > maxItems || items.some((item) => typeof item !== "string" || Buffer.byteLength(item) > maxItemBytes)) {
      return { text: `Send {"text": "the goal", "items": ["one job each"]} with up to ${maxItems} items, each text of up to ${maxItemBytes} bytes.`, final: true, result: { failed: true } };
    }
    const budget = Number.isInteger(message.content.budget_cents) ? message.content.budget_cents : defaultBudgetCents;
    return call("gregale_start_mission", { title: clip(title, 200), budget_cents: budget, max_depth: 2, expires_in: `${missionHours}h` });
  }
  const answer = answered(history, message);
  if (!answer) return { wait: true }; // nothing this thread asked for
  const seen = [...history, message]; // history ends before this message
  if (answer.tool === "gregale_cancel_mission") return failed(seen);
  if (!answer.data) return answer.tool === "gregale_start_mission" ? failed(seen) : stop(seen);
  return after[answer.tool](seen, answer);
}

function waitForJobs(batchID) {
  return call("gregale_wait_for_results", { queue, batch_id: batchID, mode: "all", wait_seconds: 300 });
}

function readTask(content) {
  const title = String(content?.text ?? "").trim();
  const items = content?.items ?? [];
  return { title, items: Array.isArray(items) && items.length === 0 ? [title] : [items].flat() };
}

function task(history) {
  return readTask(history.find((m) => m.role === "user").content);
}

// answersTo lists the answers to the last call of tool, oldest first.
function answersTo(history, tool) {
  const id = last(history, tool)?.id;
  return history.filter((m) => m.role === "tool" && callID(m) === id).map((m) => answered(history, m));
}

function resultOf(history, tool) {
  return answersTo(history, tool)[0]?.data ?? {};
}

// reviewOf is the handoff's last state. Only a completed one has a result.
function reviewOf(history) {
  const events = answersTo(history, "gregale_handoff").filter((a) => a.event && a.data && a.data.state !== "accepted");
  const { state = "unknown", result, reason } = events.at(-1)?.data ?? {};
  return { state, result, reason };
}

// outcome is what the workers returned, over every page of the batch, and
// the task's items whose job failed. Positions in a batch start at 1.
function outcome(history) {
  const done = new Map();
  for (const m of history) {
    const answer = m.role === "tool" ? answered(history, m) : null;
    if (answer?.tool !== "gregale_get_batch") continue;
    for (const { position, status, result } of answer.data?.items ?? []) if (status === "completed" && result) done.set(position, result);
  }
  const items = task(history).items;
  return { findings: items.flatMap((_, i) => done.has(i + 1) ? [{ item: done.get(i + 1).item, words: done.get(i + 1).words }] : []),
    failed: items.filter((_, i) => !done.has(i + 1)) };
}

// reviewContext shortens the findings until the handoff fits: skill, task
// and context share 1,280 bytes, counted after JSON string escaping.
function reviewContext(history) {
  const { findings, failed } = outcome(history);
  for (let max = 80; ; max = Math.floor(max / 2)) {
    const context = { title: clip(task(history).title, max), failed: failed.length,
      findings: findings.map(({ item, words }) => ({ item: clip(item, max), words })) };
    if (max === 0 || Buffer.byteLength(JSON.stringify(JSON.stringify(context))) <= 1150) return context;
  }
}

function failed(history) {
  const refusal = history.filter((m) => m.role === "tool").map((m) => answered(history, m)).find((a) => a && !a.data);
  return { text: `The mission stopped: ${refusal?.text ?? "a job failed or no reviewer was found"}`, final: true, result: { failed: true } };
}
