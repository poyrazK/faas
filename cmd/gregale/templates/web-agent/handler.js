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
//   SLACK_SIGNING_SECRET, SLACK_BOT_TOKEN, DISCORD_PUBLIC_KEY
//                       set by `gregale agent connect slack` and `... discord`
//   AGENT_HANDOFF_TO, AGENT_HANDOFF_FROM, AGENT_HANDOFF_LIVE
//                       set by `gregale agent connect handoff`
//   AGENT_SAVE_QUESTIONS, GREGALE_S3_QUESTIONS_*
//                       set by `gregale agent connect questions`
//   OPENAI_BASE_URL, OPENAI_API_KEY
//                       used instead when agent.json has "provider": "gregale"
//                       or "openai"; set by `gregale add ai` in the same way.
import Anthropic from "@anthropic-ai/sdk";
import { createApp } from "./app.js";
import { VisitorLimiter } from "./limits.js";
import { createLive, serveLive } from "./live.js";
import { loadAgent } from "./config.js";
import { openAIFormatClient } from "./openai-format.js";
import { createTests } from "./tests.js";
import { tools } from "./tools.js";

const env = process.env;
const bucket = (name) => env[`GREGALE_S3_QUESTIONS_${name}`];
let limiter; // counts each visitor's messages, also across changed settings
const live = createLive({ apiURL: env.GREGALE_API_URL, identityURL: env.FAAS_WORKLOAD_IDENTITY_ENDPOINT });
const tests = createTests({ call: live.call, agent: (found) => build(loadAgent(undefined, found)) });

// build makes the app for the agent's files and live settings.
function build({ config, system, pageOrigins, docs, services, tools: siteTools }) {
  const provider = config.provider ?? "anthropic";
  const claude = provider === "anthropic";
  const [apiKey, baseURL] = claude ? [env.ANTHROPIC_API_KEY, env.ANTHROPIC_BASE_URL] : [env.OPENAI_API_KEY, env.OPENAI_BASE_URL];
  if (!apiKey || (provider === "gregale" && !baseURL)) throw new Error(`no model key; run \`gregale add ai --app <slug> --provider ${provider}\``);
  const client = claude ? new Anthropic() : openAIFormatClient({ apiKey, baseURL: baseURL || "https://api.openai.com/v1" });
  const gateway = /\/i\/[^/]+(\/v1)?\/?$/.test(baseURL ?? "");
  // A tool of yours replaces the starter's tool of the same name.
  const allTools = [...tools, ...siteTools.filter(({ name }) => !tools.some((tool) => tool.name === name))];
  limiter ??= new VisitorLimiter();
  console.log(`web-agent ready (model=${config.model} gateway=${gateway})`);
  return createApp({ client, secret: env.AGENT_SECRET, userSecret: env.AGENT_USER_SECRET, config, system, tools: allTools, pageOrigins, docs, services, gateway, limiter, tests,
    slack: { signingSecret: env.SLACK_SIGNING_SECRET, botToken: env.SLACK_BOT_TOKEN }, discord: { publicKey: env.DISCORD_PUBLIC_KEY },
    handoff: { to: env.AGENT_HANDOFF_TO, from: env.AGENT_HANDOFF_FROM, live: env.AGENT_HANDOFF_LIVE === "on", emailURL: env.GREGALE_EMAIL_URL, identityURL: env.FAAS_WORKLOAD_IDENTITY_ENDPOINT },
    questions: { on: env.AGENT_SAVE_QUESTIONS === "on", endpoint: bucket("ENDPOINT"), region: bucket("REGION"), bucket: bucket("BUCKET"), accessKeyID: bucket("ACCESS_KEY_ID"), secretAccessKey: bucket("SECRET_ACCESS_KEY") } });
}

try {
  const app = serveLive({ build, live });
  const port = env.PORT || 8080;
  app.listen(port, () => console.log(`web-agent listening on :${port}`));
  process.on("SIGTERM", () => app.close(() => process.exit(0)));
} catch (err) {
  console.error(err.message);
  process.exit(1);
}
