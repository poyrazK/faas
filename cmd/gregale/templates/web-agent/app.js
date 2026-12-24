// HTTP routes:
//   GET  /            the chat page, to link to or open in a webview
//   GET  /agent.js    the script tag for a website: a button and the chat page
//   POST /v1/chat     one message; the answer streams as Server-Sent Events
//   GET  /healthz     health check; never calls the model
import { randomBytes } from "node:crypto";
import { createServer } from "node:http";
import { readFileSync } from "node:fs";
import { limits, VisitorLimiter } from "./limits.js";
import { runTurn, TurnError } from "./loop.js";
import { newConversation, openState, sealState, visitorID } from "./state.js";

const file = (name, type) => ({ type, body: readFileSync(new URL(`./public/${name}`, import.meta.url)) });
const assets = {
  "/": file("chat.html", "text/html; charset=utf-8"),
  "/chat.js": file("chat.js", "text/javascript; charset=utf-8"),
  "/chat.css": file("chat.css", "text/css; charset=utf-8"),
  "/agent.js": file("agent.js", "text/javascript; charset=utf-8"),
};

// frameAncestors lists the sites that may show the chat. The browser enforces
// it, so another site cannot embed your agent and spend your model budget.
export function frameAncestors(origins) {
  for (const origin of origins) {
    let url;
    try {
      url = new URL(origin);
    } catch {
      throw new Error(`agent.json: allowed_origins has ${JSON.stringify(origin)}; use an origin such as https://example.com`);
    }
    if (url.origin !== origin || !["http:", "https:"].includes(url.protocol)) {
      throw new Error(`agent.json: allowed_origins has ${JSON.stringify(origin)}; use ${url.origin === "null" ? "an https:// origin" : url.origin}`);
    }
  }
  return ["'self'", "http://localhost:*", ...origins].join(" ");
}

export function createApp({ client, secret, config, system, tools, gateway = false, limiter = new VisitorLimiter(), log = console }) {
  if (typeof secret !== "string" || secret.length < 32) throw new Error("AGENT_SECRET must have at least 32 characters");
  const csp = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; " +
    `frame-ancestors ${frameAncestors(config.allowed_origins ?? [])}`;

  async function chat(req, res) {
    // A JSON body makes a browser ask permission first, which this app never
    // gives, so a page on another site cannot post here.
    if (!/^application\/json\b/i.test(req.headers["content-type"] ?? "")) return problem(res, 415, "json_required", "Send a JSON body.");
    const body = await readJSON(req);
    const message = typeof body?.message === "string" ? body.message.trim() : "";
    if (!message) return problem(res, 400, "message_required", "Write a message first.");
    if (message.length > limits.messageChars) return problem(res, 400, "message_too_long", `Please keep messages under ${limits.messageChars} characters.`);
    const state = body.state == null ? newConversation() : openState(secret, body.state);
    if (!state) return problem(res, 409, "conversation_expired", "This conversation has expired. Please start a new one.");
    if (state.turns >= limits.turns || state.messages.reduce((n, m) => n + m.content.length, message.length) > limits.historyChars) {
      return problem(res, 409, "conversation_full", "This conversation is too long. Please start a new one.");
    }
    const visitor = visitorID(secret, clientAddress(req));
    const leave = limiter.enter(visitor);
    if (!leave) return problem(res, 429, "too_many_messages", "You're sending messages too quickly. Please wait a minute.");

    const abort = new AbortController();
    res.on("close", () => abort.abort());
    res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-store", "x-accel-buffering": "no", "x-content-type-options": "nosniff" });
    const send = (event, data) => res.write(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`);
    // Starts the response at once and keeps it open while the model thinks.
    res.write(": ok\n\n");
    const ping = setInterval(() => res.write(": ping\n\n"), 15_000);
    try {
      const turn = state.turns + 1;
      const reply = await runTurn({
        client, model: config.model, system, tools, history: state.messages, message, signal: abort.signal, log,
        headers: gateway ? gatewayHeaders(config, visitor, `${state.id}.${turn}.${randomBytes(4).toString("hex")}`) : {},
        onText: (text) => send("text", { text }),
        onTool: (name) => send("tool", { name }),
      });
      const messages = [...state.messages, { role: "user", content: message }, { role: "assistant", content: reply }];
      send("done", { state: sealState(secret, { ...state, at: Date.now(), turns: turn, messages }) });
    } catch (err) {
      if (!abort.signal.aborted) send("error", visitorError(err, log));
    } finally {
      clearInterval(ping);
      leave();
      res.end();
    }
  }

  return createServer((req, res) => {
    // Not new URL(): it throws on a path such as "//", which would end the
    // process for everyone.
    const path = req.url.split("?")[0];
    if (req.method === "POST" && path === "/v1/chat") {
      chat(req, res).catch((err) => {
        if (!res.headersSent) return problem(res, err instanceof TurnError ? 400 : 500, err.code ?? "internal", err instanceof TurnError ? err.message : "Something went wrong.");
        res.destroy();
      });
      return;
    }
    if (req.method !== "GET" && req.method !== "HEAD") return problem(res, 404, "not_found", "Not found.");
    if (path === "/healthz") return json(res, 200, { ok: true });
    if (path === "/config.json") return json(res, 200, { name: config.name, greeting: config.greeting });
    const asset = assets[path];
    if (!asset) return problem(res, 404, "not_found", "Not found.");
    res.writeHead(200, { "content-type": asset.type, "cache-control": "public, max-age=300", "content-security-policy": csp,
      "x-content-type-options": "nosniff", "referrer-policy": "no-referrer" });
    res.end(req.method === "HEAD" ? undefined : asset.body);
  });
}

// gatewayHeaders attribute the call in the AI gateway. Each request is its own
// trace, a retried message too: trace limits never reset, so a trace used
// again would lock the chat for good.
export function gatewayHeaders(config, visitor, trace) {
  const name = String(config.name ?? "").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "").slice(0, 32) || "agent";
  return { "X-Gregale-AI-User": visitor, "X-Gregale-AI-Trace": trace, "X-Gregale-AI-Tags": `agent=${name},surface=web` };
}

// clientAddress reads the address Gregale's edge sets. The edge replaces any
// X-Forwarded-For the visitor sent.
function clientAddress(req) {
  return String(req.headers["x-forwarded-for"] ?? "").split(",")[0].trim() || req.socket.remoteAddress;
}

// visitorError hides the cause from the visitor and logs it for you.
function visitorError(err, log) {
  if (err instanceof TurnError) return { code: err.code, message: err.message };
  log.error("chat failed:", err?.status ?? "", err?.message ?? err);
  if (err?.status === 429) return { code: "limit_reached", message: "I've reached my limit for now. Please try again later." };
  return { code: "unavailable", message: "I can't answer right now. Please try again in a moment." };
}

async function readJSON(req) {
  const chunks = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > limits.bodyBytes) throw new TurnError("too_large", "This conversation is too long. Please start a new one.");
    chunks.push(chunk);
  }
  try {
    return JSON.parse(Buffer.concat(chunks).toString("utf8"));
  } catch {
    throw new TurnError("invalid_json", "The request is not valid JSON.");
  }
}

function json(res, status, value) {
  res.writeHead(status, { "content-type": "application/json", "cache-control": "no-store", "x-content-type-options": "nosniff" });
  res.end(JSON.stringify(value));
}

function problem(res, status, code, message) {
  json(res, status, { code, message });
}
