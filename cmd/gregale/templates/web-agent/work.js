// Slack and Discord want an answer within three seconds, and the agent needs
// longer. So the app says "got it" at once and hands the message to itself in
// a second request, signed with AGENT_SECRET. That request stays open while
// the agent works: Gregale pauses an app that has no request to serve.
import { createHmac, timingSafeEqual } from "node:crypto";
import { json, parseJSON, readBody } from "./http.js";

export const workPath = "/v1/work";
const maxAgeSeconds = 300;

const sign = (secret, at, body) => createHmac("sha256", secret).update(`work\0${at}\0${body}`).digest();

// createWork returns hand, which passes a job on, and serve, which runs one.
// runners maps a job's kind to its function.
export function createWork({ secret, runners, log = console, fetch = globalThis.fetch, now = Date.now }) {
  const run = async (job) => {
    try {
      await runners[job.kind](job);
    } catch (err) {
      log.error(`${job.kind} answer failed:`, err?.message ?? err);
    }
  };

  // hand uses the address the first request came to. Only this app's own
  // addresses reach it, so the job cannot be sent elsewhere.
  async function hand(req, job) {
    const at = String(Math.floor(now() / 1000));
    const body = JSON.stringify(job);
    const scheme = req.headers["x-forwarded-proto"] === "https" ? "https" : "http";
    try {
      const res = await fetch(`${scheme}://${req.headers.host}${workPath}`, {
        method: "POST", redirect: "error", body,
        headers: { "content-type": "application/json", "x-agent-work": `${at}.${sign(secret, at, body).toString("base64url")}` },
      });
      if (res.status !== 200) throw new Error(`status ${res.status}`);
      // Reads to the end, so the request stays open. It may break off after
      // the work has started; the work goes on without it.
      res.text().catch(() => {});
    } catch (err) {
      log.error("could not hand the message on, answering it here:", err?.message ?? err);
      await run(job);
    }
  }

  async function serve(req, res) {
    const body = await readBody(req);
    const [at, signature] = String(req.headers["x-agent-work"] ?? "").split(".");
    const got = Buffer.from(signature ?? "", "base64url");
    const want = sign(secret, at, body);
    if (got.length !== want.length || !timingSafeEqual(got, want) || !(Math.abs(now() / 1000 - Number(at)) < maxAgeSeconds)) {
      return json(res, 404, { code: "not_found", message: "Not found." });
    }
    res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-store", "x-accel-buffering": "no" });
    res.write(": ok\n\n");
    const ping = setInterval(() => res.write(": ping\n\n"), 15_000);
    await run(parseJSON(body));
    clearInterval(ping);
    res.end();
  }

  return { hand, serve };
}
