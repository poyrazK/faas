// The lead runs one task as a mission: queue a job per item, wait for the
// workers, have another app review the findings, finish the mission. The
// mission bounds all of it: every job and handoff counts against its limits
// and budget, and `gregale agent mission cancel` stops everything at once.
import { answered, callID, calls, clip } from "../tools.js";

export const queue = "jobs";
export const workerInbox = "worker-jobs";
export const maxItems = 8;
const defaultBudgetCents = 100;
const reviewSkill = "review";

const call = (tool, input) => ({ call: { tool, input } });
const last = (history, tool) => calls(history).findLast((c) => c.tool === tool);

// stop ends the mission, which cancels its open jobs and handoffs.
const stop = () => call("gregale_cancel_mission", {});

// Each entry decides what follows one tool's answer.
const after = {
  gregale_start_mission: (history) => call("gregale_create_worker_pool", { queue, worker: workerInbox, max_workers: 2,
    max_jobs: 3 * task(history).items.length, ttl_seconds: 1800 }),
  gregale_create_worker_pool: (history) => call("gregale_enqueue_batch", { queue, items: task(history).items.map((item) => ({ item })) }),
  gregale_enqueue_batch: (_history, { data }) => waitForJobs(data.batch_id),
  gregale_wait_for_results: (_history, { data, input }) => data.status === "ready"
    ? call("gregale_get_batch", { queue, batch_id: input.batch_id }) : waitForJobs(input.batch_id),
  gregale_get_batch: (_history, { data }) => findings(data).length === 0 ? stop()
    : call("gregale_find_agent", process.env.REVIEW_AGENT ? { agent: process.env.REVIEW_AGENT } : { query: reviewSkill }),
  gregale_find_agent: (history, { data }) => {
    const reviewer = (data.agents ?? [data]).find((a) => a.skills?.some((s) => s.id === reviewSkill));
    if (!reviewer) return stop();
    return call("gregale_handoff", { agent: reviewer.agent, skill: reviewSkill, task: "Review these findings.",
      context: reviewContext(history), expires_in: "1h" });
  },
  // The offer's own answer. The reviewer's decision comes later, as events.
  gregale_handoff: (history, { data, event }) => {
    if (!event || data.state === "accepted" || last(history, "gregale_delete_worker_pool")) return { wait: true };
    return call("gregale_delete_worker_pool", { pool_id: resultOf(history, "gregale_create_worker_pool").pool_id });
  },
  gregale_delete_worker_pool: () => call("gregale_finish_mission", {}),
  gregale_finish_mission: (history) => {
    const review = reviewOf(history);
    const result = { mission_id: resultOf(history, "gregale_start_mission").mission_id,
      findings: findings(resultOf(history, "gregale_get_batch")), review };
    const verdict = review.state !== "completed" ? `not reviewed (${review.state})` : review.result?.approved ? "approved" : "rejected";
    return { text: `${task(history).title}: ${result.findings.length} findings, ${verdict}`, result, final: true };
  },
};

export function lead(history, message) {
  if (message.role === "user") {
    if (history.length > 0) return { text: "This thread already has a task. Start a new thread for another one." };
    const { title, items } = readTask(message.content);
    if (!title || items.length > maxItems) {
      return { text: `Send {"text": "the goal", "items": ["one job each"]} with up to ${maxItems} items.`, final: true, result: { failed: true } };
    }
    const budget = Number.isInteger(message.content.budget_cents) ? message.content.budget_cents : defaultBudgetCents;
    return call("gregale_start_mission", { title: clip(title, 200), budget_cents: budget, max_depth: 2, expires_in: "2h" });
  }
  const answer = answered(history, message);
  if (!answer) return { wait: true }; // nothing this thread asked for
  if (answer.tool === "gregale_cancel_mission") return failed(history);
  if (!answer.data) return answer.tool === "gregale_start_mission" ? failed([...history, message]) : stop();
  return after[answer.tool](history, answer);
}

function waitForJobs(batchID) {
  return call("gregale_wait_for_results", { queue, batch_id: batchID, mode: "all", wait_seconds: 300 });
}

function readTask(content) {
  const title = String(content?.text ?? "").trim();
  const items = Array.isArray(content?.items) && content.items.length > 0 ? content.items : [title];
  return { title, items: items.map((item) => clip(item, 240)) };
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

// findings keeps what the workers returned.
function findings(batch) {
  return (batch.items ?? []).filter((i) => i.status === "completed" && i.result)
    .map(({ result }) => ({ item: result.item, words: result.words }));
}

// reviewContext shortens the findings until the handoff fits: skill, task
// and context share 1,280 bytes, counted after JSON string escaping.
function reviewContext(history) {
  const all = findings(resultOf(history, "gregale_get_batch"));
  for (let max = 80; ; max = Math.floor(max / 2)) {
    const context = { title: clip(task(history).title, max), findings: all.map(({ item, words }) => ({ item: clip(item, max), words })) };
    if (max === 0 || Buffer.byteLength(JSON.stringify(JSON.stringify(context))) <= 1150) return context;
  }
}

function failed(history) {
  const refusal = history.filter((m) => m.role === "tool").map((m) => answered(history, m)).find((a) => a && !a.data);
  return { text: `The mission stopped: ${refusal?.text ?? "a job failed or no reviewer was found"}`, final: true, result: { failed: true } };
}
