// Tools the visitor approves, handing a chat to a person, saved questions.
import assert from "node:assert/strict";
import { createHmac } from "node:crypto";
import { once } from "node:events";
import { test } from "node:test";
import { createApp } from "../app.js";
import { handoffTool } from "../handoff.js";
import { limits } from "../limits.js";
import { createQuestions, presign } from "../questions.js";

const secret = "s".repeat(32);
const userSecret = "u".repeat(32);
const quiet = { error() {} };
const says = (text) => ({ stop_reason: "end_turn", content: [{ type: "text", text }] });
const uses = (...calls) => ({ stop_reason: "tool_use", content: calls.map(([id, name, input = {}]) => ({ type: "tool_use", id, name, input })) });

function scripted(...script) {
  const calls = [];
  return { calls, beta: { messages: { stream(params) {
    calls.push(structuredClone(params));
    const next = script.shift();
    let write = () => {};
    return { on(_, fn) { write = fn; }, async finalMessage() {
      if (next instanceof Error) throw next;
      for (const b of next.content) if (b.type === "text") write(b.text);
      return next;
    } };
  } } } };
}

async function serve(t, client, options = {}) {
  const app = createApp({ client, secret, userSecret, config: { name: "Acme", model: "m" }, system: "sys", tools: [], log: quiet, ...options });
  app.listen(0, "127.0.0.1");
  await once(app, "listening");
  t.after(() => app.close());
  const base = `http://127.0.0.1:${app.address().port}`;
  return { base, async chat(body) {
    const res = await fetch(`${base}/v1/chat`, { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(body) });
    if (!res.headers.get("content-type").startsWith("text/event-stream")) return { status: res.status, problem: await res.json() };
    const events = (await res.text()).split("\n\n").filter((e) => e.startsWith("event: ")).map((e) => ({ name: e.split("\n")[0].slice(7), data: JSON.parse(e.split("\n")[1].slice(6)) }));
    return { status: res.status, all: events, ...events.at(-1) };
  } };
}

function token(sub, name) {
  const body = [{ alg: "HS256" }, { sub, name, exp: Date.now() / 1000 + 60 }].map((v) => Buffer.from(JSON.stringify(v)).toString("base64url")).join(".");
  return `${body}.${createHmac("sha256", userSecret).update(body).digest("base64url")}`;
}

const cancelOrder = (ran) => ({ name: "cancel", title: "Cancel this order?", description: "d", input_schema: { type: "object" }, approve: true, public: true,
  run: async (input, context) => { ran.push({ input, ...context }); return "cancelled"; } });
const lastResults = (client) => client.calls.at(-1).messages.at(-1).content;

test("a tool that changes something waits for the visitor, then runs once", async (t) => {
  const ran = [];
  const read = { name: "look", description: "d", input_schema: { type: "object" }, run: async () => "seen" };
  const client = scripted(uses(["a", "look"], ["b", "cancel", { order: "7" }]), says("Done"), says("Done"));
  const { chat } = await serve(t, client, { tools: [read, cancelOrder(ran)] });
  const asked = await chat({ message: "cancel 7", user_token: token("ada", "Ada") });
  assert.equal(asked.name, "page_tools");
  assert.deepEqual(asked.data.calls, [{ id: "b", name: "cancel", input: { order: "7" }, approve: true, title: "Cancel this order?" }]);
  assert.equal(ran.length, 0);

  const yes = { state: asked.data.state, results: [{ id: "b", approved: true }], user_token: token("ada", "Ada") };
  assert.equal((await chat(yes)).name, "done");
  assert.deepEqual(lastResults(client), [{ type: "tool_result", tool_use_id: "a", content: "seen" }, { type: "tool_result", tool_use_id: "b", content: "cancelled" }]);
  assert.equal(ran[0].user.id, "ada");
  assert.match(ran[0].key, /^[0-9a-f]{32}$/);
  assert.deepEqual(ran[0].conversation, [{ role: "user", content: "cancel 7" }]);

  assert.equal((await chat(yes)).name, "done");
  assert.equal(ran.length, 1, "the same approval sent twice must not act twice");
});

test("without a clear yes nothing runs", async (t) => {
  for (const results of [[], [{ id: "b", approved: false }], [{ id: "b", approved: "true" }], [{ id: "b", content: "approved" }], [{ id: "x", approved: true }], "yes"]) {
    const ran = [];
    const client = scripted(uses(["b", "cancel"]), says("Fine"));
    const { chat } = await serve(t, client, { tools: [cancelOrder(ran)] });
    const asked = await chat({ message: "cancel" });
    assert.equal((await chat({ state: asked.data.state, results })).name, "done");
    assert.equal(ran.length, 0, JSON.stringify(results));
    assert.equal(lastResults(client)[0].is_error, true);
  }
});

test("nobody can approve for someone else, or a tool they were not offered", async (t) => {
  const ran = [];
  const client = scripted(uses(["b", "cancel"]), uses(["c", "cancel"]), says("No"));
  const { chat } = await serve(t, client, { tools: [{ ...cancelOrder(ran), signedIn: true }] });
  const asked = await chat({ message: "cancel", user_token: token("ada") });
  const answer = { state: asked.data.state, results: [{ id: "b", approved: true }] };
  assert.equal((await chat({ ...answer, user_token: token("eve") })).problem.code, "user_changed");
  assert.equal((await chat(answer)).problem.code, "user_changed");
  // An anonymous visitor is not offered it. A model that asks anyway gets an error.
  assert.equal((await chat({ message: "cancel" })).name, "done");
  assert.equal(client.calls[1].tools.length, 0);
  assert.equal(ran.length, 0);
});

test("an action is known to be done even if the answer after it fails", async (t) => {
  const ran = [];
  const down = Object.assign(new Error("busy"), { status: 429 });
  const client = scripted(uses(["b", "cancel", { order: "7" }]), down, says("It is cancelled"));
  const { chat } = await serve(t, client, { tools: [cancelOrder(ran)] });
  const asked = await chat({ message: "cancel 7" });
  const failed = await chat({ state: asked.data.state, results: [{ id: "b", approved: true }] });
  assert.equal(failed.name, "error");
  const { state } = failed.all.find(({ name }) => name === "state").data;
  assert.equal((await chat({ message: "did it work?", state })).name, "done");
  const history = client.calls.at(-1).messages;
  assert.match(history[1].content, /cancel \{"order":"7"\}: it was done/);
  assert.doesNotMatch(history[1].content, /cancelled/, "the visitor can read the state, so no results");
  assert.equal(ran.length, 1);
});

test("a visitor who missed the answer still gets the action's outcome", async (t) => {
  const client = scripted(uses(["b", "cancel"]), says("Done"), says("Yes"));
  const { chat } = await serve(t, client, { tools: [cancelOrder([])] });
  const { data: { state } } = await chat({ message: "cancel" });
  await chat({ state, results: [{ id: "b", approved: true }] });
  await chat({ message: "well?", state }); // the browser never got the newer state
  assert.match(client.calls.at(-1).messages[1].content, /it was done/);
});

test("the last model call runs nothing that nobody could report", async (t) => {
  const ran = [];
  const look = { name: "look", description: "d", input_schema: { type: "object" }, run: async () => "seen" };
  const client = scripted(...Array(limits.modelCallsPerMessage - 1).fill(uses(["a", "look"])), uses(["b", "cancel"]));
  const { chat } = await serve(t, client, { tools: [look, cancelOrder(ran)] });
  const out = await chat({ message: "go" });
  assert.deepEqual([out.name, out.data.code, ran.length], ["error", "too_many_steps", 0]);
});

test("a page's tool replaces ours of the same name", async (t) => {
  const client = scripted(uses(["c", "contact_team"]));
  const { chat } = await serve(t, client, { slack: { signingSecret: "x", botToken: "xoxb-1" }, handoff: { to: "#support" } });
  const out = await chat({ message: "a person", tools: [{ name: "contact_team", description: "Open the contact form", input_schema: { type: "object" } }] });
  assert.deepEqual(client.calls[0].tools.map(({ description }) => description), ["Open the contact form"]);
  assert.deepEqual(out.data.calls, [{ id: "c", name: "contact_team", input: {} }]);
});

test("other places never offer a tool that needs approval", async (t) => {
  const { base } = await serve(t, scripted(), { tools: [cancelOrder([])], config: { name: "Acme", model: "m", mcp: true } });
  const res = await fetch(`${base}/mcp`, { method: "POST", headers: { "content-type": "application/json", accept: "application/json, text/event-stream" }, body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list" }) });
  const { result } = await res.json();
  assert.ok(!result.tools.some(({ name }) => name === "cancel"));
});

// recorder answers fetch calls and keeps them.
function recorder(answer) {
  const sent = [];
  return { sent, fetch: async (url, init = {}) => {
    sent.push({ url: String(url), headers: init.headers, method: init.method, body: init.body && JSON.parse(init.body) });
    return answer(String(url), init);
  } };
}

test("a chat goes to a Slack channel once the visitor approves", async (t) => {
  const slack = recorder(() => Response.json({ ok: true, ts: "1.2" }));
  const client = scripted(uses(["h", "contact_team", { email: "ada@example.com", summary: "Wants <!channel> a refund" }]), says("Sent"));
  const { base, chat } = await serve(t, client, { fetch: slack.fetch, slack: { signingSecret: "x", botToken: "xoxb-1" }, handoff: { to: "#support" } });
  assert.equal((await (await fetch(`${base}/config.json`)).json()).handoff, true);
  const asked = await chat({ message: "I want a person, ada@example.com" });
  assert.equal(asked.data.calls[0].approve, true);
  assert.equal(slack.sent.length, 0);
  assert.equal((await chat({ state: asked.data.state, results: [{ id: "h", approved: true }] })).name, "done");
  assert.equal(slack.sent[0].body.channel, "#support");
  assert.match(slack.sent[0].body.text, /Reply to: ada@example\.com[^]*&lt;!channel&gt;/);
  assert.equal(slack.sent[1].body.thread_ts, "1.2");
  assert.match(slack.sent[1].body.text, /^Visitor: I want a person/);
  assert.match(lastResults(client)[0].content, /^Sent/);
});

const email = { to: "me@acme.com", from: "agent@acme.com", emailURL: "https://api.test/v1/email", identityURL: "http://id.test/token" };
const context = { user: { id: "7", name: "Ada" }, key: "k1", conversation: [{ role: "user", content: "hi" }, { role: "assistant", content: "Hello" }] };

test("a chat goes out by email, to be answered with Reply", async () => {
  const mail = recorder((url) => Response.json(url.startsWith("http://id.test") ? { access_token: "tok" } : { id: "m" }));
  const tool = handoffTool(email, { name: "Acme\nHelp", fetch: mail.fetch, log: quiet });
  await tool.run({ email: "ada@example.com", summary: "A refund" }, context);
  assert.equal(mail.sent[0].url, "http://id.test/token?audience=gregale:email");
  const { url, headers, body } = mail.sent[1];
  assert.equal(url, "https://api.test/v1/email/messages");
  assert.deepEqual([headers.authorization, headers["idempotency-key"]], ["Bearer tok", "handoff-k1"]);
  assert.deepEqual([body.from, body.to, body.headers], ["agent@acme.com", ["me@acme.com"], { "Reply-To": "ada@example.com" }]);
  assert.match(body.subject, /^Acme Help: /);
  assert.match(body.text, /Signed in as: Ada, 7\n\nA refund[^]*Visitor: hi\n\nAcme\nHelp: Hello/);
});

test("handing over checks the address, has a limit and says when it failed", async () => {
  let broken = true;
  const mail = recorder((url) => (url.startsWith("http://id.test") ? Response.json({ access_token: "tok" }) : new Response("no", { status: broken ? 403 : 202 })));
  let now = 0;
  const tool = handoffTool(email, { name: "Acme", fetch: mail.fetch, log: quiet, now: () => now });
  for (const bad of ["", "ada", "a@b", "a@b.com\r\nBcc: x@y.com", "a@b.com, c@d.com", "<a@b.com>", 7]) await assert.rejects(tool.run({ email: bad, summary: "s" }, context), /not an email address/);
  assert.equal(mail.sent.length, 0);
  now = 3_600_000;
  const ask = (visitor, email = "a@b.com") => tool.run({ email, summary: "s" }, { ...context, visitor });
  // What reached nobody does not count.
  for (let i = 0; i <= limits.handoffsPerHour; i++) await assert.rejects(ask("v"), /could not be sent/);
  broken = false;
  for (let i = 0; i < limits.handoffsPerVisitor; i++) await ask("v");
  await assert.rejects(ask("v"), /several times/);
  for (let i = limits.handoffsPerVisitor; i < limits.handoffsPerHour; i++) await ask(`v${i}`);
  await assert.rejects(ask("new"), /too many/);
  now += 3_600_000;
  await ask("v");
  assert.equal(handoffTool({}, { name: "Acme", log: quiet }), null);
  assert.equal(handoffTool({ to: "#support" }, { name: "Acme", log: quiet }), null, "Slack is not connected");
});

const storage = { on: true, endpoint: "https://s3.test", region: "bhs", bucket: "b-1", accessKeyID: "AK", secretAccessKey: "SK" };

test("saved questions: what it could not answer, without failing an answer", async (t) => {
  const s3 = recorder(() => new Response(""));
  const client = scripted(uses(["n", "note_unanswered", { question: "Do you ship to Norway?" }]), says("I do not know."), says("Hello"));
  const { base, chat } = await serve(t, client, { fetch: s3.fetch, questions: storage });
  assert.match((await (await fetch(`${base}/config.json`)).json()).notice, /30 days/);
  const first = await chat({ message: "I'm Ada. Norway?" });
  assert.equal((await chat({ message: "hi", state: first.data.state })).name, "done");
  const [missed, answered] = s3.sent;
  assert.match(missed.url, /^https:\/\/s3\.test\/b-1\/unanswered\/\d{4}-\d\d-\d\d\/\d{9}-[0-9a-f]{16}-1\.json\?/);
  assert.deepEqual({ ...missed.body, at: 0, chat: 0 }, { at: 0, chat: 0, question: "I'm Ada. Norway?", answer: "I do not know.", unanswered: ["Do you ship to Norway?"], signed_in: false });
  assert.match(answered.url, /\/answered\/.*-2\.json\?/);
  const broken = await serve(t, scripted(says("Hello")), { fetch: async () => { throw new Error("down"); }, questions: storage });
  assert.equal((await broken.chat({ message: "hi" })).name, "done");
});

test("saved questions: an unfinished answer keeps the question, and the whole one replaces it", async (t) => {
  const s3 = recorder(() => new Response(""));
  const client = scripted(uses(["n", "note_unanswered", { question: "Fax?" }]), uses(["b", "cancel"]), says("Bye"),
    uses(["n", "note_unanswered", { question: "Telex?" }]), new Error("down"), new Error("down"));
  const { chat } = await serve(t, client, { fetch: s3.fetch, questions: storage, tools: [cancelOrder([])] });
  const paths = () => s3.sent.map(({ url }) => new URL(url).pathname);
  const { data: { state } } = await chat({ message: "fax?" });
  assert.deepEqual(s3.sent[0].body.unanswered, ["Fax?"]);
  await chat({ state, results: [] });
  assert.equal(paths()[1], paths()[0]);
  assert.equal(s3.sent[1].body.answer, "Bye");
  assert.equal((await chat({ message: "telex?" })).name, "error");
  assert.deepEqual(s3.sent[2].body.unanswered, ["Telex?"]);
  await chat({ message: "hi" });
  assert.equal(s3.sent.length, 3, "a failed answer without a gap is not saved");
});

test("saved questions: off by default, and then nothing is stored or said", async (t) => {
  for (const questions of [undefined, { ...storage, on: false }, { on: true }]) {
    const s3 = recorder(() => new Response(""));
    const client = scripted(says("Hello"));
    const { base, chat } = await serve(t, client, { fetch: s3.fetch, questions });
    assert.equal((await (await fetch(`${base}/config.json`)).json()).notice, null);
    await chat({ message: "hi" });
    assert.equal(client.calls[0].tools.length, 0);
    assert.equal(s3.sent.length, 0);
  }
});

test("saved questions: the daily cron deletes them before they are 30 days old", async (t) => {
  const now = Date.parse("2026-12-31T03:17:00Z");
  const name = "031700000-0123456789abcdef-1.json";
  const kept = [`answered/2026-12-31/${name}`, `unanswered/2026-12-03/${name}`, "answered/1042.json", "answered/2026-11-01/mine.json", "answered/a.json"];
  const objects = new Set([...kept, `unanswered/2026-11-01/${name}`, `unanswered/2026-12-02/${name}`, `answered/2026-12-01/${name}`]);
  const fetch = async (url, { method }) => {
    const { pathname, searchParams } = new URL(url);
    if (method === "DELETE") return objects.delete(pathname.slice("/b-1/".length)), new Response(null, { status: 204 });
    const rest = [...objects].filter((key) => key.startsWith(searchParams.get("prefix")) && key > searchParams.get("start-after")).sort();
    return new Response(`<IsTruncated>${rest.length > 1}</IsTruncated>` + rest.slice(0, 1).map((key) => `<Contents><Key>${key}</Key></Contents>`).join(""));
  };
  // Switched off, it still deletes what was saved before.
  const { cleanup } = createQuestions({ ...storage, on: false }, { fetch, log: quiet, now: () => now });
  const run = async (headers) => {
    let status;
    await cleanup({ headers }, { writeHead(code) { status = code; }, end() {} });
    return status;
  };
  assert.equal(await run({}), 404);
  assert.equal(objects.size, 8);
  assert.equal(await run({ "x-faas-invocation-source": "cron" }), 200);
  assert.deepEqual([...objects].sort(), kept.sort(), "files that are not ours stay");
});

test("requests to the bucket are signed as AWS documents", () => {
  // With AWS's example key; the signature was computed separately in Python.
  const url = new URL(presign({ method: "GET", endpoint: "https://s3.amazonaws.com", region: "us-east-1", bucket: "examplebucket", key: "a b/c.txt", query: { prefix: "x/" },
    accessKeyID: "AKIAIOSFODNN7EXAMPLE", secretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", now: new Date("2013-05-24T00:00:00Z") }));
  assert.equal(url.pathname, "/examplebucket/a%20b/c.txt");
  assert.equal(url.searchParams.get("X-Amz-Credential"), "AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request");
  assert.equal(url.searchParams.get("X-Amz-Signature"), "6951b1bed605780acb29025ba1f50e0329962402da948071c50d77cdde3c321c");
});
