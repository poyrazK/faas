// Encode realistic server-action arguments with React's own client encoder
// (encodeReply) and print them as corpus JSONL (convert.py's format).
// Usage: node scripts/waf-fp-corpus/react.mjs <deps dir with node_modules> > react.jsonl
import { createRequire } from "node:module";
import path from "node:path";

if (!process.argv[2]) {
  console.error("usage: node scripts/waf-fp-corpus/react.mjs <deps dir with node_modules> > react.jsonl");
  process.exit(2);
}
const require = createRequire(path.join(process.argv[2], "package.json"));
const { encodeReply } = require("react-server-dom-webpack/client.edge");

const user = { id: 42, name: "Ada", roles: ["admin", "dev"] };
const addr = { street: "1 Main St", city: "Montreal" };
const cases = {
  "scalar-args": ["Ada", 42, true, null],
  "object": [{ title: "Hello", body: "World", tags: ["a", "b"] }],
  "repeated-object": [{ owner: user, editor: user, viewers: [user, user] }],
  "repeated-nested": [{ shipping: addr, billing: addr, order: { items: [{ sku: "A", addr }, { sku: "B", addr }] } }],
  "constructor-key": [{ constructor: "Grace", prototype: "x", __proto__x: 1 }],
  "constructor-repeated": (() => { const c = { constructor: { name: "Grace" } }; return [{ a: c, b: c, c: c.constructor }]; })(),
  "map-set-date-bigint": [new Map([["k", user], ["k2", user]]), new Set(["x", "y"]), new Date("2026-12-05T10:00:00Z"), 12345678901234567890n],
  "undefined-nan-inf": [undefined, NaN, Infinity, -Infinity, -0],
  "dollar-strings": ["$1:constructor", "$5 off", "${name}", "$@0", "$K1", "costs $12:99"],
  "arrays-deep": [[[[{ v: 1 }, { v: 2 }]]], [user, [user, [user]]]],
  "promise": [Promise.resolve({ ok: true })],
  "typed-array": [new Uint8Array([1, 2, 3]), new Float64Array([1.5])],
  "blob": [new Blob(["hello"], { type: "text/plain" })],
};

function formData() {
  const fd = new FormData();
  fd.append("name", "Ada");
  fd.append("constructor", "Grace");
  fd.append("file", new Blob(["x"]), "a.txt");
  return fd;
}
cases["formdata"] = [formData(), formData()];

async function bodyOf(encoded) {
  if (typeof encoded === "string") {
    return { contentType: "text/plain;charset=UTF-8", body: encoded };
  }
  const resp = new Response(encoded);
  return { contentType: resp.headers.get("content-type"), body: await resp.text() };
}

const ua = ["Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/131.0 Safari/537.36"];
for (const [name, args] of Object.entries(cases)) {
  const { contentType, body } = await bodyOf(await encodeReply(args));
  process.stdout.write(JSON.stringify({
    source: "react", id: "react-" + name, label: "benign", method: "POST", uri: "/dashboard",
    headers: { "User-Agent": ua, "Next-Action": ["7f3a9c0e1b2d4f6a8c0e1b2d4f6a8c0e1b2d4f6a"], "Accept": ["text/x-component"], "Content-Type": [contentType] },
    body,
  }) + "\n");
}
