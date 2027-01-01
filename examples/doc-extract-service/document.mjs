// Reads the document a caller sent or linked to, and counts its pages.
import { PDFDocument } from "pdf-lib";

import { Refusal } from "./refusal.mjs";

export const PAGE_CHARS = 3000;
const MAX_LINKED_BYTES = 10_000_000;

export async function readAll(stream, max) {
  const chunks = [];
  let size = 0;
  for await (const chunk of stream) {
    size += chunk.length;
    if (size > max) throw new Refusal(413, `at most ${max / 1_000_000} MB are taken`);
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
}

const isPDF = (bytes) => bytes.subarray(0, 5).toString("latin1") === "%PDF-";

async function fromPDF(pdf) {
  try {
    return { pdf, pages: (await PDFDocument.load(pdf, { updateMetadata: false })).getPageCount() };
  } catch {
    throw new Refusal(422, "the PDF is damaged or needs a password");
  }
}

const fromText = (text) => ({ text, pages: text.trim() ? Math.ceil(text.length / PAGE_CHARS) : 0 });

async function fromLink(url) {
  if (!URL.canParse(url) || new URL(url).protocol !== "https:") throw new Refusal(400, '"url" must be an https link');
  let answer;
  try {
    answer = await fetch(url, { redirect: "error", signal: AbortSignal.timeout(30_000) });
  } catch {
    throw new Refusal(422, "the document's URL did not answer");
  }
  if (!answer.ok) throw new Refusal(422, `the document's URL answered ${answer.status}`);
  const bytes = await readAll(answer.body ?? [], MAX_LINKED_BYTES);
  if (isPDF(bytes)) return fromPDF(bytes);
  if (!/^(text\/|application\/json)/.test(answer.headers.get("content-type") ?? "")) {
    throw new Refusal(415, "the document must be a PDF, plain text, Markdown, HTML or JSON");
  }
  return fromText(bytes.toString("utf8"));
}

/** Returns {pages, pdf} or {pages, text} for exactly one of url, text and pdf. */
export async function readDocument({ url, text, pdf }) {
  const given = [url, text, pdf].filter((v) => v !== undefined);
  if (given.length !== 1 || typeof given[0] !== "string") {
    throw new Refusal(400, 'send one of "url" (an https link), "text" or "pdf" (base64)');
  }
  if (url !== undefined) return fromLink(url);
  if (text !== undefined) return fromText(text);
  const bytes = Buffer.from(pdf, "base64");
  if (!isPDF(bytes)) throw new Refusal(400, '"pdf" is not a base64 PDF');
  return fromPDF(bytes);
}
