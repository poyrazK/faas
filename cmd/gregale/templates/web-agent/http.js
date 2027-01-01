// Small HTTP helpers and what every way in shares: the website's chat, Slack,
// Discord and MCP.
import { limits } from "./limits.js";
import { TurnError } from "./loop.js";

// gatewayHeaders attribute the call in the AI gateway. Each message is its own
// trace, a retried one too: trace limits never reset, so a trace used again
// would lock the chat for good.
export function gatewayHeaders(config, visitor, trace, surface = "web") {
  const name = String(config.name ?? "").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "").slice(0, 32) || "agent";
  return { "X-Gregale-AI-User": visitor, "X-Gregale-AI-Trace": trace, "X-Gregale-AI-Tags": `agent=${name},surface=${surface}` };
}

// clientAddress reads the address Gregale's edge sets. The edge replaces any
// X-Forwarded-For the visitor sent.
export function clientAddress(req) {
  return String(req.headers["x-forwarded-for"] ?? "").split(",")[0].trim() || req.socket.remoteAddress;
}

// visitorError hides the cause from the visitor and logs it for you.
export function visitorError(err, log) {
  if (err instanceof TurnError) return { code: err.code, message: err.message };
  log.error("chat failed:", err?.status ?? "", err?.message ?? err);
  if (err?.status === 429 || err?.status === 402) return { code: "limit_reached", message: "I've reached my limit for now. Please try again later." };
  return { code: "unavailable", message: "I can't answer right now. Please try again in a moment." };
}

// deliver calls another service's API. It waits and tries again when the
// service asks for that, and after a brief failure if the call is repeatable:
// one that does no harm when it arrives twice.
export async function deliver(fetch, url, init, { repeatable = false, tries = 4 } = {}) {
  for (let attempt = 1; ; attempt++) {
    let res;
    try {
      res = await fetch(url, { ...init, signal: AbortSignal.timeout(20_000) });
    } catch (err) {
      if (!repeatable || attempt === tries) throw err;
    }
    if (res && (attempt === tries || !(res.status === 429 || (repeatable && res.status >= 500)))) return res;
    const seconds = Number(res?.headers.get("retry-after") ?? attempt);
    await res?.body?.cancel();
    await new Promise((done) => setTimeout(done, Math.min(seconds >= 0 ? seconds : attempt, 60) * 1_000));
  }
}

export async function readBody(req) {
  const chunks = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > limits.bodyBytes) throw new TurnError("too_large", "This conversation is too long. Please start a new one.");
    chunks.push(chunk);
  }
  return Buffer.concat(chunks).toString("utf8");
}

export function parseJSON(text) {
  try {
    return JSON.parse(text);
  } catch {
    throw new TurnError("invalid_json", "The request is not valid JSON.");
  }
}

export function json(res, status, value, headers = {}) {
  res.writeHead(status, { "content-type": "application/json", "cache-control": "no-store", "x-content-type-options": "nosniff", ...headers });
  res.end(JSON.stringify(value));
}

export function problem(res, status, code, message) {
  json(res, status, { code, message });
}
