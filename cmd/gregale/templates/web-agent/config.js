// Reads the files that make the agent: agent.json, agent.md and knowledge/.
import { readFileSync, readdirSync } from "node:fs";
import { setLimits } from "./limits.js";

// Every message sends the whole prompt, so a large folder makes each one slow
// and costly. Give the agent a search tool (tools.js) past this size.
const maxPromptBytes = 200_000;

export function loadAgent(root = new URL("./", import.meta.url)) {
  const read = (path) => readFileSync(new URL(path, root), "utf8");
  const config = JSON.parse(read("agent.json"));
  if (typeof config.model !== "string" || !config.model) throw new Error("agent.json: set model");
  if (!Array.isArray(config.allowed_origins ?? [])) throw new Error("agent.json: allowed_origins must be a list");
  setLimits(config.limits);
  const names = knowledgeFiles(new URL("knowledge/", root)).filter((name) => /\.(md|txt)$/.test(name)).sort();
  const knowledge = names.map((name) => `<document name="${name}">\n${read(`knowledge/${name}`).trim()}\n</document>`);
  const system = [read("agent.md").trim(), ...(knowledge.length ? [`<knowledge>\n${knowledge.join("\n")}\n</knowledge>`] : [])].join("\n\n");
  if (Buffer.byteLength(system) > maxPromptBytes) throw new Error(`agent.md and knowledge/ hold more than ${maxPromptBytes} bytes; remove files or add a search tool`);
  return { config, system };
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
