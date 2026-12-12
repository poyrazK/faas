import assert from "node:assert/strict";
import { test } from "node:test";
import { createBrowserBroker, installBrowserUploads } from "./browser-broker.js";
import { uploadFile } from "./browser/upload.js";

const uploadID = "935ef420-515f-41b3-9ccd-91ccf460d33d";
const file = new File(["abcdef"], "fixture.txt", { type: "text/plain" });
const makeStore = () => {
  const seen = new Map();
  return { getItem: (key) => seen.get(key), setItem: (key, value) => seen.set(key, value) };
};

test("a lost part response resumes from provider-confirmed parts", async () => {
  let session;
  let completeCalls = 0;
  const parts = new Map();
  const calls = [];
  const opts = {
    token: "browser-token",
    storage: makeStore(),
    update: (current, total) => assert.ok(current <= total),
    send: async (url, init) => {
      if (url === "./api") {
        assert.equal(init.headers.Authorization, "Bearer browser-token");
        const input = JSON.parse(init.body);
        switch (input.action) {
          case "start":
            session = { key: "browser/" + input.fingerprint, id: uploadID, size_bytes: 6,
              part_count: 2, part_size_bytes: 3, state: "active" };
            return Response.json(session);
          case "session":
            assert.equal(input.id, uploadID);
            return Response.json(session);
          case "parts":
            return Response.json({ items: [...parts.values()] });
          case "sign":
            return Response.json({ url: "https://storage.example/" + input.part, method: "PUT",
              headers: { "Content-Length": "3", "x-amz-checksum-crc32": "fixture" } });
          case "complete":
            completeCalls++;
            assert.deepEqual(input.parts, [{ part_number: 1, etag: '"1"' }, { part_number: 2, etag: '"2"' }]);
            session.state = "completed";
            return Response.json(session);
        }
      }
      const number = Number(url.pathname.slice(1));
      calls.push(number);
      assert.equal(init.headers.has("Authorization"), false);
      assert.equal(init.headers.has("Content-Length"), false);
      assert.equal(init.headers.get("x-amz-checksum-crc32"), "fixture");
      assert.equal(init.credentials, "omit");
      assert.equal(await init.body.text(), number === 1 ? "abc" : "def");
      const etag = '"' + number + '"';
      parts.set(number, { part_number: number, etag, size_bytes: init.body.size });
      if (number === 1) throw new TypeError("connection lost after successful upload");
      return new Response(null, { headers: { ETag: etag } });
    },
  };
  await assert.rejects(uploadFile(file, opts), /connection lost/);
  assert.equal((await uploadFile(file, opts)).state, "completed");
  assert.equal((await uploadFile(file, opts)).state, "completed");
  assert.deepEqual(calls, [1, 2]);
  assert.equal(completeCalls, 1);
});

test("broker can mutate only a session in the requested fingerprint namespace", async () => {
  const calls = [];
  const broker = createBrowserBroker({
    base: "https://api.example/sessions",
    apiKey: "server-key",
    send: async (url, init) => {
      assert.equal(init.headers.Authorization, "Bearer server-key");
      calls.push([url, init.method, init.body]);
      return Response.json({ key: "browser/" + "b".repeat(64), part_count: 1 });
    },
  });
  await assert.rejects(broker({ action: "sign", id: uploadID, fingerprint: "a".repeat(64), part: 1 }), { status: 404 });
  assert.deepEqual(calls.map((call) => call[1]), ["GET"]);
  await broker({ action: "sign", id: uploadID, fingerprint: "b".repeat(64), part: 1 });
  assert.equal(calls[2][0], "https://api.example/sessions/" + uploadID + "/parts/1/signed-url");
});

test("broker request limit accepts a 10,000-part completion", () => {
  let jsonLimit;
  const express = {
    Router: () => ({ use() {}, post() {} }),
    json: ({ limit }) => { jsonLimit = limit; },
    static() {},
  };
  const env = {
    GREGALE_BROWSER_UPLOAD_TOKEN: "x".repeat(32),
    GREGALE_BROWSER_API_KEY: "server-key",
    GREGALE_BROWSER_APP: "test-app",
    GREGALE_BROWSER_BUCKET_ID: uploadID,
  };
  assert.equal(installBrowserUploads({ use() {} }, express, env), true);
  const body = JSON.stringify({
    action: "complete",
    fingerprint: "a".repeat(64),
    id: uploadID,
    parts: Array.from({ length: 10_000 }, (_, index) => ({
      part_number: index + 1,
      etag: '"' + "1".repeat(32) + '"',
    })),
  });
  assert.ok(Buffer.byteLength(body) <= jsonLimit, "the JSON parser rejects a valid completion");
});
