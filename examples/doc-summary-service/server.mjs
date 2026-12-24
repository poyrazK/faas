// A document summary sold on the Gregale marketplace. POST /summarize takes
// {"text": "..."} or {"url": "https://..."} and an optional max_words.
// Gregale charges the buyer for the pages reported in Gregale-Usage, and
// nothing when the answer is not 2xx.
import { createServer } from "node:http";
import { pathToFileURL } from "node:url";

import { claude } from "./model.mjs";
import { extract, pages, summarize } from "./summarize.mjs";

const MAX_PAGES = 200; // the listing's max_units_per_call
const MAX_BYTES = 4_000_000;

class Refusal extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

async function readAll(stream) {
  const chunks = [];
  let size = 0;
  for await (const chunk of stream) {
    size += chunk.length;
    if (size > MAX_BYTES) throw new Refusal(413, "a document takes at most 4 MB");
    chunks.push(chunk);
  }
  return Buffer.concat(chunks).toString("utf8");
}

async function documentText({ text, url }) {
  if (typeof text === "string" && url === undefined) return text;
  if (typeof url !== "string" || text !== undefined || !URL.canParse(url) || new URL(url).protocol !== "https:") {
    throw new Refusal(400, 'send either "text" or an https "url"');
  }
  let answer;
  try {
    answer = await fetch(url, { redirect: "error", signal: AbortSignal.timeout(30_000) });
  } catch {
    throw new Refusal(422, "the document's URL did not answer");
  }
  if (!answer.ok) throw new Refusal(422, `the document's URL answered ${answer.status}`);
  if (!/^(text\/|application\/json)/.test(answer.headers.get("content-type") ?? "")) {
    throw new Refusal(415, "the document must be plain text, Markdown, HTML or JSON");
  }
  return readAll(answer.body);
}

async function handle(req, ask) {
  let input;
  try {
    input = JSON.parse(await readAll(req));
  } catch (err) {
    throw err instanceof Refusal ? err : new Refusal(400, "the body is not JSON");
  }
  if (input === null || typeof input !== "object") throw new Refusal(400, "the body must be a JSON object");
  const words = input.max_words ?? 200;
  if (!Number.isInteger(words) || words < 20 || words > 1000) throw new Refusal(400, "max_words must be from 20 to 1000");
  const text = await documentText(input);
  const count = pages(text);
  if (!text.trim()) throw new Refusal(422, "the document is empty");
  if (count > MAX_PAGES) throw new Refusal(413, `the document has ${count} pages; at most ${MAX_PAGES} are taken`);
  return { pages: count, summary: await summarize(text, words, ask) };
}

export function app(ask) {
  return createServer(async (req, res) => {
    const send = (status, body, headers = {}) => {
      res.writeHead(status, { "content-type": "application/json", ...headers });
      res.end(JSON.stringify(body));
    };
    if (req.method === "GET" && req.url === "/healthz") return send(200, { ok: true });
    if (req.method !== "POST" || req.url !== "/summarize") return send(404, { error: "POST /summarize" });
    try {
      const out = await handle(req, ask);
      send(200, out, { "gregale-usage": `page=${out.pages}` });
    } catch (err) {
      // Never log the document or its URL.
      if (!(err instanceof Refusal)) console.error("summary failed:", err.message);
      send(err.status ?? 502, { error: err instanceof Refusal ? err.message : "the summary failed; try again" });
    }
  });
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) {
  const ask = process.env.SUMMARY_MODEL === "none" ? extract : claude();
  app(ask).listen(process.env.PORT || 8080);
}
