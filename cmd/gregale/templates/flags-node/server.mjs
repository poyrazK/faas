// Gregale Flags starter: one flag, one event, no dependencies.
//   GET  /healthz   readiness, no flag check
//   GET  /          the checkout page the new-checkout flag selects
//   POST /checkout  records checkout_completed for experiments and insights
// gregale-flags.mts is the Flags SDK (sdk/node/src/flags.ts), copied here so
// the app needs no npm package. Gregale sets GREGALE_API_URL in every app.

import http from "node:http";
import { GregaleFlags, GREGALE_FLAG_EVIDENCE_HEADER } from "./gregale-flags.mts";

const FLAG = "new-checkout";
let flags = null;
try {
  flags = new GregaleFlags({ apiURL: process.env.GREGALE_API_URL ?? "" });
  await flags.start();
} catch (error) {
  // Outside Gregale (no HTTPS GREGALE_API_URL) the app still serves: every
  // check gets its fallback.
  console.error("flags unavailable, serving fallbacks:", error?.message ?? error);
}

function send(res, status, body) {
  // Evidence tells `gregale flag requests` and experiments which flags this
  // request used; set it before the headers go out.
  if (flags) res.setHeader(GREGALE_FLAG_EVIDENCE_HEADER, flags.responseEvidence());
  res.writeHead(status, { "content-type": "application/json", "cache-control": "no-store" });
  res.end(JSON.stringify(body));
}

const server = http.createServer((req, res) => {
  const url = new URL(req.url, "http://localhost");
  if (url.pathname === "/healthz") {
    res.writeHead(200, { "content-type": "application/json" });
    return res.end('{"ok":true}');
  }
  const handle = () => {
    if (url.pathname === "/" && req.method === "GET") {
      const decision = flags ? flags.boolean(FLAG, false) : { value: false, reason: "flags_unavailable" };
      flags?.used(FLAG);
      return send(res, 200, {
        checkout: decision.value ? "one-page" : "classic",
        reason: decision.reason,
      });
    }
    if (url.pathname === "/checkout" && req.method === "POST") {
      flags?.boolean(FLAG, false); // the event carries this decision
      const recorded = flags?.track("checkout_completed", { value: 4200, properties: { plan: "pro" } }) ?? false;
      return send(res, 200, { recorded });
    }
    return send(res, 404, { error: "not found" });
  };
  // runRequest reads the verified customer the gateway stamps on the request.
  return flags ? flags.runRequest(req.headers, handle) : handle();
});

async function shutdown() {
  server.close();
  await flags?.flush().catch(() => {});
  flags?.close();
  process.exit(0);
}
process.on("SIGTERM", shutdown);
process.on("SIGINT", shutdown);

server.listen(Number(process.env.PORT || 8080), "0.0.0.0");
