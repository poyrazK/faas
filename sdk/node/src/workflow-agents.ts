// Durable agent loop for code-first workflows (ADR-20261211080000).
//
// `runAgent` runs an AI agent inside a workflow: each model call and each tool
// call is a durable step, so the loop survives crashes, deploys and
// scale-to-zero, and a tool marked `requiresApproval` waits for a person.
//
//   const support = defineAgent({
//     name: 'support',
//     model: anthropic({ model: 'claude-sonnet-5-5', maxTokens: 2048 }),
//     system: 'You answer questions about orders.',
//     tools: [defineTool({ name: 'lookup_order', description: 'Looks up an order.', inputSchema, run: lookupOrder })],
//   });
//   export const supportFlow = defineWorkflow('support', async (input, wf) => {
//     const result = await runAgent(wf, support, input.question);
//     return { answer: result.text };
//   });
//
// Import these names from '@gregale/sdk-node/workflows'.

import {
  NonRetryableError, WorkflowStepError,
  type Duration, type RetryPolicy, type StepContext, type WorkflowContext,
} from './workflows.js';

const AGENT_NAME = /^[A-Za-z0-9][A-Za-z0-9_-]{0,39}$/;
const TOOL_NAME = /^[A-Za-z0-9_-]{1,64}$/;
const NON_RETRYABLE_STATUS = new Set([400, 401, 403, 404, 422]);

export const DEFAULT_AGENT_MAX_TURNS = 20;
export const DEFAULT_TOOL_MAX_RESULT_BYTES = 16 * 1024;
/** A model call must answer inside one call of the entry handler (code.timeout, 30 s by default). */
export const DEFAULT_MODEL_TIMEOUT_MS = 25_000;
export const DEFAULT_AGENT_JOURNAL_BUDGET_BYTES = 1 << 20;
export const DEFAULT_AGENT_OPERATION_BUDGET = 900;
const DEFAULT_APPROVAL_TIMEOUT: Duration = '1d';

export interface ToolCall { id: string; name: string; input: unknown }
export interface ToolResult { id: string; name: string; content: string; isError: boolean }
export interface ToolSpec { name: string; description: string; input_schema: Record<string, unknown> }

export interface ModelRequest {
  system?: string;
  messages: unknown[];
  /** `[{ name, description, input_schema }]`. */
  tools: ToolSpec[];
}

export interface ModelUsage { inputTokens: number; outputTokens: number }

export interface ModelTurn {
  /** The assistant message to append to the conversation, in the model's format. */
  message?: unknown;
  text: string;
  toolCalls: ToolCall[];
  stopReason: string;
  usage?: Partial<ModelUsage>;
}

/** Calls a model and translates between its message format and the loop. */
export interface ModelAdapter {
  readonly name: string;
  call(request: ModelRequest, context: StepContext): Promise<ModelTurn>;
  userMessage(content: unknown): unknown;
  toolResultsMessages(results: ToolResult[]): unknown[];
}

export interface Tool<I = any> {
  name: string;
  description: string;
  inputSchema: Record<string, unknown>;
  run: (input: I, context: StepContext) => unknown;
  /** The tool does not run until a person sends `{ "approved": true }`. */
  requiresApproval?: boolean;
  /** Longer results are cut before they are recorded (default 16 KiB). */
  maxResultBytes?: number;
  retry?: RetryPolicy;
}

export interface ApprovalRequest {
  runId: string;
  /** Send `{"approved": true}` as this event to approve the call. */
  event: string;
  tool: string;
  input: unknown;
  turn: number;
}

export interface ApprovalPolicy {
  /** A call not approved within this time is denied (default 1 day). */
  timeout?: Duration;
  /** Runs as a durable step before the wait, e.g. to post the request to Slack. */
  notify?: (request: ApprovalRequest, context: StepContext) => unknown;
}

export interface Agent {
  name: string;
  model: ModelAdapter;
  system?: string;
  tools?: Tool[];
  /** Default 20. */
  maxTurns?: number;
  approval?: ApprovalPolicy;
  /** The loop stops with `journal_limit` before its messages pass this (default 1 MiB). */
  journalBudgetBytes?: number;
  /** The loop stops with `journal_limit` before its operations pass this (default 900). */
  operationBudget?: number;
  modelRetry?: RetryPolicy;
}

export interface AgentResult {
  text: string;
  /** The model's stop reason, `max_turns` or `journal_limit`. */
  stopReason: string;
  turns: number;
  usage: ModelUsage;
  messages: unknown[];
}

export interface RunAgentOptions {
  /**
   * Replaces the agent name in operation and event names. A workflow that
   * runs the same agent more than once must give each run its own name, so
   * an approval sent to one run can never approve a call of another.
   */
  name?: string;
}

// The agent run names each workflow invocation has used (see runAgent).
const runNames = new WeakMap<WorkflowContext, Set<string>>();

export function defineTool<I = any>(tool: Tool<I>): Tool<I> {
  if (!TOOL_NAME.test(tool.name)) throw new Error(`invalid tool name "${tool.name}": use 1-64 of A-Z a-z 0-9 _ -`);
  if (tool.maxResultBytes !== undefined && tool.maxResultBytes < 256) throw new Error('maxResultBytes must be at least 256');
  return tool;
}

export function defineAgent(agent: Agent): Agent {
  if (!AGENT_NAME.test(agent.name)) throw new Error(`invalid agent name "${agent.name}": use 1-40 of A-Z a-z 0-9 _ - starting with a letter or digit`);
  const maxTurns = agent.maxTurns ?? DEFAULT_AGENT_MAX_TURNS;
  if (!Number.isInteger(maxTurns) || maxTurns < 1 || maxTurns > 200) throw new Error('maxTurns must be between 1 and 200');
  const names = (agent.tools ?? []).map((tool) => tool.name);
  if (new Set(names).size !== names.length) throw new Error('tool names must be unique');
  for (const tool of agent.tools ?? []) defineTool(tool);
  return agent;
}

interface RecordedTurn {
  message: unknown;
  text: string;
  tool_calls: ToolCall[];
  stop_reason: string;
  usage: { input_tokens?: number; output_tokens?: number };
}

/** Runs `agent` on `input` (a string or a list of the model's messages) inside a workflow. */
export async function runAgent(wf: WorkflowContext, agent: Agent, input: unknown, options: RunAgentOptions = {}): Promise<AgentResult> {
  if (options.name !== undefined && !AGENT_NAME.test(options.name)) throw new Error(`invalid agent run name "${options.name}"`);
  const prefix = `agent.${options.name ?? agent.name}`;
  const used = runNames.get(wf) ?? new Set<string>();
  runNames.set(wf, used);
  if (used.has(prefix)) {
    throw new Error(`agent "${options.name ?? agent.name}" already ran in this workflow; pass a distinct { name } to runAgent for each run, so approval events cannot cross between runs`);
  }
  used.add(prefix);
  const adapter = agent.model;
  const tools = new Map((agent.tools ?? []).map((tool) => [tool.name, tool]));
  const specs: ToolSpec[] = (agent.tools ?? []).map((tool) => ({ name: tool.name, description: tool.description, input_schema: tool.inputSchema }));
  const messages: unknown[] = Array.isArray(input) ? [...input] : [adapter.userMessage(input)];
  const usage: ModelUsage = { inputTokens: 0, outputTokens: 0 };
  const maxTurns = agent.maxTurns ?? DEFAULT_AGENT_MAX_TURNS;
  let operations = 0;
  let turn = 0;
  while (turn < maxTurns) {
    turn++;
    if (overBudget(agent, messages, operations)) {
      return { text: lastText(messages), stopReason: 'journal_limit', turns: turn - 1, usage, messages };
    }
    const request: ModelRequest = { ...(agent.system ? { system: agent.system } : {}), messages: [...messages], tools: specs };
    const recorded = await wf.step<RecordedTurn>(`${prefix}.turn.${turn}`, async (context) => {
      const outcome = await adapter.call(request, context);
      return {
        message: outcome.message ?? null,
        text: outcome.text ?? '',
        tool_calls: (outcome.toolCalls ?? []).map((call) => ({ id: String(call.id), name: String(call.name), input: call.input ?? {} })),
        stop_reason: outcome.stopReason || 'end_turn',
        usage: { input_tokens: outcome.usage?.inputTokens ?? 0, output_tokens: outcome.usage?.outputTokens ?? 0 },
      };
    }, agent.modelRetry ? { retry: agent.modelRetry } : undefined);
    operations++;
    messages.push(recorded.message);
    usage.inputTokens += recorded.usage?.input_tokens ?? 0;
    usage.outputTokens += recorded.usage?.output_tokens ?? 0;
    const calls = recorded.tool_calls ?? [];
    if (calls.length === 0) return { text: recorded.text ?? '', stopReason: recorded.stop_reason || 'end_turn', turns: turn, usage, messages };
    const budget = {
      ops: (agent.operationBudget ?? DEFAULT_AGENT_OPERATION_BUDGET) - operations,
      bytes: (agent.journalBudgetBytes ?? DEFAULT_AGENT_JOURNAL_BUDGET_BYTES) - Buffer.byteLength(JSON.stringify(messages)),
    };
    const { results, ops, full } = await runToolCalls(wf, agent, prefix, tools, turn, calls, budget);
    operations += ops;
    messages.push(...adapter.toolResultsMessages(results));
    if (full) return { text: lastText(messages), stopReason: 'journal_limit', turns: turn, usage, messages };
  }
  return { text: lastText(messages), stopReason: 'max_turns', turns: turn, usage, messages };
}

// One turn's tool calls run in phases, each claiming one operation per call.
// A branch that chained operations (notify, then wait, then run) would claim
// its second operation at once on replay, when the first is recorded, but
// only on a later call the first time: the claim order, and so the journal,
// would differ between calls. Phases keep it fixed: (1) tools that need no
// approval and the notify steps of those that do, (2) the approval waits,
// (3) the approved tools.
//
// A turn may ask for any number of calls, so they are admitted in order while
// their operations and their largest results fit what is left of the agent's
// budgets; the rest get an error result and do not run, and the loop then
// stops with journal_limit. Admission depends only
// on the journal, so every replay admits the same calls.
async function runToolCalls(wf: WorkflowContext, agent: Agent, prefix: string, tools: Map<string, Tool>, turn: number, calls: ToolCall[], budget: { ops: number; bytes: number }): Promise<{ results: ToolResult[]; ops: number; full: boolean }> {
  const results: (ToolResult | undefined)[] = new Array(calls.length);
  const plain: number[] = [];
  const gated: number[] = [];
  const notify = agent.approval?.notify;
  let { ops: opsLeft, bytes: bytesLeft } = budget;
  let full = false;
  calls.forEach((call, index) => {
    const tool = tools.get(call.name);
    const input = call.input as Record<string, unknown> | null;
    if (!tool) {
      results[index] = { id: call.id, name: call.name, content: `unknown tool "${call.name}"`, isError: true };
      return;
    }
    if (input && typeof input === 'object' && '__invalid_arguments__' in input) {
      results[index] = { id: call.id, name: call.name, content: `invalid tool arguments: ${String(input.__invalid_arguments__)}`, isError: true };
      return;
    }
    const cost = tool.requiresApproval ? (notify ? 3 : 2) : 1;
    const bytes = tool.maxResultBytes ?? DEFAULT_TOOL_MAX_RESULT_BYTES;
    full ||= cost > opsLeft || bytes > bytesLeft;
    if (full) {
      results[index] = { id: call.id, name: call.name, content: 'not run: this agent run is near its workflow journal limit; the tool did not run', isError: true };
      return;
    }
    opsLeft -= cost;
    bytesLeft -= bytes;
    (tool.requiresApproval ? gated : plain).push(index);
  });
  const event = (index: number) => `${prefix}.approval.${turn}.${index}`;
  const phase1 = [...plain, ...(notify ? gated : [])].sort((a, b) => a - b);
  const first = await Promise.all(phase1.map((index) => {
    const call = calls[index]!;
    if (plain.includes(index)) return toolStep(wf, prefix, tools.get(call.name)!, turn, index, call);
    const request: ApprovalRequest = { runId: wf.runId, event: event(index), tool: call.name, input: call.input, turn };
    // A notify that keeps failing denies its call: nobody was asked.
    return wf.step(`${prefix}.notify.${turn}.${index}`, async (context) => { await notify!(request, context); return null; }).then(
      () => null,
      (error: unknown) => {
        if (!(error instanceof WorkflowStepError)) throw error;
        return `the approval request could not be sent (notify failed after ${error.attempts} attempt(s): ${error.message})`;
      },
    );
  }));
  const unsent = new Set<number>();
  phase1.forEach((index, i) => {
    const call = calls[index]!;
    if (plain.includes(index)) results[index] = first[i] as ToolResult;
    else if (typeof first[i] === 'string') {
      unsent.add(index);
      results[index] = { id: call.id, name: call.name, content: `not approved: ${first[i]}; the tool did not run`, isError: true };
    }
  });
  let ops = phase1.length;

  const waiting = gated.filter((index) => !unsent.has(index));
  const decisions = await Promise.all(waiting.map((index) => wf.waitForEvent<{ approved?: unknown; reason?: unknown }>(event(index), { timeout: agent.approval?.timeout ?? DEFAULT_APPROVAL_TIMEOUT })));
  ops += waiting.length;
  const approved: number[] = [];
  waiting.forEach((index, i) => {
    const decision = decisions[i];
    const call = calls[index]!;
    if (decision && typeof decision === 'object' && decision.approved === true) {
      approved.push(index);
      return;
    }
    const why = decision === null ? 'timed out' : (decision && typeof decision === 'object' && decision.reason ? String(decision.reason) : 'denied');
    results[index] = { id: call.id, name: call.name, content: `not approved by a person (${why}); the tool did not run`, isError: true };
  });

  const ran = await Promise.all(approved.map((index) => toolStep(wf, prefix, tools.get(calls[index]!.name)!, turn, index, calls[index]!)));
  ops += approved.length;
  approved.forEach((index, i) => { results[index] = ran[i]; });
  return { results: results.filter((result): result is ToolResult => result !== undefined), ops, full };
}

async function toolStep(wf: WorkflowContext, prefix: string, tool: Tool, turn: number, index: number, call: ToolCall): Promise<ToolResult> {
  try {
    const output = await wf.step<{ content: string }>(`${prefix}.tool.${turn}.${index}`, async (context) => {
      const value = await tool.run(call.input, context);
      return { content: truncate(asText(value), tool.maxResultBytes ?? DEFAULT_TOOL_MAX_RESULT_BYTES) };
    }, tool.retry ? { retry: tool.retry } : undefined);
    return { id: call.id, name: call.name, content: String(output?.content ?? ''), isError: false };
  } catch (error) {
    if (!(error instanceof WorkflowStepError)) throw error;
    return { id: call.id, name: call.name, content: `tool failed after ${error.attempts} attempt(s): ${error.message}`, isError: true };
  }
}

function overBudget(agent: Agent, messages: unknown[], operations: number): boolean {
  // A turn needs its model step and room for at least one tool call (at most
  // three operations); runToolCalls admits only the calls that still fit.
  if (operations + 1 + 3 > (agent.operationBudget ?? DEFAULT_AGENT_OPERATION_BUDGET)) return true;
  return Buffer.byteLength(JSON.stringify(messages)) > (agent.journalBudgetBytes ?? DEFAULT_AGENT_JOURNAL_BUDGET_BYTES);
}

function lastText(messages: unknown[]): string {
  for (let i = messages.length - 1; i >= 0; i--) {
    const message = messages[i] as { role?: string; content?: unknown } | null;
    if (!message || message.role !== 'assistant') continue;
    if (typeof message.content === 'string' && message.content) return message.content;
    if (Array.isArray(message.content)) {
      const text = message.content.filter((block) => block?.type === 'text').map((block) => String(block.text ?? '')).join('');
      if (text) return text;
    }
  }
  return '';
}

function asText(value: unknown): string {
  if (value === undefined || value === null) return '';
  return typeof value === 'string' ? value : JSON.stringify(value);
}

function truncate(text: string, limit: number): string {
  const raw = Buffer.from(text, 'utf8');
  if (raw.length <= limit) return text;
  const note = (kept: number) => `\n[truncated: kept ${kept} of ${raw.length} bytes]`;
  const keep = Math.max(limit - Buffer.byteLength(note(limit)), 0);
  // Drop a cut multi-byte character rather than emit a replacement character.
  let head = raw.subarray(0, keep).toString('utf8');
  if (head.endsWith('�')) head = head.slice(0, -1);
  return head + note(Buffer.byteLength(head));
}

// ---------------------------------------------------------------- model adapters

export interface HttpModelOptions {
  model: string;
  maxTokens?: number;
  /** Defaults to the provider's `*_BASE_URL` variable, then its public API. */
  baseUrl?: string;
  /** Defaults to the provider's `*_API_KEY` variable (set by `gregale add ai`). */
  apiKey?: string;
  /** Extra request body fields, e.g. `{ temperature: 0 }`. */
  extra?: Record<string, unknown>;
  /**
   * Milliseconds a model call may take (default 25 s). The call is a step
   * that must end inside one call of the workflow's entry handler
   * (code.timeout, 30 s by default); raise both together for long answers.
   */
  timeoutMs?: number;
  fetch?: typeof fetch;
}

function env(name: string): string | undefined {
  const value = typeof process !== 'undefined' ? process.env[name] : undefined;
  return value ? value : undefined;
}

async function post(fetcher: typeof fetch, url: string, headers: Record<string, string>, body: unknown, timeoutMs = DEFAULT_MODEL_TIMEOUT_MS): Promise<any> {
  let response: Response;
  try {
    response = await fetcher(url, { method: 'POST', headers, body: JSON.stringify(body), signal: AbortSignal.timeout(timeoutMs) });
  } catch (error) {
    if ((error as Error)?.name === 'TimeoutError') {
      throw new Error(`model API did not answer within ${timeoutMs} ms; raise the workflow's code.timeout and the adapter's timeoutMs together`);
    }
    throw error;
  }
  if (!response.ok) {
    const message = `model API returned ${response.status}: ${(await response.text()).slice(0, 500)}`;
    if (NON_RETRYABLE_STATUS.has(response.status)) throw new NonRetryableError(message);
    throw new Error(message);
  }
  return response.json();
}

const neutralUserMessage = (content: unknown) => ({ role: 'user', content });

/** Anthropic Messages API; reads `ANTHROPIC_BASE_URL`/`ANTHROPIC_API_KEY` (set by `gregale add ai`). */
export function anthropic(options: HttpModelOptions): ModelAdapter {
  return {
    name: 'anthropic',
    async call(request) {
      const base = (options.baseUrl ?? env('ANTHROPIC_BASE_URL') ?? 'https://api.anthropic.com').replace(/\/+$/, '');
      const key = options.apiKey ?? env('ANTHROPIC_API_KEY');
      if (!key) throw new NonRetryableError('ANTHROPIC_API_KEY is not set; run `gregale add ai --provider anthropic` or pass apiKey');
      const body: Record<string, unknown> = { model: options.model, max_tokens: options.maxTokens ?? 4096, messages: request.messages, ...options.extra };
      if (request.system) body.system = request.system;
      if (request.tools.length > 0) body.tools = request.tools;
      const data = await post(options.fetch ?? fetch, `${base}/v1/messages`, { 'x-api-key': key, 'anthropic-version': '2023-06-01', 'content-type': 'application/json' }, body, options.timeoutMs);
      const content: any[] = data.content ?? [];
      return {
        message: { role: 'assistant', content },
        text: content.filter((block) => block.type === 'text').map((block) => block.text ?? '').join(''),
        toolCalls: content.filter((block) => block.type === 'tool_use').map((block) => ({ id: block.id, name: block.name, input: block.input ?? {} })),
        stopReason: data.stop_reason ?? 'end_turn',
        usage: { inputTokens: data.usage?.input_tokens ?? 0, outputTokens: data.usage?.output_tokens ?? 0 },
      };
    },
    userMessage: neutralUserMessage,
    toolResultsMessages(results) {
      return [{ role: 'user', content: results.map((result) => ({ type: 'tool_result', tool_use_id: result.id, content: result.content, ...(result.isError ? { is_error: true } : {}) })) }];
    },
  };
}

/** OpenAI Chat Completions; reads `OPENAI_BASE_URL`/`OPENAI_API_KEY` (set by `gregale add ai`). */
export function openai(options: HttpModelOptions): ModelAdapter {
  return {
    name: 'openai',
    async call(request) {
      const base = (options.baseUrl ?? env('OPENAI_BASE_URL') ?? 'https://api.openai.com/v1').replace(/\/+$/, '');
      const key = options.apiKey ?? env('OPENAI_API_KEY');
      if (!key) throw new NonRetryableError('OPENAI_API_KEY is not set; run `gregale add ai --provider openai` or pass apiKey');
      const body: Record<string, unknown> = {
        model: options.model,
        messages: [...(request.system ? [{ role: 'system', content: request.system }] : []), ...request.messages],
        ...options.extra,
      };
      if (options.maxTokens !== undefined) body.max_completion_tokens = options.maxTokens;
      if (request.tools.length > 0) body.tools = request.tools.map((tool) => ({ type: 'function', function: { name: tool.name, description: tool.description, parameters: tool.input_schema } }));
      const data = await post(options.fetch ?? fetch, `${base}/chat/completions`, { authorization: `Bearer ${key}`, 'content-type': 'application/json' }, body, options.timeoutMs);
      const choice = data.choices?.[0] ?? {};
      const message = choice.message ?? {};
      const toolCalls: ToolCall[] = (message.tool_calls ?? []).map((call: any) => {
        let input: unknown;
        try {
          input = JSON.parse(call.function?.arguments || '{}');
        } catch (error) {
          input = { __invalid_arguments__: error instanceof Error ? error.message : String(error) };
        }
        return { id: call.id, name: call.function?.name, input };
      });
      return {
        message: { role: 'assistant', content: message.content ?? null, ...(message.tool_calls ? { tool_calls: message.tool_calls } : {}) },
        text: message.content ?? '',
        toolCalls,
        stopReason: choice.finish_reason ?? 'stop',
        usage: { inputTokens: data.usage?.prompt_tokens ?? 0, outputTokens: data.usage?.completion_tokens ?? 0 },
      };
    },
    userMessage: neutralUserMessage,
    toolResultsMessages(results) {
      return results.map((result) => ({ role: 'tool', tool_call_id: result.id, content: result.content }));
    },
  };
}

/**
 * Any other provider: `call(request, context)` returns `{ text, toolCalls, stopReason, usage }`.
 * Messages use a neutral format (`{ role: 'user' | 'assistant' | 'tool', ... }`); tool results
 * are `{ role: 'tool', tool_call_id, name, content, is_error }`.
 */
export function customModel(call: (request: ModelRequest, context: StepContext) => ModelTurn | Promise<ModelTurn>): ModelAdapter {
  return {
    name: 'custom',
    async call(request, context) {
      const outcome = await call(request, context);
      const toolCalls = outcome.toolCalls ?? [];
      return {
        ...outcome,
        toolCalls,
        message: outcome.message ?? { role: 'assistant', content: outcome.text ?? '', ...(toolCalls.length ? { tool_calls: toolCalls } : {}) },
      };
    },
    userMessage: neutralUserMessage,
    toolResultsMessages(results) {
      return results.map((result) => ({ role: 'tool', tool_call_id: result.id, name: result.name, content: result.content, is_error: result.isError }));
    },
  };
}
