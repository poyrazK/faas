import { createHash } from 'node:crypto';
import { parseHTML } from 'linkedom';
import { fetchPage, publicURL, search, WatchError } from './fetch.js';

const hash = text => createHash('sha256').update(text).digest('hex');
const numeric = /^value\s*(<=|>=|==|<|>)\s*(-?\d+(?:\.\d+)?)$/;
const selectorPart = /^(?:[a-z][\w-]*)?(?:[.#][a-z_][\w-]*)*$/i;

export function normalize(spec, config) {
  if (spec.kind === 'search') {
    if (!config.searchURL) throw new WatchError('Configure WATCH_SEARCH_URL first');
    return { ...spec, query: spec.query.replace(/\s+/g, ' ') };
  }
  const url = publicURL(spec.url);
  for (const key of url.searchParams.keys()) {
    if (/token|secret|signature|password|api[-_]?key|^sig$|^auth$/i.test(key)) {
      throw new WatchError('Use a public URL without secret query parameters');
    }
  }
  // Bound selector complexity and exclude expensive pseudo-classes.
  if (spec.selector) {
    const parts = spec.selector.split(/\s+/);
    if (parts.length > 5 || !parts.every(part => part && selectorPart.test(part))) {
      throw new WatchError('Use tags, .classes, #ids or up to five descendant selectors');
    }
  }
  if (spec.condition && !numeric.test(spec.condition)) {
    throw new WatchError('Use a condition like value < 100');
  }
  if (spec.condition && spec.contains) throw new WatchError('Choose either condition or contains');
  return { ...spec, url: url.href };
}

function testNumber(text, condition) {
  const [, op, number] = numeric.exec(condition);
  const match = /^[€£$¥₺]?\s*(-?(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?)\s*(?:[A-Z]{3}|[€£$¥₺])?$/u.exec(text);
  const value = Number(match?.[1].replaceAll(',', ''));
  const limit = Number(number);
  if (!Number.isFinite(value) || !Number.isFinite(limit)) {
    throw new WatchError('Select a single number using a decimal point');
  }
  return { '<': value < limit, '>': value > limit, '<=': value <= limit,
    '>=': value >= limit, '==': value === limit }[op];
}

export function snapshot(page, spec) {
  let text = page.text;
  if (page.html) {
    const { document } = parseHTML(text);
    for (const el of document.querySelectorAll('script,style,noscript,template,head,[hidden]')) el.remove();
    const selected = spec.selector ? new Set(document.querySelectorAll(spec.selector)) : new Set([document]);
    if (!selected.size) throw new WatchError('Selector did not match');
    // Traverse once, including text-only fragments and nested matches.
    const parts = [];
    const stack = [[document, false]];
    while (stack.length) {
      const [node, parentSelected] = stack.pop();
      const include = parentSelected || selected.has(node);
      if (include && node.nodeType === 3) parts.push(node.data);
      for (let child = node.lastChild; child; child = child.previousSibling) {
        stack.push([child, include]);
      }
    }
    text = parts.join(' ');
  } else if (spec.selector) {
    throw new WatchError('CSS selectors require HTML');
  }
  text = text.replaceAll('\0', '').replace(/\s+/g, ' ').trim();
  if (!text) throw new WatchError('No text found');
  const result = { hash: hash(text), excerpt: Array.from(text).slice(0, 300).join('') };
  if (spec.condition) result.matches = testNumber(text, spec.condition);
  if (spec.contains) result.matches = text.toLowerCase().includes(spec.contains.toLowerCase());
  return result;
}

export async function observe(spec, config, signal, send) {
  if (spec.kind === 'url') return snapshot(await fetchPage(spec.url, signal, send), spec);
  const links = await search(spec.query, config, signal, send);
  if (links.length > 100 || links.some(link => link.length > 2048)) {
    throw new WatchError('Limit the provider to 100 results with URLs up to 2048 characters');
  }
  return { hash: hash(JSON.stringify(links)), links };
}

// A failed check never reaches this function. A true condition must become
// false before it can fire again. Search ranking alone is immaterial.
export function change(before, after) {
  if (!before || before.hash === after.hash) return null;
  if (after.links) {
    const added = after.links.filter(link => !before.links.includes(link));
    const removed = before.links.filter(link => !after.links.includes(link));
    return { added_count: added.length, removed_count: removed.length,
      added: added.slice(0, 5), removed: removed.slice(0, 5) };
  }
  if ('matches' in after && (before.matches || !after.matches)) return null;
  return { before, after };
}
