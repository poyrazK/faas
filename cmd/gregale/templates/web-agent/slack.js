// The agent in Slack. It answers when someone mentions it in a channel, or
// writes to it directly. The thread is the conversation: the agent reads it
// from Slack each time, so there is nothing to store.
//
// Set up by `gregale agent connect slack`, which stores two secrets:
//   SLACK_SIGNING_SECRET   proves that a request comes from Slack
//   SLACK_BOT_TOKEN        reads the thread and posts the answer
import { createHmac, timingSafeEqual } from "node:crypto";
import { deliver, json, parseJSON, readBody } from "./http.js";
import { split } from "./answer.js";
import { userID } from "./state.js";

const maxSkewSeconds = 300;
const thinking = "Thinking…";
const answers = "gregale_agent_answer"; // marks which message a reply answers
const threadPages = 20; // of up to 999 messages
const note = `This conversation is in Slack, not in the chat on our website, and several people may take part in it. Write plain text without Markdown, and write a link as its plain address.`;

export function createSlack({ signingSecret, botToken, secret, answer, hand, log = console, fetch = globalThis.fetch, now = Date.now }) {
  const connected = Boolean(signingSecret && botToken);
  const seen = new Set();
  let self;

  async function call(method, params) {
    const res = await deliver(fetch, `https://slack.com/api/${method}`, {
      method: "POST",
      headers: { authorization: `Bearer ${botToken}`, "content-type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams(Object.entries(params).filter(([, value]) => value != null)),
    }, { repeatable: method !== "chat.postMessage" });
    const out = await res.json().catch(() => ({ error: `status ${res.status}` }));
    if (!out.ok) throw new Error(`Slack ${method}: ${out.error}`);
    return out;
  }

  function signed(req, body) {
    const at = req.headers["x-slack-request-timestamp"];
    if (!(Math.abs(now() / 1000 - Number(at)) < maxSkewSeconds)) return false;
    const want = Buffer.from(`v0=${createHmac("sha256", signingSecret).update(`v0:${at}:${body}`).digest("hex")}`);
    const got = Buffer.from(String(req.headers["x-slack-signature"] ?? ""));
    return got.length === want.length && timingSafeEqual(got, want);
  }

  // events serves POST /slack/events.
  async function events(req, res) {
    const raw = await readBody(req);
    const body = parseJSON(raw);
    // Slack checks the address before you can copy the secret from it. The
    // answer only repeats what was sent.
    if (body?.type === "url_verification" && typeof body.challenge === "string") return json(res, 200, { challenge: body.challenge.slice(0, 500) });
    if (!connected) return json(res, 503, { code: "not_connected", message: "Run gregale agent connect slack." });
    if (!signed(req, raw)) return json(res, 401, { code: "bad_signature", message: "This request is not signed by Slack." });
    json(res, 200, { ok: true });
    const event = body.type === "event_callback" ? body.event : null;
    if (!event || !isQuestion(event) || seen.has(body.event_id)) return;
    seen.add(body.event_id);
    if (seen.size > 1_000) seen.delete(seen.values().next().value);
    await hand(req, { kind: "slack", team: body.team_id, user: event.user, channel: event.channel, direct: event.channel_type === "im",
      ts: event.ts, thread: event.thread_ts, text: event.text, retry: req.headers["x-slack-retry-num"] != null });
  }

  // reply answers one message.
  async function reply(job) {
    self ??= await call("auth.test", {});
    const message = clean(job.text, self.user_id);
    // A direct chat is one conversation. In a channel each thread is one.
    const thread = job.thread ?? (job.direct ? undefined : job.ts);
    const said = await before(job);
    // Slack sends a message again when it did not hear back. If another
    // instance is already on it, its reply to this message is there.
    if (job.retry && said.some((m) => mine(m) && m.metadata?.event_type === answers && m.metadata.event_payload?.ts === job.ts)) return;
    const metadata = JSON.stringify({ event_type: answers, event_payload: { ts: job.ts } });
    const post = (text) => call("chat.postMessage", { channel: job.channel, thread_ts: thread, text, metadata, unfurl_links: "false", unfurl_media: "false" });
    if (!message) return void (await post("Hi! What would you like to know?"));
    const placeholder = await post(thinking);
    const history = said.filter((m) => Number(m.ts) < Number(job.ts)).map(asMessage).filter(Boolean);
    const text = await answer({ message, history, who: userID(secret, `slack:${job.team}:${job.user}`), surface: "slack", note });
    const [first, ...more] = pieces(text);
    const update = (text) => call("chat.update", { channel: job.channel, ts: placeholder.ts, text });
    let shown = false;
    try {
      await update(first);
      shown = true;
      for (const part of more) await post(part);
    } catch (err) {
      // Nobody should wait for the rest, or take half an answer for a whole one.
      await (shown ? post("The rest of my answer did not arrive. Please ask again.") : update("I couldn't post my answer. Please ask again.")).catch(() => {});
      throw err;
    }
  }

  // before reads what was said around the message. Without it the agent can
  // still answer, but does not remember.
  async function before({ channel, thread, ts, direct, retry }) {
    try {
      if (retry && !direct) thread ??= ts;
      if (thread) return await replies(channel, thread);
      if (!direct) return [];
      const oldest = String(Number(ts) - 24 * 3600);
      return ((await call("conversations.history", { channel, oldest, limit: 100, include_all_metadata: "true" })).messages ?? []).reverse();
    } catch (err) {
      log.error("could not read the conversation:", err?.message ?? err);
      return [];
    }
  }

  // replies reads a thread to its end: Slack lists the oldest messages first.
  async function replies(channel, ts) {
    let messages = [];
    let cursor;
    for (let page = 0; page < threadPages; page++) {
      const out = await call("conversations.replies", { channel, ts, cursor, limit: 999, include_all_metadata: "true" });
      // A later page may start with the thread's first message again.
      messages = [...messages, ...(out.messages ?? []).filter((m) => !page || m.ts !== ts)].slice(-1_000);
      cursor = out.response_metadata?.next_cursor;
      if (!cursor) break;
    }
    return messages;
  }

  const mine = (m) => m.user === self.user_id || (m.bot_id && m.bot_id === self.bot_id);

  function asMessage(m) {
    const content = clean(m.text ?? "", self.user_id);
    if (!content || content === thinking) return null;
    if (mine(m)) return { role: "assistant", content };
    return isPerson(m) ? { role: "user", content } : null;
  }

  return { events, reply };
}

// isPerson leaves out bots, so two agents never talk to each other for ever,
// and notices such as "joined the channel".
export const isPerson = (m) => Boolean(m.user) && !m.bot_id && (!m.subtype || m.subtype === "file_share" || m.subtype === "thread_broadcast");

const isQuestion = (event) => isPerson(event) && typeof event.text === "string" &&
  (event.type === "app_mention" || (event.type === "message" && event.channel_type === "im"));

// clean turns Slack's markup into the text people see.
export function clean(text, self) {
  return text
    .replaceAll(`<@${self}>`, "")
    .replace(/<([^<>|]+)\|([^<>]*)>/g, (_, target, label) => (/^(https?|mailto):/.test(target) ? (label && !target.endsWith(label) ? `${label} (${target})` : target) : label || target))
    .replace(/<([^<>]+)>/g, "$1")
    .replaceAll("&lt;", "<").replaceAll("&gt;", ">").replaceAll("&amp;", "&")
    .trim();
}

// pieces fits an answer into Slack's messages. Escaped, it cannot notify a
// channel or a person, whatever the model wrote.
export function pieces(text) {
  const escape = (part) => part.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;");
  return split(text, 3_500).flatMap((part) => (escape(part).length > 4_000 ? split(part, 700) : [part])).map(escape);
}
