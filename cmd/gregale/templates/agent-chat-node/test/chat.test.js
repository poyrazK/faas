import assert from "node:assert/strict";
import { createServer } from "node:http";
import { once } from "node:events";
import { spawn } from "node:child_process";
import { after, before, beforeEach, test } from "node:test";
import { fileURLToPath } from "node:url";
import { Gregale } from "../gregale.js";
import { Chat } from "../public/chat.js";
import { budgetOf, createApp } from "../server.js";

// A small Gregale: conversations with tokens, and scripted streams.
let calls, gone, streams, replies;
const api = createServer(async (req, res) => {
  const raw = Buffer.concat(await req.toArray()).toString();
  const body = req.headers["content-type"] === "application/octet-stream" ? raw : JSON.parse(raw || "null");
  calls.push({ call: `${req.method} ${req.url}`, auth: req.headers.authorization, body });
  const json = (status, value) => { res.writeHead(status, { "content-type": "application/json" }); res.end(JSON.stringify(value)); };
  const id = req.url.match(/agent-conversations\/([^/]+)/)?.[1];
  if (gone.has(id)) return json(404, { code: "agent_conversation_not_found" });
  if (req.url === "/v1/agents/support/conversations") return json(201, { id: `c${calls.length}` });
  if (req.url.endsWith("/tokens")) return json(201, { token: `gcv_${id}`, expires_at: "2030-01-01T00:00:00Z" });
  if (req.method === "DELETE") { res.writeHead(204); return res.end(); }
  if (req.url.startsWith("/v1/agent-chat")) {
    if (req.headers.authorization === "Bearer gcv_old") return json(401, { code: "unauthorized" });
    if (req.url.includes("/stream")) {
      res.writeHead(200, { "content-type": "text/event-stream" });
      const next = streams.shift();
      if (next === undefined) return res.write(": heartbeat\n\n"); // stays open
      // Cut in the middle of a character, as a network may.
      const raw = Buffer.from(next);
      res.write(raw.subarray(0, raw.length >> 1));
      return setTimeout(() => res.end(raw.subarray(raw.length >> 1)), 5);
    }
    const next = replies.shift();
    if (next === "cut") return res.destroy();
    return json(next.status, next.body);
  }
  json(500, {});
});
let apiURL, gregale, site, base;
const logged = [];
const listen = async (server) => { server.listen(0, "127.0.0.1"); await once(server, "listening"); return `http://127.0.0.1:${server.address().port}`; };
before(async () => {
  apiURL = await listen(api);
  gregale = new Gregale({ apiURL: `${apiURL}/`, key: "secret-key" });
  site = createServer(createApp({ gregale, password: "demo", log: { error: (m) => logged.push(m) } }));
  base = await listen(site);
});
after(() => { for (const s of [api, site]) { s.closeAllConnections(); s.close(); } });
beforeEach(() => { calls = []; gone = new Set(); streams = []; replies = []; });

const as = (name, password = "demo") => ({ authorization: "Basic " + Buffer.from(`${name}:${password}`).toString("base64") });
const post = (path, headers) => fetch(base + path, { method: "POST", headers: { origin: base, ...headers } });
const cookie = (res) => res.headers.get("set-cookie").split(";")[0];

test("a visitor gets a token for a conversation of their own, and keeps it", async () => {
  const first = await post("/chat/token", as("ada"));
  assert.deepEqual(await first.json(), { api_url: apiURL, chat: "c1", token: "gcv_c1", expires_at: "2030-01-01T00:00:00Z" });
  assert.deepEqual(calls.map((c) => [c.call, c.auth, c.body]), [
    ["POST /v1/agents/support/conversations", "Bearer secret-key", { input_untrusted: true }],
    ["POST /v1/agent-conversations/c1/tokens", "Bearer secret-key", { allowed_origins: [base], max_messages: 50, ttl_seconds: 3600 }],
  ]);
  assert.match(first.headers.get("set-cookie"), /HttpOnly; SameSite=Strict/);
  assert.equal((await (await post("/chat/token", { ...as("ada"), cookie: cookie(first) })).json()).chat, "c1");
  // Another visitor with a copied cookie starts their own.
  assert.notEqual((await (await post("/chat/token", { ...as("bob"), cookie: cookie(first) })).json()).chat, "c1");
});

test("an expired conversation is replaced, and New chat deletes the old one", async () => {
  const first = await post("/chat/token", as("ada"));
  const second = await post("/chat/new", { ...as("ada"), cookie: cookie(first) });
  assert.ok(calls.some((c) => c.call === "DELETE /v1/agent-conversations/c1"));
  const { chat } = await second.json();
  gone.add(chat);
  const third = await (await post("/chat/token", { ...as("ada"), cookie: cookie(second) })).json();
  assert.ok(third.chat !== chat && third.chat !== "c1");
});

test("nobody else gets in, and nothing leaks", async () => {
  for (const headers of [{}, as("ada", "wrong"), as("")]) {
    assert.equal((await post("/chat/token", headers)).status, 401);
    assert.equal((await fetch(base, { headers })).status, 401);
  }
  assert.equal((await post("/chat/token", { ...as("ada"), origin: "https://other.example" })).status, 403);
  assert.equal(calls.length, 0);
  const page = await fetch(base, { headers: as("ada") });
  assert.match(page.headers.get("content-security-policy"), new RegExp(`connect-src 'self' ${apiURL};`));
  assert.doesNotMatch(await page.text(), /secret-key/);
  for (const path of ["/server.js", "/constructor", "/../gregale.js"]) assert.equal((await fetch(base + path, { headers: as("ada") })).status, 404);
});

test("a refusal is logged by its code and not shown", async () => {
  const unset = createServer(createApp({ gregale: new Gregale({ apiURL, key: "" }), password: "demo", log: { error: (m) => logged.push(m) } }));
  const url = await listen(unset);
  const res = await fetch(`${url}/chat/token`, { method: "POST", headers: { ...as("ada"), origin: url } });
  unset.close();
  assert.equal(res.status, 502);
  assert.doesNotMatch(await res.text(), /CHAT_API_KEY/);
  assert.equal(logged.at(-1), "CHAT_API_KEY is not set");
});

const sse = (name, data, id) => `${id ? `id: ${id}\n` : ""}event: ${name}\ndata: ${JSON.stringify(data)}\n\n`;
// follow runs a Chat until done(chat), and returns what it showed on the way.
async function follow(done, options = {}) {
  const drafts = [];
  let finish;
  const finished = new Promise((resolve) => { finish = resolve; });
  const chat = new Chat({ getAccess: async () => ({ api_url: apiURL, token: "gcv_c1" }), wait: () => new Promise((r) => setTimeout(r, 1)),
    changed() { if (drafts.at(-1) !== chat.draft) drafts.push(chat.draft); if (done(chat)) finish(); }, ...options });
  const running = chat.run();
  await finished;
  chat.close();
  await running;
  return { chat, drafts };
}

test("the reply grows, replaces its draft, and a new stream goes on after it", async () => {
  streams = [
    sse("message", { seq: 1, role: "user", state: "working", content: "hi" }, 1) + sse("state", { state: "working" })
      + sse("draft", { text: "Looking", reset: true }) + sse("draft", { text: "Grüße", reset: true }) + sse("draft", { text: " an dich" }),
    sse("message", { seq: 2, role: "assistant", state: "done", content: "Grüße an dich!", reply_to: 1 }, 2) + sse("state", { state: "idle" }),
  ];
  const { chat, drafts } = await follow((c) => c.messages.size === 2 && !c.working);
  assert.deepEqual(drafts, ["", "Looking", "Grüße", "Grüße an dich", ""]);
  assert.deepEqual([...chat.messages.values()].map((m) => m.content), ["hi", "Grüße an dich!"]);
  assert.deepEqual(calls.map((c) => c.call).slice(0, 2), ["GET /v1/agent-chat/stream?after=0", "GET /v1/agent-chat/stream?after=1"]);
});

test("the page knows what the agent does, and which question is open", async () => {
  const question = { text: "Which site?", choices: ["A", "B"] };
  const seen = [];
  streams = [
    sse("message", { seq: 1, role: "user", state: "working", content: "hi" }, 1) + sse("state", { state: "working" })
      + sse("activity", { kind: "browsing" }) + sse("state", { state: "working", waiting_for: "approval" }) + sse("state", { state: "working" })
      + sse("message", { seq: 2, role: "assistant", state: "done", content: "", reply_to: 1, question }, 2) + sse("state", { state: "idle" }),
  ];
  const { chat } = await follow((c) => {
    seen.push([c.activity, c.waitingFor, c.question()?.text].join());
    return c.question();
  });
  assert.deepEqual([...new Set(seen)], [",,", "browsing,,", "browsing,approval,", ",,Which site?"]);
  assert.deepEqual(chat.question(), question);
  replies = [{ status: 202, body: { seq: 3, role: "user", state: "working", content: "A" } }];
  await chat.send("A");
  assert.equal(chat.question(), undefined);
});

test("another answer replaces the last one, also when an earlier retry was missed", async () => {
  streams = [
    [[1, "user", "a"], [2, "user", "b"], [3, "assistant", "A", { reply_to: 1 }], [4, "assistant", "B", { reply_to: 2 }], [7, "user", "b2", { replaces: 2 }],
      [8, "assistant", "B2", { reply_to: 7 }]].map(([seq, role, content, more]) => sse("message", { seq, role, content, state: "done", ...more }, seq)).join("")
      + sse("state", { state: "idle" }),
  ];
  const { chat } = await follow((c) => c.messages.size === 4 && c.messages.has(8));
  assert.deepEqual([...chat.messages.values()].map((m) => m.content), ["a", "A", "b2", "B2"]);
  replies = [{ status: 202, body: { seq: 9, role: "user", state: "working", content: "b2", replaces: 2 } },
    { status: 202, body: { seq: 11, role: "user", state: "working", content: "c", replaces: 2 } }];
  await chat.retry();
  await chat.retry("c");
  const sent = calls.filter((c) => c.call.startsWith("POST")).map(({ body: { dedupe_key, ...body } }) => (assert.ok(dedupe_key), body));
  assert.deepEqual(sent, [{ replaces: 7 }, { content: "c", replaces: 9 }]);
  assert.deepEqual([...chat.messages.values()].map((m) => m.content), ["a", "A", "c"]);
  // An edit names the message it was written for, not the one that is last now.
  calls = [];
  replies = [{ status: 409, body: { code: "agent_message_not_last", detail: "not the last" } }];
  await assert.rejects(chat.retry("late", [], 9), { message: "not the last" });
  assert.equal(calls[0].body.replaces, 9);
});

test("a message cancelled while it waited does not wait for ever", async () => {
  streams = [sse("message", { seq: 1, role: "user", state: "queued", content: "hi" }, 1) + sse("state", { state: "idle" })];
  replies = [{ status: 200, body: { items: [{ seq: 1, role: "user", state: "cancelled", content: "hi" }] } }];
  const { chat } = await follow((c) => c.messages.get(1)?.state === "cancelled");
  assert.equal(chat.unanswered().length, 1);
});

test("a token that ran out is replaced", async () => {
  const asked = [];
  streams = [sse("state", { state: "working" })];
  await follow((c) => c.working, { getAccess: async (renew) => { asked.push(renew); return { api_url: apiURL, token: renew ? "gcv_c1" : "gcv_old" }; } });
  assert.deepEqual(asked, [false, true]);
});

test("a retried message keeps its key, and a refusal says why", async () => {
  const chat = new Chat({ getAccess: async () => ({ api_url: apiURL, token: "gcv_c1" }), changed() {}, wait: async () => {} });
  replies = ["cut", { status: 200, body: { seq: 1, role: "user", state: "working", content: "hi" } },
    { status: 403, body: { code: "agent_conversation_token_spent", detail: "no messages left" } }];
  await chat.send("hi");
  assert.equal(calls.length, 2);
  assert.ok(calls[0].body.dedupe_key && calls[0].body.dedupe_key === calls[1].body.dedupe_key);
  assert.equal(chat.messages.get(1).content, "hi");
  await assert.rejects(chat.send("more"), { message: "no messages left", code: "agent_conversation_token_spent" });
});

// The first deploy runs before the settings exist, so the site must start.
test("the site starts without settings", async () => {
  const free = createServer();
  const url = await listen(free);
  free.close();
  await once(free, "close");
  const child = spawn(process.execPath, [fileURLToPath(new URL("../server.js", import.meta.url))], { env: { PORT: new URL(url).port }, stdio: "ignore" });
  const exited = once(child, "exit");
  let status;
  for (let i = 0; i < 100 && !status && child.exitCode === null; i++) {
    status = await fetch(`${url}/healthz`).then((res) => res.status, () => new Promise((done) => setTimeout(done, 100)));
  }
  child.kill();
  await exited;
  assert.equal(status, 200);
});

test("files are uploaded before their message, and read by message and name", async () => {
  const chat = new Chat({ getAccess: async () => ({ api_url: apiURL, token: "gcv_c1" }), changed() {}, wait: async () => {} });
  replies = [{ status: 201, body: { id: "f1", name: "a b.txt", size: 2 } }, { status: 202, body: { seq: 1, role: "user", state: "working", content: "look" } },
    { status: 200, body: { saved: true } }, { status: 422, body: { detail: "no room" } }];
  await chat.send("look", [new File(["hi"], "a b.txt")]);
  assert.deepEqual(calls.map((c) => c.call), ["POST /v1/agent-chat/files?name=a%20b.txt", "POST /v1/agent-chat/messages"]);
  assert.equal(calls[0].body, "hi");
  assert.deepEqual(calls[1].body.files, ["f1"]);
  assert.equal(await (await chat.file(2, "out/r#1.csv")).text(), '{"saved":true}');
  assert.equal(calls[2].call, "GET /v1/agent-chat/messages/2/files/out/r%231.csv");
  await assert.rejects(chat.send("again", [new File(["x"], "b")]), /no room/);
  assert.equal(calls.length, 4); // a refused file stops the message
  await assert.rejects(chat.send("again", [new File([""], "b")]), /empty/);
  assert.equal(calls.length, 4);
});

test("files that cannot be sent are not uploaded", async () => {
  const chat = new Chat({ getAccess: async () => ({ api_url: apiURL, token: "gcv_c1" }), changed() {}, wait: async () => {} });
  const file = (name, size = 1) => new File(["x".repeat(size)], name);
  await assert.rejects(chat.send("m", [..."abcdef"].map((n) => file(n))), /at most 5 files/);
  await assert.rejects(chat.send("m", [file("a", 6 << 20), file("b", 5 << 20)]), /10 MB together/);
  await assert.rejects(chat.send("m", [file("a"), file("a")]), /same name/);
  assert.equal(calls.length, 0);
});

test("sending again uploads only what is not up yet", async () => {
  const chat = new Chat({ getAccess: async () => ({ api_url: apiURL, token: "gcv_c1" }), changed() {}, wait: async () => {} });
  const files = [new File(["1"], "a"), new File(["2"], "b")];
  const up = (id) => ({ status: 201, body: { id } });
  const sent = { status: 202, body: { seq: 1, role: "user", state: "working", content: "m" } };
  replies = [up("f1"), { status: 503, body: { detail: "busy" } }, up("f2"), { status: 429, body: { detail: "wait" } },
    { status: 422, body: { code: "agent_conversation_file_not_found", detail: "too old" } }, up("f3"), up("f4"), sent, up("f5"), up("f6"), sent];
  const uploads = () => calls.splice(0).filter((c) => c.call.includes("/files?")).length;
  await assert.rejects(chat.send("m", files), /busy/);
  assert.equal(uploads(), 2);
  await assert.rejects(chat.send("m", files), /wait/);
  assert.equal(uploads(), 1);
  await assert.rejects(chat.send("m", files), /too old/);
  assert.equal(uploads(), 0);
  await chat.send("m", files);
  assert.deepEqual(calls.at(-1).body.files, ["f3", "f4"]);
  assert.equal(uploads(), 2);
  await chat.send("m", files); // a message took them, so they go up again
  assert.deepEqual(calls.at(-1).body.files, ["f5", "f6"]);
});

test("a budget that is no amount stops the server", async () => {
  assert.deepEqual([undefined, "", " ", "2", "0.50"].map(budgetOf), [0, 0, 0, 2, 0.5]);
  for (const bad of ["$2", "2,50", "abc", "0", "-1", "0.001", "Infinity"]) assert.throws(() => budgetOf(bad), /CONVERSATION_BUDGET_USD/);
  const child = spawn(process.execPath, [fileURLToPath(new URL("../server.js", import.meta.url))], { env: { PORT: "0", CONVERSATION_BUDGET_USD: "$2" }, stdio: "ignore" });
  const [code] = await once(child, "exit");
  assert.equal(code, 1);
});

test("files and a budget are asked for only when they are set", async () => {
  const other = createServer(createApp({ gregale, password: "demo", files: true, budgetUSD: 2 }));
  const origin = await listen(other);
  const res = await fetch(`${origin}/chat/token`, { method: "POST", headers: { origin, ...as("ada") } });
  assert.equal((await res.json()).files, true);
  assert.deepEqual(calls[0].body, { input_untrusted: true, ai_budget_millicents: 200_000 });
  assert.equal(calls[1].body.files, true);
  other.closeAllConnections();
  other.close();
});
