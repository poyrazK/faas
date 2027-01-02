// One run of a hosted agent (ADR-20261226200000 §2): runAgent's loop with a
// journal that lives only as long as the process.

import { randomUUID } from 'node:crypto';
import { setTimeout as delay } from 'node:timers/promises';
import { isStandardSchema, parseWith, toJSONSchema } from './agent-schema.js';
import { RESULT_TOOL, type HostedAgent } from './hosted-agents.js';
import { checkToolInput } from './workflow-agents.js';
import {
  defineTool, NonRetryableError, runAgent, WorkflowStepError,
  type ModelAdapter, type ModelTurn, type ModelUsage, type RetryPolicy, type StepContext, type Tool, type WorkflowContext,
} from './workflows.js';

const RETRY_BASE_MS = 1_000;
const RETRY_MAX_MS = 30_000;
const DEFAULT_MAX_TURNS = 20;
/** How often a model that stops without a result is asked for one. */
const RESULT_REMINDERS = 2;
const APPROVALS_UNAVAILABLE = 'no one can be asked in a run outside Gregale';

/**
 * Asks Gregale before a tool of the agent runs (ADR-20261226200000 §5). It
 * throws when the tool must not run, and returns what reports how it ended.
 */
export type ToolGate = (tool: string, input: unknown) => Promise<(failed: boolean, result: unknown) => Promise<void>>;

export interface HostedAgentResult<Output = unknown> {
  /** What the model submitted, for an agent with `output`. */
  output?: Output;
  text: string;
  turns: number;
  usage: ModelUsage;
  /** The conversation, for a later run to go on from. */
  messages: unknown[];
}

export interface LocalAgentOptions {
  /** Replaces the agent's model, for example with a scripted `customModel`. */
  model?: ModelAdapter;
  inputs?: Record<string, unknown>;
  /** The first message; it wins over `inputs`. */
  prompt?: string;
  /** An earlier result's messages. */
  messages?: unknown[];
  /** Tools beside the agent's own, such as stand-ins for platform tools. */
  tools?: Tool<any>[];
  /** Called with the conversation before each model call. */
  onMessages?: (messages: unknown[]) => void | Promise<void>;
  /** Decides on tools with `requiresApproval`. Without it they do not run. */
  approve?: (tool: string, input: unknown) => boolean | Promise<boolean>;
  runId?: string;
}

/** Runs an agent in this process, for tests and for `gregale agent dev --local`. */
export function runAgentLocally<I, O>(agent: HostedAgent<I, O>, options: LocalAgentOptions = {}): Promise<HostedAgentResult<O>> {
  return runAgentLoop(agent, options, (tool) => askLocally(tool, options.approve));
}

/**
 * The loop of one run. `guard` wraps each tool of the agent's own. `notes`
 * are what Gregale tells the run, such as what earlier runs remembered.
 */
export async function runAgentLoop<I, O>(agent: HostedAgent<I, O>, options: LocalAgentOptions & { notes?: string }, guard: (tool: Tool<any>) => Tool<any>): Promise<HostedAgentResult<O>> {
  const o = agent.options;
  const adapter = options.model ?? o.model;
  const wf = processContext(options.runId ?? randomUUID());
  const result: { value?: O; submitted: boolean } = { submitted: false };
  const tools = [...(o.tools ?? []).map(guard), ...(options.tools ?? []).map((tool) => askLocally(tool, options.approve))];
  if (o.output) tools.push(resultTool(o.output, result));

  // The loop ends when the model stops calling tools. A submitted result
  // ends it without another model call.
  const done: { message?: unknown } = {};
  const model: ModelAdapter = {
    name: adapter.name,
    userMessage: (content) => adapter.userMessage(content),
    toolResultsMessages: (results) => adapter.toolResultsMessages(results),
    async call(request, context): Promise<ModelTurn> {
      if (result.submitted) {
        done.message = { role: 'assistant', content: '' };
        return { message: done.message, text: '', toolCalls: [], stopReason: 'end_turn', usage: { inputTokens: 0, outputTokens: 0 } };
      }
      await options.onMessages?.(request.messages);
      return adapter.call(request, context);
    },
  };

  const usage: ModelUsage = { inputTokens: 0, outputTokens: 0 };
  let turns = 0;
  let messages: unknown[] = [...(options.messages ?? []), adapter.userMessage([firstMessage(o.prompt, options), options.notes].filter(Boolean).join('\n\n'))];
  for (let attempt = 0; ; attempt++) {
    const left = (o.maxTurns ?? DEFAULT_MAX_TURNS) - turns;
    if (left <= 0) throw new Error(`the agent did not finish within ${turns} model calls (maxTurns)`);
    const loop = await runAgent(wf, {
      name: 'agent', model, tools, maxTurns: left, ...(o.system ? { system: o.system } : {}),
      journalBudgetBytes: 16 << 20, operationBudget: 1_000_000,
    }, messages, { name: `agent-${attempt}` });
    messages = done.message ? loop.messages.filter((message) => message !== done.message) : loop.messages;
    turns += loop.turns - (done.message ? 1 : 0);
    usage.inputTokens += loop.usage.inputTokens;
    usage.outputTokens += loop.usage.outputTokens;
    if (result.submitted) return { output: result.value as O, text: loop.text, turns, usage, messages };
    if (loop.stopReason === 'max_turns') throw new Error(`the agent did not finish within ${turns} model calls (maxTurns)`);
    if (loop.stopReason === 'max_tokens' || loop.stopReason === 'length') throw new Error("the model's answer was cut off; raise the model's maxTokens");
    if (loop.stopReason === 'journal_limit') throw new Error('the conversation is too long to go on');
    if (!o.output) return { text: loop.text, turns, usage, messages };
    if (attempt === RESULT_REMINDERS) throw new Error(`the model did not call ${RESULT_TOOL}, so the run has no result`);
    messages = [...messages, adapter.userMessage(`Call ${RESULT_TOOL} with your final result.`)];
  }
}

function firstMessage(prompt: ((inputs: any) => string) | undefined, options: LocalAgentOptions): string {
  const own = prompt?.(options.inputs ?? {});
  if (own !== undefined) return options.prompt ? `${own}\n\n${options.prompt}` : own;
  if (options.prompt) return options.prompt;
  return JSON.stringify(options.inputs ?? {});
}

function resultTool<O>(schema: NonNullable<HostedAgent<any, O>['options']['output']>, result: { value?: O; submitted: boolean }): Tool<any> {
  return defineTool<any>({
    name: RESULT_TOOL,
    description: 'Submits the final result and ends the run. Call it once, when the work is done.',
    inputSchema: toJSONSchema(schema, 'output'),
    async run(input: unknown) {
      if (result.submitted) throw new NonRetryableError('a result was already submitted');
      try {
        const value = isStandardSchema(schema) ? await parseWith<O>(schema, input) : (input as O);
        result.value = value;
      } catch (error) {
        throw new NonRetryableError(error instanceof Error ? error.message : String(error));
      }
      result.submitted = true;
      return 'submitted';
    },
  });
}

// An approval is asked and answered here, because the loop's own way waits
// for a workflow event.
function askLocally(tool: Tool<any>, approve: LocalAgentOptions['approve']): Tool<any> {
  if (!tool.requiresApproval) return tool;
  return { ...tool, requiresApproval: false, async run(input, context) {
    if (!approve) throw new NonRetryableError(`not approved: ${APPROVALS_UNAVAILABLE}; the tool did not run`);
    if (!(await approve(tool.name, input))) throw new NonRetryableError('not approved by a person; the tool did not run');
    return tool.run(input, context);
  } };
}

/** Runs `tool` only after Gregale admitted the call. Its retries are one call. */
export function guardTool(tool: Tool<any>, gate: ToolGate): Tool<any> {
  return { ...tool, requiresApproval: false, retry: { maxAttempts: 1 }, async run(input, context) {
    await checkToolInput(tool, input);
    let report: Awaited<ReturnType<ToolGate>>;
    try {
      report = await gate(tool.name, input);
    } catch (error) {
      throw new NonRetryableError(`${error instanceof Error ? error.message : String(error)}; the tool did not run`);
    }
    try {
      const value = await attempt(context.idempotencyKey, tool.name, (step) => tool.run(input, step), tool.retry);
      await report(false, value);
      return value;
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      await report(true, message);
      throw new NonRetryableError(message);
    }
  } };
}

function processContext(runId: string): WorkflowContext {
  const unavailable = (what: string) => async (): Promise<never> => { throw new Error(`${what} is not available in a hosted agent`); };
  return {
    runId, workflow: 'agent', invocation: 1,
    step: (name, fn, options) => attempt(`run/${runId}/${name}`, name, fn, options?.retry),
    sleep: unavailable('sleep'), waitForEvent: unavailable('waitForEvent'),
    call: unavailable('call'), sandboxJob: unavailable('sandboxJob'),
  };
}

async function attempt<T>(idempotencyKey: string, name: string, fn: (context: StepContext) => T | Promise<T>, retry?: RetryPolicy): Promise<T> {
  const max = retry?.maxAttempts ?? 3;
  for (let n = 1; ; n++) {
    try {
      return await fn({ attempt: n, idempotencyKey });
    } catch (error) {
      const message = error instanceof Error ? error.message || error.name : String(error);
      if (error instanceof NonRetryableError || n >= max) throw new WorkflowStepError(name, message, n);
      await delay(Math.min(RETRY_MAX_MS, RETRY_BASE_MS * (retry?.backoff === 'fixed' ? 1 : 2 ** (n - 1))));
    }
  }
}
