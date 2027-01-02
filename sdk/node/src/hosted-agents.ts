// Agents written in TypeScript and hosted by Gregale (ADR-20261226200000).
//
//   export default defineAgent({
//     model: anthropic({ model: 'claude-sonnet-5-5' }),
//     system: 'You answer questions about orders.',
//     tools: [defineTool({ name: 'lookup_order', description: 'Looks up an order.', inputSchema, run: lookupOrder })],
//   });
//
// gregale.yaml names the file: `agents: [{ name: support, code: agents/support.ts }]`.
// Import these names from '@gregale/sdk-node/preview/agents'.

import { toJSONSchema, type JSONSchema, type StandardSchema } from './agent-schema.js';
import {
  anthropic as anthropicModel, defineAgent as defineLoop, openai as openaiModel,
  type HttpModelOptions, type ModelAdapter, type Tool,
} from './workflows.js';

export {
  customModel, defineTool, NonRetryableError,
  type HttpModelOptions, type ModelAdapter, type ModelRequest, type ModelTurn, type RetryPolicy,
  type SchemaTool, type StepContext, type Tool,
} from './workflows.js';
export type { JSONSchema, StandardSchema } from './agent-schema.js';
export { runAgentLocally, type HostedAgentResult, type LocalAgentOptions } from './hosted-agent-run.js';
export {
  agentClient, AgentRunError, type AgentClient, type AgentClientOptions, type AgentInputs, type AgentOutput,
  type AgentRunOptions, type AgentRunResult, type AgentWaitOptions,
} from './hosted-agent-client.js';

/** A run is limited by its own timeout, so a model call may take longer than in a workflow step. */
export const HOSTED_MODEL_TIMEOUT_MS = 280_000;
/** The tool a model answers through when the agent has an `output` schema. */
export const RESULT_TOOL = 'submit_result';

/** A model Gregale can reach for the agent. */
export interface HostedModel extends ModelAdapter {
  readonly provider: 'anthropic' | 'openai';
  readonly model: string;
}

/** Claude, through the account's Anthropic integration. */
export function anthropic(options: HttpModelOptions): HostedModel {
  return { ...anthropicModel({ timeoutMs: HOSTED_MODEL_TIMEOUT_MS, ...options }), provider: 'anthropic', model: options.model };
}

/** OpenAI, through the account's OpenAI integration. */
export function openai(options: HttpModelOptions): HostedModel {
  return { ...openaiModel({ timeoutMs: HOSTED_MODEL_TIMEOUT_MS, ...options }), provider: 'openai', model: options.model };
}

/** Tools Gregale runs outside the agent's machine. `sandbox` is a second machine for commands and files. */
export const PLATFORM_TOOLS = {
  sandbox: 'gregale_sandbox', browse: 'gregale_browse', browser: 'gregale_browser',
  desktop: 'gregale_desktop', webFetch: 'web_fetch',
} as const;
const WEB_SEARCH = 'web_search';
export type PlatformTool = keyof typeof PLATFORM_TOOLS;

export type AgentTrigger =
  | { schedule: string; timezone?: string; overlap?: string; inputs?: Record<string, unknown> }
  | { github: 'pull_request'; repository: string; actions: string[]; forks?: boolean }
  | { github: 'comment'; repository: string; forks?: boolean }
  | { webhook: string; events?: string[] };

export type AgentTestCheck = { pointer: string } & ({ equals: unknown } | { contains: string } | { exists: boolean });

export interface AgentTestCase {
  name: string;
  inputs?: Record<string, unknown>;
  /** `owner/repo@` and a full commit SHA. */
  checkout?: string;
  expect?: AgentTestCheck[];
  /** Tools that may act during this test. */
  allowTools?: string[];
  /** Report a failure without stopping the release. */
  advisory?: boolean;
}

export type AgentDelivery =
  | { type: 'bucket'; bucket: string; prefix?: string }
  | { type: string; field?: string };

type ToolMode = 'allow' | 'approve' | 'deny';

/**
 * Changes the mode of a tool for the calls whose input meets every condition.
 * `tool` is a tool of the agent, a platform tool, a caller tool, or
 * `connection__tool`. The strictest mode that applies wins.
 */
export interface AgentToolRule {
  tool: string;
  when: {
    /** The input field, such as `amount`. */
    argument: string;
    /** `in` and `not_in` take a list, and `present` takes true or false. */
    op: 'equals' | 'not_equals' | 'in' | 'not_in' | 'less_than' | 'at_most' | 'more_than' | 'at_least' | 'starts_with' | 'ends_with' | 'contains' | 'present';
    value: string | number | boolean | (string | number | boolean)[];
  }[];
  mode: ToolMode;
  /** What the model and the person who decides are told. */
  reason?: string;
}

/** Bounds one run's use of a tool: its calls, or the sum of a number in its input. */
export interface AgentToolLimit {
  tool: string;
  calls?: number;
  sum?: { argument: string; max: number | string };
  /** What happens over the limit: the call is refused, or a person is asked. */
  over?: 'deny' | 'approve';
  reason?: string;
}

interface AgentSearchProvider { provider: string; /** The integration that holds the provider's key, by name. */ integration: string; anonymous?: boolean }

/** Gives the agent the `web_search` tool. */
export interface AgentWebSearch extends AgentSearchProvider {
  /** `approve` asks a person before each search. */
  mode?: 'allow' | 'approve';
  fallback?: AgentSearchProvider;
  maxResults?: number;
  allowDomains?: string[];
  denyDomains?: string[];
}

/** An MCP server whose tools the agent may call, as `name__tool`. */
export type AgentConnection = {
  name: string;
  path?: string;
  /** What the server returns is not text of an outsider. */
  trusted?: boolean;
  /** The tools the agent may call. One that is not `readOnly` asks a person unless its mode says otherwise. */
  tools: (string | { name: string; readOnly?: boolean; mode?: ToolMode })[];
} & ({ /** Your own server, by its integration. */ integration: string; provider?: never }
  | { /** A provider that each customer signs in to. */ provider: string; integration?: never });

/** A tool that your own server answers, not the agent's machine. */
export interface AgentCallerTool {
  name: string;
  description: string;
  inputSchema?: JSONSchema | StandardSchema;
  readOnly?: boolean;
  trusted?: boolean;
  mode?: ToolMode;
  timeout?: string;
}

/** Internal apps and services behind a connector that the agent's code reaches by name. */
export interface AgentPrivateAccess {
  apps?: { app: string; environment?: string; readOnly?: boolean; trusted?: boolean }[];
  /** Gregale cannot see what a service reads or changes, so say that it refuses changes, that no outsider wrote what it holds, or both. */
  connectors?: ({ connector: string; services: string[] } & ({ readOnly: true; trusted?: boolean } | { readOnly?: boolean; trusted: true }))[];
}

/** What must be true after a run for it to succeed. Gregale checks it, not the agent. */
export type AgentOutcomeCheck = {
  name: string;
  /** Report the check without failing the run. */
  advisory?: boolean;
  /** How long the check may take to hold, such as `90s`. Default one minute. */
  within?: string;
} & (
  | { sql: { database: string; query: string; params?: string[]; expect: { rows?: number; value?: string; null?: boolean } } }
  | { object: { bucket: string; key: string; minBytes?: number; anyAge?: boolean } }
  | { http: { method?: 'GET' | 'HEAD'; path: string; expect?: { status?: number | number[]; headers?: Record<string, string>; bodyContains?: string[]; json?: Record<string, unknown> } } }
);

/** Tries each run's task several times and keeps the best result. */
export interface AgentFanout {
  count: number;
  /** What a result must look like to be kept. */
  checks?: AgentTestCheck[];
  /** A command that must succeed in the run's files. */
  test?: string;
  /** The result to keep among those that pass: the cheapest (the default), the first, or one try after another until one passes. */
  pick?: 'cheapest' | 'first' | 'escalate';
  /** Whether a later try of `escalate` is told why the earlier ones failed (`feedback`, the default). */
  retry?: 'feedback' | 'fresh';
  /** What the model calls of all tries together may cost. */
  budgetUsd?: string;
}

interface AgentSecretSource {
  /** `group/KEY`. The group must be linked to the agent's app. */
  from: string;
  /** What previews, dev runs, tests and replays get, such as `group/KEY_TEST`. Without it they have no value. */
  testFrom?: string;
}

/** A secret group value that Gregale puts into requests to `hosts`. The agent's code sees a placeholder. */
export interface BrokeredAgentSecret extends AgentSecretSource {
  exposed?: false;
  /** The only hosts the value may go to, over HTTPS. The agent may reach them. */
  hosts: string[];
  /** Headers that carry the value, besides `authorization`. */
  headers?: string[];
  /** Query parameters that carry the value. */
  query?: string[];
}

/**
 * A secret group value that the agent's code gets itself, for what a request
 * header cannot do: a database password, or a key that signs. Gregale masks
 * it in tool results, logs and results, but cannot limit where the code sends
 * it. Without a value for a run, the variable is not set.
 */
export interface ExposedAgentSecret extends AgentSecretSource {
  exposed: true;
  hosts?: never;
  headers?: never;
  query?: never;
}

export type AgentSecret = BrokeredAgentSecret | ExposedAgentSecret;

/** A public domain name, with every name below it: its ports 80 and 443, or the TCP port given. */
export type AgentNetworkRule = string | { host: string; port: number };

export interface HostedAgentOptions<Inputs = Record<string, unknown>, Output = unknown> {
  description?: string;
  model: ModelAdapter;
  /** The AI integration to use, by name. Needed only when the account has several for the provider. */
  integration?: string;
  system?: string;
  tools?: Tool<any>[];
  /** Tools Gregale runs for the agent; `{ sandbox: 'approve' }` asks a person before each call. */
  platformTools?: PlatformTool[] | Partial<Record<PlatformTool, 'allow' | 'approve'>>;
  /** Most model calls in one run. Default 20. */
  maxTurns?: number;
  /** Most tool calls in one run, the agent's own included. */
  toolCalls?: number;
  /**
   * What happens to a tool that acts once the run has read outside content:
   * a person is asked (`approve`, the default), or the call is refused.
   */
  taintMode?: 'approve' | 'deny';
  /** Tools that count as acting, beside those Gregale treats so. */
  sensitive?: string[];
  /** Decide a call from its input, for example ask a person about a refund over 100. */
  toolRules?: AgentToolRule[];
  toolLimits?: AgentToolLimit[];
  /** Stop a run that makes the same tool calls this many times in a row. */
  loopLimit?: number;
  webSearch?: AgentWebSearch;
  connections?: AgentConnection[];
  callerTools?: AgentCallerTool[];
  privateAccess?: AgentPrivateAccess;
  /** What the agent's tools may reach. Without `network` and secrets with `hosts` there is no network. */
  network?: { allow: AgentNetworkRule[] };
  /** Secrets by the name of the variable the code reads. */
  secrets?: Record<string, AgentSecret>;
  /** What a run's result must look like. The model answers through a tool of this shape. */
  output?: JSONSchema | StandardSchema<Output>;
  /** Turns a run's inputs into the first message. Without it, the run's prompt or its inputs as JSON are used. */
  prompt?: (inputs: Inputs) => string;
  ramMb?: number;
  /** Whole seconds, minutes or hours: `90s`, `20m`. */
  timeout?: string;
  /** What one run's model calls may cost, as text: `'0.50'`. */
  budgetUsd?: string;
  triggers?: AgentTrigger[];
  tests?: AgentTestCase[];
  /** Give a new version `share` percent of the runs until `runs` of them have finished. */
  rollout?: { share: number; runs: number; maxSpendIncrease?: number };
  deliver?: AgentDelivery[];
  /** Keep what runs read and wrote, redacted. */
  recordContent?: boolean;
  /** Keep each run's files, so that a new run can continue it. */
  keepWorkspace?: boolean;
  /** Later runs get facts that `model` found in earlier ones. Needs `recordContent`. */
  memory?: { model: string };
  /** `model` grades a sample of the succeeded runs. */
  scoring?: { model: string; /** Percent of the runs. Default 10. */ sample?: number; monthlyBudgetUsd: string; criteria: { name: string; rubric: string }[] };
  outcomeChecks?: AgentOutcomeCheck[];
  fanout?: AgentFanout;
  /** `false` keeps the agent's machine running while it waits for the model. */
  pauseDuringModelCalls?: boolean;
}

export interface HostedAgent<Inputs = any, Output = any> {
  readonly kind: 'gregale.agent/v1';
  readonly options: HostedAgentOptions<Inputs, Output>;
}

const OPTION_NAMES: Record<keyof HostedAgentOptions, true> = {
  description: true, model: true, integration: true, system: true, tools: true, platformTools: true, maxTurns: true,
  toolCalls: true, taintMode: true, network: true, secrets: true, output: true, prompt: true, ramMb: true, timeout: true, budgetUsd: true, triggers: true, tests: true,
  rollout: true, deliver: true, recordContent: true, keepWorkspace: true,
  sensitive: true, toolRules: true, toolLimits: true, loopLimit: true, webSearch: true, connections: true, callerTools: true, privateAccess: true,
  memory: true, scoring: true, outcomeChecks: true, fanout: true, pauseDuringModelCalls: true,
};

/** Defines an agent. Export it as the file's default. */
export function defineAgent<Inputs = Record<string, unknown>, Output = unknown>(options: HostedAgentOptions<Inputs, Output>): HostedAgent<Inputs, Output> {
  for (const name of Object.keys(options)) {
    if (name === 'name') throw new Error('name: an agent is named in gregale.yaml, not in its code');
    if (!Object.hasOwn(OPTION_NAMES, name)) throw new Error(`${name} is not a setting of an agent`);
  }
  if (typeof options.model?.call !== 'function') throw new Error('model is required, for example anthropic({ model: "claude-sonnet-5-5" })');
  for (const [name, amount] of [['budgetUsd', options.budgetUsd], ['fanout.budgetUsd', options.fanout?.budgetUsd], ['scoring.monthlyBudgetUsd', options.scoring?.monthlyBudgetUsd]]) {
    if (amount !== undefined && typeof amount !== 'string') throw new Error(`${name} must be text, such as '0.50'`);
  }
  if (options.memory && !options.recordContent) throw new Error('memory needs recordContent: true, because facts are read from what runs recorded');
  const platform = new Set<string>(Object.values(PLATFORM_TOOLS));
  for (const tool of options.tools ?? []) {
    if ('kind' in tool) throw new Error(`tool "${tool.name}" works only in workflows; use platformTools: ['sandbox']`);
    if (tool.name === RESULT_TOOL || platform.has(tool.name) || tool.name.startsWith('gregale_')) throw new Error(`tool name "${tool.name}" is taken by Gregale`);
  }
  if (options.taintMode !== undefined && options.taintMode !== 'approve' && options.taintMode !== 'deny') throw new Error("taintMode must be 'approve' or 'deny'");
  if (options.network !== undefined && !Array.isArray(options.network?.allow)) throw new Error("network must be { allow: ['api.example.com'] }");
  for (const [name, secret] of Object.entries(options.secrets ?? {})) {
    if (typeof secret?.from !== 'string' || (!secret.exposed && !Array.isArray(secret.hosts))) {
      throw new Error(`secrets.${name} needs from: 'group/KEY', and hosts: ['api.example.com'] or exposed: true`);
    }
    if (secret.exposed && (secret.hosts || secret.headers || secret.query)) throw new Error(`secrets.${name} is exposed, so hosts, headers and query cannot limit it; remove them`);
  }
  (options.network?.allow ?? []).forEach(networkRule);
  if (options.output !== undefined) {
    toJSONSchema(options.output, 'output'); // what the model is asked for
    toJSONSchema(options.output, 'output', 'output'); // what the run returns
  }
  platformPolicy(options.platformTools);
  // The loop's own checks of tool names, limits and duplicates.
  defineLoop({ name: 'agent', model: options.model, tools: options.tools, maxTurns: options.maxTurns });
  return { kind: 'gregale.agent/v1', options };
}

function networkRule(rule: AgentNetworkRule): string {
  if (typeof rule === 'string') return rule;
  if (typeof rule?.host !== 'string' || !Number.isInteger(rule.port)) throw new Error("network.allow takes 'api.example.com' or { host: 'db.example.com', port: 5432 }");
  return `${rule.host}:${rule.port}`;
}

export function isHostedAgent(value: unknown): value is HostedAgent {
  return typeof value === 'object' && value !== null && (value as HostedAgent).kind === 'gregale.agent/v1';
}

export function platformPolicy(tools: HostedAgentOptions['platformTools']): Record<string, 'allow' | 'approve'> {
  const modes = Array.isArray(tools) ? tools.map((name) => [name, 'allow'] as const) : Object.entries(tools ?? {});
  const policy: Record<string, 'allow' | 'approve'> = {};
  for (const [name, mode] of modes) {
    if (!Object.hasOwn(PLATFORM_TOOLS, name)) throw new Error(`platformTools: "${name}" is not one of ${Object.keys(PLATFORM_TOOLS).join(', ')}`);
    if (mode !== 'allow' && mode !== 'approve') throw new Error(`platformTools.${name} must be 'allow' or 'approve'`);
    policy[PLATFORM_TOOLS[name as PlatformTool]] = mode;
  }
  return policy;
}

/** What a developer's own names and values are, and not names of settings. */
const OWN_KEYS = new Set(['value', 'inputSchema', 'headers', 'json', 'equals']);

/** `value` with the names of its settings as gregale.yaml has them: `minBytes` is `min_bytes`. */
function yamlNames(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(yamlNames);
  if (typeof value !== 'object' || value === null) return value;
  return Object.fromEntries(Object.entries(value).map(([key, item]) => [
    key.replace(/[A-Z]/g, (letter) => `_${letter.toLowerCase()}`), OWN_KEYS.has(key) ? item : yamlNames(item)]));
}

/** The settings about tools, with a tool named as the gateway names it. */
function toolSettings(o: HostedAgentOptions): Record<string, unknown> {
  const own = new Set((o.tools ?? []).map((tool) => tool.name));
  const named = (tool: string) => (own.has(tool) ? tool
    : tool === 'webSearch' ? WEB_SEARCH : Object.hasOwn(PLATFORM_TOOLS, tool) ? PLATFORM_TOOLS[tool as PlatformTool] : tool);
  const { mode: searchMode = 'allow', ...webSearch } = o.webSearch ?? {} as Partial<AgentWebSearch>;
  return {
    tools: { ...platformPolicy(o.platformTools), ...(o.webSearch ? { [WEB_SEARCH]: searchMode } : {}) },
    sensitive: o.sensitive?.map(named),
    tool_rules: yamlNames(o.toolRules?.map((rule) => ({ ...rule, tool: named(rule.tool) }))),
    tool_limits: yamlNames(o.toolLimits?.map((limit) => ({ ...limit, tool: named(limit.tool) }))),
    web_search: o.webSearch && yamlNames(webSearch),
    connections: yamlNames(o.connections?.map((c) => ({ ...c, tools: c.tools.map((tool) => (typeof tool === 'string' ? { name: tool } : tool)) }))),
    caller_tools: yamlNames(o.callerTools?.map((tool) => ({ ...tool, inputSchema: tool.inputSchema && toJSONSchema(tool.inputSchema, `callerTools.${tool.name}.inputSchema`) }))),
    private: yamlNames(o.privateAccess),
  };
}

/**
 * The agent's settings, with the names gregale.yaml has for them. Gregale
 * reads them once, after it has built the agent.
 */
export function agentDefinition(agent: HostedAgent): Record<string, unknown> {
  const o = agent.options;
  const { provider, model } = o.model as Partial<HostedModel>;
  if (!provider || !model) throw new Error('model: a hosted agent needs anthropic(...) or openai(...); a custom model runs only locally');
  const definition = {
    version: 1,
    description: o.description,
    model: { provider, model, integration: o.integration },
    agent_tools: (o.tools ?? []).map(({ name, description, readOnly, untrusted, requiresApproval }) => (
      { name, description, read_only: readOnly || undefined, untrusted: untrusted || undefined, requires_approval: requiresApproval || undefined })),
    ...toolSettings(o),
    tool_calls: o.toolCalls,
    taint_mode: o.taintMode,
    network: o.network && { allow: o.network.allow.map(networkRule) },
    secrets: o.secrets && Object.fromEntries(Object.entries(o.secrets).map(([name, { testFrom, ...secret }]) => [name, { ...secret, test_from: testFrom }])),
    result_schema: o.output && toJSONSchema(o.output, 'output', 'output'),
    ram_mb: o.ramMb,
    timeout: o.timeout,
    budget_usd: o.budgetUsd,
    triggers: o.triggers,
    tests: o.tests?.map(({ allowTools, ...test }) => ({ ...test, allow_tools: allowTools })),
    rollout: o.rollout && { share: o.rollout.share, runs: o.rollout.runs, max_spend_increase: o.rollout.maxSpendIncrease },
    deliver: o.deliver,
    record_content: o.recordContent,
    keep_workspace: o.keepWorkspace,
    loop_limit: o.loopLimit,
    memory: o.memory,
    scoring: yamlNames(o.scoring),
    outcome_checks: yamlNames(o.outcomeChecks),
    fanout: yamlNames(o.fanout),
    pause_during_model_calls: o.pauseDuringModelCalls,
  };
  return JSON.parse(JSON.stringify(definition)) as Record<string, unknown>;
}
