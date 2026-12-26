import assert from "node:assert/strict";
import { createServer } from "node:http";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { after, before, test } from "node:test";
import { fileURLToPath } from "node:url";
import { Gregale } from "../gregale.js";
import { createApp } from "../server.js";

const calls = [];
let answer = { status: 201, body: { url: "https://api.example/v1/customer-agents#link=one-time" } };
const gregale = new Gregale({ apiURL: "https://api.example/", key: "seller-key", fetchImpl: async (url, init) => {
  calls.push({ url, auth: init.headers.authorization, body: JSON.parse(init.body) });
  return new Response(JSON.stringify(answer.body), { status: answer.status });
} });
const logged = [];
const customers = { acme: "tenant-acme", globex: "tenant-globex" };
const server = createServer(createApp({ gregale, customers, password: "demo", sellerName: "<Seller>", log: { error: (m) => logged.push(m) } }));
let base;
before(async () => {
  await new Promise((done) => server.listen(0, "127.0.0.1", done));
  base = `http://127.0.0.1:${server.address().port}`;
});
after(() => server.close());

const as = (name, password = "demo") => ({ authorization: "Basic " + Buffer.from(`${name}:${password}`).toString("base64") });
const open = (headers, query = "") => fetch(`${base}/agents${query}`, { method: "POST", headers, redirect: "manual" });

test("a customer is sent to its own page, whatever the request names", async () => {
  const res = await open(as("acme"), "?tenant=tenant-globex");
  assert.equal(res.status, 303);
  assert.equal(res.headers.get("location"), "https://api.example/v1/customer-agents#link=one-time");
  assert.equal(res.headers.get("cache-control"), "no-store");
  assert.deepEqual(calls.at(-1), { url: "https://api.example/v1/account/platform-tenants/tenant-acme/agents-link", auth: "Bearer seller-key",
    body: { seller_name: "<Seller>", scopes: ["platform_tenant:agents:run", "platform_tenant:agents:approve"] } });
});

test("the page may take keys and accounts only when the offer needs them", async () => {
  const full = createServer(createApp({ gregale, customers, password: "demo", customerKeys: true, customerAccounts: true }));
  await new Promise((done) => full.listen(0, "127.0.0.1", done));
  await fetch(`http://127.0.0.1:${full.address().port}/agents`, { method: "POST", headers: as("acme"), redirect: "manual" });
  full.close();
  assert.equal("seller_name" in calls.at(-1).body, false); // the page's own name shows
  assert.deepEqual(calls.at(-1).body.scopes, ["platform_tenant:agents:run", "platform_tenant:agents:approve",
    "platform_tenant:agents:keys", "platform_tenant:agents:connect"]);
});

test("nobody else gets a link", async () => {
  const before = calls.length;
  for (const headers of [{}, as("acme", "wrong"), as("stranger"), as("constructor"), as("")]) {
    assert.equal((await open(headers)).status, 401);
  }
  assert.equal(calls.length, before);
});

test("without DEMO_PASSWORD nobody can sign in", async () => {
  const closed = createServer(createApp({ gregale, customers, password: "" }));
  await new Promise((done) => closed.listen(0, "127.0.0.1", done));
  const res = await fetch(`http://127.0.0.1:${closed.address().port}/`, { headers: as("acme", "") });
  closed.close();
  assert.equal(res.status, 401);
});

test("the page escapes names and never shows the key", async () => {
  const html = await (await fetch(base, { headers: as("acme") })).text();
  assert.match(html, /&#60;Seller&#62;/);
  assert.doesNotMatch(html, /seller-key|tenant-acme/);
});

test("a refusal is logged by its code and not shown", async () => {
  answer = { status: 404, body: { code: "platform_tenant_not_found", detail: "tenant-acme" } };
  const res = await open(as("acme"));
  assert.equal(res.status, 502);
  assert.doesNotMatch(await res.text(), /tenant/);
  assert.deepEqual(logged, ["agents link: HTTP 404 platform_tenant_not_found"]);
});

// The first deploy runs before the settings exist, so the site must start.
test("the site starts without settings", async () => {
  const port = server.address().port;
  await new Promise((done) => server.close(done)); // its port is free now
  const child = spawn(process.execPath, [fileURLToPath(new URL("../server.js", import.meta.url))], { env: { PORT: String(port) }, stdio: "ignore" });
  const exited = once(child, "exit");
  let status;
  for (let i = 0; i < 100 && !status && child.exitCode === null; i++) {
    status = await fetch(`${base}/healthz`).then((res) => res.status, () => new Promise((done) => setTimeout(done, 100)));
  }
  child.kill();
  await exited;
  assert.equal(status, 200);
});

test("a link without the key is refused, not sent", async () => {
  const unset = new Gregale({ key: "", fetchImpl: () => assert.fail("called the API") });
  await assert.rejects(unset.agentsLink("t", { scopes: [] }), /SELLER_API_KEY is not set/);
});
