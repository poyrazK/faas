// A person from your team in the website's chat. After a visitor's chat was
// handed over in Slack, they and your team write to each other here: what the
// visitor writes goes to the Slack thread, and replies in the thread come back
// to the chat. The agent says nothing until it gets the chat back.
//
// The thread holds the conversation, so there is nothing to store. The chat
// asks for news every few seconds and keeps no request open, so the app is
// paused in between. On: `gregale agent connect handoff --to "#support" --live`.
//
// In the thread: a message that starts with // stays between your team, one
// that mentions the agent is for the agent, and !agent gives the chat back.
import { deliver } from "./http.js";
import { limits } from "./limits.js";
import { clean, isPerson, pieces } from "./slack.js";
import { openPending, sealPending } from "./state.js";

export const teamPath = "/v1/team";
export const teamNote = "They read this chat now. Reply in this thread and they see it on the website. Only text reaches them. Start a message with // to keep it between you. Write !agent to give the chat back to the assistant.";
const pollMs = 4_000;
const readsPerMinute = 45; // Slack allows a workspace about 50
const giveBack = /^!agent\b/i;

export function createTeam({ live, botToken, secret } = {}, { fetch = globalThis.fetch, log = console, now = Date.now } = {}) {
  const on = Boolean(live && botToken);
  const chats = new Map(); // which chats asked for news in the last minute
  let pausedUntil = 0;

  const join = (state, team) => (state.team = sealPending(secret, state.id, team));

  async function post({ channel, thread }, text) {
    const res = await deliver(fetch, "https://slack.com/api/chat.postMessage", {
      method: "POST", headers: { authorization: `Bearer ${botToken}`, "content-type": "application/json; charset=utf-8" },
      body: JSON.stringify({ channel, thread_ts: thread, text, unfurl_links: false, unfurl_media: false }),
    });
    const out = await res.json().catch(() => ({ error: `status ${res.status}` }));
    if (!out.ok) throw new Error(`Slack: ${out.error}`);
  }

  // news reads what people wrote in the thread since at.seen.
  async function news(at) {
    if (now() < pausedUntil) return { found: [], more: false };
    const res = await fetch("https://slack.com/api/conversations.replies", {
      method: "POST", signal: AbortSignal.timeout(10_000),
      headers: { authorization: `Bearer ${botToken}`, "content-type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({ channel: at.channel, ts: at.thread, oldest: at.seen, limit: "200" }),
    });
    if (res.status === 429) {
      pausedUntil = now() + Math.min(Number(res.headers.get("retry-after")) || 30, 120) * 1_000;
      await res.body?.cancel();
      return { found: [], more: false };
    }
    const out = await res.json().catch(() => ({ error: `status ${res.status}` }));
    if (!out.ok) throw new Error(`Slack: ${out.error}`);
    const found = (out.messages ?? []).filter((m) => m.ts !== at.thread && Number(m.ts) > Number(at.seen));
    return { found, more: Boolean(out.has_more && found.length) };
  }

  // wait says when a chat may ask again. All chats share what Slack allows.
  function wait(id, more) {
    for (const [chat, at] of chats) if (now() - at > 60_000) chats.delete(chat);
    chats.set(id, now());
    return more ? 500 : Math.max(pollMs, Math.ceil((chats.size * 60_000) / readsPerMinute), pausedUntil - now());
  }

  // visit is one request of a chat the team has: it brings what the visitor
  // wrote, if anything, and returns what the team wrote. It changes state.
  async function visit(state, { text = "", leave = false }) {
    const at = openPending(secret, state.id, state.team);
    const messages = [];
    let back = false;
    let more = false;
    try {
      const read = await news(at);
      more = read.more;
      for (const m of read.found) {
        at.seen = m.ts;
        const raw = m.text ?? "";
        const said = clean(raw, at.bot);
        if (!isPerson(m) || !said || said.startsWith("//") || (at.bot && raw.includes(`<@${at.bot}>`))) continue;
        if (giveBack.test(said)) {
          back = true;
          break;
        }
        messages.push(said);
        remember(state, "assistant", `[A person from the team wrote:] ${said}`);
      }
    } catch (err) {
      log.error("could not read what the team wrote:", err?.message ?? err);
    }
    // Written before they knew the assistant is back: it is for the assistant.
    const sent = Boolean(text && !back);
    if (sent) {
      for (const part of pieces(text)) await post(at, `Visitor: ${part}`);
      remember(state, "user", text);
    }
    if (back || leave) {
      await post(at, back ? "The assistant has the chat again." : "The visitor went back to the assistant. They do not see new replies here.").catch((err) => log.error("the team was not told:", err?.message ?? err));
      remember(state, "assistant", "[The person from the team has left. The assistant answers again.]");
      delete state.team;
      chats.delete(state.id);
    } else {
      join(state, at);
    }
    return { messages, team: !back && !leave, sent, ...(!back && !leave && { next: wait(state.id, more) }) };
  }

  return { on, join, visit };
}

// remember keeps the chat for the assistant, which may get it back. A long one
// loses its beginning and not the assistant.
function remember(state, role, content) {
  state.messages.push({ role, content });
  let size = state.messages.reduce((n, m) => n + m.content.length, 0);
  while (size > limits.historyChars / 2 && state.messages.length > 1) size -= state.messages.shift().content.length;
  while (state.messages[0].role === "assistant" && state.messages.length > 1) state.messages.shift();
}
