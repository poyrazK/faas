// Reads the files that make the agent: agent.json, agent.md and knowledge/.
// Settings that Gregale keeps for it (live.js) replace the ones in the files.
// When knowledge/site/ has pages it also returns the tool that searches them
// and the sites they are on, whose addresses the chat shows as links. docs is
// all of the knowledge, for other AI apps (mcp.js).
import { readFileSync, readdirSync } from "node:fs";
import { setLimits } from "./limits.js";
import { serviceTools } from "./services.js";
import { parsePage, searchTool, sitePrompt } from "./search.js";

// Every message sends the whole prompt, so a large folder makes each one slow
// and costly. Pages in knowledge/site/ are searched instead of sent.
const maxPromptBytes = 200_000;

export function loadAgent(root = new URL("./", import.meta.url), live = {}) {
  const read = (path) => readFileSync(new URL(path, root), "utf8");
  const { instructions, answers = [], ...changed } = live.settings ?? {};
  const config = JSON.parse(read("agent.json"));
  // The live model is a Claude model. Another provider does not know it.
  if ((config.provider ?? "anthropic") !== "anthropic") delete changed.model;
  Object.assign(config, changed);
  if (typeof config.model !== "string" || !config.model) throw new Error("agent.json: set model");
  if (!Array.isArray(config.allowed_origins ?? [])) throw new Error("agent.json: allowed_origins must be a list");
  if (!["anthropic", "gregale", "openai"].includes(config.provider ?? "anthropic")) throw new Error("agent.json: provider must be anthropic, gregale or openai");
  if (config.color && !/^#[0-9a-f]{6}$/i.test(config.color)) throw new Error("agent.json: color must look like #1f6feb");
  if (typeof (config.mcp ?? false) !== "boolean") throw new Error("agent.json: mcp must be true or false");
  setLimits(config.limits);
  const names = knowledgeFiles(new URL("knowledge/", root)).filter((name) => /\.(md|txt)$/.test(name)).sort();
  const texts = names.map((name) => ({ name, text: read(`knowledge/${name}`).trim() }));
  const knowledge = texts.map(({ name, text }) => `<document name="${name}">\n${text}\n</document>`);
  const saved = knowledgeFiles(new URL("knowledge/site/", root)).filter((name) => /\.(md|txt)$/.test(name)).sort()
    .map((name) => ({ file: name, ...parsePage(name, read(`knowledge/site/${name}`)) })).filter((page) => page.text);
  // A page that Gregale read again replaces the copy in the files.
  const fresh = (live.pages ?? []).map((page) => ({ file: page.url, ...page }));
  const pages = [...fresh, ...saved.filter(({ url }) => !url || !fresh.some((page) => page.url === url))];
  const system = [
    instructions || read("agent.md").trim(),
    ...(answers.length ? [answersPrompt(answers)] : []),
    ...(knowledge.length ? [`<knowledge>\n${knowledge.join("\n")}\n</knowledge>`] : []),
    ...(pages.length ? [sitePrompt(pages)] : []),
  ].join("\n\n");
  if (Buffer.byteLength(system) > maxPromptBytes) throw new Error(`agent.md and knowledge/ hold more than ${maxPromptBytes} bytes; move files to knowledge/site/, where the agent searches them`);
  const pageOrigins = [...new Set(pages.map(({ url }) => URL.parse(url)?.origin).filter((origin) => /^https?:/.test(origin)))];
  const docs = [...answers.map(({ question, answer }, i) => ({ id: `answers/${i + 1}`, title: question, url: "", text: answer })), ...texts.map(({ name, text }) => ({ id: name, ...parsePage(name, text) })), ...pages.map(({ file, ...page }) => ({ id: `site/${file}`, ...page }))].filter(({ text }) => text);
  return { config, system, pageOrigins, docs, services: (live.services ?? []).length, tools: [...(pages.length ? [searchTool(pages)] : []), ...serviceTools(live.services)] };
}

// answersPrompt holds the answers its owner wrote for common questions.
function answersPrompt(answers) {
  const list = answers.map(({ question, answer }) => `<answer question=${JSON.stringify(question)}>\n${answer}\n</answer>`);
  return `<answers>\nWhen a visitor asks one of these questions, in any words, give its answer. It comes before what the knowledge or a page says.\n${list.join("\n")}\n</answers>`;
}

// An agent without a knowledge/ folder has nothing to add to its prompt.
// Git does not keep an empty folder, so a deploy from Git may lack it.
function knowledgeFiles(folder) {
  try {
    return readdirSync(folder);
  } catch (err) {
    if (err.code === "ENOENT") return [];
    throw err;
  }
}
