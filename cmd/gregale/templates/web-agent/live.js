// Settings that change without a deploy: `gregale agent settings`, or the
// dashboard. Gregale keeps them, and this app looks for newer ones when
// someone uses the agent. A setting that is not set there comes from the
// files. When Gregale cannot be reached, the agent goes on with what it has.
import { createServer } from "node:http";
import { loadAgent } from "./config.js";

const everyMs = 5_000;
const timeoutMs = 2_000;
const missingMs = 60_000; // how often to look when nothing is set there
const failedMs = 30_000;
const unchanging = ["/healthz", "/chat.js", "/chat.css"];

// createLive returns next, which gives newer settings or null, and call, which
// asks Gregale about this agent.
export function createLive({ apiURL, identityURL } = {}, { fetch = globalThis.fetch, log = console, now = Date.now } = {}) {
  const on = Boolean(apiURL && identityURL);
  let tag = null;
  let lookAt = 0;
  let looking = null;
  let token = null;

  async function call(path, { headers, ms = 10_000, ...init } = {}) {
    const signal = AbortSignal.timeout(ms);
    if (!token || token.until <= now()) {
      const res = await fetch(`${identityURL}?audience=gregale:web-agents`, { signal });
      if (!res.ok) throw new Error(`identity: status ${res.status}`);
      const { access_token: value, expires_in: seconds } = await res.json();
      token = { value, until: now() + Math.max((seconds ?? 0) - 60, 0) * 1000 };
    }
    const res = await fetch(`${apiURL.replace(/\/+$/, "")}/v1/runtime/web-agent${path}`, { ...init, signal, headers: { ...(init.body && { "content-type": "application/json" }), ...headers, authorization: `Bearer ${token.value}` } });
    if (res.status === 401 || res.status === 403) token = null; // it may be refused after the app moved to another instance
    return res;
  }

  async function look() {
    const res = await call("", { ms: timeoutMs, headers: tag ? { "if-none-match": tag } : {} });
    if (res.status === 304) return null;
    if (res.status === 404) {
      lookAt = now() + missingMs;
      return null;
    }
    if (!res.ok) throw new Error(`settings: status ${res.status}`);
    const found = await res.json();
    return { ...found, tag: res.headers.get("etag") };
  }

  return {
    call,
    // used marks settings as the ones in use, so they are not sent again.
    used: (found) => (tag = found.tag),
    next() {
      if (!on || (!looking && now() < lookAt)) return Promise.resolve(null);
      looking ??= Promise.resolve().then(() => {
        lookAt = now() + everyMs;
        return look();
      }).catch((err) => {
        lookAt = now() + failedMs; // a visitor waits for each look
        log.error("live settings not read:", err?.message ?? err);
        return null;
      }).finally(() => (looking = null));
      return looking;
    },
  };
}

// serveLive answers each request with the newest agent. build makes the app
// for what loadAgent returns.
export function serveLive({ live, build, load = loadAgent, log = console }) {
  let app = build(load());
  let changing = null;

  async function refresh() {
    const found = await live.next();
    if (!found) return;
    try {
      app = build(load(undefined, found));
    } catch (err) {
      log.error("live settings not used:", err?.message ?? err);
    }
    live.used(found); // these cannot work either way: do not read them again
  }

  return createServer(async (req, res) => {
    const path = req.url.split("?")[0];
    if (!unchanging.includes(path)) {
      // Every request that comes while newer settings are on the way waits.
      changing ??= refresh().finally(() => (changing = null));
      await changing;
      if (res.destroyed) return; // the visitor left
    }
    app.emit("request", req, res);
  });
}
