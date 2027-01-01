// Summarizes a long document: each part on its own, then the parts together.

export const PAGE_CHARS = 3000;
const PART_CHARS = 24 * PAGE_CHARS;
const PART_WORDS = 600;
const PARALLEL = 5;

/** The number of pages a document is billed as: one for every started 3,000 characters. */
export const pages = (text) => Math.ceil(text.length / PAGE_CHARS);

/** Splits text into parts, at a paragraph or sentence end where one is near. */
export function split(text, size = PART_CHARS) {
  const parts = [];
  while (text.length > size) {
    const head = text.slice(0, size);
    const end = Math.max(head.lastIndexOf("\n\n"), head.lastIndexOf(". ") + 1);
    const cut = end > size / 2 ? end : size;
    parts.push(text.slice(0, cut));
    text = text.slice(cut);
  }
  if (text.trim()) parts.push(text);
  return parts;
}

/** Runs work over items, a few at a time, and keeps their order. */
async function each(items, work) {
  const out = new Array(items.length);
  let next = 0;
  await Promise.all(
    Array.from({ length: Math.min(PARALLEL, items.length) }, async () => {
      while (next < items.length) {
        const i = next++;
        out[i] = await work(items[i]);
      }
    }),
  );
  return out;
}

/** Summarizes text in about maxWords words. ask(text, words) summarizes one part. */
export async function summarize(text, maxWords, ask) {
  let parts = split(text);
  // Every round makes the text much shorter; the bound stops a model that does not.
  for (let round = 0; parts.length > 1 && round < 4; round++) {
    const notes = await each(parts, (part) => ask(part, PART_WORDS));
    parts = split(notes.join("\n\n"));
  }
  if (parts.length !== 1) throw new Error("the document did not get shorter");
  return ask(parts[0], maxWords);
}

/** Picks whole sentences without a model. For tests only: SUMMARY_MODEL=none. */
export async function extract(text, words) {
  const out = [];
  let count = 0;
  for (const sentence of text.replace(/\s+/g, " ").match(/[^.!?]+[.!?]*/g) ?? []) {
    const n = sentence.trim().split(" ").length;
    if (count > 0 && count + n > words) break;
    out.push(sentence.trim());
    count += n;
  }
  return out.join(" ");
}
