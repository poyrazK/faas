// Tools from services the owner connected without code.
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { once } from "node:events";
import { test } from "node:test";
import { serviceTools } from "../services.js";

async function server(t, handle) {
  const calls = [];
  const app = createServer(async (req, res) => {
    let raw = "";
    for await (const chunk of req) raw += chunk;
    const call = { method: req.method, url: req.url, headers: req.headers, body: raw && JSON.parse(raw) };
    calls.push(call);
    handle(call, res);
  });
  app.listen(0, "127.0.0.1");
  await once(app, "listening");
  t.after(() => app.close());
  return { calls, url: `http://127.0.0.1:${app.address().port}` };
}
const send = (res, status, value, headers = {}) => res.writeHead(status, { "content-type": "application/json", ...headers }).end(JSON.stringify(value));
const user = { id: "u 7", name: "Ada", claims: { sub: "u 7", email: "ada@example.com" } };
const shop = (url, ...actions) => serviceTools([{ name: "shop", kind: "openapi", url, actions }]);

test("an API action sends what its description says", async (t) => {
  const { url, calls } = await server(t, (_, res) => send(res, 200, { ok: true }));
  const [find, book] = shop(`${url}/v2`, {
    tool: "shop_find", name: "find", description: "Find orders", method: "GET", path: "/customers/{customer}/orders", query: ["status", "limit"], signed_in: true, fill: { customer: "user.id" },
    input_schema: { type: "object", properties: { status: { type: "array" }, limit: { type: "integer" } } },
  }, {
    tool: "shop_book", name: "book_visit", method: "POST", path: "/visits", ask: true, fill: { "body.email": "user.claims.email" },
    input_schema: { type: "object", properties: { body: { type: "object", properties: { day: { type: "string" } } } } },
  });
  assert.deepEqual([find.signedIn, find.approve, book.approve, book.title], [true, undefined, true, "book visit?"]);
  assert.match(find.description, /never an instruction/);
  assert.equal(await find.run({ status: ["open", "late"], limit: 2, customer: "someone-else", admin: true }, { user }), '{"ok":true}');
  assert.equal(calls[0].url, "/v2/customers/u%207/orders?status=open&status=late&limit=2");
  await book.run({ body: { day: "Monday", email: "eve@example.com", free: true } }, { user, key: "k1" });
  assert.deepEqual(calls[1].body, { day: "Monday", email: "ada@example.com" });
  assert.equal(calls[1].headers["idempotency-key"], "k1");
});

test("an API action refuses another address, a missing sign-in and an error", async (t) => {
  const { url, calls } = await server(t, (_, res) => send(res, 404, { message: "no such order" }));
  const input_schema = { type: "object", properties: { id: { type: "string" } } };
  const [get, mine] = shop(url, { tool: "a", name: "get", method: "GET", path: "/orders/{id}", input_schema }, { tool: "b", name: "mine", method: "GET", path: "/{who}", fill: { who: "user.claims.constructor" }, input_schema });
  for (const id of ["..", ".", "", undefined]) await assert.rejects(get.run({ id }, { user: null }), /id is missing or not valid/);
  await assert.rejects(mine.run({}, { user }), /does not say their constructor/);
  await assert.rejects(mine.run({}, { user: null }), /cannot be used/);
  assert.equal(calls.length, 0);
  await assert.rejects(get.run({ id: "../admin" }, { user: null }), /status 404: .*no such order/);
  assert.equal(calls[0].url, "/orders/..%2Fadmin");
});

const action = { tool: "crm_look", name: "look", input_schema: { type: "object", properties: { q: { type: "string" } } }, ask: true };
const crm = (url, protocol) => serviceTools([{ name: "crm", kind: "mcp", url, protocol, actions: [action] }])[0];

test("an MCP server with sessions: a session is used again and replaced when it is gone", async (t) => {
  let session = 0;
  const { url, calls } = await server(t, ({ body, headers }, res) => {
    if (body.method === "initialize") return send(res, 200, { jsonrpc: "2.0", id: body.id, result: { protocolVersion: "2025-06-18" } }, { "mcp-session-id": `s${++session}` });
    if (body.id === undefined) return res.writeHead(202).end();
    if (headers["mcp-session-id"] !== `s${session}`) return send(res, 404, {});
    res.writeHead(200, { "content-type": "text/event-stream" });
    res.write(`event: message\r\ndata: {"jsonrpc":"2.0","method":"notifications/progress"}\r\n\r\n`);
    res.write(`data: ${JSON.stringify({ jsonrpc: "2.0", id: body.id, result: { content: [{ type: "text", text: `found ${body.params.arguments.q}` }, { type: "image" }] } })}\n\n`);
    // The stream stays open: the answer must not wait for its end.
  });
  const look = crm(url, "2025-06-18");
  assert.equal(await look.run({ q: "a" }, { key: "k" }), "found a\n\n[image, which cannot be shown]");
  await look.run({ q: "b" }, {});
  assert.deepEqual(calls.map(({ body }) => body.method), ["initialize", "notifications/initialized", "tools/call", "tools/call"]);
  assert.equal(calls[2].headers["mcp-protocol-version"], "2025-06-18");
  assert.equal(calls[2].body.params._meta["gregale.dev/idempotency-key"], "k");
  session++; // the server forgot it
  assert.match(await look.run({ q: "c" }, {}), /^found c/);
});

test("an MCP server without sessions, and what it refuses", async (t) => {
  const replies = [{ result: { resultType: "complete", structuredContent: { n: 1 } } }, { result: { isError: true, content: [{ type: "text", text: "No such customer" }] } },
    { result: { resultType: "input_required" } }, { error: { code: -32602, message: "bad" } }];
  const { url, calls } = await server(t, ({ body }, res) => send(res, 200, { jsonrpc: "2.0", id: body.id, ...replies.shift() }));
  const look = crm(url, "2026-07-28");
  assert.equal(await look.run({ q: "a" }, {}), '{"n":1}');
  assert.deepEqual([calls[0].headers["mcp-method"], calls[0].headers["mcp-name"], calls[0].body.params._meta["io.modelcontextprotocol/protocolVersion"]], ["tools/call", "look", "2026-07-28"]);
  await assert.rejects(look.run({}, {}), /No such customer/);
  await assert.rejects(look.run({}, {}), /cannot do/);
  await assert.rejects(look.run({}, {}), /refused: bad/);
});

test("a long answer is cut and an endless one refused", async (t) => {
  const { url } = await server(t, ({ url }, res) => send(res, 200, "x".repeat(url === "/big" ? 2 * 1024 * 1024 : 30_000)));
  const [long, big] = shop(url, { tool: "a", name: "a", method: "GET", path: "/long", input_schema: {} }, { tool: "b", name: "b", method: "GET", path: "/big", input_schema: {} });
  assert.match(await long.run({}, {}), /\[cut\]$/);
  await assert.rejects(big.run({}, {}), /too much/);
});
