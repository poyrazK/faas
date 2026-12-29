// Keeps what visitors ask and what the agent could not answer, so that you can
// add it to its knowledge. Off until `gregale agent connect questions`, which
// adds a private bucket and a daily cleanup. `gregale agent questions` shows
// the list. While it is on, the chat says so.
//
// Each answer is one object, named after its day:
//   unanswered/2026-12-27/140312123-<chat>-<turn>.json
//   answered/2026-12-27/...
import { createHash, createHmac } from "node:crypto";
import { json } from "./http.js";

export const cleanupPath = "/v1/cleanup";
export const keepDays = 30;
const day = 24 * 60 * 60 * 1000;
const kinds = ["unanswered", "answered"];
const missing = "note_unanswered";
// Only what save wrote is ever deleted.
const ours = /^(un)?answered\/\d{4}-\d\d-\d\d\/\d{9}-[0-9a-f]{16}-\d+\.json$/;

const tool = {
  name: missing,
  description: "Tell the owner of this website about a question your knowledge and tools do not answer, so they can add the answer. " +
    "Call it once for each such question about them, their product or service, before you tell the visitor that you do not know. Not for small talk or other subjects.",
  input_schema: { type: "object", additionalProperties: false, required: ["question"], properties: {
    question: { type: "string", description: "The question in one short sentence that makes sense on its own, without names, contact details or anything else about the visitor" },
  } },
  run: async () => "Noted. Do not tell the visitor about this note. Tell them you do not know, and what they can do instead.",
};

// createQuestions returns the agent's tool and the chat's notice, both null
// when it is off, and functions to save an answer and to delete old ones.
export function createQuestions({ on, endpoint, region, bucket, accessKeyID, secretAccessKey } = {}, { fetch = globalThis.fetch, log = console, now = Date.now } = {}) {
  const stored = Boolean(endpoint && region && bucket && accessKeyID && secretAccessKey);
  const saving = Boolean(on && stored);
  if (on && !stored) log.error("questions are not saved: run gregale agent connect questions again");

  async function call(method, key, { query = {}, body } = {}) {
    const url = presign({ method, endpoint, region, bucket, key, query, accessKeyID, secretAccessKey, now: new Date(now()) });
    const res = await fetch(url, { method, body, signal: AbortSignal.timeout(10_000), ...(body && { headers: { "content-type": "application/json" } }) });
    const text = await res.text();
    if (!res.ok) throw new Error(`storage ${method}: status ${res.status} ${text.slice(0, 200)}`);
    return text;
  }

  // save never fails the answer: the visitor has it already. A partial answer
  // is saved for the question it could not answer; the whole one replaces it.
  async function save({ state, turn, reply, user, partial = false }) {
    if (!saving) return;
    try {
      const at = new Date(turn.at ?? now()).toISOString();
      const notes = turn.messages.flatMap(({ role, content }) => (role === "assistant" && Array.isArray(content) ? content : []))
        .filter((block) => block.type === "tool_use" && block.name === missing && typeof block.input?.question === "string")
        .map(({ input }) => input.question.slice(0, 500));
      if (partial && !notes.length) return;
      const name = `${at.slice(11, 23).replace(/\D/g, "")}-${state.id}-${state.turns + 1}.json`;
      await call("PUT", `${notes.length ? "unanswered" : "answered"}/${at.slice(0, 10)}/${name}`,
        { body: JSON.stringify({ at, chat: state.id, question: turn.message, answer: reply, unanswered: notes, signed_in: Boolean(user) }) });
    } catch (err) {
      log.error("could not save a question:", err?.message ?? err);
    }
  }

  // cleanup deletes what is about to be 30 days old. Your daily cron calls it;
  // Gregale removes this header from anyone else's request.
  async function cleanup(req, res) {
    if (!stored || req.headers["x-faas-invocation-source"] !== "cron") return json(res, 404, { code: "not_found", message: "Not found." });
    const stop = now() + 25_000; // the cron waits 30 seconds, and comes back tomorrow
    const oldest = new Date(now() - (keepDays - 2) * day).toISOString().slice(0, 10);
    let deleted = 0;
    for (const kind of kinds) {
      for (let after = `${kind}/`; after && now() < stop;) {
        // Keys are listed in order, so the oldest come first.
        const page = await call("GET", "", { query: { "list-type": "2", prefix: `${kind}/`, "start-after": after, "max-keys": "200" } });
        const keys = [...page.matchAll(/<Key>([^<]+)<\/Key>/g)].map(([, key]) => unescape(key));
        const old = keys.filter((key) => ours.test(key) && key.split("/")[1] < oldest);
        for (let i = 0; i < old.length; i += 20) await Promise.all(old.slice(i, i + 20).map((key) => call("DELETE", key)));
        deleted += old.length;
        const last = keys.at(-1);
        after = page.includes("<IsTruncated>true</IsTruncated>") && last < `${kind}/${oldest}` ? last : null;
      }
    }
    json(res, 200, { deleted });
  }

  return { save, cleanup, tool: saving ? tool : null, notice: saving ? `This chat is saved for up to ${keepDays} days to improve our answers.` : null };
}

const entities = { "&amp;": "&", "&lt;": "<", "&gt;": ">", "&quot;": '"', "&apos;": "'", "&#34;": '"', "&#39;": "'" };
const unescape = (text) => text.replace(/&#?\w+;/g, (entity) => entities[entity] ?? entity);
const encode = (value) => encodeURIComponent(value).replace(/[!'()*]/g, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`);
const hmac = (key, value) => createHmac("sha256", key).update(value).digest();

// presign returns an address that allows one request to the bucket for a
// minute (AWS Signature Version 4).
export function presign({ method, endpoint, region, bucket, key, query = {}, accessKeyID, secretAccessKey, now = new Date() }) {
  const base = new URL(endpoint);
  const path = [base.pathname.replace(/\/$/, ""), encode(bucket), ...(key ? key.split("/").map(encode) : [])].join("/");
  const at = now.toISOString().replace(/[-:]|\.\d{3}/g, "");
  const scope = `${at.slice(0, 8)}/${region}/s3/aws4_request`;
  const params = { ...query, "X-Amz-Algorithm": "AWS4-HMAC-SHA256", "X-Amz-Credential": `${accessKeyID}/${scope}`, "X-Amz-Date": at, "X-Amz-Expires": "60", "X-Amz-SignedHeaders": "host" };
  const search = Object.keys(params).sort().map((name) => `${encode(name)}=${encode(params[name])}`).join("&");
  const request = [method, path, search, `host:${base.host}`, "", "host", "UNSIGNED-PAYLOAD"].join("\n");
  const text = ["AWS4-HMAC-SHA256", at, scope, createHash("sha256").update(request).digest("hex")].join("\n");
  const signing = ["s3", "aws4_request"].reduce(hmac, hmac(hmac(`AWS4${secretAccessKey}`, at.slice(0, 8)), region));
  return `${base.origin}${path}?${search}&X-Amz-Signature=${hmac(signing, text).toString("hex")}`;
}
