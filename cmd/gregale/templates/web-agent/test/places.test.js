// The agent in Slack, in Discord and over MCP.
import assert from "node:assert/strict";
import { createHmac, generateKeyPairSync, sign } from "node:crypto";
import { once } from "node:events";
import { test } from "node:test";
import { recent, split } from "../answer.js";
import { createApp } from "../app.js";
import { clean, pieces } from "../slack.js";

const secret = "s".repeat(32);
const signingSecret = "slack-signing-secret";
const quiet = { error() {} };
const text = (t) => ({ stop_reason: "end_turn", content: [{ type: "text", text: t }] });

function fakeClient(...script) {
  const calls = [];
  return { calls, beta: { messages: { stream(params, options) {
    calls.push({ params: structuredClone(params), options });
    const next = script.shift();
    return {
      on(event, fn) { if (event === "text" && !(next instanceof Error)) next.content.forEach((b) => b.type === "text" && fn(b.text)); },
      async finalMessage() { if (next instanceof Error) throw next; return next; },
    };
  } } } };
}

// serve runs the app. Requests to itself are real; others go to outside.
async function serve(t, client, outside, options = {}) {
  const sent = [];
  const waiting = [];
  const fetchFake = async (url, init) => {
    if (url.startsWith("http://127.0.0.1")) return options.noWork ? new Response("", { status: 502 }) : fetch(url, init);
    const body = init.body instanceof URLSearchParams ? Object.fromEntries(init.body) : JSON.parse(init.body);
    const call = { url, method: init.method, body, headers: init.headers };
    sent.push(call);
    waiting.splice(0).forEach((wake) => wake());
    const out = outside?.(call) ?? {};
    return out instanceof Response ? out : Response.json(out);
  };
  const app = createApp({ client, secret, config: { name: "Acme Help", model: "m", ...options.config }, system: "sys", tools: options.tools ?? [], docs: options.docs,
    slack: options.slack ?? { signingSecret, botToken: "xoxb-1" }, discord: options.discord, gateway: true, log: quiet, fetch: fetchFake });
  app.listen(0, "127.0.0.1");
  await once(app, "listening");
  t.after(() => (app.closeAllConnections(), app.close()));
  const base = `http://127.0.0.1:${app.address().port}`;
  return { base, sent, async until(count) {
    while (sent.length < count) await new Promise((wake) => waiting.push(wake));
    return sent;
  } };
}

let events = 0;
function slackRequest(base, event, { headers = {}, key = signingSecret, at = Math.floor(Date.now() / 1000), ...rest } = {}) {
  const body = JSON.stringify({ type: "event_callback", team_id: "T1", event_id: `Ev${++events}`, event, ...rest });
  return fetch(`${base}/slack/events`, { method: "POST", body, headers: { "content-type": "application/json", "x-slack-request-timestamp": String(at),
    "x-slack-signature": `v0=${createHmac("sha256", key).update(`v0:${at}:${body}`).digest("hex")}`, ...headers } });
}

// slack plays the Slack API over one conversation.
const slack = (messages = []) => ({ url }) => ({
  "auth.test": { ok: true, user_id: "UBOT", bot_id: "B1" },
  "conversations.replies": { ok: true, messages },
  "conversations.history": { ok: true, messages: [...messages].reverse() },
  "chat.postMessage": { ok: true, ts: "99.1" },
  "chat.update": { ok: true },
}[url.split("/").at(-1)]);
const method = ({ url }) => url.split("/").at(-1);
const mention = { type: "app_mention", user: "U1", channel: "C1", ts: "10.0", text: "<@UBOT> do you ship to <http://acme.com|acme.com>?" };

test("Slack: a mention is answered in its thread, which is the memory", async (t) => {
  const client = fakeClient(text("Yes & <!channel> soon"));
  const { base, until } = await serve(t, client, slack([
    { user: "U2", ts: "1.0", text: "Hello &amp; hi" }, { user: "UBOT", bot_id: "B1", ts: "2.0", text: "Hi Bob" }, { user: "UBOT", bot_id: "B1", ts: "2.5", text: "Thinking…" },
    { user: "U9", bot_id: "B9", ts: "3.0", text: "other bot" }, { user: "U3", subtype: "channel_join", ts: "4.0", text: "joined" }, { ...mention, ts: "10.0" }, { user: "U2", ts: "11.0", text: "later" }]));
  const res = await slackRequest(base, { ...mention, thread_ts: "1.0" });
  assert.equal(res.status, 200);
  const sent = await until(4);
  assert.deepEqual(sent.map(method), ["auth.test", "conversations.replies", "chat.postMessage", "chat.update"]);
  assert.equal(sent[2].body.thread_ts, "1.0");
  assert.deepEqual(sent[3].body, { channel: "C1", ts: "99.1", text: "Yes &amp; &lt;!channel&gt; soon" });
  const { params, options } = client.calls[0];
  assert.deepEqual(params.messages, [{ role: "user", content: "Hello & hi" }, { role: "assistant", content: "Hi Bob" }, { role: "user", content: "do you ship to http://acme.com?" }]);
  assert.match(options.headers["X-Gregale-AI-User"], /^u-[0-9a-f]{32}$/);
  assert.equal(options.headers["X-Gregale-AI-Tags"], "agent=acme-help,surface=slack");
});

test("Slack: a direct message is answered without a thread", async (t) => {
  const client = fakeClient(text("Hi"));
  const { base, until } = await serve(t, client, slack([{ user: "U1", ts: "5.0", text: "I'm Ada" }]));
  await slackRequest(base, { type: "message", channel_type: "im", user: "U1", channel: "D1", ts: "10.0", text: "Who am I?" });
  const sent = await until(4);
  assert.deepEqual(sent.map(method), ["auth.test", "conversations.history", "chat.postMessage", "chat.update"]);
  assert.equal(sent[2].body.thread_ts, undefined);
  assert.deepEqual(client.calls[0].params.messages.map((m) => m.content), ["I'm Ada", "Who am I?"]);
});

test("Slack: only signed, new questions from people reach the model", async (t) => {
  const client = fakeClient();
  const { base, sent } = await serve(t, client, slack());
  assert.equal((await slackRequest(base, mention, { key: "wrong" })).status, 401);
  assert.equal((await slackRequest(base, mention, { at: Math.floor(Date.now() / 1000) - 600 })).status, 401);
  assert.equal((await slackRequest(base, mention, { headers: { "x-slack-request-timestamp": "x" } })).status, 401);
  for (const event of [{ ...mention, bot_id: "B9" }, { ...mention, type: "message", channel_type: "channel" }, { ...mention, type: "message", channel_type: "im", subtype: "message_changed" }]) {
    assert.equal((await slackRequest(base, event)).status, 200);
  }
  const work = await fetch(`${base}/v1/work`, { method: "POST", headers: { "x-agent-work": `${Math.floor(Date.now() / 1000)}.AAAA` }, body: JSON.stringify({ kind: "slack" }) });
  assert.equal(work.status, 404);
  assert.equal(sent.length, 0);
  assert.equal(client.calls.length, 0);
});

test("Slack: a message sent again is answered once", async (t) => {
  const client = fakeClient(text("Yes"), text("again"));
  const { base, until, sent } = await serve(t, client, slack([{ ...mention }, { user: "UBOT", bot_id: "B1", ts: "12.0", text: "Yes", metadata: { event_type: "gregale_agent_answer", event_payload: { ts: mention.ts } } }]));
  await slackRequest(base, mention, { event_id: "Same" });
  await until(3);
  await slackRequest(base, mention, { event_id: "Same" }); // this instance knows it
  await slackRequest(base, mention, { headers: { "x-slack-retry-num": "1" } }); // another one would see the answer
  await until(4);
  await new Promise((done) => setTimeout(done, 50));
  assert.equal(client.calls.length, 1);
  assert.equal(sent.filter((c) => method(c) === "chat.postMessage").length, 1);
});

test("Slack: a message sent again is answered although a later one already was", async (t) => {
  const client = fakeClient(text("Yes"));
  const { base, until } = await serve(t, client, slack([{ ...mention }, { user: "U1", ts: "12.0", text: "And B?" },
    { user: "UBOT", bot_id: "B1", ts: "13.0", text: "B", metadata: { event_type: "gregale_agent_answer", event_payload: { ts: "12.0" } } }]));
  await slackRequest(base, mention, { headers: { "x-slack-retry-num": "1" } });
  const sent = await until(4);
  assert.equal(sent[1].body.include_all_metadata, "true");
  assert.deepEqual(JSON.parse(sent[2].body.metadata), { event_type: "gregale_agent_answer", event_payload: { ts: "10.0" } });
  assert.equal(sent[3].body.text, "Yes");
});

test("Slack: a long thread is read to its end", async (t) => {
  const client = fakeClient(text("Yes"));
  const first = { user: "U2", ts: "1.0", text: "first" };
  const { base, until } = await serve(t, client, (call) => (method(call) !== "conversations.replies" ? slack()(call)
    : call.body.cursor ? { ok: true, messages: [first, { user: "U2", ts: "9.0", text: "newest" }] }
      : { ok: true, messages: [first], has_more: true, response_metadata: { next_cursor: "next" } }));
  await slackRequest(base, { ...mention, thread_ts: "1.0" });
  await until(5);
  assert.deepEqual(client.calls[0].params.messages.map((m) => m.content), ["first", "newest", "do you ship to http://acme.com?"]);
});

test("Slack: it waits when asked to, and never leaves half an answer unexplained", async (t) => {
  const busy = () => new Response('{"ok":false,"error":"ratelimited"}', { status: 429, headers: { "retry-after": "0" } });
  let posts = 0;
  const waits = await serve(t, fakeClient(text("Yes")), (call) => (method(call) === "chat.postMessage" && ++posts === 1 ? busy() : slack()(call)));
  await slackRequest(waits.base, mention);
  assert.equal((await waits.until(4)).at(-1).body.text, "Yes");

  let updates = 0;
  const refused = await serve(t, fakeClient(text("Yes")), (call) => (method(call) === "chat.update" && ++updates === 1 ? { ok: false, error: "msg_too_long" } : slack()(call)));
  await slackRequest(refused.base, mention);
  assert.match((await refused.until(4)).at(-1).body.text, /couldn't post my answer/);

  let more = 0;
  const cut = await serve(t, fakeClient(text("word ".repeat(1_500))), (call) => (method(call) === "chat.postMessage" && ++more === 2 ? { ok: false, error: "fatal_error" } : slack()(call)));
  await slackRequest(cut.base, mention);
  assert.match((await cut.until(5)).at(-1).body.text, /rest of my answer did not arrive/);
});

test("Slack: the address is confirmed before the secrets are set", async (t) => {
  const { base } = await serve(t, fakeClient(), null, { slack: {} });
  const res = await fetch(`${base}/slack/events`, { method: "POST", body: JSON.stringify({ type: "url_verification", challenge: "abc" }) });
  assert.deepEqual(await res.json(), { challenge: "abc" });
  assert.equal((await slackRequest(base, mention)).status, 503);
});

test("Slack: a failure is a message, and an app that cannot reach itself still answers", async (t) => {
  const client = fakeClient(Object.assign(new Error("cap"), { status: 402 }));
  const { base, until } = await serve(t, client, slack(), { noWork: true });
  await slackRequest(base, mention);
  assert.match((await until(3)).at(-1).body.text, /reached my limit/);
});

test("Slack markup becomes text, and text cannot become markup", () => {
  assert.equal(clean("<@UBOT> see <https://a.com/x|the page> in <#C1|general>, <mailto:a@b.c|a@b.c> &lt;b&gt;", "UBOT"), "see the page (https://a.com/x) in general, mailto:a@b.c <b>");
  assert.ok(pieces("&".repeat(5_000)).every((p) => p.length <= 4_000));
  assert.equal(pieces("<@U1>").join(""), "&lt;@U1&gt;");
  assert.deepEqual(split("one two three", 8), ["one two", "three"]);
  assert.equal(split("😀".repeat(50), 9).join(""), "😀".repeat(50));
  assert.deepEqual(recent([{ role: "assistant", content: "a" }, { role: "user", content: "b" }]), [{ role: "user", content: "b" }]);
});

const { publicKey, privateKey } = generateKeyPairSync("ed25519");
const rawKey = publicKey.export({ format: "der", type: "spki" }).subarray(-32).toString("hex");
function discordRequest(base, value, { at = String(Math.floor(Date.now() / 1000)), signature } = {}) {
  const body = JSON.stringify(value);
  return fetch(`${base}/discord/interactions`, { method: "POST", body, headers: { "x-signature-timestamp": at,
    "x-signature-ed25519": signature ?? sign(null, Buffer.from(at + body), privateKey).toString("hex") } });
}
const ask = (value) => ({ type: 2, application_id: "A1", token: "tok", member: { user: { id: "7" } }, data: { name: "ask", options: [{ name: "question", value }] } });

test("Discord: /ask is answered below the question", async (t) => {
  const client = fakeClient(text(`${"word ".repeat(500)}@everyone`));
  const { base, until } = await serve(t, client, null, { discord: { publicKey: rawKey } });
  assert.deepEqual(await (await discordRequest(base, { type: 1 })).json(), { type: 1 });
  assert.deepEqual(await (await discordRequest(base, ask(" Do you\nship? "))).json(), { type: 5 });
  const [first, second] = await until(2);
  assert.equal(`${first.method} ${first.url}`, "PATCH https://discord.com/api/v10/webhooks/A1/tok/messages/@original");
  assert.match(first.body.content, /^> Do you ship\?\nword/);
  assert.equal(`${second.method} ${second.url}`, "POST https://discord.com/api/v10/webhooks/A1/tok");
  for (const { body } of [first, second]) {
    assert.ok(body.content.length <= 2_000);
    assert.deepEqual(body.allowed_mentions, { parse: [] });
  }
  assert.equal(client.calls[0].options.headers["X-Gregale-AI-Tags"], "agent=acme-help,surface=discord");
});

test("Discord: it tries again after a brief failure", async (t) => {
  let calls = 0;
  const { base, until } = await serve(t, fakeClient(text("Yes")), () => (++calls === 1 ? new Response("", { status: 503, headers: { "retry-after": "0" } }) : {}), { discord: { publicKey: rawKey } });
  await discordRequest(base, ask("Do you ship?"));
  assert.match((await until(2))[1].body.content, /Yes$/);
});

test("Discord: an unsigned or old request is refused", async (t) => {
  const client = fakeClient();
  const { base } = await serve(t, client, null, { discord: { publicKey: rawKey } });
  for (const bad of [{ signature: "00".repeat(64) }, { signature: "zz" }, { at: "1" }, { at: "x" }]) assert.equal((await discordRequest(base, ask("hi"), bad)).status, 401);
  const off = await serve(t, client);
  assert.equal((await discordRequest(off.base, ask("hi"))).status, 503);
  assert.equal(client.calls.length, 0);
});

const docs = [{ id: "faq.md", title: "faq", url: "", text: "We open at nine." }, { id: "site/ship.md", title: "Shipping", url: "https://acme.com/ship", text: "## Cost\nShipping costs $5." }];
const tools = [
  { name: "stock", description: "Stock", input_schema: { type: "object" }, public: true, run: async () => ({ left: 3 }) },
  { name: "private", description: "p", input_schema: { type: "object" }, run: async () => "no" },
  { name: "orders", description: "o", input_schema: { type: "object" }, public: true, signedIn: true, run: async () => "no" }];
const version = "2026-07-28";
async function rpc(base, methodName, params = {}, { headers, legacy, ...rest } = {}) {
  const modern = { "mcp-protocol-version": version, "mcp-method": methodName, ...(params.name && { "mcp-name": params.name }) };
  const res = await fetch(`${base}/mcp`, { method: "POST", headers: { "content-type": "application/json", ...(legacy ? {} : modern), ...headers },
    body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: methodName, params: legacy ? params : { ...params, _meta: { "io.modelcontextprotocol/protocolVersion": version } }, ...rest }) });
  return { status: res.status, ...(res.status === 202 ? {} : await res.json()) };
}

test("MCP: other AI apps search, read and call public tools, without the model", async (t) => {
  const client = fakeClient();
  const { base } = await serve(t, client, null, { config: { mcp: true }, docs, tools });
  assert.deepEqual((await rpc(base, "server/discover")).result.supportedVersions[0], version);
  const list = (await rpc(base, "tools/list")).result;
  assert.equal(list.resultType, "complete");
  assert.deepEqual(list.tools.map((tool) => tool.name), ["search", "fetch", "stock"]);
  const found = (await rpc(base, "tools/call", { name: "search", arguments: { query: "shipping cost" } })).result;
  assert.deepEqual(found.structuredContent.results[0], { id: "site/ship.md", title: "Shipping: Cost", url: "https://acme.com/ship", text: "Shipping costs $5." });
  assert.deepEqual(JSON.parse(found.content[0].text), found.structuredContent);
  assert.equal((await rpc(base, "tools/call", { name: "fetch", arguments: { id: "faq.md" } })).result.structuredContent.text, "We open at nine.");
  assert.equal((await rpc(base, "tools/call", { name: "fetch", arguments: { id: "../agent.md" } })).result.isError, true);
  assert.deepEqual((await rpc(base, "tools/call", { name: "stock" })).result.structuredContent, { left: 3 });
  for (const name of ["private", "orders", "constructor"]) assert.equal((await rpc(base, "tools/call", { name })).error.code, -32602);
  assert.equal(client.calls.length, 0);
});

test("MCP: your tool replaces ours of the same name, and its errors stay private", async (t) => {
  const own = { name: "search", description: "Products", input_schema: { type: "object" }, public: true, run: async ({ q }) => {
    if (!q) throw new Error("connect postgres://admin:hunter2@10.0.0.5 failed");
    return { product: q };
  } };
  const { base } = await serve(t, fakeClient(), null, { config: { mcp: true }, docs, tools: [own] });
  assert.deepEqual((await rpc(base, "tools/list")).result.tools.map((tool) => tool.name), ["fetch", "search"]);
  assert.deepEqual((await rpc(base, "tools/call", { name: "search", arguments: { q: "tea" } })).result.structuredContent, { product: "tea" });
  const failed = (await rpc(base, "tools/call", { name: "search" })).result;
  assert.equal(failed.isError, true);
  assert.doesNotMatch(failed.content[0].text, /postgres|hunter2|10\.0/);
  assert.match((await rpc(base, "tools/call", { name: "fetch", arguments: { id: "nope" } })).result.content[0].text, /use an id from search/);
});

test("MCP: older clients connect too", async (t) => {
  const { base } = await serve(t, fakeClient(), null, { config: { mcp: true }, docs });
  const hello = await rpc(base, "initialize", { protocolVersion: "2025-06-18", capabilities: {} }, { legacy: true });
  assert.equal(hello.result.protocolVersion, "2025-06-18");
  assert.equal((await rpc(base, "initialize", { protocolVersion: "1999-01-01" }, { legacy: true })).result.protocolVersion, "2025-11-25");
  assert.equal((await rpc(base, "notifications/initialized", {}, { legacy: true, id: undefined })).status, 202);
  const older = { legacy: true, headers: { "mcp-protocol-version": "2025-06-18" } };
  assert.deepEqual((await rpc(base, "tools/list", {}, older)).result.tools.map((tool) => tool.name), ["search", "fetch"]);
  assert.equal((await rpc(base, "resources/list", {}, older)).error.code, -32601);
});

test("MCP: a bad request gets the protocol's error", async (t) => {
  const { base } = await serve(t, fakeClient(), null, { config: { mcp: true }, docs });
  const check = async (status, code, ...args) => {
    const out = await rpc(base, ...args);
    assert.deepEqual([out.status, out.error.code], [status, code]);
  };
  await check(400, -32020, "tools/list", {}, { headers: { "mcp-method": "tools/call" } });
  await check(400, -32020, "tools/list", {}, { headers: { "mcp-protocol-version": "2025-11-25" } });
  await check(400, -32020, "tools/call", { name: "search" }, { headers: { "mcp-name": "fetch" } });
  await check(400, -32022, "tools/list", {}, { params: { _meta: { "io.modelcontextprotocol/protocolVersion": "2099-01-01" } }, headers: { "mcp-protocol-version": "2099-01-01" } });
  await check(404, -32601, "constructor");
  await check(403, -32600, "tools/list", {}, { headers: { origin: "https://evil.example" } });
  assert.equal((await fetch(`${base}/mcp`)).status, 405);
  const off = await serve(t, fakeClient(), null, { docs });
  assert.equal((await fetch(`${off.base}/mcp`, { method: "POST", body: "{}" })).status, 404);
});
