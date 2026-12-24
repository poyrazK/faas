import assert from "node:assert/strict";
import { once } from "node:events";
import { test } from "node:test";

import { app } from "./server.mjs";
import { extract, pages, split, summarize } from "./summarize.mjs";

test("a split document loses nothing", () => {
  const text = "One sentence here. ".repeat(500) + "x".repeat(5000);
  assert.equal(split(text, 1000).join(""), text);
  assert.ok(split(text, 1000).every((part) => part.length <= 1000));
});

test("a long document is summarized in rounds", async () => {
  const asked = [];
  const out = await summarize("A fact. ".repeat(20_000), 50, async (text, words) => {
    asked.push(words);
    return extract(text, 5);
  });
  assert.ok(asked.length > 2 && asked.at(-1) === 50 && out.length < 100);
  await assert.rejects(summarize("A fact. ".repeat(20_000), 50, async (text) => text));
});

test("the service reports pages only for a summary", async (t) => {
  const server = app(extract).listen(0, "127.0.0.1");
  t.after(() => server.close());
  await once(server, "listening");
  const post = (body) => fetch(`http://127.0.0.1:${server.address().port}/summarize`, { method: "POST", body });
  const text = "The contract ends in May. ".repeat(200);
  const ok = await post(JSON.stringify({ text, max_words: 20 }));
  assert.equal(ok.status, 200);
  assert.equal(ok.headers.get("gregale-usage"), `page=${pages(text)}`);
  assert.match((await ok.json()).summary, /^The contract ends in May\./);
  for (const [body, status] of [
    ["not json", 400],
    ["null", 400],
    ["{}", 400],
    ['{"text":" "}', 422],
    ['{"text":"a","url":"https://example.com"}', 400],
    ['{"url":"http://example.com"}', 400],
    ['{"text":"a","max_words":1}', 400],
    [JSON.stringify({ text: "a".repeat(700_000) }), 413],
    [JSON.stringify({ text: "a".repeat(4_100_000) }), 413],
  ]) {
    const refused = await post(body);
    assert.equal(refused.status, status, body.slice(0, 40));
    assert.equal(refused.headers.get("gregale-usage"), null);
  }
});
