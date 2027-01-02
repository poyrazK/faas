// Durable agent loop for code-first workflows (ADR-20261211080000).
//
// `runAgent` records model and tool operations in a workflow journal.
// The loop survives crashes, deploys and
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
  NonRetryableError, WorkflowStepError, parseDuration,
  type Duration, type RetryPolicy, type StepContext, type WorkflowContext,
} from './workflows.js';

import { budgetLimits, modelSpend, type AgentBudget, type AgentBudgetReport } from './workflow-agent-budget.js';
import { readAnthropic, readOpenAI, type ModelStream } from './workflow-model-stream.js';
export type { ModelStream } from './workflow-model-stream.js';
import { isStandardSchema, parseWith, toJSONSchema, type StandardSchema } from './agent-schema.js';
import type { SandboxTool } from './workflow-sandbox-tool.js';
import type { WorkspaceTool } from './workflow-workspace.js';
import type { WorkflowSandboxJobOptions } from './workflow-sandbox.js';

export type { AgentBudget, AgentBudgetReport } from './workflow-agent-budget.js';
export { sandboxTool, type SandboxTool, type SandboxToolOptions } from './workflow-sandbox-tool.js';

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
  readonly supportsStreaming?: boolean;
  call(request: ModelRequest, context: StepContext, stream?: ModelStream): Promise<ModelTurn>;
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
  /**
   * The tool changes nothing outside the run. Only agents hosted by Gregale
   * use it: every other tool counts as one that acts, so it asks a person once
   * the run has read outside content, and tests do not run it by default.
   */
  readOnly?: boolean;
  /**
   * An outsider may have written what the tool returns, such as a web page or
   * an email. Only agents hosted by Gregale use it.
   */
  untrusted?: boolean;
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
  tools?: (Tool | SandboxTool)[];
  budget?: AgentBudget;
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
  /** The model's stop reason or the first exhausted budget. */
  stopReason: string;
  turns: number;
  usage: ModelUsage;
  budget?: AgentBudgetReport;
  messages: unknown[];
}

export interface RunAgentOptions {
  /**
   * Replaces the agent name in operation and event names. A workflow that
   * runs the same agent more than once must give each run its own name, so
   * an approval sent to one run can never approve a call of another.
   */
  name?: string;
  /** Record bounded dispatch and result metadata for the session event stream. */
  sessionProgress?: boolean;
  /** Runs inside the model step, so replay never publishes text twice. */
  streamModel?: (step: string, call: (stream: ModelStream) => Promise<ModelTurn>) => Promise<ModelTurn>;
}

// The agent run names each workflow invocation has used (see runAgent).
const runNames = new WeakMap<WorkflowContext, Set<string>>();

/** A tool whose input is described by a schema library, such as Zod 4.2. */
export type SchemaTool<I> = Omit<Tool<I>, 'inputSchema'> & { inputSchema: StandardSchema<I> };

const inputChecks = new WeakMap<object, (input: unknown) => Promise<unknown>>();

/** Fails when the tool's schema library refuses the input, without running the tool. */
export async function checkToolInput(tool: Tool, input: unknown): Promise<void> {
  await inputChecks.get(tool)?.(input);
}

/** Gives `copy`, which wraps `tool`, the input check of `tool`. */
export function keepInputCheck<I>(tool: Tool<I>, copy: Tool<I>): Tool<I> {
  const check = inputChecks.get(tool);
  if (check) inputChecks.set(copy, check);
  return copy;
}

export function defineTool<I>(tool: SchemaTool<I>): Tool<I>;
export function defineTool<I = any>(tool: Tool<I>): Tool<I>;
export function defineTool<I>(tool: Tool<I> | SchemaTool<I>): Tool<I> {
  const schema = tool.inputSchema;
  if (isStandardSchema(schema)) {
    const { run } = tool;
    const parse = async (input: unknown): Promise<I> => {
      try {
        return await parseWith(schema as StandardSchema<I>, input);
      } catch (error) {
        throw new NonRetryableError(error instanceof Error ? error.message : String(error));
      }
    };
    const defined = defineTool<I>({ ...tool, inputSchema: toJSONSchema(schema, `inputSchema of tool "${tool.name}"`),
      run: async (input, context) => run(await parse(input), context) });
    inputChecks.set(defined, parse);
    return defined;
  }
  return checkTool(tool as Tool<I>);
}

function checkTool<I>(tool: Tool<I>): Tool<I> {
  if (!TOOL_NAME.test(tool.name)) throw new Error(`invalid tool name "${tool.name}": use 1-64 of A-Z a-z 0-9 _ -`);
  if (tool.maxResultBytes !== undefined && tool.maxResultBytes < 256) throw new Error('maxResultBytes must be at least 256');
  return tool;
}

export function defineAgent(agent: Agent): Agent {
  if (!AGENT_NAME.test(agent.name)) throw new Error(`invalid agent name "${agent.name}": use 1-40 of A-Z a-z 0-9 _ - starting with a letter or digit`);
  budgetLimits(agent.budget ?? {}, agent.maxTurns, DEFAULT_AGENT_MAX_TURNS);
  if (agent.budget && (agent.operationBudget ?? DEFAULT_AGENT_OPERATION_BUDGET) < 2) throw new Error('operationBudget needs space for two budget steps');
  const names = (agent.tools ?? []).map((tool) => tool.name);
  if (new Set(names).size !== names.length) throw new Error('tool names must be unique');
  for (const tool of agent.tools ?? []) if (!isSandbox(tool)) checkTool(tool);
  return agent;
}

interface RecordedTurn {
  message: unknown;
  text: string;
  tool_calls: ToolCall[];
  stop_reason: string;
  expired?: boolean;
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
  const config = budgetLimits(agent.budget ?? {}, agent.maxTurns, DEFAULT_AGENT_MAX_TURNS);
  // Only budgeted loops add journal entries. Persist the effective limits and
  // start time together so a replay cannot reset either.
  const start = agent.budget && await wf.step(prefix + '.budget.start', () => ({ startedAt: Date.now(), limits: config }));
  const limits = start?.limits ?? config;
  const deadline = start && limits.maxDurationMs !== undefined ? start.startedAt + limits.maxDurationMs : undefined;
  const counts = { toolCalls: 0, sandboxJobs: 0 };
  let completeUsage = true;
  let operations = start ? 2 : 0; // Includes the final report.
  let turn = 0;

  async function finish(reason: string, text = lastText(messages)): Promise<AgentResult> {
    const result = { text, stopReason: reason, turns: turn, usage, messages };
    if (!start) return result;
    const { tokens, estimatedCostUSD } = modelSpend(usage, completeUsage, limits);
    const budget = await wf.step<AgentBudgetReport>(prefix + '.budget.end', () => {
      const now = Date.now();
      return {
        stopReason: deadline !== undefined && now >= deadline ? 'max_duration' : reason,
        limits, used: { turns: turn, ...counts, tokens, estimatedCostUSD, elapsedMs: Math.max(0, now - start.startedAt) },
      };
    });
    return { ...result, budget, stopReason: budget.stopReason };
  }

  while (turn < limits.maxTurns) {
    if (overBudget(agent, messages, operations)) return finish('journal_limit');
    const request: ModelRequest = { ...(agent.system ? { system: agent.system } : {}), messages: [...messages], tools: specs };
    const recorded = await wf.step<RecordedTurn | null>(prefix + '.turn.' + (turn + 1), async (context) => {
      if (deadline !== undefined && Date.now() >= deadline) return null;
      const outcome = adapter.supportsStreaming && options.streamModel
        ? await options.streamModel(prefix + '.turn.' + (turn + 1), stream => adapter.call(request, context, stream))
        : await adapter.call(request, context);
      return {
        message: outcome.message ?? null,
        text: outcome.text ?? '',
        tool_calls: (outcome.toolCalls ?? []).map((call) => ({ id: String(call.id), name: String(call.name), input: call.input ?? {} })),
        stop_reason: outcome.stopReason || 'end_turn',
        usage: {
          input_tokens: outcome.usage?.inputTokens ?? (start ? undefined : 0),
          output_tokens: outcome.usage?.outputTokens ?? (start ? undefined : 0),
        },
        ...(deadline !== undefined && Date.now() >= deadline && { expired: true }),
      };
    }, agent.modelRetry ? { retry: agent.modelRetry } : undefined);
    if (!recorded) return finish('max_duration');
    turn++;
    operations++;
    messages.push(recorded.message);
    const inputTokens = recorded.usage?.input_tokens;
    const outputTokens = recorded.usage?.output_tokens;
    if (validTokens(inputTokens)) usage.inputTokens += inputTokens;
    if (validTokens(outputTokens)) usage.outputTokens += outputTokens;
    completeUsage &&= validTokens(inputTokens) && validTokens(outputTokens);
    if (recorded.expired) return finish('max_duration', recorded.text);
    const { reason } = modelSpend(usage, completeUsage, limits);
    if (reason) return finish(reason, recorded.text);
    const calls = recorded.tool_calls ?? [];
    if (calls.length === 0) return finish(recorded.stop_reason || 'end_turn', recorded.text ?? '');
    const budget = {
      ops: (agent.operationBudget ?? DEFAULT_AGENT_OPERATION_BUDGET) - operations,
      bytes: (agent.journalBudgetBytes ?? DEFAULT_AGENT_JOURNAL_BUDGET_BYTES) - Buffer.byteLength(JSON.stringify(messages)),
      counts, limits, deadline, progress: options.sessionProgress,
    };
    const batch = await runToolCalls(wf, agent, prefix, tools, turn, calls, budget);
    operations += batch.ops;
    messages.push(...adapter.toolResultsMessages(batch.results));
    if (batch.stop) return finish(batch.stop);
  }
  return finish('max_turns');
}

function validTokens(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0;
}

interface ToolBudget {
  progress?: boolean;
  ops: number;
  bytes: number;
  counts: { toolCalls: number; sandboxJobs: number };
  limits: AgentBudgetReport['limits'];
  deadline?: number;
}

// Each parallel branch must claim just one operation before suspending. A
// sandbox job chains submit, waits, receipts and possibly cancellation. Run
// these sequentially at phase boundaries to keep journal order stable.
async function runToolCalls(wf: WorkflowContext, agent: Agent, prefix: string, tools: Map<string, Tool | SandboxTool>,
  turn: number, calls: ToolCall[], budget: ToolBudget) {
  const results: (ToolResult | undefined)[] = new Array(calls.length);
  const jobs = new Map<number, WorkflowSandboxJobOptions>();
  const plain: number[] = [];
  const gated: number[] = [];
  const workspace = new Set<number>();
  const notify = agent.approval?.notify;
  const { counts, limits, deadline } = budget;
  let { ops: opsLeft, bytes: bytesLeft } = budget;
  let stop: string | undefined;
  let ops = 0;
  let clockReserved = false;
  function reject(index: number, content: string) {
    const call = calls[index]!;
    results[index] = { id: call.id, name: call.name, content, isError: true };
  }
  calls.forEach((call, index) => {
    const tool = tools.get(call.name);
    const input = call.input as Record<string, unknown> | null;
    if (!tool) return reject(index, 'unknown tool "' + call.name + '"');
    if (input && typeof input === 'object' && '__invalid_arguments__' in input) {
      return reject(index, 'invalid tool arguments: ' + String(input.__invalid_arguments__));
    }
    const shared = isWorkspace(tool);
    if (shared && !tool.accepts(input)) return reject(index, 'invalid workspace arguments');
    const sandbox = isSandbox(tool);
    const job = sandbox ? tool.resolve(input) : undefined;
    if (sandbox && !job) return reject(index, 'invalid sandbox command: choose one listed command and supply no other fields');
    const clock = deadline !== undefined && tool.requiresApproval && !clockReserved;
    const command = sandbox || (shared && tool.command);
    // Reserve the worst case even though parallel calls share progress steps.
    const markers = budget.progress ? (tool.requiresApproval ? 3 : 2) : 0;
    const cost = markers + (job ? jobOperations(job) : 1) + (tool.requiresApproval ? (notify ? 2 : 1) : 0) + (clock ? 1 : 0);
    const bytes = (!sandbox && tool.maxResultBytes) || DEFAULT_TOOL_MAX_RESULT_BYTES;
    if (limits.maxToolCalls !== undefined && counts.toolCalls >= limits.maxToolCalls) stop ??= 'max_tool_calls';
    if (command && limits.maxSandboxJobs !== undefined && counts.sandboxJobs >= limits.maxSandboxJobs) stop ??= 'max_sandbox_jobs';
    if (cost > opsLeft || bytes > bytesLeft) stop ??= 'journal_limit';
    if (stop) return reject(index, stop === 'journal_limit'
      ? 'not run: this agent run is near its workflow journal limit; the tool did not run' : 'not run: ' + stop);
    if (clock) clockReserved = true;
    opsLeft -= cost;
    bytesLeft -= bytes;
    counts.toolCalls++;
    if (job) jobs.set(index, job);
    if (command) counts.sandboxJobs++;
    if (shared) workspace.add(index);
    (tool.requiresApproval ? gated : plain).push(index);
  });
  const done = () => ({ results: results.filter((result): result is ToolResult => result !== undefined), ops, stop });
  const event = (index: number) => prefix + '.approval.' + turn + '.' + index;
  const unsent = new Set<number>();
  async function requestApproval(index: number) {
    const call = calls[index]!;
    const request: ApprovalRequest = { runId: wf.runId, event: event(index), tool: call.name, input: call.input, turn };
    try {
      await wf.step(prefix + '.notify.' + turn + '.' + index, async context => {
        if (deadline === undefined || Date.now() < deadline) await notify!(request, context);
        return null;
      });
    } catch (error) {
      if (!(error instanceof WorkflowStepError)) throw error;
      unsent.add(index);
      reject(index, `not approved: the approval request could not be sent (notify failed after ${error.attempts} attempt(s): ${error.message}); the tool did not run`);
    }
  }
  async function run(index: number) {
    const call = calls[index]!;
    const tool = tools.get(call.name)!;
    const job = jobs.get(index);
    const name = prefix + '.tool.' + turn + '.' + index;
    try {
      if (job) {
        ops += jobOperations(job);
        const receipt = await wf.sandboxJob(name, { ...job, deadlineMs: deadline });
        results[index] = { id: call.id, name: call.name, content: JSON.stringify(receipt), isError: receipt.state !== 'succeeded' };
      } else if (!isSandbox(tool)) {
        ops++;
        const output = await wf.step<{ content: string; isError?: boolean; sandbox?: boolean } | null>(name, async context => {
          if (deadline !== undefined && Date.now() >= deadline) return null;
          const value = await tool.run(call.input, context);
          const content = truncate(asText(value), tool.maxResultBytes ?? DEFAULT_TOOL_MAX_RESULT_BYTES);
          // `sandbox` lets the session charge a failed turn's workspace
          // commands as sandbox jobs; plain tools and file reads are not.
          return workspace.has(index) ? { content, isError: (value as { ok: boolean }).ok !== true,
            ...((tool as WorkspaceTool).command && { sandbox: true }) } : { content };
        }, tool.retry ? { retry: tool.retry } : undefined);
        if (!output) return reject(index, 'not run: max_duration');
        results[index] = { id: call.id, name: call.name, content: String(output.content ?? ''), isError: !!output.isError };
      }
    } catch (error) {
      if (!(error instanceof WorkflowStepError)) throw error;
      reject(index, job ? 'sandbox job could not be verified' : `tool failed after ${error.attempts} attempt(s): ${error.message}`);
    }
  }
  // A marker must settle before dispatch. Keep it outside Promise.all so a
  // retry of one parallel tool cannot shift the journal of its siblings.
  async function progress(phase: 'dispatch' | 'result' | 'decision', indices: number[]) {
    if (!budget.progress || !indices.length) return;
    ops++;
    await wf.step(prefix + '.' + phase + '.' + turn + '.' + indices[0], () => indices.map(index => {
      const call = calls[index]!;
      const tool = tools.get(call.name)!;
      const item = { index, tool: call.name };
      if (phase === 'dispatch') return item;
      if (phase === 'decision') return { ...item, approved: approved.includes(index) };
      const result = results[index]!;
      const changed = isWorkspace(tool) && tool.action === 'write_file' && !result.isError;
      let exitCode: number | undefined;
      if (isWorkspace(tool) || jobs.has(index)) {
        try {
          const code = JSON.parse(result.content)?.exitCode;
          if (Number.isInteger(code)) exitCode = code;
        } catch { /* Transport failures are plain tool errors. */ }
      }
      return { ...item, ok: !result.isError, exitCode,
        ...(changed && { path: (call.input as { path: string }).path }) };
    }));
  }
  async function runGroup(indices: number[]) {
    await progress('dispatch', indices);
    await Promise.all(indices.map(run));
    await progress('result', indices);
  }
  const independent = (i: number) => !jobs.has(i) && !workspace.has(i);
  const phase1 = [...plain.filter(independent), ...(notify ? gated : [])].sort((a, b) => a - b);
  if (notify) ops += gated.length;
  const initial = plain.filter(independent);
  await progress('dispatch', initial);
  await Promise.all(phase1.map(i => gated.includes(i) ? requestApproval(i) : run(i)));
  await progress('result', initial);
  for (const i of plain) if (jobs.has(i)) await runGroup([i]);

  const waiting = gated.filter(i => !unsent.has(i));
  let timeout = agent.approval?.timeout ?? DEFAULT_APPROVAL_TIMEOUT;
  if (waiting.length && deadline !== undefined) {
    const now = await wf.step(prefix + '.budget.approval.' + turn, () => Date.now());
    ops++;
    if (now >= deadline) {
      stop = 'max_duration';
      for (const i of new Set([...waiting, ...workspace])) if (!results[i]) reject(i, 'not run: max_duration');
      return done();
    }
    timeout = Math.min(parseDuration(timeout), deadline - now);
  }
  const decisions = await Promise.all(waiting.map(i => wf.waitForEvent<{ approved?: unknown; reason?: unknown }>(event(i), { timeout })));
  ops += waiting.length;
  const approved: number[] = [];
  waiting.forEach((index, i) => {
    const decision = decisions[i];
    if (decision && typeof decision === 'object' && decision.approved === true) {
      approved.push(index);
      return;
    }
    const why = decision === null ? 'timed out' : (decision && typeof decision === 'object' && decision.reason ? String(decision.reason) : 'denied');
    reject(index, `not approved by a person (${why}); the tool did not run`);
  });
  await progress('decision', waiting);
  await runGroup(approved.filter(independent));
  for (const i of approved) if (jobs.has(i)) await runGroup([i]);
  // A gated write must settle before a later read of the same checkout.
  // Each call has one durable step, and all shared mutations follow model order.
  for (const i of workspace) if (!results[i]) await runGroup([i]);
  return done();
}

function jobOperations(job: WorkflowSandboxJobOptions): number {
  // Submit, two wait/status pairs, backoff, recheck and cancel. Optional logs add one read.
  return job.output ? 9 : 8;
}

function isWorkspace(tool: Tool | SandboxTool | WorkspaceTool): tool is WorkspaceTool {
  return 'kind' in tool && tool.kind === 'workspace';
}

function isSandbox(tool: Tool | SandboxTool): tool is SandboxTool {
  return 'kind' in tool && tool.kind === 'sandbox';
}

function overBudget(agent: Agent, messages: unknown[], operations: number): boolean {
  // Leave room for a model step and one ordinary approved tool. Admission
  // separately reserves the larger bound for each sandbox job.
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

async function post(fetcher: typeof fetch, url: string, headers: Record<string, string>, body: Record<string, unknown>,
  timeoutMs = DEFAULT_MODEL_TIMEOUT_MS, stream?: ModelStream, provider?: 'openai' | 'anthropic'): Promise<any> {
  const timeout = AbortSignal.timeout(timeoutMs);
  const signal = stream ? AbortSignal.any([timeout, stream.signal]) : timeout;
  if (stream) {
    body.stream = true;
    if (provider === 'openai') body.stream_options = { ...(body.stream_options as object), include_usage: true };
  }
  let response: Response;
  try {
    response = await fetcher(url, { method: 'POST', headers, body: JSON.stringify(body), signal });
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
  if (!stream) return response.json();
  const events = { signal, onText: (text: string) => stream.onText(text) };
  return provider === 'openai' ? readOpenAI(response, events) : readAnthropic(response, events);
}

const neutralUserMessage = (content: unknown) => ({ role: 'user', content });

/** Anthropic Messages API; reads `ANTHROPIC_BASE_URL`/`ANTHROPIC_API_KEY` (set by `gregale add ai`). */
export function anthropic(options: HttpModelOptions): ModelAdapter {
  return {
    name: 'anthropic',
    supportsStreaming: true,
    async call(request, _context, stream) {
      const base = (options.baseUrl ?? env('ANTHROPIC_BASE_URL') ?? 'https://api.anthropic.com').replace(/\/+$/, '');
      const key = options.apiKey ?? env('ANTHROPIC_API_KEY');
      if (!key) throw new NonRetryableError('ANTHROPIC_API_KEY is not set; run `gregale add ai --provider anthropic` or pass apiKey');
      const body: Record<string, unknown> = { model: options.model, max_tokens: options.maxTokens ?? 4096, messages: request.messages, ...options.extra };
      if (request.system) body.system = request.system;
      if (request.tools.length > 0) body.tools = request.tools;
      const data = await post(options.fetch ?? fetch, `${base}/v1/messages`, { 'x-api-key': key, 'anthropic-version': '2023-06-01', 'content-type': 'application/json' }, body, options.timeoutMs, stream, 'anthropic');
      const content: any[] = data.content ?? [];
      return {
        message: { role: 'assistant', content },
        text: content.filter((block) => block.type === 'text').map((block) => block.text ?? '').join(''),
        toolCalls: content.filter((block) => block.type === 'tool_use').map((block) => ({ id: block.id, name: block.name, input: block.input ?? {} })),
        stopReason: data.stop_reason ?? 'end_turn',
        usage: { inputTokens: data.usage?.input_tokens, outputTokens: data.usage?.output_tokens },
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
    supportsStreaming: true,
    async call(request, _context, stream) {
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
      const data = await post(options.fetch ?? fetch, `${base}/chat/completions`, { authorization: `Bearer ${key}`, 'content-type': 'application/json' }, body, options.timeoutMs, stream, 'openai');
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
        usage: { inputTokens: data.usage?.prompt_tokens, outputTokens: data.usage?.completion_tokens },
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
