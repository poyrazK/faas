// A client for the agents of an account (ADR-20261226200000 §7), with the
// types of an agent written in TypeScript:
//
//   import type support from './agents/support.js';
//   const { output } = await agentClient<typeof support>('support').run({ question });

import { randomUUID } from 'node:crypto';
import { setTimeout as delay } from 'node:timers/promises';
import type { HostedAgent } from './hosted-agents.js';

const POLL_MIN_MS = 500;
const POLL_MAX_MS = 5_000;
const REQUEST_TIMEOUT_MS = 30_000;
const ATTEMPTS = 5;
const RETRY_BASE_MS = 500;
const RETRY_MAX_MS = 10_000;

/** What a run of the agent takes: the type of its `prompt`'s inputs. */
export type AgentInputs<Agent> = Agent extends HostedAgent<infer Inputs, any> ? Inputs : Record<string, unknown>;
/** What a run of the agent returns: the type of its `output` schema, and `unknown` for a JSON Schema. */
export type AgentOutput<Agent> = Agent extends HostedAgent<any, infer Output> ? Output : unknown;

export interface AgentClientOptions {
  /** An API key; defaults to GREGALE_API_KEY. */
  apiKey?: string;
  /** Defaults to GREGALE_API_URL, then https://api.gregale.dev. */
  apiURL?: string;
  fetch?: typeof fetch;
}

export interface AgentRunOptions {
  /** Text for the agent beside the inputs, or instead of them. */
  prompt?: string;
  /**
   * Starts at most one run per key: a second start returns the first run.
   * 1 to 200 printable characters without spaces.
   */
  dedupeKey?: string;
  /** The inputs or the prompt hold text an outsider may have written, so tools that act need a person. */
  untrusted?: boolean;
  /** A finished run of the same agent to go on from. It needs `prompt`, and an agent with `keepWorkspace`. */
  continueFrom?: string;
}

export interface AgentWaitOptions {
  /** Stops waiting. The run goes on; `cancel` ends it. */
  signal?: AbortSignal;
}

export interface AgentRunResult<Output = unknown> {
  runId: string;
  /** The agent's result. An agent without `output` answers `{ reply: string }`. */
  output: Output;
}

/** A call that Gregale refused, or a run that did not succeed. */
export class AgentRunError extends Error {
  constructor(message: string, readonly details: {
    /** The run, once there is one. */
    runId?: string;
    /** How the run ended, such as `failed` or `cancelled`. */
    state?: string;
    /** Why, such as `budget_exceeded`. */
    code?: string;
    /** The HTTP status of a refused call. */
    status?: number;
  } = {}) {
    super(message);
    this.name = 'AgentRunError';
  }

  get runId(): string | undefined { return this.details.runId; }
  get code(): string | undefined { return this.details.code; }
}

export interface AgentClient<Agent> {
  /** Starts a run and waits for its result. */
  run(inputs?: AgentInputs<Agent>, options?: AgentRunOptions & AgentWaitOptions): Promise<AgentRunResult<AgentOutput<Agent>>>;
  /** Starts a run and returns its ID. */
  start(inputs?: AgentInputs<Agent>, options?: AgentRunOptions): Promise<{ runId: string }>;
  /** Waits for a run and returns its result. */
  result(runId: string, options?: AgentWaitOptions): Promise<AgentRunResult<AgentOutput<Agent>>>;
  /** Asks Gregale to end a run. */
  cancel(runId: string): Promise<void>;
}

interface Run {
  id: string;
  state: string;
  finished_at?: string;
  outcome?: { code: string; message?: string };
}

/** Calls the agent of this name, from a server: the API key must not reach a browser. */
export function agentClient<Agent = HostedAgent>(name: string, options: AgentClientOptions = {}): AgentClient<Agent> {
  if (!name) throw new AgentRunError('the agent needs its name from gregale.yaml');

  // Every call here can be repeated: a start carries a dedupe key.
  async function call(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<Response> {
    const key = options.apiKey ?? process.env.GREGALE_API_KEY;
    if (!key) throw new AgentRunError('calling an agent needs apiKey or GREGALE_API_KEY');
    const url = new URL(path, options.apiURL ?? process.env.GREGALE_API_URL ?? 'https://api.gregale.dev').href;
    for (let attempt = 1; ; attempt++) {
      const limit = AbortSignal.timeout(REQUEST_TIMEOUT_MS);
      let response: Response;
      try {
        response = await (options.fetch ?? fetch)(url, {
          method, redirect: 'error', signal: signal ? AbortSignal.any([signal, limit]) : limit,
          headers: { Authorization: `Bearer ${key}`, ...(body !== undefined && { 'Content-Type': 'application/json' }) },
          ...(body !== undefined && { body: JSON.stringify(body) }),
        });
      } catch (error) {
        signal?.throwIfAborted();
        if (attempt === ATTEMPTS) throw new AgentRunError(`Gregale cannot be reached: ${error instanceof Error ? error.message : String(error)}`);
        await delay(backoff(attempt), undefined, { signal });
        continue;
      }
      if (response.ok) return response;
      const refused = await refusal(response);
      if (attempt === ATTEMPTS || !(response.status === 429 || response.status >= 500)) throw refused;
      await delay(retryAfter(response) ?? backoff(attempt), undefined, { signal });
    }
  }

  const runPath = (runId: string) => `/v1/agent-runs/${encodeURIComponent(runId)}`;

  const client: AgentClient<Agent> = {
    async start(inputs, { prompt, dedupeKey, untrusted, continueFrom } = {}) {
      const run = (await (await call('POST', `/v1/agents/${encodeURIComponent(name)}/runs`, {
        inputs, prompt, dedupe_key: dedupeKey ?? randomUUID(), input_untrusted: untrusted || undefined, continue_from: continueFrom,
      })).json()) as Run;
      return { runId: run.id };
    },
    async result(runId, { signal } = {}) {
      for (let wait = POLL_MIN_MS; ; wait = Math.min(wait * 1.5, POLL_MAX_MS)) {
        const run = (await (await call('GET', runPath(runId), undefined, signal)).json()) as Run;
        if (run.finished_at) {
          if (run.state !== 'succeeded') throw runFailure(run);
          const outputs = (await (await call('GET', `${runPath(runId)}/outputs`, undefined, signal)).json()) as { result?: unknown };
          return { runId, output: outputs.result as AgentOutput<Agent> };
        }
        await delay(wait, undefined, { signal });
      }
    },
    async run(inputs, { signal, ...start } = {}) {
      signal?.throwIfAborted();
      const { runId } = await client.start(inputs, start);
      return client.result(runId, { signal });
    },
    async cancel(runId) {
      await call('DELETE', runPath(runId));
    },
  };
  return client;
}

function runFailure(run: Run): AgentRunError {
  const why = run.outcome?.message || run.outcome?.code;
  return new AgentRunError(`run ${run.id} ${run.state}${why ? `: ${why}` : ''}`, { runId: run.id, state: run.state, code: run.outcome?.code });
}

async function refusal(response: Response): Promise<AgentRunError> {
  let problem: { code?: unknown; detail?: unknown } = {};
  try {
    problem = ((await response.json()) ?? {}) as typeof problem;
  } catch {
    // Not a problem document.
  }
  const code = typeof problem.code === 'string' ? problem.code : undefined;
  const why = typeof problem.detail === 'string' ? problem.detail : code;
  return new AgentRunError(`Gregale refused the call with status ${response.status}${why ? `: ${why}` : ''}`, { status: response.status, code });
}

const backoff = (attempt: number) => Math.min(RETRY_BASE_MS * 2 ** (attempt - 1), RETRY_MAX_MS);

function retryAfter(response: Response): number | undefined {
  const seconds = Number(response.headers.get('retry-after') ?? NaN);
  return seconds > 0 ? Math.min(seconds * 1000, RETRY_MAX_MS) : undefined;
}
