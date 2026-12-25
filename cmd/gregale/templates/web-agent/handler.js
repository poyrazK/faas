// web-agent: an AI agent you can put on a website, open as a page, or show in
// a desktop or mobile webview. Edit agent.md, agent.json, knowledge/ and
// tools.js; the rest is the server around them.
//
// Settings:
//   AGENT_SECRET        required; signs conversations (at least 32 characters)
//   AGENT_USER_SECRET   optional; verifies who is signed in to your site (README.md)
//   ANTHROPIC_BASE_URL, ANTHROPIC_API_KEY
//                       set by `gregale add ai --app <slug> --provider anthropic`,
//                       which keeps your real key out of the app. A plain
//                       ANTHROPIC_API_KEY also works, without the gateway's caps.
import Anthropic from "@anthropic-ai/sdk";
import { createApp } from "./app.js";
import { loadAgent } from "./config.js";
import { tools } from "./tools.js";

const gateway = /\/i\/[^/]+\/?$/.test(process.env.ANTHROPIC_BASE_URL ?? "");
try {
  if (!process.env.ANTHROPIC_API_KEY) throw new Error("no model key; run `gregale add ai --app <slug> --provider anthropic`");
  const { config, system, pageOrigins, tools: siteTools } = loadAgent();
  // A tool of yours replaces the starter's tool of the same name.
  const allTools = [...tools, ...siteTools.filter(({ name }) => !tools.some((tool) => tool.name === name))];
  const app = createApp({ client: new Anthropic(), secret: process.env.AGENT_SECRET, userSecret: process.env.AGENT_USER_SECRET, config, system, tools: allTools, pageOrigins, gateway });
  const port = process.env.PORT || 8080;
  app.listen(port, () => console.log(`web-agent listening on :${port} (model=${config.model} gateway=${gateway})`));
  process.on("SIGTERM", () => app.close(() => process.exit(0)));
} catch (err) {
  console.error(err.message);
  process.exit(1);
}
