// agent-chat-node — a chat page for a hosted agent.
//
//   GET  /            the page, for a signed-in visitor
//   POST /chat/token  a short-lived token for the visitor's conversation
//   POST /chat/new    deletes that conversation and starts another
//   GET  /healthz
//
// The page then talks to Gregale itself: this server sees no message.
//
// Settings: CHAT_API_KEY, DEMO_PASSWORD, AGENT (default "support"),
// CHAT_FILES=1 to let visitors send files, CONVERSATION_BUDGET_USD to limit
// what the model calls of one conversation cost, PUBLIC_URL when the page's address is not the one requests arrive with.
import { createHmac, timingSafeEqual } from "node:crypto";
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import { pathToFileURL } from "node:url";
import { Gregale } from "./gregale.js";

const tokenMessages = 50;
const tokenSeconds = 3600;
const cookieSeconds = 30 * 24 * 3600; // a conversation lives 30 days after its last message
const cookieName = "agent_chat";

const file = (name, type) => ({ type, body: readFileSync(new URL(`./public/${name}`, import.meta.url)) });
const pages = {
  "/": file("index.html", "text/html; charset=utf-8"),
  "/chat.css": file("chat.css", "text/css; charset=utf-8"),
  "/page.js": file("page.js", "text/javascript; charset=utf-8"),
  "/chat.js": file("chat.js", "text/javascript; charset=utf-8"),
};

const same = (a, b) => {
  const [x, y] = [Buffer.from(a), Buffer.from(b)];
  return x.length === y.length && timingSafeEqual(x, y);
};

// visitorOf returns the ID of the signed-in visitor, or null. REPLACE IT with
// your own login: this one is HTTP Basic with any name and one shared
// password, for trying the starter. Every message costs you money, so do not
// let everyone in without a limit of your own.
export function visitorOf(req, { password }) {
  const [scheme, value] = String(req.headers.authorization ?? "").split(" ");
  if (!password || scheme !== "Basic" || !value) return null;
  const text = Buffer.from(value, "base64").toString();
  const cut = text.indexOf(":");
  return cut > 0 && same(text.slice(cut + 1), password) ? text.slice(0, cut) : null;
}

export function createApp({ gregale, password, agent = "support", publicURL = "", files = false, budgetUSD = 0, log = console }) {
  const publicOrigin = publicURL && new URL(publicURL).origin;

  // The cookie holds the conversation's ID, signed for this visitor, so
  // nobody can open another visitor's conversation.
  const sign = (visitor, id) => createHmac("sha256", `agent-chat:${gregale.key}`).update(JSON.stringify([visitor, id])).digest("base64url");
  const cookieFor = (visitor, id, secure) =>
    `${cookieName}=${id}.${sign(visitor, id)}; Path=/chat; HttpOnly; SameSite=Strict; Max-Age=${cookieSeconds}${secure ? "; Secure" : ""}`;
  function conversationOf(req, visitor) {
    const value = String(req.headers.cookie ?? "").split("; ").find((c) => c.startsWith(`${cookieName}=`))?.slice(cookieName.length + 1) ?? "";
    const cut = value.indexOf(".");
    const id = value.slice(0, cut);
    return cut > 0 && same(value.slice(cut + 1), sign(visitor, id)) ? id : null;
  }

  function originOf(req) {
    if (publicOrigin) return publicOrigin;
    const proto = String(req.headers["x-forwarded-proto"] ?? "http").split(",")[0].trim();
    return `${proto === "https" ? "https" : "http"}://${req.headers.host}`;
  }

  function send(res, status, type, body, headers = {}) {
    res.writeHead(status, { "content-type": type, "cache-control": "no-store", "referrer-policy": "no-referrer", "x-content-type-options": "nosniff",
      "content-security-policy": `default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self' ${new URL(gregale.apiURL).origin}; form-action 'none'; base-uri 'none'; frame-ancestors 'none'`,
      ...headers });
    res.end(body);
  }
  const json = (res, status, body, headers) => send(res, status, "application/json", JSON.stringify(body), headers);

  async function access(req, visitor, origin) {
    const token = (id) => gregale.createToken(id, { origin, maxMessages: tokenMessages, ttlSeconds: tokenSeconds, files });
    let id = conversationOf(req, visitor);
    if (id && req.url === "/chat/new") {
      // A conversation that is gone already is what the visitor wants.
      await gregale.deleteConversation(id).catch((err) => { if (err.status !== 404) throw err; });
      id = null;
    }
    if (id) {
      try {
        return { id, token: await token(id) };
      } catch (err) {
        if (err.status !== 404) throw err; // expired or deleted: start another
      }
    }
    id = await gregale.startConversation(agent, budgetUSD);
    return { id, token: await token(id) };
  }

  return async function handle(req, res) {
    if (req.method === "GET" && req.url === "/healthz") return send(res, 200, "text/plain", "ok");
    const visitor = visitorOf(req, { password });
    if (!visitor) return send(res, 401, "text/plain", "Sign in", { "www-authenticate": 'Basic realm="chat", charset="UTF-8"' });
    const page = req.method === "GET" && Object.hasOwn(pages, req.url) && pages[req.url];
    if (page) return send(res, 200, page.type, page.body);
    if (req.method !== "POST" || !["/chat/token", "/chat/new"].includes(req.url)) return send(res, 404, "text/plain", "Not found");
    const origin = originOf(req);
    // Another site must not start conversations with this visitor's sign-in.
    if (req.headers.origin !== origin) return json(res, 403, { error: "This page is not allowed to start a chat." });
    try {
      const { id, token } = await access(req, visitor, origin);
      return json(res, 200, { api_url: gregale.apiURL, chat: id, token: token.token, expires_at: token.expires_at, ...(files && { files }) },
        { "set-cookie": cookieFor(visitor, id, origin.startsWith("https:")) });
    } catch (err) {
      log.error(err.message); // the message never holds the key or a token
      return json(res, 502, { error: "The chat is not available right now. Try again in a minute." });
    }
  };
}

// budgetOf reads CONVERSATION_BUDGET_USD. A value that is no amount stops the
// server: without it, chats would run with no limit.
export function budgetOf(value) {
  if (!value?.trim()) return 0;
  const usd = Number(value);
  if (!(usd >= 0.01 && usd <= 1_000_000)) throw new Error(`CONVERSATION_BUDGET_USD must be an amount in US dollars from 0.01, such as 2 or 0.50, not ${JSON.stringify(value)}`);
  return usd;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const handle = createApp({ gregale: new Gregale(), password: process.env.DEMO_PASSWORD, agent: process.env.AGENT || undefined,
    publicURL: process.env.PUBLIC_URL, files: process.env.CHAT_FILES === "1", budgetUSD: budgetOf(process.env.CONVERSATION_BUDGET_USD) });
  createServer((req, res) => {
    handle(req, res).catch((err) => { console.error(err); res.destroy(); });
  }).listen(process.env.PORT || 8080);
}
