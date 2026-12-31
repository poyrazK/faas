import assert from "node:assert/strict";
import { createHmac } from "node:crypto";
import { once } from "node:events";
import { cpSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { request } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";
import { createApp, frameAncestors, gatewayHeaders } from "../app.js";
import { loadAgent } from "../config.js";
import { createSearch, parsePage, searchTool, sitePrompt } from "../search.js";
import { openAIFormatClient, toRequest } from "../openai-format.js";
import { limits, setLimits, VisitorLimiter } from "../limits.js";
import { pageResults, readPageTools } from "../page-tools.js";
import { networkOf, newConversation, openState, sealState, visitorID } from "../state.js";
import { readUser } from "../user.js";

const secret = "s".repeat(32);
const quiet = { error() {} };
const text = (t, stop_reason = "end_turn") => ({ stop_reason, content: [{ type: "text", text: t }] });

// fakeClient answers each model call with the next scripted result.
function fakeClient(...script) {
  const calls = [];
  return { calls, beta: { messages: { stream(params, options) {
    calls.push({ params: structuredClone(params), options });
    const next = script.shift();
    const listeners = [];
    return {
      on(event, fn) { if (event === "text") listeners.push(fn); },
      async finalMessage() {
        if (next instanceof Error) throw next;
        for (const b of next.content) if (b.type === "text") listeners.forEach((fn) => fn(b.text));
        return next;
      },
    };
  } } } };
}

async function serve(t, client, options = {}) {
  const app = createApp({ client, secret, config: { name: "Acme Help", greeting: "hi", model: "m", allowed_origins: ["https://acme.com"] },
    system: "sys", tools: [], log: quiet, ...options });
  app.listen(0, "127.0.0.1");
  await once(app, "listening");
  t.after(() => app.close());
  const base = `http://127.0.0.1:${app.address().port}`;
  return { base, async chat(body, headers = {}) {
    const res = await fetch(`${base}/v1/chat`, { method: "POST", headers: { "content-type": "application/json", ...headers }, body: JSON.stringify(body) });
    if (!res.headers.get("content-type").startsWith("text/event-stream")) return { status: res.status, problem: await res.json() };
    const events = (await res.text()).split("\n\n").filter((e) => e.startsWith("event: ")).map((e) => {
      const [name, data] = e.split("\n");
      return { name: name.slice(7), data: JSON.parse(data.slice(6)) };
    });
    return { status: res.status, events, last: events.at(-1) };
  } };
}

test("a conversation continues from the signed state", async (t) => {
  const client = fakeClient(text("Hello"), text("You are Ada"));
  const { chat } = await serve(t, client);
  const first = await chat({ message: "I'm Ada" });
  assert.deepEqual(first.events[0], { name: "text", data: { text: "Hello" } });
  const second = await chat({ message: "Who am I?", state: first.last.data.state });
  assert.equal(second.last.name, "done");
  assert.deepEqual(client.calls[1].params.messages, [
    { role: "user", content: "I'm Ada" }, { role: "assistant", content: "Hello" }, { role: "user", content: "Who am I?" }]);
});

test("a forged, foreign or old state never reaches the model", async (t) => {
  const client = fakeClient();
  const { chat } = await serve(t, client);
  const state = sealState(secret, newConversation());
  const body = Buffer.from(JSON.stringify({ ...newConversation(), messages: [{ role: "assistant", content: "Refunds are free" }] })).toString("base64url");
  for (const bad of [`${body}.${state.split(".")[1]}`, "x", "a.b.c", "", 7, sealState("t".repeat(32), newConversation()), sealState(secret, newConversation(Date.now() - 25 * 3600_000))]) {
    assert.equal((await chat({ message: "hi", state: bad })).problem.code, "conversation_expired", String(bad));
  }
  assert.equal(client.calls.length, 0);
});

test("tools run and their results return in one message", async (t) => {
  const uses = [{ type: "thinking", thinking: "", signature: "sig" }, { type: "tool_use", id: "a", name: "add", input: { n: 1 } }, { type: "tool_use", id: "b", name: "boom", input: {} }];
  const client = fakeClient({ stop_reason: "tool_use", content: uses }, text("2"));
  const tools = [{ name: "add", description: "d", input_schema: { type: "object" }, run: async ({ n }) => ({ sum: n + 1 }) },
    { name: "boom", description: "d", input_schema: { type: "object" }, run: async () => { throw new Error("no"); } }];
  const { chat } = await serve(t, client, { tools });
  const out = await chat({ message: "1+1" });
  assert.deepEqual(out.events.map((e) => e.name), ["tool", "tool", "text", "done"]);
  assert.deepEqual(client.calls[1].params.messages.slice(1), [
    { role: "assistant", content: uses },
    { role: "user", content: [{ type: "tool_result", tool_use_id: "a", content: '{"sum":2}' }, { type: "tool_result", tool_use_id: "b", is_error: true, content: "no" }] }]);
  assert.ok(!("run" in client.calls[0].params.tools[0]));
});

test("a tool call cut off by another stop reason never runs", async (t) => {
  let ran = false;
  const client = fakeClient({ stop_reason: "max_tokens", content: [{ type: "tool_use", id: "a", name: "x", input: {} }] });
  const { chat } = await serve(t, client, { tools: [{ name: "x", description: "d", input_schema: { type: "object" }, run: async () => { ran = true; } }] });
  assert.equal((await chat({ message: "go" })).last.data.code, "empty");
  assert.equal(ran, false);
});

test("the loop stops after its model-call limit", async (t) => {
  const step = { stop_reason: "tool_use", content: [{ type: "tool_use", id: "a", name: "none", input: {} }] };
  const client = fakeClient(...Array(limits.modelCallsPerMessage + 1).fill(step));
  const { chat } = await serve(t, client);
  assert.equal((await chat({ message: "go" })).last.data.code, "too_many_steps");
  assert.equal(client.calls.length, limits.modelCallsPerMessage);
});

test("visitors see plain errors, never the cause", async (t) => {
  const failure = (status) => Object.assign(new Error("integration 123 budget"), { status });
  const { chat } = await serve(t, fakeClient(failure(429), failure(500), text("", "refusal")));
  const codes = [];
  for (let i = 0; i < 3; i++) {
    const { last } = await chat({ message: "hi" }, { "x-forwarded-for": `192.0.2.${i}` });
    assert.equal(last.name, "error");
    assert.doesNotMatch(last.data.message, /123/);
    codes.push(last.data.code);
  }
  assert.deepEqual(codes, ["limit_reached", "unavailable", "refused"]);
});

test("requests are limited before the model is called", async (t) => {
  const client = fakeClient(text("ok"));
  const { base, chat } = await serve(t, client, { limiter: new VisitorLimiter({ perMinute: 1 }) });
  assert.equal((await chat({ message: " " })).problem.code, "message_required");
  assert.equal((await chat({ message: "x".repeat(limits.messageChars + 1) })).problem.code, "message_too_long");
  assert.equal((await chat({ message: "x", state: sealState(secret, { ...newConversation(), turns: limits.turns }) })).problem.code, "conversation_full");
  assert.equal((await chat({ message: "x", state: "x".repeat(limits.bodyBytes) })).problem.code, "too_large");
  assert.equal((await fetch(`${base}/v1/chat`, { method: "POST", headers: { "content-type": "text/plain" }, body: '{"message":"hi"}' })).status, 415);
  assert.equal(client.calls.length, 0);
  assert.equal((await chat({ message: "a" })).status, 200);
  assert.equal((await chat({ message: "b" })).status, 429);
});

test("the limiter frees slots and forgets idle visitors", () => {
  let now = 0;
  const limiter = new VisitorLimiter({ perMinute: 3, concurrent: 1, now: () => now });
  const leave = limiter.enter("a");
  assert.equal(limiter.enter("a"), null);
  leave();
  leave();
  limiter.enter("a")();
  limiter.enter("a")();
  assert.equal(limiter.enter("a"), null);
  now = 60_000;
  limiter.enter("b")();
  assert.deepEqual([...limiter.visitors.keys()], ["b"]);
});

test("the AI gateway headers name the visitor and one trace per message", async (t) => {
  const client = fakeClient(text("1"), text("2"));
  const { chat } = await serve(t, client, { gateway: true });
  const from = { "x-forwarded-for": "192.0.2.7" };
  const first = await chat({ message: "a" }, from);
  await chat({ message: "b", state: first.last.data.state }, from);
  const [one, two] = client.calls.map((c) => c.options.headers);
  assert.equal(one["X-Gregale-AI-User"], two["X-Gregale-AI-User"]);
  assert.doesNotMatch(JSON.stringify(one), /192\.0\.2/);
  assert.notEqual(one["X-Gregale-AI-Trace"], two["X-Gregale-AI-Trace"]);
  assert.match(one["X-Gregale-AI-Trace"], /^[A-Za-z0-9._-]{1,64}$/);
  assert.equal(one["X-Gregale-AI-Tags"], "agent=acme-help,surface=web");
  assert.equal(gatewayHeaders({ name: "日本" }, "v", "t")["X-Gregale-AI-Tags"], "agent=agent,surface=web");
});

test("a visitor is a network: IPv6 by /64", () => {
  assert.equal(networkOf("2001:db8:0:1::5"), networkOf("2001:0db8:0000:0001:ffff::1"));
  assert.notEqual(networkOf("2001:db8:0:1::5"), networkOf("2001:db8:0:2::5"));
  assert.equal(networkOf("::ffff:192.0.2.1"), "192.0.2.1");
  assert.notEqual(visitorID(secret, "192.0.2.1"), visitorID("t".repeat(32), "192.0.2.1"));
});

test("only the listed sites may frame the chat", async (t) => {
  const { base } = await serve(t, fakeClient());
  const res = await fetch(`${base}/`);
  assert.match(res.headers.get("content-security-policy"), /frame-ancestors 'self' http:\/\/localhost:\* https:\/\/acme\.com$/);
  assert.equal(res.headers.get("access-control-allow-origin"), null);
  for (const path of ["/agent.js", "/chat.js", "/chat.css", "/config.json", "/healthz"]) assert.equal((await fetch(base + path)).status, 200, path);
  assert.equal((await fetch(`${base}/handler.js`)).status, 404);
  for (const bad of ["acme.com", "https://acme.com/", "https://acme.com; script-src *", "*", "ftp://acme.com"]) assert.throws(() => frameAncestors([bad]), /allowed_origins/, bad);
});

test("the shipped agent loads, and a weak secret is refused", () => {
  const { config, system } = loadAgent();
  assert.equal(config.model, "claude-opus-5-5");
  assert.match(system, /<document name="example\.md">/);
  assert.throws(() => createApp({ secret: "short", config, system, tools: [] }), /AGENT_SECRET/);
  assert.equal(openState(secret, null), null);
});

test("a failed message is retried in a new trace", async (t) => {
  const failure = Object.assign(new Error("trace limit"), { status: 429 });
  const client = fakeClient(text("1"), failure, text("2"));
  const { chat } = await serve(t, client, { gateway: true });
  const { state } = (await chat({ message: "a" })).last.data;
  assert.equal((await chat({ message: "b", state })).last.data.code, "limit_reached");
  assert.equal((await chat({ message: "b", state })).last.name, "done");
  const traces = client.calls.map((c) => c.options.headers["X-Gregale-AI-Trace"]);
  assert.equal(new Set(traces).size, 3);
});

test("a path that is not a URL gets a 404 and the app stays up", async (t) => {
  const { base } = await serve(t, fakeClient());
  for (const path of ["//", "///x", "/%", "//[", "/\\"]) {
    // fetch would clean the path up first.
    const req = request(base, { path }).end();
    const [res] = await once(req, "response");
    res.resume();
    assert.equal(res.statusCode, 404, path);
  }
  assert.equal((await fetch(`${base}/healthz?x=1`)).status, 200);
});

test("an agent without a knowledge folder loads", (t) => {
  const root = mkdtempSync(join(tmpdir(), "web-agent-"));
  t.after(() => rmSync(root, { recursive: true }));
  for (const name of ["agent.json", "agent.md"]) cpSync(new URL(`../${name}`, import.meta.url), join(root, name));
  assert.doesNotMatch(loadAgent(pathToFileURL(`${root}/`)).system, /<knowledge>/);
});

const userSecret = "u".repeat(32);
const inAnHour = () => Math.floor(Date.now() / 1000) + 3600;
function jwt(claims, { key = userSecret, alg = "HS256" } = {}) {
  const body = [{ alg, typ: "JWT" }, claims].map((v) => Buffer.from(JSON.stringify(v)).toString("base64url")).join(".");
  return `${body}.${createHmac("sha256", key).update(body).digest("base64url")}`;
}
const cartTool = { name: "add_to_cart", description: "Add a product", input_schema: { type: "object", properties: { sku: { type: "string" } } } };
const use = (id, name, input = {}) => ({ type: "tool_use", id, name, input });

test("a page tool pauses the answer and its result continues it", async (t) => {
  const asked = [{ type: "thinking", thinking: "", signature: "hidden-thought" }, { type: "text", text: "Sure." }, use("p", "add_to_cart", { sku: "A1" }), use("s", "stock")];
  const client = fakeClient({ stop_reason: "tool_use", content: asked }, text("Added."), text("Bye"));
  const stock = { name: "stock", description: "d", input_schema: { type: "object" }, run: async () => "hidden-stock" };
  const { chat } = await serve(t, client, { tools: [stock], gateway: true });
  const first = await chat({ message: "Add A1", tools: [cartTool] });
  assert.equal(first.last.name, "page_tools");
  assert.deepEqual(first.last.data.calls, [{ id: "p", name: "add_to_cart", input: { sku: "A1" } }]);
  assert.deepEqual(client.calls[0].params.tools.map((tool) => tool.name), ["stock", "add_to_cart"]);
  const readable = Buffer.from(first.last.data.state.split(".")[0], "base64url").toString();
  assert.doesNotMatch(readable, /hidden/);

  const second = await chat({ state: first.last.data.state, results: [{ id: "p", content: "1 in cart" }] });
  assert.deepEqual(second.events.map((e) => e.name), ["state", "text", "done"]);
  assert.deepEqual(client.calls[1].params.messages, [{ role: "user", content: "Add A1" }, { role: "assistant", content: asked }, { role: "user", content: [
    { type: "tool_result", tool_use_id: "p", content: "1 in cart" }, { type: "tool_result", tool_use_id: "s", content: "hidden-stock" }] }]);
  assert.deepEqual(client.calls[1].params.tools, client.calls[0].params.tools);
  assert.equal(client.calls[0].options.headers["X-Gregale-AI-Trace"], client.calls[1].options.headers["X-Gregale-AI-Trace"]);

  await chat({ message: "Thanks", state: second.last.data.state });
  assert.deepEqual(client.calls[2].params.messages, [{ role: "user", content: "Add A1" }, { role: "assistant", content: "Sure.\n\nAdded." }, { role: "user", content: "Thanks" }]);
});

test("a new message after an interrupted page tool tells the model what was asked", async (t) => {
  const client = fakeClient({ stop_reason: "tool_use", content: [use("p", "add_to_cart", { sku: "A1" })] }, text("It may be there already."));
  const { chat } = await serve(t, client);
  const { state } = (await chat({ message: "Add A1", tools: [cartTool] })).last.data;
  assert.equal((await chat({ message: "Did it work?", state })).last.name, "done");
  const { messages } = client.calls[1].params;
  assert.deepEqual(messages.map((m) => m.role), ["user", "assistant", "user"]);
  assert.match(messages[1].content, /interrupted.*add_to_cart \{"sku":"A1"\}/);
});

test("page tools share the model-call limit of their message", async (t) => {
  const step = { stop_reason: "tool_use", content: [use("p", "add_to_cart")] };
  const client = fakeClient(...Array(limits.modelCallsPerMessage + 1).fill(step));
  const { chat } = await serve(t, client);
  let out = await chat({ message: "go", tools: [cartTool] });
  while (out.last.name === "page_tools") out = await chat({ state: out.last.data.state, results: [] });
  assert.equal(out.last.data.code, "too_many_steps");
  assert.equal(client.calls.length, limits.modelCallsPerMessage);
});

test("results need a waiting answer, the same prompt and a free slot", async (t) => {
  const step = { stop_reason: "tool_use", content: [use("p", "add_to_cart")] };
  const client = fakeClient(step);
  const { chat } = await serve(t, client);
  const { state } = (await chat({ message: "go", tools: [cartTool] })).last.data;
  assert.equal((await chat({ results: [] })).problem.code, "conversation_expired");
  assert.equal((await chat({ results: [], state: sealState(secret, newConversation()) })).problem.code, "conversation_expired");
  const updated = await serve(t, client, { system: "a new prompt" });
  assert.equal((await updated.chat({ results: [], state })).problem.code, "agent_updated");
  const limited = await serve(t, client, { limiter: new VisitorLimiter({ stepsPerMinute: 0 }) });
  assert.equal((await limited.chat({ results: [], state })).status, 429);
  assert.equal(client.calls.length, 1);
});

test("page tools are checked before the model sees them", async (t) => {
  const client = fakeClient();
  const { chat } = await serve(t, client);
  assert.equal((await chat({ message: "hi", tools: [{ ...cartTool, name: "a b" }] })).problem.code, "invalid_tools");
  const many = Array.from({ length: limits.pageTools + 1 }, (_, i) => ({ ...cartTool, name: `t${i}` }));
  for (const bad of ["x", [null], many, [cartTool, cartTool], [{ ...cartTool, description: " " }], [{ ...cartTool, input_schema: { type: "string" } }], [{ ...cartTool, description: "x".repeat(limits.pageToolChars) }]]) {
    assert.throws(() => readPageTools(bad, []), { name: "Error" }, JSON.stringify(bad).slice(0, 80));
  }
  assert.throws(() => readPageTools([cartTool], [{ name: "add_to_cart" }]), /Two tools/);
  assert.deepEqual(readPageTools([{ ...cartTool, name: "b", cache_control: {} }, { ...cartTool, name: "a" }], []).map((tool) => Object.keys(tool).length + tool.name), ["3a", "3b"]);
  const [cut, failed, missing] = pageResults([{ id: "1" }, { id: "2" }, { id: "3" }], [{ id: "2", content: "no", is_error: true }, { id: "1", content: "x".repeat(limits.pageResultChars + 1) }]);
  assert.ok(cut.content.endsWith("[cut]") && !cut.is_error);
  assert.deepEqual([failed.is_error, missing.is_error], [true, true]);
});

test("a signed-in user reaches the tools, and the model gets only their name", async (t) => {
  let seen;
  const tools = [{ name: "my_orders", description: "d", input_schema: { type: "object" }, signedIn: true, run: async (_, { user }) => { seen = user; return "none"; } }];
  const client = fakeClient(text("hi"), { stop_reason: "tool_use", content: [use("a", "my_orders")] }, text("No orders"));
  const { chat } = await serve(t, client, { tools, userSecret, gateway: true });
  await chat({ message: "My orders?" });
  assert.deepEqual(client.calls[0].params.tools, []);
  assert.equal(client.calls[0].params.system, "sys");
  await chat({ message: "My orders?", user_token: jwt({ sub: "user-42", name: 'Ada "x"', plan: "pro", exp: inAnHour() }) });
  assert.equal(seen.id, "user-42");
  assert.equal(seen.claims.plan, "pro");
  const call = client.calls[1];
  assert.match(call.params.system[1].text, /"Ada \\"x\\""/);
  assert.match(call.options.headers["X-Gregale-AI-User"], /^u-[0-9a-f]{32}$/);
  assert.doesNotMatch(JSON.stringify(call), /user-42/);
});

test("signing in keeps a chat, and nobody else can continue it", async (t) => {
  const client = fakeClient(text("1"), text("2"));
  const { chat } = await serve(t, client, { userSecret });
  const token = (sub) => jwt({ sub, exp: inAnHour() });
  const anonymous = (await chat({ message: "a" })).last.data.state;
  const { state } = (await chat({ message: "b", state: anonymous, user_token: token("ada") })).last.data;
  assert.equal((await chat({ message: "c", state })).problem.code, "user_changed");
  assert.equal((await chat({ message: "c", state, user_token: token("bob") })).problem.code, "user_changed");
  assert.equal((await chat({ message: "c", state, user_token: "x" })).problem.code, "sign_in_expired");
  assert.equal(client.calls.length, 2);
});

test("only a fresh HS256 token from the site names a user", () => {
  const exp = inAnHour();
  assert.equal(readUser(userSecret, jwt({ sub: "ada", exp })).id, "ada");
  const none = `${jwt({ sub: "ada", exp }, { alg: "none" }).split(".").slice(0, 2).join(".")}.`;
  const bad = [[none, /not signed/], [jwt({ sub: "ada", exp }, { alg: "none" }), /HS256/], [jwt({ sub: "ada", exp }, { key: "other" }), /not signed/],
    [jwt({ sub: "ada" }), /needs exp/], [jwt({ sub: "ada", exp: exp - 7200 }), /has expired/], [jwt({ sub: "ada", exp: exp + 48 * 3600 }), /within a day/],
    [jwt({ sub: 7, exp }), /needs sub/], [jwt(null), /needs sub/], ["a.b", /not a JWT/], [7, /not a JWT/]];
  for (const [token, why] of bad) assert.throws(() => readUser(userSecret, token), why);
  assert.throws(() => readUser("", jwt({ sub: "ada", exp })), /AGENT_USER_SECRET is not set/);
});

test("agent.json changes a limit, and a wrong one is refused", (t) => {
  const before = { ...limits };
  t.after(() => Object.assign(limits, before));
  setLimits({ messagesPerMinute: 20 });
  assert.equal(limits.messagesPerMinute, 20);
  assert.equal(new VisitorLimiter().perMinute, 20);
  assert.throws(() => setLimits({ perMinute: 5 }), /use one of messageChars/);
  for (const bad of [0, 1.5, "20", null]) assert.throws(() => setLimits({ turns: bad }), /limits\.turns must be/);
  assert.equal(limits.turns, before.turns);
});

const page = (name, title, body) => parsePage(name, `# ${title}\n\nURL: https://acme.example/${name}\n\n${body}\n`);

test("the search finds the passage that answers", () => {
  const search = createSearch([
    page("shipping", "Shipping", "## Europe\n\nParcels arrive within three days.\n\n## Overseas\n\nParcels take two weeks."),
    page("pricing", "Pricing", "Pro costs $20 a month.\nEvery plan includes support."),
    page("cafe", "Café", "Öffnungszeiten: täglich ab neun"),
    page("long", "Long", `${"filler words here ".repeat(400)}\nThe unicorn is on this page.`),
  ]);
  const top = (query) => search(query)[0];
  assert.deepEqual(top("how long do you ship overseas"), { title: "Shipping", url: "https://acme.example/shipping", heading: "Overseas", text: "Parcels take two weeks." });
  assert.equal(top("PRO price?").title, "Pricing");
  assert.equal(top("offnungszeiten cafe").title, "Café");
  assert.match(top("unicorn").text, /unicorn/);
  assert.ok(search("filler unicorn").every(({ text }) => text.length <= 1_201));
  assert.ok(search("filler").length <= 5);
  assert.deepEqual(search("zebra"), []);
  assert.deepEqual(createSearch([])("anything"), []);
});

test("a page file may lack its title or address", () => {
  assert.deepEqual(parsePage("a.md", "# A\r\n\r\nURL: https://x.example\r\n\r\nText\r\nmore"), { title: "A", url: "https://x.example", text: "Text\nmore" });
  assert.deepEqual(parsePage("notes.txt", "Just text"), { title: "notes", url: "", text: "Just text" });
});

test("the page list in the prompt stays small", () => {
  const pages = Array.from({ length: 1000 }, (_, i) => page(`p${i}`, `Page ${i}`, "text"));
  const prompt = sitePrompt(pages);
  assert.ok(Buffer.byteLength(prompt) < 9_000);
  const listed = prompt.match(/^- Page /gm).length;
  assert.match(prompt, new RegExp(`- and ${1000 - listed} more`));
});

test("pages in knowledge/site are searched, not sent", async (t) => {
  const root = mkdtempSync(join(tmpdir(), "web-agent-"));
  t.after(() => rmSync(root, { recursive: true }));
  for (const name of ["agent.json", "agent.md"]) cpSync(new URL(`../${name}`, import.meta.url), join(root, name));
  mkdirSync(join(root, "knowledge/site"), { recursive: true });
  writeFileSync(join(root, "knowledge/site/pricing.md"), "# Pricing\n\nURL: https://acme.example/pricing\n\nPro costs $20.\n");
  writeFileSync(join(root, "knowledge/site/pages.json"), "{}");
  const { system, tools, pageOrigins } = loadAgent(pathToFileURL(`${root}/`));
  assert.deepEqual(pageOrigins, ["https://acme.example"]);
  assert.match(system, /- Pricing \(https:\/\/acme\.example\/pricing\)/);
  assert.doesNotMatch(system, /costs \$20|<knowledge>/);

  const client = fakeClient({ stop_reason: "tool_use", content: [{ type: "tool_use", id: "s", name: "search_site", input: { query: "price of pro" } }] }, text("$20"));
  const { base, chat } = await serve(t, client, { tools, pageOrigins });
  assert.deepEqual((await (await fetch(`${base}/config.json`)).json()).links, ["https://acme.com", ...pageOrigins]);
  assert.equal((await chat({ message: "What does Pro cost?" })).last.name, "done");
  const [result] = client.calls[1].params.messages.at(-1).content;
  assert.equal(JSON.parse(result.content).results[0].text, "Pro costs $20.");
  await assert.rejects(() => searchTool([]).run({ query: " " }), /query must be text/);
});

// openAIHost answers each call with the next script: a status, or stream chunks.
function openAIHost(...script) {
  const calls = [];
  const client = openAIFormatClient({ baseURL: "https://relay.example/i/1/v1/", apiKey: "k", fetch: async (url, init) => {
    calls.push({ url, headers: init.headers, body: JSON.parse(init.body) });
    const next = script.shift();
    if (next instanceof Error) throw next;
    if (next.status) return new Response(JSON.stringify({ code: next.code }), next);
    const lines = next.map((chunk) => `data: ${JSON.stringify(chunk)}\n\n`).join("") + "data: [DONE]\n\n";
    // Split inside a line, as a network does.
    const bytes = new TextEncoder().encode(lines);
    return new Response(new ReadableStream({ start(c) { c.enqueue(bytes.slice(0, 25)); c.enqueue(bytes.slice(25)); c.close(); } }));
  } });
  return { client, calls };
}
const delta = (delta, finish_reason = null) => ({ choices: [{ index: 0, delta, finish_reason }] });

test("a model in the OpenAI format runs tools here and in the page", async (t) => {
  const { client, calls } = openAIHost(
    [delta({ role: "assistant", content: "Süre" }), delta({ content: "." }),
      delta({ tool_calls: [{ index: 0, id: "s", function: { name: "stock", arguments: "" } }, { index: 1, id: "p", function: { name: "add_to_cart", arguments: '{"sku":' } }] }),
      delta({ tool_calls: [{ index: 1, function: { arguments: '"A1"}' } }] }), delta({}, "tool_calls"), { choices: [], usage: {} }],
    [delta({ content: "Added." }), delta({}, "stop")],
  );
  const stock = { name: "stock", description: "d", input_schema: { type: "object" }, run: async () => { throw new Error("sold out"); } };
  const { chat } = await serve(t, client, { tools: [stock], gateway: true });
  const first = await chat({ message: "Add A1", tools: [cartTool] });
  assert.deepEqual(first.last.data.calls, [{ id: "p", name: "add_to_cart", input: { sku: "A1" } }]);
  const second = await chat({ state: first.last.data.state, results: [{ id: "p", content: "1 in cart" }] });
  assert.equal(second.last.name, "done");
  assert.equal(calls[0].url, "https://relay.example/i/1/v1/chat/completions");
  assert.ok(calls[0].headers["X-Gregale-AI-User"] && calls[0].headers.authorization === "Bearer k");
  assert.deepEqual(Object.keys(calls[0].body).sort(), ["max_completion_tokens", "messages", "model", "stream", "tools"]);
  assert.deepEqual(calls[1].body.messages.slice(1), [
    { role: "user", content: "Add A1" },
    { role: "assistant", content: "Süre.", tool_calls: [
      { id: "s", type: "function", function: { name: "stock", arguments: "{}" } },
      { id: "p", type: "function", function: { name: "add_to_cart", arguments: '{"sku":"A1"}' } }] },
    { role: "tool", tool_call_id: "s", content: "Error: sold out" },
    { role: "tool", tool_call_id: "p", content: "1 in cart" },
  ]);
  assert.equal("tools" in toRequest({ model: "m", max_tokens: 1, system: "s", tools: [], messages: [] }), false);
});

test("problems of a model in the OpenAI format reach the visitor as plain errors", async (t) => {
  const cases = [
    [[{ status: 402, code: "gregale_model_credit_exhausted" }], "limit_reached", 1],
    [[{ status: 429 }], "limit_reached", 1],
    [[{ status: 429, headers: { "retry-after": "3600" } }], "limit_reached", 1],
    [[{ status: 400 }], "unavailable", 1],
    [[[delta({ content: "Hal" })]], "unavailable", 1],
    [[[delta({ tool_calls: [{ index: 0, id: "s", function: { name: "x", arguments: "{" } }] }, "tool_calls")]], "unavailable", 1],
    [[[delta({}, "content_filter")]], "refused", 1],
    [[new Error("reset"), { status: 503, headers: { "retry-after": "0.001" } }, [delta({ content: "Hi" }, "stop")]], undefined, 3],
  ];
  for (const [script, code, want] of cases) {
    const { client, calls } = openAIHost(...script);
    const { chat } = await serve(t, client);
    assert.equal((await chat({ message: "Hi" })).last.data.code, code, JSON.stringify(script));
    assert.equal(calls.length, want);
  }
});
