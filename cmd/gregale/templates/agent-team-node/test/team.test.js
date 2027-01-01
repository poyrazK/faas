// The whole team against a fake Gregale that keeps queues, handoffs and the
// mission, and answers as the platform does: one tool result per call, by
// message, and handoff changes as events.
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { handleSlice, parseRecord, runSlice } from "../agent.js";
import { nextStep } from "../roles/index.js";
import { review } from "../roles/reviewer.js";
import { work } from "../roles/worker.js";
import { clip, GregaleTools } from "../tools.js";

const quiet = { warn() {} };

class MemoryStore {
  rows = [];

  async transaction(threadID, fn) {
    const staged = [];
    const rows = () => [...this.rows, ...staged].filter((r) => r.thread_id === threadID);
    const out = await fn({
      seen: async (id) => rows().some((r) => r.message_id === id),
      undispatched: async (id) => rows().find((r) => r.message_id === `assistant:${id}` && r.content.tool_call?.dispatched === false)?.content.tool_call ?? null,
      answered: async (id) => rows().some((r) => r.message_id === `assistant:${id}` && r.content.final === true),
      history: async () => rows().map(({ role, content }) => ({ role, content })),
      append: async (message_id, role, content) => { staged.push({ thread_id: threadID, message_id, role, content: structuredClone(content) }); },
    });
    this.rows.push(...staged);
    return out;
  }

  async markDispatched(threadID, id) {
    this.rows.find((r) => r.thread_id === threadID && r.message_id === id).content.tool_call.dispatched = true;
  }

  thread(id) { return this.rows.filter((r) => r.thread_id === id); }
}

// FakeGregale runs the tools. refuse maps a tool to the text it answers.
class FakeGregale {
  constructor({ refuse = {}, reviewer = true, timeouts = 0, page = 16, broken = [], strangers = 0 } = {}) {
    Object.assign(this, { refuse, reviewer, timeouts, page, broken, strangers, inbox: [], log: [], revoked: [], jobs: [], n: 0, seen: new Set() });
    this.store = new MemoryStore();
    this.deps = { store: this.store, next: nextStep, platform: this, tools: new GregaleTools({ platform: this }) };
  }

  issueCallback(_ep, thread) { return { url: `https://api.example.test/v1/agent-callbacks/${thread}`, expires_at: "2026-12-25T00:00:00Z" }; }
  revokeCallbacks(_ep, thread) { this.revoked.push(thread); }

  send(thread, kind, content, id = `m-${++this.n}`) {
    this.inbox.push({ endpoint_id: "ep-1", attempt: 1, metadata: { thread_id: thread, message_id: id, kind },
      data_base64: Buffer.from(JSON.stringify(content)).toString("base64") });
  }

  event(call, state, more = {}) {
    this.send(call.group_id, "event", { type: "subscription_event", group_id: call.group_id, tool_call_id: call.id,
      text: JSON.stringify({ handoff_id: "h-1", state, ...more }) });
  }

  async call(path, inv) {
    assert.equal(path, "/v1/agent-tools/invoke");
    assert.equal(inv.callback_url, `https://api.example.test/v1/agent-callbacks/${inv.group_id}`);
    if (this.seen.has(inv.id + inv.group_id)) return;
    this.seen.add(inv.id + inv.group_id);
    this.log.push(inv.operation);
    const refusal = this.refuse[inv.operation];
    const out = refusal ?? this[inv.operation](inv.arguments, inv);
    this.send(inv.group_id, "tool_result", { type: "tool_result", group_id: inv.group_id, id: inv.id,
      text: typeof out === "string" ? out : JSON.stringify(out) });
    this.after?.();
    this.after = undefined;
  }

  gregale_start_mission(args) { this.mission = { ...args, state: "open" }; return { mission_id: "mission-1", state: "open" }; }
  gregale_finish_mission() { this.mission.state = "finished"; return { mission_id: "mission-1", state: "finished" }; }
  gregale_cancel_mission() { this.poolAtCancel = this.pool; this.mission.state = "cancelled"; return { mission_id: "mission-1", state: "cancelled" }; }
  gregale_create_worker_pool(args) { this.pool = args; return { pool_id: "pool-1", status: "active" }; }
  gregale_delete_worker_pool(args) { assert.equal(args.pool_id, "pool-1"); this.pool = null; return { pool_id: "pool-1", status: "deleted" }; }

  gregale_enqueue_batch({ items }) {
    this.jobs = items.map((payload, i) => ({ message_id: `job-${i}`, position: i + 1, status: "pending", payload }));
    this.after = () => this.jobs.forEach((_, i) => this.send(`pool-worker-${i}`, "user", { type: "worker_assignment", text: "claim-work jobs" }));
    return { queue: "jobs", status: "queued", batch_id: "batch-1", message_ids: this.jobs.map((j) => j.message_id) };
  }

  gregale_claim_work(_args, inv) {
    const i = Number(inv.group_id.replace("pool-worker-", ""));
    return { queue: "jobs", status: "claimed", claim_id: `claim-${i}`, payload: this.jobs[i].payload };
  }

  gregale_complete_work({ claim_id, result }) {
    const i = Number(claim_id.replace("claim-", ""));
    Object.assign(this.jobs[i], this.broken.includes(i) ? { status: "dead_letter" } : { status: "completed", result });
    return { queue: "jobs", status: "completed" };
  }

  gregale_wait_for_results({ batch_id }) {
    assert.equal(batch_id, "batch-1");
    return { queue: "jobs", batch_id, status: this.timeouts-- > 0 ? "timeout" : "ready" };
  }

  gregale_get_batch({ after = 0 }) {
    const rest = this.jobs.filter((j) => j.position > after).map(({ payload, ...job }) => job);
    const items = rest.slice(0, this.page);
    return { batch_id: "batch-1", items, ...(items.length < rest.length && { next_after: items.at(-1).position }) };
  }

  gregale_find_agent({ agent, after }) {
    const found = { agent: "acme-reviewer", name: "Reviewer", skills: [{ id: "review" }] };
    if (agent) return { ...found, agent };
    if (this.strangers > 0 && !after) {
      return { agents: Array.from({ length: this.strangers }, (_, i) => ({ ...found, agent: `aaa-${i}`, other_account: true })), next_after: "aaa-9" };
    }
    return { agents: [{ agent: "other", name: "Other", skills: [{ id: "translate" }] }, ...(this.reviewer ? [found] : [])] };
  }

  gregale_handoff(args, inv) {
    this.offer = { args, inv };
    this.after = () => this.send("handoff-h-1", "user", { type: "handoff_offer", handoff_id: "h-1", text: "gregale_get_handoff h-1" });
    return { handoff_id: "h-1", state: "pending", agent: args.agent };
  }

  gregale_accept_handoff({ handoff_id }) {
    this.event(this.offer.inv, "accepted");
    return { handoff_id, state: "accepted", task: this.offer.args.task, context: this.offer.args.context };
  }

  gregale_complete_handoff({ handoff_id, result }) {
    this.event(this.offer.inv, "completed", { result });
    return { handoff_id, state: "completed", result };
  }

  gregale_decline_handoff({ handoff_id, reason }) {
    this.event(this.offer.inv, "declined", { reason });
    return { handoff_id, state: "declined" };
  }

  // run delivers messages until none is left. Pool work goes first, as a
  // result wait answers only once the jobs are done.
  async run() {
    for (let steps = 0; this.inbox.length > 0; steps++) {
      assert.ok(steps < 200, "the team does not stop");
      const i = Math.max(0, this.inbox.findIndex((r) => r.metadata.thread_id.startsWith("pool-worker-")));
      const message = parseRecord(this.inbox.splice(i, 1)[0]);
      await handleSlice(message, this.deps, { log: quiet });
      // Delivery is at least once.
      assert.ok((await runSlice(message, this.deps)).skipped);
    }
  }

  answer(thread = "t-1") { return this.store.thread(thread).at(-1).content; }
}

beforeEach(() => { delete process.env.REVIEW_AGENT; });

test("a mission queues jobs, collects them, gets a review and finishes", async () => {
  const g = new FakeGregale({ timeouts: 1 });
  g.send("t-1", "user", { text: "Count words", items: ["one two", "three four five"], budget_cents: 250 });
  await g.run();
  const out = g.answer();
  assert.equal(out.final, true);
  assert.equal(out.text, "Count words: 2 findings, approved");
  assert.deepEqual(out.result.findings, [{ item: "one two", words: 2 }, { item: "three four five", words: 3 }]);
  assert.deepEqual(out.result.review.result, { approved: true, notes: "2 findings, 0 empty, 0 failed" });
  assert.equal(g.mission.budget_cents, 250);
  assert.equal(g.mission.state, "finished");
  assert.equal(g.pool, null);
  assert.equal(g.offer.args.agent, "acme-reviewer");
  assert.equal(g.offer.args.skill, "review");
  for (const thread of ["t-1", "handoff-h-1", "pool-worker-0", "pool-worker-1"]) assert.ok(g.revoked.includes(thread), thread);
});

test("REVIEW_AGENT names the reviewer", async () => {
  process.env.REVIEW_AGENT = "my-reviewer";
  const g = new FakeGregale();
  g.send("t-1", "user", { text: "one job" });
  await g.run();
  assert.equal(g.offer.args.agent, "my-reviewer");
  assert.equal(g.answer().final, true);
});

test("a rejected review is reported", async () => {
  const g = new FakeGregale();
  g.send("t-1", "user", { text: "Count words", items: ["one", " "] });
  await g.run();
  assert.equal(g.answer().text, "Count words: 2 findings, rejected");
});

test("no reviewer cancels the mission", async () => {
  const g = new FakeGregale({ reviewer: false });
  g.send("t-1", "user", { text: "one job" });
  await g.run();
  assert.equal(g.mission.state, "cancelled");
  assert.equal(g.answer().result.failed, true);
});

test("a stopped mission deletes its worker pool first", async () => {
  const g = new FakeGregale({ reviewer: false });
  g.send("t-1", "user", { text: "one job" });
  await g.run();
  assert.equal(g.mission.state, "cancelled");
  assert.equal(g.poolAtCancel, null);
});

test("the pool lives as long as the mission", async () => {
  const g = new FakeGregale();
  const create = g.gregale_create_worker_pool;
  let ttl;
  g.gregale_create_worker_pool = function pool(args) { ttl = args.ttl_seconds; return create.call(this, args); };
  g.send("t-1", "user", { text: "one job" });
  await g.run();
  assert.equal(`${ttl / 3600}h`, g.mission.expires_in);
});

test("every page of the results is read", async () => {
  const g = new FakeGregale({ page: 2 });
  g.send("t-1", "user", { text: "Count words", items: ["a", "b", "c", "d", "e"] });
  await g.run();
  assert.equal(g.answer().text, "Count words: 5 findings, approved");
  assert.deepEqual(g.answer().result.findings.map((f) => f.item), ["a", "b", "c", "d", "e"]);
});

test("a failed job is reported and the report is rejected", async () => {
  const g = new FakeGregale({ broken: [0] });
  g.send("t-1", "user", { text: "Count words", items: ["lost", "kept"] });
  await g.run();
  assert.equal(g.answer().text, "Count words: 1 findings, 1 failed, rejected");
  assert.deepEqual(g.answer().result.failed, ["lost"]);
  assert.equal(g.offer.args.context.failed, 1);
});

test("a task whose jobs all failed stops", async () => {
  const g = new FakeGregale({ broken: [0] });
  g.send("t-1", "user", { text: "one job" });
  await g.run();
  assert.equal(g.mission.state, "cancelled");
  assert.equal(g.offer, undefined);
});

test("another account's reviewer is not chosen", async () => {
  const g = new FakeGregale({ strangers: 10 });
  g.send("t-1", "user", { text: "one job" });
  await g.run();
  assert.equal(g.offer.args.agent, "acme-reviewer");
  const alone = new FakeGregale({ strangers: 1, reviewer: false });
  alone.send("t-1", "user", { text: "one job" });
  await alone.run();
  assert.equal(alone.offer, undefined);
  assert.equal(alone.mission.state, "cancelled");
});

test("a refused tool stops the mission and says why", async () => {
  for (const tool of ["gregale_create_worker_pool", "gregale_enqueue_batch", "gregale_handoff", "gregale_delete_worker_pool"]) {
    const g = new FakeGregale({ refuse: { [tool]: `mission_closed: ${tool}` } });
    g.send("t-1", "user", { text: "one job" });
    await g.run();
    assert.equal(g.mission.state, "cancelled", tool);
    assert.match(g.answer().text, new RegExp(`mission_closed: ${tool}`));
    assert.equal(g.answer().final, true);
  }
});

test("a refused mission starts nothing", async () => {
  const g = new FakeGregale({ refuse: { gregale_start_mission: "Missions are not available for this account yet." } });
  g.send("t-1", "user", { text: "one job" });
  await g.run();
  assert.deepEqual(g.log, ["gregale_start_mission"]);
  assert.match(g.answer().text, /not available/);
});

test("a cancelled handoff ends the review as not reviewed", async () => {
  const g = new FakeGregale();
  g.gregale_accept_handoff = function accept({ handoff_id }) {
    this.event(this.offer.inv, "cancelled");
    this.event(this.offer.inv, "cancelled");
    return { handoff_id, state: "cancelled" };
  };
  g.gregale_complete_handoff = () => "Handoff state or call ID conflict.";
  g.send("t-1", "user", { text: "one job" });
  await g.run();
  assert.equal(g.answer().text, "one job: 1 findings, not reviewed (cancelled)");
  assert.equal(g.log.filter((t) => t === "gregale_delete_worker_pool").length, 1);
});

test("too many items are refused before a mission starts", async () => {
  const g = new FakeGregale();
  g.send("t-1", "user", { text: "big", items: Array(9).fill("x") });
  await g.run();
  assert.deepEqual(g.log, []);
  assert.equal(g.answer().final, true);
});

test("items that are not short texts are refused, not mangled", async () => {
  for (const items of [[{ url: "a" }], ["ok", 7], { url: "a" }, ["x".repeat(241)]]) {
    const g = new FakeGregale();
    g.send("t-1", "user", { text: "Summarize", items });
    await g.run();
    assert.deepEqual(g.log, []);
    assert.equal(g.answer().result.failed, true);
  }
});

test("results of calls this thread did not make are kept and ignored", async () => {
  const g = new FakeGregale();
  g.send("t-2", "tool_result", { type: "tool_result", group_id: "t-2", id: "outside", text: "{}" });
  await g.run();
  assert.equal(g.store.thread("t-2").length, 1);
  assert.deepEqual(g.log, []);
  assert.deepEqual(g.revoked, []);
});

test("a lost dispatch is repeated with the same call ID", async () => {
  const g = new FakeGregale();
  const call = g.call.bind(g);
  const ids = [];
  g.call = async (path, inv) => {
    ids.push(inv.id);
    if (ids.length === 1) throw new Error("connection lost");
    return call(path, inv);
  };
  g.send("t-1", "user", { text: "one job" });
  const message = parseRecord(g.inbox[0]);
  await assert.rejects(handleSlice(message, g.deps, { log: quiet }), /connection lost/);
  await handleSlice(message, g.deps, { log: quiet });
  assert.deepEqual(ids, [ids[0], ids[0]]);
});

test("the last attempt closes the thread instead of blocking it", async () => {
  const g = new FakeGregale();
  g.call = async () => { throw new Error("api down"); };
  g.send("t-1", "user", { text: "one job" });
  const turn = await handleSlice({ ...parseRecord(g.inbox[0]), attempt: 5 }, g.deps, { attempts: 5, log: quiet });
  assert.equal(turn.failed, true);
  assert.match(g.answer().text, /api down/);
});

test("a full handoff fits its 1,280 escaped bytes", async () => {
  const g = new FakeGregale();
  g.send("t-1", "user", { text: "\"".repeat(200), items: Array(8).fill("\" ".repeat(120)) });
  await g.run();
  const { task, context, skill } = g.offer.args;
  assert.ok(Buffer.byteLength(JSON.stringify(JSON.stringify({ skill, task, context }))) <= 1280);
  assert.equal(context.findings.length, 8);
});

test("jobs and results fit the queue's limits", () => {
  const item = clip("\"".repeat(400), 240);
  assert.ok(Buffer.byteLength(JSON.stringify(Array(8).fill({ item }))) <= 4096);
  assert.ok(Buffer.byteLength(JSON.stringify({ item })) <= 1024);
  assert.ok(Buffer.byteLength(JSON.stringify(work({ item }))) <= 1024);
});

test("a review without findings is not an approval", () => {
  assert.equal(review(undefined).approved, false);
  assert.equal(review({ findings: [] }).approved, false);
});

test("records that are not inbox messages are refused", () => {
  const md = { thread_id: "t", message_id: "m" };
  assert.equal(parseRecord({ endpoint_id: "e", metadata: { ...md, kind: "other" }, data_base64: "e30=" }), null);
  assert.equal(parseRecord({ endpoint_id: "e", metadata: { ...md, kind: "event" }, data_base64: "e30=" }), null);
  assert.equal(parseRecord({ endpoint_id: "e", metadata: { ...md, kind: "user" }, data_base64: "!!" }), null);
});
