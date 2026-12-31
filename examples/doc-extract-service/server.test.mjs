import assert from "node:assert/strict";
import { once } from "node:events";
import { test } from "node:test";

import { PDFDocument } from "pdf-lib";

import { claude } from "./model.mjs";
import { checkSchema } from "./schema.mjs";
import { app } from "./server.mjs";

const schema = { type: "object", properties: { total: { type: "number" } }, required: ["total"] };

async function pdfOf(pages, options) {
  const doc = await PDFDocument.create();
  for (let i = 0; i < pages; i++) doc.addPage().drawText(`Page ${i + 1}`);
  return Buffer.from(await doc.save(options)).toString("base64");
}

async function serve(t, ask) {
  const server = app(ask).listen(0, "127.0.0.1");
  t.after(() => server.close());
  await once(server, "listening");
  return (body) =>
    fetch(`http://127.0.0.1:${server.address().port}/extract`, { method: "POST", body: typeof body === "string" ? body : JSON.stringify(body) });
}

test("pages are reported for an extraction", async (t) => {
  const asked = [];
  const post = await serve(t, async (document, ...rest) => {
    asked.push([document, ...rest]);
    return { data: { total: 5 }, missing: [] };
  });
  // With and without compressed object streams, where a page is not visible in the bytes.
  for (const useObjectStreams of [true, false]) {
    const ok = await post({ pdf: await pdfOf(3, { useObjectStreams }), schema, instructions: "In euros" });
    assert.equal(ok.status, 200);
    assert.equal(ok.headers.get("gregale-usage"), "page=3");
    assert.deepEqual(await ok.json(), { pages: 3, data: { total: 5 }, missing: [] });
  }
  assert.ok(asked[0][0].pdf.length > 100);
  assert.deepEqual(asked[0].slice(1), [{ ...schema, additionalProperties: false }, "In euros"]);
  const text = await post({ text: "a".repeat(3001), schema });
  assert.equal(text.headers.get("gregale-usage"), "page=2");
});

test("a refused document is free", async (t) => {
  const post = await serve(t, async () => assert.fail("the model was asked"));
  for (const [body, status] of [
    ["not json", 400],
    ["null", 400],
    [{ schema }, 400],
    [{ text: "a" }, 400],
    [{ text: "a", url: "https://example.com", schema }, 400],
    [{ url: "http://example.com", schema }, 400],
    [{ text: 1, schema }, 400],
    [{ text: "a", schema, instructions: "a".repeat(2001) }, 400],
    [{ pdf: "bm90IGEgcGRm", schema }, 400],
    [{ pdf: Buffer.from("%PDF-1.7 broken").toString("base64"), schema }, 422],
    [{ text: " ", schema }, 422],
    [{ text: "a".repeat(300_001), schema }, 413],
    [{ pdf: await pdfOf(101), schema }, 413],
    [{ text: "a".repeat(4_100_000), schema }, 413],
  ]) {
    const refused = await post(body);
    const { error } = await refused.json();
    assert.equal(refused.status, status, `${JSON.stringify(body).slice(0, 60)}: ${error}`);
    assert.equal(refused.headers.get("gregale-usage"), null);
  }
});

test("a schema the model cannot hold to is refused with its place", () => {
  const field = (v) => ({ type: "object", properties: { a: v } });
  const nested = checkSchema(field({ type: ["array", "null"], items: field({ enum: ["x", null] }) }));
  assert.equal(nested.properties.a.items.additionalProperties, false);
  let deep = { type: "string" };
  for (let i = 0; i < 11; i++) deep = field(deep);
  for (const [bad, message] of [
    [undefined, /type "object"/],
    [{ type: "array", items: { type: "string" } }, /type "object"/],
    [field({ type: "string", minLength: 1 }), /at \/a: minLength/],
    [field({ $ref: "#" }), /\$ref/],
    [field({}), /needs a type/],
    [field({ type: "text" }), /JSON Schema type/],
    [field({ type: "string", format: "phone" }), /format phone/],
    [field({ type: "object" }), /list its properties/],
    [field({ type: "array" }), /items/],
    [{ ...field({ type: "string" }), additionalProperties: true }, /additionalProperties/],
    [{ ...field({ type: "string" }), required: ["b"] }, /required/],
    [deep, /levels deep/],
    [field({ type: "string", description: "a".repeat(16_000) }), /16 KB/],
  ]) {
    assert.throws(() => checkSchema(bad), message);
  }
});

test("Claude is asked for the schema, and its stops are told apart", async (t) => {
  let reply;
  let sent;
  const ask = claude({ GREGALE_AI_INTEGRATION_ID: "ai", GREGALE_OUTBOUND_URL: "http://outbound" }, async (url, init) => {
    sent = { url, headers: init.headers, body: JSON.parse(init.body) };
    return reply;
  });
  const post = await serve(t, ask);
  const answer = (stop_reason, value) =>
    Response.json({ stop_reason, content: [{ type: "thinking", thinking: "" }, { type: "text", text: JSON.stringify(value) }] });
  reply = answer("end_turn", { data: { total: 0 }, missing: ["total"] });
  const ok = await post({ pdf: await pdfOf(1), schema });
  assert.deepEqual(await ok.json(), { pages: 1, data: { total: 0 }, missing: ["total"] });
  assert.equal(sent.url, "http://outbound/i/ai/v1/messages");
  assert.equal(sent.headers["x-api-key"], undefined);
  assert.equal(sent.headers["x-gregale-ai-tags"], "market-service=doc-extract");
  assert.deepEqual(sent.body.output_config.format.schema.properties.data, { ...schema, additionalProperties: false });
  assert.equal(sent.body.messages[0].content[0].source.media_type, "application/pdf");
  t.mock.method(console, "error", () => {});
  for (const [next, status] of [
    [answer("max_tokens", {}), 422],
    [answer("refusal", {}), 422],
    [new Response('{"error":{"message":"Schema is too complex"}}', { status: 400 }), 422],
    [new Response("overloaded", { status: 529 }), 502],
    [answer("pause_turn", {}), 502],
    [Response.json({ stop_reason: "end_turn", content: [{ type: "text", text: "{" }] }), 502],
  ]) {
    reply = next;
    const failed = await post({ text: "a", schema });
    assert.equal(failed.status, status);
    assert.equal(failed.headers.get("gregale-usage"), null);
  }
});
