// Document extraction sold on the Gregale marketplace. POST /extract takes a
// document ("url", "text" or "pdf") and a JSON Schema, and answers with JSON
// in that schema. Gregale charges the buyer for the pages reported in
// Gregale-Usage, and nothing when the answer is not 2xx.
import { createServer } from "node:http";
import { pathToFileURL } from "node:url";

import { readAll, readDocument } from "./document.mjs";
import { claude } from "./model.mjs";
import { Refusal } from "./refusal.mjs";
import { checkSchema } from "./schema.mjs";

const MAX_PAGES = 100; // the listing's max_units_per_call
const MAX_BODY_BYTES = 4_000_000;
const MAX_NOTE_CHARS = 2000;

async function handle(req, ask) {
  let input;
  const body = await readAll(req, MAX_BODY_BYTES);
  try {
    input = JSON.parse(body.toString("utf8"));
  } catch {
    throw new Refusal(400, "the body is not JSON");
  }
  if (input === null || typeof input !== "object") throw new Refusal(400, "the body must be a JSON object");
  const note = input.instructions ?? "";
  if (typeof note !== "string" || note.length > MAX_NOTE_CHARS) {
    throw new Refusal(400, `"instructions" must be text of at most ${MAX_NOTE_CHARS} characters`);
  }
  let schema;
  try {
    schema = checkSchema(input.schema);
  } catch (err) {
    throw new Refusal(400, err.message);
  }
  const document = await readDocument(input);
  if (!document.pages) throw new Refusal(422, "the document is empty");
  if (document.pages > MAX_PAGES) throw new Refusal(413, `the document has ${document.pages} pages; at most ${MAX_PAGES} are taken`);
  const { data, missing } = await ask(document, schema, note);
  return { pages: document.pages, data, missing };
}

export function app(ask) {
  return createServer(async (req, res) => {
    const send = (status, body, headers = {}) => {
      res.writeHead(status, { "content-type": "application/json", ...headers });
      res.end(JSON.stringify(body));
    };
    if (req.method === "GET" && req.url === "/healthz") return send(200, { ok: true });
    if (req.method !== "POST" || req.url !== "/extract") return send(404, { error: "POST /extract" });
    try {
      const out = await handle(req, ask);
      send(200, out, { "gregale-usage": `page=${out.pages}` });
    } catch (err) {
      // Never log the document, its URL or the extracted data.
      const refused = err instanceof Refusal;
      if (!refused) console.error("extraction failed:", err instanceof SyntaxError ? "the model's answer is not JSON" : err.message);
      send(refused ? err.status : 502, { error: refused ? err.message : "the extraction failed; try again" });
    }
  });
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) {
  app(claude()).listen(process.env.PORT || 8080);
}
