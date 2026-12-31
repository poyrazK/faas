import assert from "node:assert/strict";
import { once } from "node:events";
import { test } from "node:test";
import { createApp } from "../app.js";
import { loadAgent } from "../config.js";
import { createLive, serveLive } from "../live.js";

const quiet = { error() {} };
const starter = new URL("../", import.meta.url);

// platform stands in for the identity endpoint and the Gregale API.
function platform() {
  const state = { settings: {}, pages: [], tag: '"1-0"', status: 200, looks: 0, tokens: 0 };
  return Object.assign(state, { async fetch(url, { headers = {} } = {}) {
    if (url.startsWith("http://identity/")) {
      assert.equal(url, "http://identity/?audience=gregale:web-agents");
      state.tokens++;
      return Response.json({ access_token: "t", expires_in: 600 });
    }
    assert.equal(url, "https://api.test/v1/runtime/web-agent");
    assert.equal(headers.authorization, "Bearer t");
    state.looks++;
    if (state.status !== 200) return new Response("{}", { status: state.status });
    if (headers["if-none-match"] === state.tag) return new Response(null, { status: 304 });
    return Response.json({ settings: state.settings, pages: state.pages }, { headers: { etag: state.tag } });
  } });
}

function look(gregale, clock) {
  return createLive({ apiURL: "https://api.test/", identityURL: "http://identity/" }, { fetch: gregale.fetch, log: quiet, now: () => clock.now });
}

async function serve(t, live, load = loadAgent) {
  const build = ({ config, system, pageOrigins, tools }) => createApp({ client: {}, secret: "s".repeat(32), config, system, tools, pageOrigins, log: quiet });
  const app = serveLive({ live, build, load, log: quiet });
  app.listen(0, "127.0.0.1");
  await once(app, "listening");
  t.after(() => app.close());
  return `http://127.0.0.1:${app.address().port}`;
}

const config = async (base) => (await fetch(`${base}/config.json`)).json();

test("a running agent takes changed settings", async (t) => {
  const gregale = platform();
  const clock = { now: 0 };
  Object.assign(gregale, { settings: { name: "Acme", color: "#112233", allowed_origins: ["https://acme.com"] } });
  const base = await serve(t, look(gregale, clock));
  assert.equal((await config(base)).name, "Acme");
  const page = await fetch(base);
  assert.match(page.headers.get("content-security-policy"), /https:\/\/acme\.com/);
  assert.equal(page.headers.get("cache-control"), "no-cache");
  assert.match(await (await fetch(`${base}/agent.js`)).text(), /\|\| "#112233"/);
  assert.equal(gregale.looks, 1, "it looks at most once in five seconds");

  Object.assign(gregale, { settings: { greeting: "Welcome" }, tag: '"2-0"' });
  assert.equal((await config(base)).name, "Acme");
  clock.now += 5_000;
  const changed = await config(base);
  assert.equal(changed.greeting, "Welcome");
  assert.equal(changed.name, "Assistant", "a setting that is gone comes from agent.json again");
  assert.equal(gregale.tokens, 1);
});

test("requests that come together wait for one look", async (t) => {
  const gregale = platform();
  gregale.settings = { name: "Acme" };
  const base = await serve(t, look(gregale, { now: 0 }));
  const names = await Promise.all(Array.from({ length: 8 }, () => config(base)));
  assert.ok(names.every(({ name }) => name === "Acme"));
  assert.equal(gregale.looks, 1);
  await fetch(`${base}/healthz`);
});

test("the agent keeps its settings when Gregale does not answer", async (t) => {
  const gregale = platform();
  const clock = { now: 0 };
  gregale.settings = { name: "Acme" };
  const base = await serve(t, look(gregale, clock));
  assert.equal((await config(base)).name, "Acme");
  for (const status of [500, 404, 403]) {
    gregale.status = status;
    clock.now += 60_000;
    assert.equal((await config(base)).name, "Acme", `after ${status}`);
  }
  const looks = gregale.looks;
  clock.now += 5_000;
  await config(base);
  assert.equal(gregale.looks, looks, "after a failure it waits longer");
});

test("settings that do not work are not used and not read again", async (t) => {
  const gregale = platform();
  const clock = { now: 0 };
  gregale.settings = { name: "Acme", allowed_origins: ["not a site"] };
  const base = await serve(t, look(gregale, clock));
  assert.equal((await config(base)).name, "Assistant");
  clock.now += 5_000;
  assert.equal((await config(base)).name, "Assistant");
  gregale.settings = { name: "Acme" };
  gregale.tag = '"2-0"';
  clock.now += 5_000;
  assert.equal((await config(base)).name, "Acme");
});

test("without Gregale the files decide", async (t) => {
  const live = createLive({}, { fetch: () => assert.fail("nothing to ask") });
  assert.equal((await config(await serve(t, live))).name, "Assistant");
});

test("live settings replace those in the files", async () => {
  const { config, system, docs, tools, pageOrigins } = loadAgent(starter, {
    settings: { instructions: "Sell boats.", model: "claude-x", answers: [{ question: 'Do you ship "fast"?', answer: "In two days." }] },
    pages: [{ url: "https://acme.com/boats", title: "Boats", text: "A boat costs 9 dollars." }] });
  assert.equal(config.model, "claude-x");
  assert.match(system, /^Sell boats\./);
  assert.match(system, /In two days\./);
  assert.match(system, /- Boats \(https:\/\/acme\.com\/boats\)/);
  assert.deepEqual(pageOrigins, ["https://acme.com"]);
  assert.ok(docs.some(({ id }) => id === "answers/1") && docs.some(({ id }) => id === "site/https://acme.com/boats"));
  assert.equal((await tools[0].run({ query: "boat price" })).results.length, 1);
});
