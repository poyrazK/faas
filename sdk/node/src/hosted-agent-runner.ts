// The program around a hosted agent (ADR-20261226200000 §2, §3). Gregale
// bundles it with the agent into one file, from an entry it generates:
//
//   import agent from './agents/support.ts';
//   import { hostAgent } from '@gregale/sdk-node/preview/agents/host';
//   hostAgent(agent);
//
//   node agent.mjs definition   writes the agent's settings as JSON
//   node agent.mjs run          runs it on /input, writes output/result.json

import { existsSync } from 'node:fs';
import { mkdir, readFile, rename, writeFile } from 'node:fs/promises';
import { request } from 'node:http';
import path from 'node:path';
import { runAgentLocally } from './hosted-agent-run.js';
import { agentDefinition, isHostedAgent, platformPolicy, type HostedAgent } from './hosted-agents.js';
import { NonRetryableError, type Tool } from './workflows.js';

const TOOLS_URL_ENV = 'GREGALE_CAPABILITY_MCP_URL';
const CONTINUED_ENV = 'GREGALE_CONTINUED_FROM';
const PROTOCOL_VERSION = '2025-06-18';

export interface RunnerPaths { input: string; work: string }
const GUEST: RunnerPaths = { input: '/input', work: '/work' };

/** Runs `agent` on a run's files and leaves its result where Gregale reads it. */
export async function runHosted(agent: HostedAgent, paths: RunnerPaths = GUEST, env: NodeJS.ProcessEnv = process.env): Promise<void> {
  const inputs = JSON.parse(await readOr(path.join(paths.input, 'event.json'), '{}')) as Record<string, unknown>;
  const prompt = (await readOr(path.join(paths.input, 'prompt.txt'), '')).trim();
  const provider = agent.options.model.name;
  const state = path.join(paths.work, '.gregale', 'messages.json');
  const save = (messages: unknown[]) => writeWhole(state, JSON.stringify({ version: 1, provider, messages }));
  const result = await runAgentLocally(agent, {
    inputs, ...(prompt ? { prompt } : {}),
    messages: env[CONTINUED_ENV] ? await savedMessages(state, provider) : [],
    tools: await platformTools(agent, env[TOOLS_URL_ENV]),
    onMessages: save,
  });
  await save(result.messages);
  const value = agent.options.output ? result.output : { reply: result.text };
  await writeWhole(path.join(paths.work, 'output', 'result.json'), JSON.stringify(value));
  if (result.text) console.log(result.text);
}

async function readOr(file: string, missing: string): Promise<string> {
  return existsSync(file) ? readFile(file, 'utf8') : missing;
}

// A run can be stopped at any moment, so a file is replaced in one step.
async function writeWhole(file: string, text: string): Promise<void> {
  await mkdir(path.dirname(file), { recursive: true });
  await writeFile(`${file}.tmp`, text);
  await rename(`${file}.tmp`, file);
}

// Providers write messages differently, so another provider's cannot be used.
async function savedMessages(file: string, provider: string): Promise<unknown[]> {
  try {
    const saved = JSON.parse(await readFile(file, 'utf8')) as { version?: number; provider?: string; messages?: unknown };
    if (saved.version === 1 && saved.provider === provider && Array.isArray(saved.messages)) return saved.messages;
  } catch { /* no conversation was kept */ }
  console.error('agent: no earlier conversation to go on from; starting a new one');
  return [];
}

interface MCPTool { name: string; description?: string; inputSchema?: Record<string, unknown> }

/** The gateway's tools: the platform tools and connections this version may use. */
async function platformTools(agent: HostedAgent, url: string | undefined): Promise<Tool[]> {
  const wanted = Object.keys(platformPolicy(agent.options.platformTools));
  if (!url) {
    if (wanted.length) console.error(`agent: ${wanted.join(', ')} not available in this run`);
    return [];
  }
  const listed = ((await callGateway(url, 'tools/list', {})) as { tools?: MCPTool[] }).tools ?? [];
  const missing = wanted.filter((name) => !listed.some((tool) => tool.name === name));
  if (missing.length) console.error(`agent: ${missing.join(', ')} not available in this run`);
  return listed.map((tool) => ({
    name: tool.name, description: tool.description ?? '', inputSchema: tool.inputSchema ?? { type: 'object' },
    // The gateway may have acted before an answer was lost.
    retry: { maxAttempts: 1 },
    async run(input: unknown) {
      const result = (await callGateway(url, 'tools/call', { name: tool.name, arguments: input ?? {} })) as
        { isError?: boolean; content?: { type: string; text?: string }[] };
      const text = (result.content ?? []).map((part) => (part.type === 'text' ? part.text ?? '' : `[${part.type} left out]`)).join('\n');
      if (result.isError) throw new NonRetryableError(text || 'the tool failed');
      return text;
    },
  }));
}

// node:http and not fetch, which gives up after 5 minutes without headers: a
// call can wait an hour for a person.
function callGateway(url: string, method: string, params: unknown): Promise<unknown> {
  const body = JSON.stringify({ jsonrpc: '2.0', id: 1, method, params });
  return new Promise((resolve, reject) => {
    const req = request(url, { method: 'POST', headers: {
      'content-type': 'application/json', accept: 'application/json, text/event-stream',
      'mcp-protocol-version': PROTOCOL_VERSION, 'content-length': Buffer.byteLength(body),
    } }, (res) => {
      const chunks: Buffer[] = [];
      res.on('data', (chunk: Buffer) => chunks.push(chunk));
      res.on('error', reject);
      res.on('end', () => {
        const text = Buffer.concat(chunks).toString('utf8');
        try {
          if (res.statusCode !== 200) throw new Error(`Gregale's tools answered ${res.statusCode}: ${text.slice(0, 300)}`);
          const reply = JSON.parse(text) as { result?: unknown; error?: { message?: string } };
          if (reply.error) throw new Error(reply.error.message ?? 'the tool call was refused');
          resolve(reply.result);
        } catch (error) {
          reject(error);
        }
      });
    });
    req.on('error', reject);
    req.end(body);
  });
}

/** Answers the command line of a bundled agent, then ends the process. */
export function hostAgent(agent: unknown, args: string[] = process.argv.slice(2), env: NodeJS.ProcessEnv = process.env): void {
  hostCommand(agent, args, env).then(() => process.exit(0), (error: unknown) => {
    console.error(error instanceof Error ? error.message : String(error));
    process.exit(1);
  });
}

async function hostCommand(agent: unknown, args: string[], env: NodeJS.ProcessEnv): Promise<void> {
  if (!isHostedAgent(agent)) throw new Error('the file must export an agent as its default: export default defineAgent({ ... })');
  if (args.length === 1 && args[0] === 'definition') {
    const text = JSON.stringify(agentDefinition(agent));
    await new Promise<void>((resolve) => process.stdout.write(text, () => resolve()));
    return;
  }
  if (args.length !== 1 || args[0] !== 'run') throw new Error('usage: definition | run');
  // Outside a run, gregale agent dev --local names folders of its own.
  await runHosted(agent, { input: env.GREGALE_AGENT_INPUT_DIR ?? GUEST.input, work: env.GREGALE_AGENT_WORK_DIR ?? GUEST.work }, env);
}
