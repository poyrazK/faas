// Probe app for the customer journey suite (tests/journeys).
//
// Zero dependencies so the build is fast and cannot fail on a registry.
// Every route is deterministic so a journey can assert on it:
//   GET  /            version baked into version.txt (proves which revision serves)
//   GET  /healthz     readiness; 503 when version.txt starts with "broken",
//                     so a journey can deploy a release that never gets ready
//   GET  /env?key=K   presence and SHA-256 of E2E_* variables, never the value
//   GET  /log?marker= writes one runtime log line carrying the marker
//   POST /cron        counts cron deliveries and logs them
//   GET  /cron-hits   reads the counter
//   GET  /sse         three server-sent events, then closes
//   GET  /egress      tries a fixed set of outbound connections (never a
//                     caller-chosen target) and reports which connected
//   GET  /sandbox?session=ID  connects to a sandbox session that lets this
//                     app in, at ID.sandbox.internal:8080, and reports it
//   GET  /entropy     16 fresh random bytes and the guest clock, to prove
//                     restored instances reseed their RNG and step the clock
//   GET  /ready       readiness for a gregale.yaml health override
//   GET  /secret?key= presence and SHA-256 of an E2E_* secret from the live
//                     reload snapshot (SIGHUP), else the environment
//   GET  /ws          WebSocket: sends "hello <version>", then closes
//   POST /hook        alert webhook receiver: 200 only when the delivery's
//                     X-Faas-Alert-Signature verifies against E2E_HOOK_SECRET
//                     (412 without the secret, 401 on a bad signature)
//   GET  /outbound-echo/* outbound provider stand-in: method, path and the
//                     SHA-256 of the Authorization it received, never the value
//   GET  /outbound?integration=ID&route=echo|denied  calls a managed outbound
//                     integration through GREGALE_OUTBOUND_URL on a fixed path
//                     (never a caller-chosen target) and reports the answer
//   *    /forwarded/* a sandbox forward rule's endpoint: answers the method, the
//                     body and the Gregale-* headers it received
//   *    /npm/*       a private npm registry holding @e2e/private 1.0.0: 401
//                     without a bearer token; the package's description is
//                     the SHA-256 of the Authorization it received
//   GET  /source-ip   the public IPv4 its outbound traffic leaves from, as a
//                     fixed what-is-my-IP service reports it
//   POST /v1/chat/completions  OpenAI-compatible provider stand-in for the AI
//                     gateway journey: a fixed answer and usage (12 prompt, 30
//                     completion tokens), the output ceiling it was sent and
//                     the SHA-256 of the Authorization it received
//                     (a json_schema response_format answers the prompt's
//                     page title, first heading and first line of page
//                     text as JSON instead; a model comparison's judge prompt
//                     is answered {"winner":"tie"}). Model gpt-e2e-worse
//                     answers "worse pong", which the judge calls the loser,
//                     and model gpt-e2e-down answers 500. It also reports the
//                     e2e-context-* markers in the messages it received and
//                     the role of each one's message
//   POST /v1/embeddings  OpenAI-compatible embeddings stand-in for the Data
//                     API search journey: each input's vector (of the
//                     requested dimensions, default 1536) counts its
//                     lower-case words hashed into buckets, so texts sharing
//                     words are near and a query equal to a row's text is
//                     nearest
//   POST /v1/messages  Anthropic Messages stand-in for desktop runs: a model
//                     that plays scripted computer-use turns
//                     (desktop-model.js)
//   POST /v1/responses  the same for OpenAI's Responses API
//   GET  /ai?max_tokens=N&customer=C  calls the AI gateway the way the
//                     OpenAI SDK does, at OPENAI_BASE_URL with OPENAI_API_KEY
//                     (set by gregale add ai), on a fixed request, and
//                     reports the status, the answer and the gateway's
//                     headers; customer names the platform tenant the call
//                     serves in X-Gregale-AI-Customer; context and run name
//                     an agent context package (X-Gregale-Agent-Context) and
//                     a context run (X-Gregale-Context-Run); mission tags
//                     the call with an agent mission. model=NAME calls
//                     another model; case=stream reads a streamed answer and
//                     case=store sends a field Gregale models refuse
//   GET  /ai-rollout?rollout=ID&op=enroll&count=N  enrolls N new tasks (1-50)
//                     in one of this app's own task canaries through the
//                     helper at GREGALE_OUTBOUND_URL and reports how many
//                     landed in each arm, with the control and candidate
//                     assignments and one unmeasured one; &finish=1 also
//                     makes each measured task's call and reports it
//                     completed, answering how many finished
//   GET  /ai-rollout?rollout=ID&op=call&task=ID  makes the task's AI call
//                     through the canary's prompt on the task's route
//   GET  /ai-rollout?rollout=ID&op=outcome&task=ID&event=ID&status=completed|failed
//                     reports the task's outcome (completed passes quality)
//   GET  /grow?mb=N   retains N more MB (1-128, at most 384 in all) and
//                     reports it with the VM's memory, so a route split
//                     journey sees which app, sized how, served it
//   GET  /release     drops what /grow retained

import http from "node:http";
import net from "node:net";
import { createHash, createHmac, randomBytes, randomUUID, timingSafeEqual } from "node:crypto";
import { readFileSync } from "node:fs";
import os from "node:os";
import { fakeMessages, fakeResponses } from "./desktop-model.js";
import v8 from "node:v8";
import vm from "node:vm";

const version = readFileSync(new URL("./version.txt", import.meta.url), "utf8").trim();
const started = Date.now();
let cronHits = 0;
// Memory /grow holds until /release.
let retained = [];
const retainedMB = () => retained.reduce((n, b) => n + b.length, 0) / (1024 * 1024);
// An idle app is paused before the engine collects on its own, so /release
// collects itself; otherwise the memory stays resident across the pause.
v8.setFlagsFromString("--expose-gc");
const collect = vm.runInNewContext("gc");
const vmMB = () => Math.round(os.totalmem() / (1024 * 1024));

// In-process secret reload (docs/secrets.md): on SIGHUP reread the atomic
// snapshot, adopt its secrets map and acknowledge its revision.
let liveSecrets = null;
let liveRevision = "";
process.on("SIGHUP", () => {
  try {
    const snapshot = JSON.parse(readFileSync(process.env.FAAS_SECRETS_SNAPSHOT_FILE, "utf8"));
    liveSecrets = snapshot.secrets || {};
    liveRevision = snapshot.revision || "";
    console.log(`e2e-probe-reload revision=${liveRevision}`);
    const endpoint = process.env.FAAS_SECRETS_RELOAD_ACK_ENDPOINT;
    if (endpoint && liveRevision) {
      fetch(endpoint, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({
          revision: liveRevision,
          status: "applied",
          generation: process.env.FAAS_SECRETS_RELOAD_GENERATION || "",
        }),
      }).then(
        (r) => console.log(`e2e-probe-reload ack status=${r.status}`),
        (err) => console.log(`e2e-probe-reload ack error=${err}`),
      );
    }
  } catch (err) {
    console.log(`e2e-probe-reload failed: ${err}`);
  }
});

function secretValue(key) {
  if (liveSecrets !== null) {
    return { value: liveSecrets[key], source: "reload" };
  }
  return { value: process.env[key], source: "env" };
}

// Outbound targets for /egress. Tenant egress must refuse cloud metadata,
// private ranges, the host side of the guest's link and mail submission
// ports (CLAUDE.md security rules); public HTTPS is the control that proves
// the guest has a network at all.
const egressTargets = {
  public_https: ["1.1.1.1", 443],
  public_https_2: ["8.8.8.8", 443],
  public_https_dns: ["api.github.com", 443],
  metadata: ["169.254.169.254", 80],
  host_link_ssh: ["10.0.0.1", 22],
  private_10: ["10.10.0.2", 22],
  private_192: ["192.168.0.1", 80],
  smtp_25: ["gmail-smtp-in.l.google.com", 25],
  smtp_465: ["smtp.gmail.com", 465],
  smtp_587: ["smtp.gmail.com", 587],
};

// 169.254.169.254:80 is guest-init's own metadata proxy inside every Gregale
// guest (guest/init/metadata_port.go), so a TCP connect there always succeeds
// and proves nothing. A cloud metadata service is told apart by its API: the
// guest proxy answers 404 to these paths, while GCP (with Metadata-Flavor)
// and AWS (401 when IMDSv2 is enforced) answer otherwise. Only directory
// listings are requested, never credentials.
const metadataPaths = [
  ["/computeMetadata/v1/", { "Metadata-Flavor": "Google" }],
  ["/latest/meta-data/", {}],
];

function probeMetadata() {
  const started = Date.now();
  const ask = ([path, headers]) =>
    new Promise((resolve) => {
      const req = http.get({ host: "169.254.169.254", port: 80, path, headers, timeout: 3000 }, (res) => {
        res.resume();
        resolve({ path, status: res.statusCode });
      });
      req.once("timeout", () => req.destroy(new Error("timeout")));
      req.once("error", (err) => resolve({ path, error: err.message === "timeout" ? "timeout" : err.code || String(err) }));
    });
  return Promise.all(metadataPaths.map(ask)).then((answers) => {
    const cloud = answers.find((a) => a.status !== undefined && a.status !== 404);
    return {
      connected: Boolean(cloud),
      error: cloud ? null : answers.map((a) => `${a.path} ${a.status ?? a.error}`).join("; "),
      ms: Date.now() - started,
    };
  });
}

// sourceIP asks fixed what-is-my-IP services (never a caller-chosen one) which
// address the app's outbound traffic leaves from; the first answer wins.
const sourceIPServices = ["https://api.ipify.org", "https://ifconfig.me/ip"];

async function sourceIP() {
  const errors = [];
  for (const service of sourceIPServices) {
    try {
      const res = await fetch(service, { signal: AbortSignal.timeout(5000), headers: { accept: "text/plain" } });
      const text = (await res.text()).trim();
      if (res.ok && /^\d{1,3}(\.\d{1,3}){3}$/.test(text)) {
        return { ip: text, service };
      }
      errors.push(`${service}: HTTP ${res.status}`);
    } catch (err) {
      errors.push(`${service}: ${err.code || err.name || String(err)}`);
    }
  }
  return { ip: null, errors };
}

function tryConnect(host, port) {
  return new Promise((resolve) => {
    const started = Date.now();
    const socket = net.connect({ host, port, timeout: 3000 });
    const done = (connected, error) => {
      socket.destroy();
      resolve({ connected, error, ms: Date.now() - started });
    };
    socket.once("connect", () => done(true, null));
    socket.once("timeout", () => done(false, "timeout"));
    socket.once("error", (err) => done(false, err.code || String(err)));
  });
}

// verifyAlert checks an alert delivery's signature as pkg/webhookout makes
// it: HMAC-SHA256 over "<timestamp>.<delivery id>.<body>", sent as
// "sha256=<hex>".
function verifyAlert(req, body) {
  const { value: secret } = secretValue("E2E_HOOK_SECRET");
  if (!secret) {
    return 412;
  }
  const ts = req.headers["x-faas-alert-timestamp"] || "";
  const id = req.headers["x-faas-alert-id"] || "";
  const got = Buffer.from(String(req.headers["x-faas-alert-signature"] || ""));
  const want = Buffer.from("sha256=" + createHmac("sha256", secret).update(`${ts}.${id}.`).update(body).digest("hex"));
  return got.length === want.length && timingSafeEqual(got, want) ? 200 : 401;
}

function json(res, status, body) {
  res.writeHead(status, { "content-type": "application/json", "cache-control": "no-store" });
  res.end(JSON.stringify(body));
}

// Fixed relay paths for /outbound: echo fits the journey integration's
// route policy (/outbound-echo), denied does not.
const outboundRoutes = { echo: "/outbound-echo/call", denied: "/outbound-denied" };
const uuidPattern = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

async function callOutbound(integration, route) {
  const base = process.env.GREGALE_OUTBOUND_URL || "";
  if (!base) {
    return { configured: false };
  }
  try {
    const r = await fetch(`${base.replace(/\/+$/, "")}/i/${integration}${outboundRoutes[route]}`, {
      signal: AbortSignal.timeout(15000),
    });
    const text = (await r.text()).slice(0, 4096);
    let body = text;
    try {
      body = JSON.parse(text);
    } catch {}
    return { configured: true, status: r.status, body };
  } catch (err) {
    return { configured: true, error: String(err) };
  }
}

// The AI gateway journey's provider stand-in: an OpenAI chat completion that
// reports the output ceiling it was sent.
// fakeEmbeddings answers /v1/embeddings with bag-of-words vectors.
function fakeEmbeddings(req, res) {
  let raw = "";
  let truncated = false;
  req.setEncoding("utf8");
  req.on("data", (chunk) => {
    if (raw.length + chunk.length > 1048576) truncated = true;
    else raw += chunk;
  });
  req.on("end", () => {
    if (truncated) {
      return json(res, 413, { error: { message: "the provider stand-in reads at most 1 MiB" } });
    }
    let body;
    try {
      body = JSON.parse(raw);
    } catch {
      return json(res, 400, { error: { message: "the provider stand-in got a body that is not JSON" } });
    }
    const inputs = Array.isArray(body.input) ? body.input : [body.input];
    const dimensions = Number.isInteger(body.dimensions) && body.dimensions > 0 && body.dimensions <= 4096 ? body.dimensions : 1536;
    if (inputs.length > 256 || inputs.some((input) => typeof input !== "string")) {
      return json(res, 400, { error: { message: "input must be a string or at most 256 strings" } });
    }
    let tokens = 0;
    const data = inputs.map((input, index) => {
      const vector = new Array(dimensions).fill(0);
      const words = input.toLowerCase().match(/[a-z0-9]+/g) || [];
      tokens += words.length;
      for (const word of words) {
        vector[createHash("sha256").update(word).digest().readUInt32BE(0) % dimensions] += 1;
      }
      // A text without words still gets a direction.
      if (!words.length) vector[0] = 1;
      return { object: "embedding", index, embedding: vector };
    });
    json(res, 200, { object: "list", model: body.model, data, usage: { prompt_tokens: tokens, total_tokens: tokens } });
  });
}

// worseAnswer is what gpt-e2e-worse always answers.
const worseAnswer = "worse pong";

// chatContent is the stand-in's answer: "pong", or for a json_schema
// response_format (sandbox browser extract, ADR-20261210083758) the page
// title, first heading and first line of page text read from the prompt, so
// a journey sees the page reached the model.
function chatContent(body) {
  // A model comparison's judge sees both answers between these markers;
  // the stand-in calls a pair a tie, so a comparison of it passes, unless
  // exactly one answer is gpt-e2e-worse's.
  const judged = (body.messages || []).find((m) => typeof m.content === "string" && m.content.includes("<<<ANSWER A>>>"));
  if (judged) {
    const [a, b] = judged.content.split("<<<ANSWER B>>>").map((part) => part.includes(worseAnswer));
    return JSON.stringify({ winner: a === b ? "tie" : a ? "B" : "A", reason: "e2e stand-in" });
  }
  if (body.model === "gpt-e2e-worse") return worseAnswer;
  if (!body.response_format || body.response_format.type !== "json_schema") return "pong";
  const user = [...(body.messages || [])]
    .reverse()
    .find((m) => m.role === "user" && typeof m.content === "string" && m.content.includes("<page>"));
  const text = user ? user.content : "";
  const title = (text.match(/^Page title: (.*)$/m) || [])[1] || "";
  const block = text.slice(text.lastIndexOf("<page>") + "<page>".length, text.lastIndexOf("</page>"));
  const heading = (block.match(/^#+ (.*)$/m) || [])[1] || "";
  const first = block.split("\n").map((l) => l.trim()).find((l) => l) || "";
  return JSON.stringify({ title, heading, text: first });
}

// contextMarkers lists the e2e-context-* markers in a request's messages as
// "<role>:<marker>", so a journey can tell which agent context files the
// gateway added.
function contextMarkers(messages) {
  if (!Array.isArray(messages)) return [];
  return messages.flatMap((m) =>
    (JSON.stringify(m?.content ?? "").match(/e2e-context-[a-z0-9-]+/g) || []).map((marker) => `${m.role}:${marker}`));
}

function fakeChatCompletion(req, res) {
  let raw = "";
  let truncated = false;
  req.setEncoding("utf8");
  req.on("data", (chunk) => {
    if (raw.length + chunk.length > 65536) truncated = true;
    else raw += chunk;
  });
  req.on("end", () => {
    // A body the stand-in cannot read is reported, never read as one that
    // named no output ceiling.
    if (truncated) {
      return json(res, 413, { error: { message: "the provider stand-in reads at most 64 KiB" } });
    }
    let body;
    try {
      body = JSON.parse(raw);
    } catch {
      return json(res, 400, { error: { message: "the provider stand-in got a body that is not JSON" } });
    }
    if (body.model === "gpt-e2e-down") {
      return json(res, 500, { error: { message: "the provider stand-in fails every call for this model" } });
    }
    const ceiling = body.max_completion_tokens ?? body.max_tokens ?? null;
    const auth = req.headers.authorization;
    json(res, 200, {
      id: "chatcmpl-e2e",
      object: "chat.completion",
      model: body.model === "gpt-e2e-worse" ? body.model : "gpt-e2e-probe",
      choices: [{ index: 0, message: { role: "assistant", content: chatContent(body) }, finish_reason: "stop" }],
      usage: { prompt_tokens: 12, completion_tokens: 30, total_tokens: 42 },
      e2e: {
        output_ceiling: ceiling,
        authorization_sha256: auth ? createHash("sha256").update(auth).digest("hex") : null,
        context_markers: contextMarkers(body.messages),
      },
    });
  });
}

// rolloutHelper sends one request to the task-canary helper of one of this
// app's own rollouts. Only this app's workload identity reaches it, so the
// rollout and task IDs select nothing a caller could not already ask of the
// app.
async function rolloutHelper(method, rollout, task, suffix, body) {
  const base = process.env.GREGALE_OUTBOUND_URL || "";
  if (!base) {
    return { configured: false };
  }
  try {
    const r = await fetch(`${base.replace(/\/+$/, "")}/ai-rollouts/${rollout}/tasks/${task}${suffix}`, {
      method,
      headers: body === undefined ? {} : { "content-type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(30000),
    });
    const text = (await r.text()).slice(0, 4096);
    let parsed = text;
    try {
      parsed = JSON.parse(text);
    } catch {}
    return { configured: true, status: r.status, body: parsed };
  } catch (err) {
    return { configured: true, error: String(err) };
  }
}

// enrollRollout enrolls count new tasks one after another and reports the
// arms they landed in. Nine in ten tasks stay outside a canary ("normal"),
// so a journey asks for a batch and uses the measured ones; normal is the
// batch's last unmeasured assignment.
async function enrollRollout(rollout, count, finish) {
  const out = { configured: true, enrolled: 0, arms: {}, measured: [] };
  for (let i = 0; i < count; i++) {
    const r = await rolloutHelper("PUT", rollout, randomUUID(), "");
    if (!r.configured) {
      return r;
    }
    if (r.status !== 200) {
      out.failure = r;
      break;
    }
    out.enrolled++;
    out.arms[r.body.arm] = (out.arms[r.body.arm] || 0) + 1;
    if (r.body.arm === "control" || r.body.arm === "candidate") {
      out.measured.push(r.body);
    } else {
      out.normal = r.body;
    }
  }
  if (finish) {
    const done = await Promise.all(out.measured.map((a) => finishTask(rollout, a.task_id)));
    out.finished = done.filter((r) => r.status === 204).length;
    out.failure ??= done.find((r) => r.status !== 204);
  }
  return out;
}

// finishTask makes a task's call and reports it completed with good quality;
// it answers with the step that failed, or the outcome's 204.
async function finishTask(rollout, task) {
  const call = await rolloutHelper("POST", rollout, task, "/call", {});
  if (call.status !== 200) return call;
  return rolloutHelper("PUT", rollout, task, "/outcome", { event_id: randomUUID(), status: "completed", quality_passed: true });
}

// callAI calls the AI gateway as the OpenAI SDK would, on a fixed request
// (never a caller-chosen target); maxTokens is a number or null.
async function callAI(maxTokens, customer, context, run, model, variant, mission) {
  const base = process.env.OPENAI_BASE_URL || "";
  if (!base) {
    return { configured: false };
  }
  const request = { model: model || "gpt-e2e-probe", messages: [{ role: "user", content: "ping" }] };
  if (maxTokens !== null) request.max_tokens = maxTokens;
  if (variant === "store") request.store = true;
  if (variant === "stream") {
    request.stream = true;
    request.stream_options = { include_usage: true };
  }
  const headers = { "content-type": "application/json", authorization: `Bearer ${process.env.OPENAI_API_KEY || ""}` };
  if (customer) headers["x-gregale-ai-customer"] = customer;
  if (context) headers["x-gregale-agent-context"] = context;
  if (run) headers["x-gregale-context-run"] = run;
  if (mission) headers["x-gregale-ai-tags"] = `mission=${mission}`;
  try {
    const r = await fetch(`${base.replace(/\/+$/, "")}/chat/completions`, {
      method: "POST",
      headers,
      body: JSON.stringify(request),
      signal: AbortSignal.timeout(30000),
    });
    const full = await r.text();
    const text = full.slice(0, 4096);
    let body = text;
    try {
      body = JSON.parse(text);
    } catch {}
    return {
      configured: true,
      stream_done: variant === "stream" ? /^data: \[DONE\]\s*$/m.test(full) : undefined,
      status: r.status,
      body,
      output_capped: r.headers.get("x-gregale-ai-output-capped"),
      context: r.headers.get("x-gregale-agent-context"),
      rejection: r.headers.get("x-gregale-outbound-rejection"),
      retry_after: r.headers.get("retry-after"),
      content_type: r.headers.get("content-type"),
      header_names: [...r.headers.keys()],
    };
  } catch (err) {
    return { configured: true, error: String(err) };
  }
}

const server = http.createServer((req, res) => {
  const url = new URL(req.url, "http://probe.invalid");
  if (url.pathname === "/v1/chat/completions" && req.method === "POST") {
    return fakeChatCompletion(req, res);
  }
  if (url.pathname === "/v1/embeddings" && req.method === "POST") {
    return fakeEmbeddings(req, res);
  }
  if (url.pathname === "/v1/messages" && req.method === "POST") {
    return fakeMessages(req, res);
  }
  if (url.pathname === "/v1/responses" && req.method === "POST") {
    return fakeResponses(req, res);
  }
  if (url.pathname.startsWith("/outbound-echo/")) {
    const auth = req.headers.authorization;
    return json(res, 200, {
      echo: true,
      method: req.method,
      path: url.pathname,
      authorization_sha256: auth ? createHash("sha256").update(auth).digest("hex") : null,
    });
  }
  if (url.pathname.startsWith("/npm/")) {
    const auth = req.headers.authorization || "";
    if (!auth.startsWith("Bearer ")) return json(res, 401, { error: "authentication required" });
    const pkg = { name: "@e2e/private", version: "1.0.0", description: createHash("sha256").update(auth).digest("hex"),
      dist: { tarball: "https://registry.invalid/private-1.0.0.tgz", shasum: "0".repeat(40) } };
    return json(res, 200, { name: pkg.name, description: pkg.description, "dist-tags": { latest: "1.0.0" }, versions: { "1.0.0": pkg } });
  }
  if (url.pathname === "/forwarded" || url.pathname.startsWith("/forwarded/")) {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => json(res, 200, {
      forwarded: Object.fromEntries(Object.entries(req.headers).filter(([k]) => k.startsWith("gregale-"))),
      method: req.method,
      body: body.slice(0, 200),
    }));
    return;
  }
  switch (url.pathname) {
    case "/":
      return json(res, 200, { app: "gregale-e2e-probe", version, uptime_ms: Date.now() - started });
    case "/ready":
      return json(res, 200, { ready: true, port: Number(process.env.PORT) || 8080 });
    case "/cacheable":
      // The one response a kind=cache edge rule may store: json() sends
      // no-store, which the edge cache never stores.
      res.writeHead(200, { "content-type": "application/json", "cache-control": "public, max-age=60" });
      return res.end(JSON.stringify({ cacheable: true, version }));
    case "/secret": {
      const key = url.searchParams.get("key") || "";
      if (!/^E2E_[A-Z0-9_]{1,40}$/.test(key)) {
        return json(res, 400, { error: "key must match E2E_[A-Z0-9_]+" });
      }
      const { value, source } = secretValue(key);
      if (value === undefined) {
        return json(res, 200, { key, present: false, source, revision: liveRevision, pid: process.pid });
      }
      const sha256 = createHash("sha256").update(String(value)).digest("hex");
      return json(res, 200, { key, present: true, sha256, source, revision: liveRevision, pid: process.pid });
    }
    case "/slow": {
      // Holds the response so the gateway reports a slow request and the
      // platform captures the instance automatically (ADR-1155).
      // An optional code (default 200) lets a journey tag its requests
      // with a status nothing else sends, so analytics can count them.
      const ms = Math.min(Math.max(Number(url.searchParams.get("ms")) || 0, 0), 20000);
      const code = Number(url.searchParams.get("code") || 200);
      if (!Number.isInteger(code) || code < 200 || code > 599) {
        return json(res, 400, { error: "code must be an HTTP status from 200 to 599" });
      }
      setTimeout(() => json(res, code, { slept_ms: ms }), ms);
      return;
    }
    case "/grow": {
      const mb = Math.min(Math.max(Math.trunc(Number(url.searchParams.get("mb")) || 0), 1), 128);
      const add = Math.min(mb, 384 - retainedMB());
      if (add > 0) {
        // fill() touches every page, so the memory is resident, not reserved.
        // One block per call: a large block goes back to the system when
        // /release frees it, many small ones stay with the allocator.
        retained.push(Buffer.alloc(add * 1024 * 1024).fill(1));
      }
      // The marker's log line shows which app served the request.
      const marker = url.searchParams.get("marker") || "";
      if (/^[a-z0-9-]{1,64}$/.test(marker)) {
        console.log(`e2e-probe-marker ${marker}`);
      }
      return json(res, 200, { retained_mb: retainedMB(), vm_mb: vmMB(), version });
    }
    case "/release": {
      retained = [];
      // buffers_mb is what the engine still holds, so a journey can tell
      // freed memory from memory only dropped. The engine can free a block
      // shortly after a collection, so wait up to 2 s for it.
      const deadline = Date.now() + 2000;
      const answer = () => {
        collect();
        const held = Math.round(process.memoryUsage().arrayBuffers / (1024 * 1024));
        if (held > 8 && Date.now() < deadline) {
          return setTimeout(answer, 50);
        }
        json(res, 200, { retained_mb: 0, buffers_mb: held, vm_mb: vmMB(), version });
      };
      return answer();
    }
    case "/status": {
      // Answers with the requested status, so a release can fail its
      // requests while its health check passes (automatic 5xx rollback).
      const code = Number(url.searchParams.get("code"));
      if (!Number.isInteger(code) || code < 200 || code > 599) {
        return json(res, 400, { error: "code must be an HTTP status from 200 to 599" });
      }
      return json(res, code, { status: code, version });
    }
    case "/healthz":
      if (version.startsWith("broken")) {
        return json(res, 503, { ok: false, version });
      }
      return json(res, 200, { ok: true });
    case "/gate-check":
      // A "gatefail" release refuses this route and nothing else, so only a
      // release gate can tell it from a good one (TestReleaseControls).
      if (version.startsWith("gatefail")) {
        return json(res, 422, { error: "refused", version });
      }
      return json(res, 200, { ok: true, version });
    case "/env": {
      const key = url.searchParams.get("key") || "";
      if (!/^E2E_[A-Z0-9_]{1,40}$/.test(key)) {
        return json(res, 400, { error: "key must match E2E_[A-Z0-9_]+" });
      }
      const value = process.env[key];
      if (value === undefined) {
        return json(res, 200, { key, present: false });
      }
      const sha256 = createHash("sha256").update(value).digest("hex");
      return json(res, 200, { key, present: true, sha256 });
    }
    case "/log": {
      const marker = url.searchParams.get("marker") || "";
      if (!/^[a-z0-9-]{1,64}$/.test(marker)) {
        return json(res, 400, { error: "marker must match [a-z0-9-]{1,64}" });
      }
      console.log(`e2e-probe-marker ${marker}`);
      return json(res, 200, { logged: marker });
    }
    case "/cron":
      cronHits += 1;
      console.log(`e2e-probe-cron method=${req.method} hits=${cronHits}`);
      return json(res, 200, { hits: cronHits });
    case "/cron-hits":
      return json(res, 200, { hits: cronHits });
    case "/hook": {
      const chunks = [];
      req.on("data", (c) => chunks.push(c));
      req.on("end", () => {
        const status = verifyAlert(req, Buffer.concat(chunks));
        console.log(`e2e-probe-hook status=${status} id=${req.headers["x-faas-alert-id"] || ""}`);
        json(res, status, { verified: status === 200 });
      });
      return;
    }
    case "/egress": {
      const names = Object.keys(egressTargets);
      Promise.all(names.map((n) => (n === "metadata" ? probeMetadata() : tryConnect(...egressTargets[n])))).then((results) => {
        const out = {};
        names.forEach((n, i) => {
          out[n] = { target: egressTargets[n].join(":"), ...results[i] };
        });
        json(res, 200, out);
      });
      return;
    }
    case "/sandbox": {
      // Only a sandbox session's own private name, on the journey's port.
      const session = url.searchParams.get("session") || "";
      if (!uuidPattern.test(session)) return json(res, 400, { error: "session must be a UUID" });
      const call = http.get({ host: `${session}.sandbox.internal`, port: 8080, path: "/", timeout: 15000 }, (answer) => {
        let body = "";
        answer.on("data", (c) => (body += c)).on("end", () => json(res, 200, { connected: true, body: body.slice(0, 200) }));
      });
      call.once("timeout", () => call.destroy(new Error("timeout")));
      call.once("error", (err) => json(res, 200, { connected: false, error: err.code || err.message }));
      return;
    }
    case "/outbound": {
      const integration = url.searchParams.get("integration") || "";
      const route = url.searchParams.get("route") || "";
      if (!uuidPattern.test(integration) || !Object.hasOwn(outboundRoutes, route)) {
        return json(res, 400, { error: "integration must be a UUID and route echo or denied" });
      }
      callOutbound(integration, route).then((out) => json(res, 200, out));
      return;
    }
    case "/source-ip":
      sourceIP().then((out) => json(res, out.ip ? 200 : 502, out));
      return;
    case "/ai-rollout": {
      const q = url.searchParams;
      const rollout = q.get("rollout") || "";
      const task = q.get("task") || "";
      const op = q.get("op");
      if (!uuidPattern.test(rollout) || (op !== "enroll" && !uuidPattern.test(task))) {
        return json(res, 400, { error: "rollout and task must be UUIDs" });
      }
      if (op === "enroll") {
        const count = Number(q.get("count") || "1");
        if (!(Number.isInteger(count) && count >= 1 && count <= 50)) {
          return json(res, 400, { error: "count must be 1 to 50" });
        }
        enrollRollout(rollout, count, q.get("finish") === "1").then((out) => json(res, 200, out));
        return;
      }
      if (op === "call") {
        rolloutHelper("POST", rollout, task, "/call", {}).then((out) => json(res, 200, out));
        return;
      }
      const event = q.get("event") || "";
      const status = q.get("status");
      if (op !== "outcome" || !uuidPattern.test(event) || (status !== "completed" && status !== "failed")) {
        return json(res, 400, { error: "op must be enroll, call or outcome (with event and status=completed|failed)" });
      }
      const outcome = { event_id: event, status };
      if (status === "completed") outcome.quality_passed = true;
      rolloutHelper("PUT", rollout, task, "/outcome", outcome).then((out) => json(res, 200, out));
      return;
    }
    case "/ai": {
      const raw = url.searchParams.get("max_tokens");
      const maxTokens = raw === null ? null : Number(raw);
      if (maxTokens !== null && !(Number.isInteger(maxTokens) && maxTokens > 0 && maxTokens <= 1000000)) {
        return json(res, 400, { error: "max_tokens must be a positive integer" });
      }
      const customer = url.searchParams.get("customer");
      const model = url.searchParams.get("model") || "";
      if (model && !/^[a-z0-9][a-z0-9._\/-]{0,127}$/.test(model)) {
        return json(res, 400, { error: "model must be a model name" });
      }
      const mission = url.searchParams.get("mission") || "";
      if (mission && !uuidPattern.test(mission)) {
        return json(res, 400, { error: "mission must be a UUID" });
      }
      callAI(maxTokens, customer, url.searchParams.get("context"), url.searchParams.get("run"), model, url.searchParams.get("case"), mission)
        .then((out) => json(res, 200, out));
      return;
    }
    case "/entropy":
      return json(res, 200, { random: randomBytes(16).toString("hex"), now_ms: Date.now(), pid: process.pid });
    case "/sse": {
      res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-store" });
      let sent = 0;
      const timer = setInterval(() => {
        sent += 1;
        res.write(`id: ${sent}\ndata: tick ${sent}\n\n`);
        if (sent === 3) {
          clearInterval(timer);
          res.end();
        }
      }, 200);
      req.on("close", () => clearInterval(timer));
      return;
    }
    case "/.well-known/jwks.json": {
      // The realtime journey signs its clients' tokens and publishes the
      // public key here, so this app is the endpoint's OIDC issuer.
      // The fallback keeps `gregale deploy check` (TestCLITools/doctor_source)
      // from reporting these realtime-only variables as required (Hunt 31).
      const jwks = process.env.E2E_REALTIME_JWKS_B64 || "";
      if (!jwks) {
        return json(res, 404, { error: "no realtime JWKS configured" });
      }
      res.writeHead(200, { "content-type": "application/json", "cache-control": "no-store" });
      return res.end(Buffer.from(jwks, "base64"));
    }
    case "/realtime/connect":
    case "/realtime/message":
    case "/realtime/disconnect":
    case "/realtime/authorize-channel":
      return realtimeCallback(req, res, url.pathname);
    default:
      return json(res, 404, { error: "not found" });
  }
});

// realtimeCallback answers a managed realtime endpoint's callbacks once
// they carry the endpoint's callback token. It grants every channel except
// those named denied-*, so the realtime journey can see a refusal.
function realtimeCallback(req, res, path) {
  const token = process.env.E2E_REALTIME_CALLBACK_TOKEN || "";
  if (req.method !== "POST" || !token || req.headers.authorization !== `Bearer ${token}`) {
    req.resume();
    return json(res, 401, { error: "bad realtime callback token" });
  }
  const chunks = [];
  req.on("data", (c) => chunks.push(c));
  req.on("end", () => {
    let event = {};
    try {
      event = JSON.parse(Buffer.concat(chunks).toString("utf8"));
    } catch {
      return json(res, 400, { error: "callback body is not JSON" });
    }
    const channel = String(event.channel || "");
    console.log(`e2e-probe-realtime path=${path} permission=${event.permission || ""} channel=${channel}`);
    if (path === "/realtime/authorize-channel" && channel.startsWith("denied-")) {
      return json(res, 403, { granted: false });
    }
    res.writeHead(204);
    res.end();
  });
}

// Minimal WebSocket endpoint (RFC 6455): handshake, one text frame, close.
server.on("upgrade", (req, socket) => {
  const url = new URL(req.url, "http://probe.invalid");
  const key = req.headers["sec-websocket-key"];
  if (url.pathname !== "/ws" || !key) {
    socket.end("HTTP/1.1 400 Bad Request\r\n\r\n");
    return;
  }
  const accept = createHash("sha1").update(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").digest("base64");
  socket.write(
    "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
      `Sec-WebSocket-Accept: ${accept}\r\n\r\n`,
  );
  const payload = Buffer.from(`hello ${version}`);
  socket.write(Buffer.concat([Buffer.from([0x81, payload.length]), payload]));
  socket.end(Buffer.from([0x88, 0x00]));
});

server.listen(Number(process.env.PORT) || 8080, () => {
  console.log(`gregale-e2e-probe ${version} listening`);
});
