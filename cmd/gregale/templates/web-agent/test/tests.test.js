// The owner's test questions.
import assert from "node:assert/strict";
import { once } from "node:events";
import { test } from "node:test";
import { createApp } from "../app.js";
import { loadAgent } from "../config.js";
import { createTests, testsPath } from "../tests.js";

const starter = new URL("../", import.meta.url);
const id = "0b7e3c1a-1111-4222-8333-444455556666";
const quiet = { error() {} };
const user = (params) => params.messages[0].content;

// serve runs the agent as Gregale does. model answers a question and judges
// an answer; each may be text or an Error.
async function serve(t, { questions, model, settings = { instructions: "Sell boats." }, claimed = [200], over = false, failing = 0 }) {
  const calls = [];
  const client = { beta: { messages: { stream(params, options) {
    const judging = params.tools.length === 0;
    calls.push({ judging, params, options });
    const out = model(judging ? JSON.parse(user(params)) : user(params), judging);
    return {
      on: (event, fn) => event === "text" && typeof out === "string" && fn(out),
      async finalMessage() { if (out instanceof Error) throw out; return { stop_reason: "end_turn", content: [{ type: "text", text: out }] }; },
    };
  } } } };
  const results = [];
  const asked = [];
  const waits = [];
  const job = { id, settings, pages: [{ url: "https://acme.com/", title: "Home", text: "Boats." }], tests: questions };
  const call = async (path, init = {}) => {
    asked.push(`${init.method ?? "GET"} ${path}`);
    if (path.endsWith("/start")) {
      const status = claimed.length > 1 ? claimed.shift() : claimed[0];
      if (status === "lost") throw new Error("connection lost");
      return Response.json(job, { status });
    }
    if (path.endsWith("/results")) {
      if (failing-- > 0) return new Response("", { status: 503 });
      results.push(JSON.parse(init.body));
      return new Response(null, { status: 204 });
    }
    return Response.json(job, { status: over ? 409 : 200 });
  };
  const secret = "s".repeat(32);
  const build = ({ config, system, docs, tools }) => createApp({ client, secret, config, system, docs, tools, gateway: true, log: quiet, tests });
  const tests = createTests({ call, agent: (found) => build(loadAgent(starter, found)), log: quiet, wait: async (ms) => waits.push(ms) });
  const app = build(loadAgent(starter));
  app.listen(0, "127.0.0.1");
  await once(app, "listening");
  t.after(() => (app.closeAllConnections(), app.close()));
  job.url = `http://127.0.0.1:${app.address().port}`;
  const start = (run = id, source = "async_invoke") => fetch(job.url + testsPath, { method: "POST", body: JSON.stringify({ run }), headers: { "content-type": "application/json", "x-faas-invocation-source": source } });
  const done = async (count) => {
    while (results.length < count) await new Promise((next) => setTimeout(next, 5));
    return results.sort((a, b) => a.index - b.index);
  };
  return { start, done, calls, asked, waits, results };
}

test("each question is answered with the new settings and judged", async (t) => {
  const questions = Array.from({ length: 5 }, (_, i) => ({ question: `Question ${i}?`, ...(i === 1 && { expect: "Two days" }) }));
  const { start, done, calls } = await serve(t, { questions, model: (input, judging) => {
    if (!judging) return `Answer to ${input}`;
    return input.expected ? "**FAIL**\nIt does not say two days." : "PASS\nIt answers the question.";
  } });
  assert.equal((await start()).status, 200);
  const results = await done(5);
  assert.deepEqual(results.map(({ index, state }) => [index, state]), [[0, "passed"], [1, "failed"], [2, "passed"], [3, "passed"], [4, "passed"]]);
  assert.deepEqual(results[1], { index: 1, state: "failed", answer: "Answer to Question 1?", reason: "It does not say two days." });
  const answer = calls.find(({ judging }) => !judging);
  assert.match(answer.params.system[0].text, /^Sell boats\./);
  assert.match(answer.options.headers["X-Gregale-AI-Tags"], /surface=test$/);
  assert.equal(new Set(calls.map(({ options }) => options.headers["X-Gregale-AI-User"])).size, 5, "each question is a visitor of its own");
  assert.ok(calls.find(({ judging }) => judging).params.system.startsWith("You check the answers"));
});

test("only Gregale starts a run, and once", async (t) => {
  const { start, asked } = await serve(t, { questions: [{ question: "a" }], model: () => "PASS", claimed: [409], over: true });
  assert.equal((await start(id, "")).status, 404);
  assert.equal((await start("../../other")).status, 404);
  assert.deepEqual(asked, []);
  assert.equal((await start()).status, 200);
  assert.deepEqual(asked, [`POST /test-runs/${id}/start`, `GET /test-runs/${id}`], "the run is over");
});

test("a run whose first call got lost goes on with the next one, once", async (t) => {
  const { start, done, calls } = await serve(t, { questions: [{ question: "a" }, { question: "b" }], model: (_, judging) => (judging ? "PASS" : "Yes"), claimed: ["lost", 409] });
  assert.ok((await start()).status >= 500);
  assert.equal((await start()).status, 200);
  await done(2);
  assert.equal((await start()).status, 200);
  await new Promise((next) => setTimeout(next, 50));
  assert.equal(calls.length, 4, "a third call asks nothing again");
});

test("a failure is told as one, not as a wrong answer", async (t) => {
  const status = (code) => Object.assign(new Error("no"), { status: code });
  const { start, done, waits } = await serve(t, { failing: 2, questions: [{ question: "key" }, { question: "cap" }, { question: "unclear" }],
    model: (input, judging) => (judging ? "Well, maybe." : { key: status(401), cap: status(429), unclear: "Hm" }[input]) });
  await start();
  const results = await done(3);
  assert.ok(results.every(({ state }) => state === "error"));
  assert.match(results[0].reason, /key/);
  assert.match(results[1].reason, /limit/);
  assert.match(results[2].reason, /did not say/);
  assert.equal(waits.length, 2, "a result is sent again when Gregale was briefly away");
});

test("settings the agent cannot use fail each question", async (t) => {
  const { start, done, calls } = await serve(t, { questions: [{ question: "a" }, { question: "b" }], model: () => "PASS", settings: { allowed_origins: ["not a site"] } });
  await start();
  const results = await done(2);
  assert.match(results[0].reason, /cannot use these settings/);
  assert.equal(calls.length, 0);
});
