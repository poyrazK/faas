// A person from the team takes a chat over in Slack and answers in the chat.
import assert from "node:assert/strict";
import { once } from "node:events";
import { test } from "node:test";
import { createApp } from "../app.js";
import { createTeam } from "../team.js";

const secret = "s".repeat(32);
const quiet = { error() {} };
const says = (text) => ({ stop_reason: "end_turn", content: [{ type: "text", text }] });
const asks = (input) => ({ stop_reason: "tool_use", content: [{ type: "tool_use", id: "h", name: "contact_team", input }] });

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

// slack keeps one thread, as Slack would.
function slack() {
  const thread = [];
  let at = 1_700_000_000;
  const add = (message) => thread.push({ ts: `${++at}.000100`, ...message }) && thread.at(-1);
  const world = { thread, status: 200, person: (text, more) => add({ user: "U1", text, ...more }), async fetch(url, init) {
    if (world.status !== 200) return new Response("{}", { status: world.status, headers: { "retry-after": "7" } });
    if (url.endsWith("chat.postMessage")) {
      const { text, channel, thread_ts } = JSON.parse(init.body);
      const message = add({ user: "UBOT", bot_id: "B1", text, thread_ts });
      return Response.json({ ok: true, ts: message.ts, channel: channel === "#support" ? "C1" : channel, message });
    }
    const { oldest, ts, channel } = Object.fromEntries(init.body);
    assert.equal(channel, "C1");
    return Response.json({ ok: true, messages: thread.filter((m) => m.ts === ts || Number(m.ts) > Number(oldest)) });
  } };
  return world;
}

async function handedOver(t, { script = [], email } = {}) {
  const world = slack();
  const client = scripted(asks({ summary: "A refund", ...(email && { email }) }), ...(script.length ? script : [says("Someone will write here soon.")]));
  const app = createApp({ client, secret, config: { name: "Acme", model: "m" }, system: "sys", tools: [], log: quiet, fetch: world.fetch, handoff: { to: "#support", live: true }, slack: { botToken: "xoxb-1", signingSecret: "x" } });
  app.listen(0, "127.0.0.1");
  await once(app, "listening");
  t.after(() => app.close());
  const post = async (path, body) => {
    const res = await fetch(`http://127.0.0.1:${app.address().port}${path}`, { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(body) });
    if (!res.headers.get("content-type").startsWith("text/event-stream")) return { status: res.status, ...(await res.json()) };
    return (await res.text()).split("\n\n").filter((e) => e.startsWith("event: ")).map((e) => ({ name: e.split("\n")[0].slice(7), ...JSON.parse(e.split("\n")[1].slice(6)) }));
  };
  const asked = (await post("/v1/chat", { message: "I want a person" })).at(-1);
  const events = await post("/v1/chat", { state: asked.state, results: [{ id: "h", approved: true }] });
  return { world, client, post, asked, events, state: events.findLast((e) => e.state).state, team: (body) => post("/v1/team", body) };
}

test("a person answers in the chat, and the assistant is quiet until it gets the chat back", async (t) => {
  const { world, client, post, events, state, team } = await handedOver(t, { script: [says("Someone will write here soon."), says("Welcome back")] });
  assert.equal(events.at(-1).name, "done");
  assert.equal(events.at(-1).team, true);
  assert.match(world.thread[0].text, /They gave no email address\./);
  assert.match(world.thread.at(-1).text, /Start a message with \/\//);
  assert.equal((await post("/v1/chat", { message: "hello?", state })).code, "with_team");

  let got = await team({ state });
  assert.deepEqual([got.messages, got.team, got.next], [[], true, 4000]);
  world.person("Hi, I am &lt;Sam&gt;");
  world.person("// looks like a hard one");
  world.person("<@UBOT> what is our refund policy?");
  world.person("joined", { subtype: "channel_join" });
  got = await team({ state: got.state });
  assert.deepEqual(got.messages, ["Hi, I am <Sam>"]);
  got = await team({ state: got.state, message: "My order is <!channel> 7" });
  assert.deepEqual([got.messages, got.sent], [[], true], "nothing is shown twice");
  assert.equal(world.thread.at(-1).text, "Visitor: My order is &lt;!channel&gt; 7");
  assert.equal(client.calls.length, 2, "the model is not called");

  world.person("All done");
  world.person("!agent");
  got = await team({ state: got.state, message: "And do you ship?" });
  assert.deepEqual([got.messages, got.team, got.sent, got.next], [["All done"], false, false, undefined]);
  assert.equal((await team({ state: got.state })).code, "no_team");
  assert.equal((await post("/v1/chat", { message: "And do you ship?", state: got.state })).at(-1).name, "done");
  const said = client.calls.at(-1).messages.map(({ content }) => content);
  assert.deepEqual(said.slice(-5), ["[A person from the team wrote:] Hi, I am <Sam>", "My order is <!channel> 7", "[A person from the team wrote:] All done", "[The person from the team has left. The assistant answers again.]", "And do you ship?"]);
});

test("the visitor can go back to the assistant, and the team is told", async (t) => {
  const { world, state, team } = await handedOver(t, { email: "ada@example.com" });
  assert.match(world.thread[0].text, /Reply to: ada@example\.com/);
  const got = await team({ state, leave: true });
  assert.equal(got.team, false);
  assert.match(world.thread.at(-1).text, /went back to the assistant/);
});

test("the team has the chat even if the answer after the handover fails", async (t) => {
  const { world, state, events, team } = await handedOver(t, { script: [new Error("down")] });
  assert.equal(events.at(-1).name, "error");
  assert.equal(events.find((e) => e.name === "state").team, true);
  world.person("Hello");
  assert.deepEqual((await team({ state })).messages, ["Hello"]);
});

test("a busy or broken Slack loses nothing", async (t) => {
  const { world, state, team } = await handedOver(t);
  world.person("Hello");
  world.status = 429;
  const busy = await team({ state });
  assert.deepEqual([busy.status, busy.messages, busy.team], [200, [], true]);
  assert.ok(busy.next > 6_000);
  world.status = 500;
  const failed = await team({ state: busy.state, message: "Are you there?" });
  assert.deepEqual([failed.status, failed.code], [502, "not_sent"]);
});

test("nobody else can read the thread", async (t) => {
  const { state, team, asked } = await handedOver(t);
  assert.ok(!Buffer.from(state.split(".")[0], "base64url").toString().includes("C1"), "the channel is not readable");
  assert.equal((await team({ state: asked.state })).code, "no_team");
  assert.equal((await team({})).code, "no_team");
  assert.equal((await team({ state: `${state}x` })).code, "conversation_expired");
});

test("many chats share what Slack allows", async () => {
  const world = slack();
  const team = createTeam({ live: true, botToken: "x", secret }, { fetch: world.fetch, log: quiet });
  let next;
  for (let i = 0; i < 9; i++) {
    const state = { id: `chat-${i}`, messages: [{ role: "user", content: "hi" }] };
    team.join(state, { channel: "C1", thread: "1.0", seen: "1.0" });
    ({ next } = await team.visit(state, {}));
  }
  assert.equal(next, 12_000);
});
