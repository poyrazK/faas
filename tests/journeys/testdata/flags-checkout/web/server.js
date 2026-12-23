// The checkout probe of the Flags journey (tests/journeys,
// TestFlagsAndExperiments). It uses the repository's Node flags SDK source,
// which the journey copies in as gregale-flags.mts (Node 24 strips its
// types), and the API URL the journey writes to config.json.
//
//   GET /                    {"probe", "customer"}: the verified customer
//   GET /debug               why the SDK has no configuration: the refresh
//                            error and the identity and runtime statuses
//   GET /checkout            checks the "checkout" variant flag, marks it used
//   GET /checkout?peek=1     the same decision, without tracking an event
//   GET /checkout?convert=1  also tracks an order_completed conversion
//   POST /hooks/analytics    records an analytics export webhook delivery
//   GET /hooks/analytics     {"deliveries": [...]}: the recorded deliveries,
//                            raw body and signature headers, newest last
//   POST /v1/chat/completions  OpenAI-compatible provider stand-in (42 tokens)
//   GET /ai                  calls the AI gateway as the OpenAI SDK would, at
//                            OPENAI_BASE_URL with OPENAI_API_KEY (set by
//                            gregale add ai), naming the verified customer in
//                            X-Gregale-AI-Customer, and reports the status
//
// /checkout answers the served variant, its reason, the configuration version,
// the verified customer and this process's instance ID (the load journey counts
// instances by it), and returns the request's flag evidence so the gateway
// records the exposure.
import http from "node:http";
import { readFileSync } from "node:fs";
import { randomUUID } from "node:crypto";
import { GregaleFlags, GREGALE_FLAG_EVIDENCE_HEADER, GREGALE_FLAG_SDK_CAPABILITIES } from "./gregale-flags.mts";

// instanceID tells this VM apart from the app's other instances. It is read
// on first use, after any snapshot restore, from the kernel RNG that the
// resume hook reseeds: a value made at module load is baked into the
// snapshot and every restored instance would share it (prod load run
// 2026-12-20 counted 1 instance).
let instance = "";
function instanceID() {
  if (!instance) {
    try {
      instance = readFileSync("/proc/sys/kernel/random/uuid", "utf8").trim();
    } catch {
      instance = randomUUID();
    }
  }
  return instance;
}

const config = JSON.parse(readFileSync(new URL("./config.json", import.meta.url), "utf8"));
const flags = new GregaleFlags({ apiURL: config.apiURL, refreshMs: 2000, maxStaleMs: 10000 });
await flags.start();

// debug reports what the SDK's refresh sees, without the token.
async function debug() {
  const out = { identity_endpoint: Boolean(process.env.FAAS_WORKLOAD_IDENTITY_ENDPOINT) };
  try {
    await flags.refresh();
    out.refresh = "ok";
  } catch (err) {
    out.refresh = String(err && err.message ? err.message : err);
  }
  try {
    const id = new URL(process.env.FAAS_WORKLOAD_IDENTITY_ENDPOINT || "http://127.0.0.1:1/");
    id.searchParams.set("audience", "gregale:flags");
    const ir = await fetch(id, { signal: AbortSignal.timeout(3000) });
    out.identity_status = ir.status;
    const token = ir.ok ? (await ir.json()).access_token : "";
    if (!ir.ok) out.identity_body = (await ir.text()).slice(0, 300);
    if (token) {
      const fr = await fetch(new URL("/v1/runtime/flags", config.apiURL), {
        signal: AbortSignal.timeout(5000),
        headers: { Authorization: `Bearer ${token}`, "X-Faas-Flags-Capabilities": GREGALE_FLAG_SDK_CAPABILITIES },
      });
      out.runtime_status = fr.status;
      out.runtime_body = (await fr.text()).slice(0, 400);
    }
  } catch (err) {
    out.probe_error = String(err && err.message ? err.message : err);
  }
  return out;
}

// deliveries holds the last analytics webhook deliveries this instance got.
// The journey verifies their signatures itself, with the secret it was shown.
const deliveries = [];

function hook(req, res) {
  if (req.method !== "POST") {
    send(res, 200, { deliveries });
    return;
  }
  const chunks = [];
  req.on("data", (c) => chunks.push(c));
  req.on("end", () => {
    deliveries.push({
      id: req.headers["x-faas-delivery-id"] || "",
      timestamp: req.headers["x-faas-webhook-timestamp"] || "",
      signature: req.headers["x-faas-webhook-signature"] || "",
      headers: Object.keys(req.headers).sort(),
      body: Buffer.concat(chunks).toString("utf8"),
    });
    if (deliveries.length > 20) deliveries.shift();
    send(res, 200, { ok: true });
  });
}

// callAI makes one fixed call to the AI gateway for customer (a platform
// tenant ID), the way the experiment spend journey counts AI use per variant.
async function callAI(customer) {
  const base = process.env.OPENAI_BASE_URL || "";
  if (!base) return { configured: false };
  const headers = { "content-type": "application/json", authorization: `Bearer ${process.env.OPENAI_API_KEY || ""}` };
  if (customer) headers["x-gregale-ai-customer"] = customer;
  try {
    const r = await fetch(`${base.replace(/\/+$/, "")}/chat/completions`, {
      method: "POST",
      headers,
      body: JSON.stringify({ model: "gpt-e2e-probe", max_tokens: 100, messages: [{ role: "user", content: "ping" }] }),
      signal: AbortSignal.timeout(30000),
    });
    return { configured: true, status: r.status, body: (await r.text()).slice(0, 1024) };
  } catch (err) {
    return { configured: true, error: String(err) };
  }
}

function send(res, status, body, headers = {}) {
  res.writeHead(status, { "content-type": "application/json", ...headers });
  res.end(JSON.stringify(body));
}

http
  .createServer((req, res) => {
    const url = new URL(req.url, "http://localhost");
    const customer = req.headers["x-faas-platform-tenant-id"] || "";
    if (url.pathname === "/hooks/analytics") {
      hook(req, res);
      return;
    }
    // An OpenAI-compatible provider stand-in, so the experiment spend step
    // needs no second app: the AI gateway calls this app back as the
    // provider (the run's shared probe answers the same way).
    if (url.pathname === "/v1/chat/completions" && req.method === "POST") {
      req.resume();
      req.on("end", () =>
        send(res, 200, {
          id: "chatcmpl-e2e",
          object: "chat.completion",
          model: "gpt-e2e-probe",
          choices: [{ index: 0, message: { role: "assistant", content: "pong" }, finish_reason: "stop" }],
          usage: { prompt_tokens: 12, completion_tokens: 30, total_tokens: 42 },
        }),
      );
      return;
    }
    if (url.pathname === "/ai") {
      callAI(customer).then((out) => send(res, 200, { probe: "gregale-e2e-flags", customer, ...out }));
      return;
    }
    if (url.pathname === "/debug") {
      debug().then((body) => send(res, 200, body), (err) => send(res, 500, { error: String(err) }));
      return;
    }
    // Edge routing (ADR-20261124212701): two plain pages the gateway picks
    // between; the code never checks a flag here.
    if (url.pathname === "/page" || url.pathname === "/page-b") {
      send(res, 200, { probe: "gregale-e2e-flags", customer, page: url.pathname === "/page" ? "a" : "b" });
      return;
    }
    if (url.pathname !== "/checkout") {
      send(res, 200, { probe: "gregale-e2e-flags", customer });
      return;
    }
    flags
      .runRequest(req.headers, async () => {
        const decision = flags.variant("checkout", "fallback");
        flags.used("checkout");
        const convert = url.searchParams.get("convert") === "1";
        // A plain visit is a funnel's first step; the journey converts in a
        // later request, since a funnel step must come after the one before.
        const peek = url.searchParams.get("peek") === "1";
        const tracked = peek ? false : convert ? flags.track("order_completed", { value: 1200 }) : flags.track("checkout_viewed");
        await flags.flush();
        send(
          res,
          200,
          {
            probe: "gregale-e2e-flags",
            customer,
            variant: decision.value,
            reason: decision.reason,
            rule_id: decision.rule_id || "",
            config_version: decision.config_version,
            instance: instanceID(),
            tracked,
            dropped: flags.droppedEvents(),
          },
          { [GREGALE_FLAG_EVIDENCE_HEADER]: flags.responseEvidence() },
        );
      })
      .catch((err) => send(res, 500, { probe: "gregale-e2e-flags", error: String(err) }));
  })
  .listen(Number(process.env.PORT) || 8080);
