// Hosted computer-use runs (ADR-20261215080439): give a desktop session a
// goal and Gregale runs the model loop through one of the account's
// Anthropic or OpenAI AI gateway integrations.

import type { SandboxApi } from './api.js';

export type GregaleDesktopRunState =
  | 'queued'
  | 'thinking'
  | 'acting'
  | 'waiting_for_person'
  | 'succeeded'
  | 'failed'
  | 'cancelled';

export interface GregaleDesktopRunOptions {
  /** What the run is to get done on the desktop, in words. */
  goal: string;
  /** One of the account's Anthropic or OpenAI AI gateway integrations. */
  integrationId: string;
  /** A model that takes the computer toolset, such as claude-sonnet-5-5. */
  model: string;
  /** The answer's JSON Schema; the run answers text without it. */
  schema?: Record<string, unknown>;
  /** Model turns the run may take, 1-100 (default 40). */
  maxSteps?: number;
}

export interface GregaleDesktopRunAction {
  member: string;
  input?: unknown;
  seq?: number;
  screenshotUrl?: string;
  error?: string;
}

export interface GregaleDesktopRun {
  id: string;
  sandboxId: string;
  state: GregaleDesktopRunState;
  goal: string;
  model: string;
  steps: number;
  maxSteps: number;
  /** The text answer of a succeeded run without a schema. */
  answer?: string;
  /** The answer of a succeeded run with a schema. */
  data?: unknown;
  /**
   * Whether the model said it reached the goal; absent when it did not say.
   * A `succeeded` run may have `false`, with the reason in goalProblem.
   */
  goalReached?: boolean;
  goalProblem?: string;
  error?: { code: string; detail: string };
  /** What a waiting run asks a person, and how to open the desktop. */
  help?: { reason: string; askedAt: string; watch: string };
  usage: { calls: number; inputTokens: number; outputTokens: number; cacheReadTokens: number };
  createdAt: string;
  finishedAt?: string;
  /** What a run that opened its own desktop left in /workspace/outputs; read one with `readFile`. */
  files?: GregaleDesktopRunFile[];
  /** How many files in that folder were not kept. */
  filesLeftOut?: number;
  /** Why no file could be saved. */
  filesError?: string;
  /** When the files' contents are deleted. */
  filesExpireAt?: string;
  trace?: { n: number; note?: string; actions: GregaleDesktopRunAction[] }[];
  /** How a browser run's repeat of a recipe went (ADR-20261226090000 §4). */
  recipe?: GregaleRunRecipe;
}

export interface GregaleDesktopRunFile {
  /** Its path in the output folder. */
  name: string;
  size: number;
  sha256: string;
}

export interface GregaleRunRecipe {
  name: string;
  revision: number;
  steps: number;
  state: 'replaying' | 'completed' | 'model_took_over' | 'interrupted';
  /** Where, from 1, and why the model took over. */
  stoppedAtStep?: number;
  reason?: string;
}

export type RunView = {
  id: string;
  sandbox_id: string;
  state: GregaleDesktopRunState;
  goal: string;
  model: string;
  steps: number;
  max_steps: number;
  answer?: string;
  data?: unknown;
  goal_reached?: boolean;
  goal_problem?: string;
  error?: { code: string; detail: string };
  help?: { reason: string; asked_at: string; watch: string };
  usage: { calls: number; input_tokens: number; output_tokens: number; cache_read_tokens: number };
  created_at: string;
  finished_at?: string;
  files?: GregaleDesktopRunFile[];
  files_left_out?: number;
  files_error?: string;
  files_expire_at?: string;
  trace?: { n: number; note?: string; actions: { member: string; input?: unknown; seq?: number; screenshot_url?: string; error?: string }[] }[];
  recipe?: { name: string; revision: number; steps: number; state: GregaleRunRecipe['state']; stopped_at_step?: number; reason?: string };
};

const ENDED = new Set<GregaleDesktopRunState>(['succeeded', 'failed', 'cancelled']);

/** Whether a run has ended. */
export function desktopRunEnded(run: GregaleDesktopRun): boolean {
  return ENDED.has(run.state);
}

export function runOf(v: RunView): GregaleDesktopRun {
  return {
    id: v.id,
    sandboxId: v.sandbox_id,
    state: v.state,
    goal: v.goal,
    model: v.model,
    steps: v.steps,
    maxSteps: v.max_steps,
    ...(v.answer !== undefined ? { answer: v.answer } : {}),
    ...(v.data !== undefined ? { data: v.data } : {}),
    ...(v.goal_reached !== undefined ? { goalReached: v.goal_reached } : {}),
    ...(v.goal_problem ? { goalProblem: v.goal_problem } : {}),
    ...(v.error ? { error: v.error } : {}),
    ...(v.help ? { help: { reason: v.help.reason, askedAt: v.help.asked_at, watch: v.help.watch } } : {}),
    usage: {
      calls: v.usage.calls,
      inputTokens: v.usage.input_tokens,
      outputTokens: v.usage.output_tokens,
      cacheReadTokens: v.usage.cache_read_tokens,
    },
    createdAt: v.created_at,
    ...(v.finished_at ? { finishedAt: v.finished_at } : {}),
    ...(v.files ? { files: v.files.map(({ name, size, sha256 }) => ({ name, size, sha256 })) } : {}),
    ...(v.files_left_out ? { filesLeftOut: v.files_left_out } : {}),
    ...(v.files_error ? { filesError: v.files_error } : {}),
    ...(v.files_expire_at ? { filesExpireAt: v.files_expire_at } : {}),
    ...(v.trace
      ? {
          trace: v.trace.map((s) => ({
            n: s.n,
            ...(s.note ? { note: s.note } : {}),
            actions: s.actions.map((a) => ({
              member: a.member,
              ...(a.input !== undefined ? { input: a.input } : {}),
              ...(a.seq ? { seq: a.seq } : {}),
              ...(a.screenshot_url ? { screenshotUrl: a.screenshot_url } : {}),
              ...(a.error ? { error: a.error } : {}),
            })),
          })),
        }
      : {}),
    ...(v.recipe
      ? {
          recipe: {
            name: v.recipe.name,
            revision: v.recipe.revision,
            steps: v.recipe.steps,
            state: v.recipe.state,
            ...(v.recipe.stopped_at_step ? { stoppedAtStep: v.recipe.stopped_at_step } : {}),
            ...(v.recipe.reason ? { reason: v.recipe.reason } : {}),
          },
        }
      : {}),
  };
}

/** How long to wait for a run, and what to call when it waits for a person. */
export interface RunWaitOptions {
  timeoutMs?: number;
  onWaiting?: (run: GregaleDesktopRun) => void;
}

/** The run calls of one session; GregaleSandboxSession wraps them. */
export class DesktopRuns {
  constructor(
    readonly api: SandboxApi,
    readonly sandboxId: string,
  ) {}

  #path(runId?: string): string {
    return `/v1/sandboxes/${this.sandboxId}/runs${runId ? `/${encodeURIComponent(runId)}` : ''}`;
  }

  async start(options: GregaleDesktopRunOptions): Promise<GregaleDesktopRun> {
    const json = { goal: options.goal, integration_id: options.integrationId, model: options.model, schema: options.schema, max_steps: options.maxSteps };
    return runOf(await this.api.control<RunView>('POST', this.#path(), { json }));
  }

  async get(runId: string, options: { waitSeconds?: number; since?: GregaleDesktopRunState; trace?: boolean } = {}): Promise<GregaleDesktopRun> {
    const query: Record<string, string | number | undefined> = {};
    if (options.waitSeconds) {
      query.wait = Math.min(Math.floor(options.waitSeconds), 30);
      if (options.since) query.state = options.since;
    }
    if (options.trace) query.steps = 1;
    return runOf(await this.api.control<RunView>('GET', this.#path(runId), { query }));
  }

  async list(): Promise<GregaleDesktopRun[]> {
    const out = await this.api.control<{ runs: RunView[] }>('GET', this.#path());
    return out.runs.map(runOf);
  }

  async cancel(runId: string): Promise<GregaleDesktopRun> {
    return runOf(await this.api.control<RunView>('POST', `${this.#path(runId)}/cancel`));
  }

  /** The contents of a file the run left (GregaleDesktopRun.files). */
  async readFile(runId: string, name: string): Promise<Uint8Array> {
    return this.api.controlBytes('GET', `${this.#path(runId)}/files/${name.split('/').map(encodeURIComponent).join('/')}`);
  }

  /**
   * Starts a run and waits for it to end. onWaiting is called each time the
   * run starts waiting for a person; timeoutMs bounds the whole wait.
   */
  async run(
    options: GregaleDesktopRunOptions & RunWaitOptions,
  ): Promise<GregaleDesktopRun> {
    return this.wait(await this.start(options), options);
  }

  /** Waits for a run of this session to end. */
  async wait(started: GregaleDesktopRun, options: RunWaitOptions = {}): Promise<GregaleDesktopRun> {
    let run = started;
    const deadline = Date.now() + (options.timeoutMs ?? 60 * 60_000);
    while (!desktopRunEnded(run)) {
      if (Date.now() > deadline) throw new Error(`run ${run.id} did not end in time; it is ${run.state}`);
      const next = await this.get(run.id, { waitSeconds: 25, since: run.state });
      if (next.state === 'waiting_for_person' && run.state !== 'waiting_for_person') options.onWaiting?.(next);
      run = next;
    }
    return run;
  }
}
