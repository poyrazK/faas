// One half of the loop for TestAsyncLoopGuard (tests/journeys). ping/handler.js
// is the same file with the names swapped.
//
// Zero dependencies: it speaks the SDK functions client's wire contract
// directly. GET /start sends {tag} to the other function without a hop, which
// starts a chain at hop 1. Every delivery (POST /loop) logs its hop and sends
// the same body back, forwarding the hop it received, so the chain never ends
// on its own.
const SELF = "pong";
const OTHER = "ping";

const functions = (() => {
  try {
    return JSON.parse(process.env.GREGALE_FUNCTIONS || "{}");
  } catch {
    return {};
  }
})();

function baseURL(slug) {
  const key = "GREGALE_SERVICE_" + slug.toUpperCase().replace(/[^A-Z0-9]/g, "_") + "_URL";
  return (process.env[key] || `http://${slug}.internal:10081`).replace(/\/+$/, "");
}

async function send(body, hop) {
  const slug = functions[OTHER];
  if (!slug) return { status: 0, body: { error: `${OTHER} is not in GREGALE_FUNCTIONS`, functions } };
  const headers = { "content-type": "application/json", accept: "application/json", "X-Gregale-Function-Call": "1", "X-Gregale-Invoke": "async" };
  if (hop) headers["X-Gregale-Async-Hop"] = hop;
  const res = await fetch(baseURL(slug) + "/loop", { method: "POST", headers, body: JSON.stringify(body) });
  const text = await res.text();
  let parsed = text;
  try {
    parsed = JSON.parse(text);
  } catch {}
  return { status: res.status, body: parsed };
}

export default {
  async fetch(request) {
    const url = new URL(request.url);
    if (url.pathname === "/start") {
      return Response.json(await send({ tag: url.searchParams.get("tag") || "" }, ""));
    }
    if (request.method === "POST" && url.pathname === "/loop") {
      const body = await request.json().catch(() => ({}));
      const hop = request.headers.get("x-gregale-async-hop") || "";
      console.log(`e2e-loop tag=${body.tag} fn=${SELF} hop=${hop}`);
      const sent = await send(body, hop);
      if (sent.status !== 202) console.log(`e2e-loop tag=${body.tag} fn=${SELF} send=${sent.status} ${JSON.stringify(sent.body)}`);
      return Response.json({ hop, sent: sent.status });
    }
    return Response.json({ probe: `gregale-e2e-${SELF}` });
  },
};
