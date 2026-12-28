// agent-team-node — several stateless agents working on one mission.
//
// The same code plays three roles, one per thread (roles/index.js):
//   lead      your backend's thread: starts the mission, queues one job per
//             item, collects the results, hands them to a reviewer
//   worker    a thread the worker pool starts for one queued job
//   reviewer  a thread another app's handoff starts
//
// Routes:
//   trigger record (POST)      one slice of a thread (agent.js)
//   GET /threads/:id           the thread, for your backend; needs
//                              Authorization: Bearer $AGENT_READ_TOKEN
//   POST /realtime/connect     refused: the inboxes take no browser clients
//
// Settings: DATABASE_URL (attach a Postgres database), AGENT_READ_TOKEN
// (GET /threads is off without it), REVIEW_AGENT (optional: the app that
// reviews, instead of the first one found), GREGALE_API_URL.
import { timingSafeEqual } from "node:crypto";
import { handleSlice, parseRecord } from "./agent.js";
import { GregalePlatform } from "./platform.js";
import { nextStep } from "./roles/index.js";
import { PostgresStore } from "./store.js";
import { GregaleTools } from "./tools.js";

let deps;

function dependencies() {
  if (!deps) {
    const platform = new GregalePlatform();
    deps = { store: new PostgresStore(), next: nextStep, platform, tools: new GregaleTools({ platform }) };
  }
  return deps;
}

function json(statusCode, value) {
  return { statusCode, headers: { "content-type": "application/json" }, body: JSON.stringify(value) };
}

function parseBody(event) {
  const body = event?.body;
  if (body && typeof body === "object") return body;
  try {
    return JSON.parse(body ?? "");
  } catch {
    return null;
  }
}

function authorized(event) {
  const want = Buffer.from(process.env.AGENT_READ_TOKEN ?? "");
  const got = Buffer.from(String(event?.headers?.authorization ?? event?.headers?.Authorization ?? "").replace(/^Bearer /, ""));
  return want.length > 0 && got.length === want.length && timingSafeEqual(got, want);
}

export async function handler(event, ctx) {
  const method = String(event?.method ?? "POST").toUpperCase();
  const path = String(event?.path ?? "/").split("?")[0];
  if (path.startsWith("/realtime/")) {
    return path === "/realtime/connect" ? json(403, { error: "the agent inboxes take no client connections" }) : json(200, {});
  }
  const thread = /^\/threads\/([A-Za-z0-9._:-]{1,64})$/.exec(path);
  if (method === "GET" && thread) {
    if (!authorized(event)) return json(404, { error: "not found" });
    return json(200, { thread_id: thread[1], messages: await dependencies().store.thread(thread[1]) });
  }
  // Gregale delivers records here and refuses anyone else's request to this
  // path. A record on any other path is a stranger's.
  if (!path.startsWith("/_triggers/")) return json(404, { error: "not found" });
  const message = parseRecord(parseBody(event));
  if (!message) {
    // Not an inbox message: complete it, since a retry cannot fix it.
    ctx.log.warn("ignored a record that is not an agent-inbox message");
    return json(200, { ignored: true });
  }
  const turn = await handleSlice(message, dependencies(), { log: ctx.log });
  if (turn.failed) {
    ctx.log.error("slice failed on its last attempt; the thread is closed", { thread_id: message.threadId,
      message_id: message.messageId, attempt: message.attempt, reason: turn.reason });
  } else {
    ctx.log.info("slice", { thread_id: message.threadId, message_id: message.messageId, attempt: message.attempt,
      skipped: turn.skipped === true, tool: turn.pending?.tool, final: turn.final === true });
  }
  return json(200, { ok: true });
}
