// Hands a visitor over to your team, when the agent cannot help or they ask
// for a person. The visitor gives an email address and approves what is sent.
//
// Set up by `gregale agent connect handoff`, which stores:
//   AGENT_HANDOFF_TO     a Slack channel, or an email address
//   AGENT_HANDOFF_FROM   the sender, for email
//   AGENT_HANDOFF_LIVE   "on" when your team answers in the chat (team.js)
import { pieces } from "./slack.js";
import { deliver } from "./http.js";
import { limits } from "./limits.js";
import { Handover } from "./loop.js";
import { teamNote } from "./team.js";

const maxChatChars = 20_000;

// handoffTool returns the tool, or null when nobody is set to receive a chat.
export function handoffTool({ to, from, live, botToken, emailURL, identityURL } = {}, { name, fetch = globalThis.fetch, log = console, now = Date.now }) {
  if (!to) return null;
  const byEmail = to.includes("@");
  if (byEmail ? !(from && emailURL && identityURL) : !botToken) {
    log.error(`chats cannot be handed over: ${byEmail ? "run gregale agent connect handoff" : "connect Slack first"}`);
    return null;
  }
  const send = byEmail ? mail : slack;
  const joins = live && !byEmail; // the team answers in the chat itself
  let hour = { since: 0, count: 0, visitors: new Map() };

  return {
    name: "contact_team",
    title: "Send this chat to our team?",
    description: joins
      ? "Bring a person from the team behind this website into this chat. Use it when the visitor asks for a person, or when you cannot help and they want one. " +
        "Ask once for an email address, in case they leave before the team answers; never guess it, and go on without one if they do not want to give it. The visitor confirms before anything is sent."
      : "Send this chat to the people behind this website, who answer by email. Use it when the visitor asks for a person, or when you cannot help and they want to be contacted. " +
        "Ask for their email address first; never guess it. The visitor confirms before anything is sent.",
    input_schema: { type: "object", additionalProperties: false, required: joins ? ["summary"] : ["email", "summary"], properties: {
      email: { type: "string", description: "The address the visitor gave in this chat" },
      summary: { type: "string", description: "What they need, in one or two sentences" },
    } },
    approve: true,
    run: async ({ email, summary }, { user, visitor, key, conversation }) => {
      // One plain address: it goes into a mail header.
      if (joins && !email) email = "";
      else if (typeof email !== "string" || email.length > 254 || !/^[^\s@<>,;:"()[\]\\]+@[^\s@<>,;:"()[\]\\]+\.[^\s@<>,;:"()[\]\\]+$/.test(email)) throw new Error("That is not an email address. Ask the visitor again.");
      if (typeof summary !== "string" || !summary.trim()) throw new Error("Say what the visitor needs.");
      if (now() - hour.since >= 3_600_000) hour = { since: now(), count: 0, visitors: new Map() };
      const { visitors } = hour;
      const mine = visitors.get(visitor) ?? 0;
      if (mine >= limits.handoffsPerVisitor) throw new Error("This visitor's chat went to the team several times already. Tell them the team will answer.");
      if (hour.count >= limits.handoffsPerHour) throw new Error("The team gets too many messages right now. Ask the visitor to try again later.");
      const counted = hour;
      counted.count++;
      visitors.set(visitor, mine + 1);
      const about = [email ? `Reply to: ${email}` : "They gave no email address.", ...(user ? [`Signed in as: ${[user.name, user.id].filter(Boolean).join(", ")}`] : []), "", summary.trim().slice(0, 2_000)].join("\n");
      let team;
      try {
        team = await send({ about, email, key, chat: transcript(conversation, name) });
      } catch (err) {
        // It reached nobody, so it does not count.
        counted.count--;
        visitors.set(visitor, visitors.get(visitor) - 1);
        log.error("a chat was not handed over:", err?.message ?? err);
        throw new Error("It could not be sent. Tell the visitor so, and how else to reach the team if you know.");
      }
      if (joins) return new Handover("Sent. The team has the chat now and answers in it. Tell the visitor that someone will write here soon, in one short sentence. You do not answer again until the team gives the chat back.", team);
      return `Sent. The team will answer at ${email}.`;
    },
  };

  async function slack({ about, chat }) {
    const post = async (text, thread) => {
      const res = await deliver(fetch, "https://slack.com/api/chat.postMessage", {
        method: "POST", headers: { authorization: `Bearer ${botToken}`, "content-type": "application/json; charset=utf-8" },
        body: JSON.stringify({ channel: to, text, ...(thread && { thread_ts: thread }), unfurl_links: false, unfurl_media: false }),
      });
      const out = await res.json().catch(() => ({ error: `status ${res.status}` }));
      if (!out.ok) throw new Error(`Slack: ${out.error}`);
      return out;
    };
    const [first, ...more] = pieces(`Someone in the chat of ${name} needs a person.\n${about}`);
    const opened = await post(first);
    try {
      for (const part of [...more, ...pieces(chat), ...(joins ? [teamNote] : [])]) await post(part, opened.ts);
    } catch (err) {
      log.error("the team got the request without the whole chat:", err?.message ?? err);
    }
    // Someone may have answered while the chat was still being posted.
    return { channel: opened.channel ?? to, thread: opened.ts, seen: opened.ts, bot: opened.message?.user };
  }

  async function mail({ about, email, key, chat }) {
    const id = await (await deliver(fetch, `${identityURL}?audience=gregale:email`, {}, { repeatable: true })).json();
    const res = await deliver(fetch, `${emailURL}/messages`, {
      method: "POST",
      headers: { authorization: `Bearer ${id.access_token}`, "content-type": "application/json", "idempotency-key": `handoff-${key}` },
      body: JSON.stringify({ from, to: [to], subject: `${name.replace(/\s+/g, " ").slice(0, 80)}: someone in the chat needs a person`, headers: { "Reply-To": email }, text: `${about}\n\n---- The chat ----\n\n${chat}\n` }),
    }, { repeatable: true });
    if (!res.ok) throw new Error(`email: status ${res.status} ${(await res.text()).slice(0, 300)}`);
  }
}

// transcript keeps the newest part of a long chat.
function transcript(conversation, name) {
  const text = conversation.map(({ role, content }) => `${role === "user" ? "Visitor" : name}: ${content}`).join("\n\n");
  return text.length > maxChatChars ? `[The beginning is left out]\n\n${text.slice(-maxChatChars)}` : text;
}
