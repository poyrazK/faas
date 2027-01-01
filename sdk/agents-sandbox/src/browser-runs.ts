// Browser runs in one call (ADR-20261223230500 §6): give a page a goal, and
// Gregale opens a browser session, runs the model loop on it through one of
// the account's Anthropic or OpenAI AI gateway integrations and closes it.

import type { SandboxApi } from './api.js';
import { DesktopRuns, runOf, type GregaleDesktopRun, type RunView, type RunWaitOptions } from './desktop-runs.js';

/** A login the run may type and never sees. */
export interface GregaleBrowserRunCredential {
  name: string;
  /** The sites whose pages take it, such as `login.example.com`. */
  hosts: string[];
  /** Where the value is: a secret group's key. */
  secret?: { group: string; key: string };
  /** The value itself, when it is in no secret group. */
  value?: string;
  /** The value is a TOTP seed: its current code is typed. */
  totp?: boolean;
}

/** What every browser run takes, whether it has a goal or repeats a recipe. */
export interface GregaleBrowserRunSession {
  /** Model turns the run may take, 1-100 (default 40, more for a long recipe). */
  maxSteps?: number;
  /** Start signed in from a saved browser profile. */
  browserProfile?: { name: string; mode?: 'read_write' | 'read_only' };
  credentials?: GregaleBrowserRunCredential[];
  record?: boolean;
  /** Sign the browser's requests as Gregale's, for sites that let known agents in (paid plans). */
  signedRequests?: boolean;
  lifetimeS?: number;
  labels?: Record<string, string>;
}

/** A run that works a page towards a goal. */
export interface GregaleBrowserGoalRunOptions extends GregaleBrowserRunSession {
  /** The page the run starts at. */
  startUrl: string;
  /** What the run is to get done on the site, in words. */
  goal: string;
  /** One of the account's Anthropic or OpenAI AI gateway integrations. */
  integrationId: string;
  model: string;
  /** What the model works from: page text (default) or screenshots. */
  view?: 'text' | 'screenshots';
  /** `ask` (default) has a person confirm steps that are hard to undo. */
  confirm?: 'ask' | 'never';
  /** The answer's JSON Schema; the run answers text without it. */
  schema?: Record<string, unknown>;
}

/**
 * A run that repeats a saved recipe without the model, which takes over when
 * a step no longer fits the page (ADR-20261226090000). The recipe has its own
 * page, goal, schema and rule.
 */
export interface GregaleBrowserRecipeRunOptions extends GregaleBrowserRunSession {
  recipe: string;
  /** A value for each of the recipe's inputs. */
  inputs?: Record<string, string>;
  /** End after the last step, with no answer and no model call. */
  skipAnswer?: boolean;
  /** Default: the saved run's. */
  integrationId?: string;
  /** Default: the saved run's. */
  model?: string;
}

export type GregaleBrowserRunOptions = GregaleBrowserGoalRunOptions | GregaleBrowserRecipeRunOptions;

function runWire(options: GregaleBrowserRunOptions): Record<string, unknown> {
  const own =
    'recipe' in options
      ? { recipe: options.recipe, inputs: options.inputs, skip_answer: options.skipAnswer }
      : { start_url: options.startUrl, goal: options.goal, view: options.view, confirm: options.confirm, schema: options.schema };
  return {
    ...own,
    integration_id: options.integrationId,
    model: options.model,
    max_steps: options.maxSteps,
    browser_profile: options.browserProfile,
    credentials: options.credentials?.map((c) => ({ use: 'type', ...c })),
    record: options.record,
    signed_requests: options.signedRequests,
    lifetime_s: options.lifetimeS,
    labels: options.labels,
  };
}

/** A saved run to repeat (ADR-20261226090000). */
export interface GregaleBrowserRecipe {
  name: string;
  revision: number;
  goal: string;
  startUrl?: string;
  integrationId: string;
  model: string;
  /** The inputs a run of it takes. */
  inputs: string[];
  stepCount: number;
  /** The typed credentials a run of it needs, by name. */
  credentials: string[];
  createdAt: string;
  updatedAt: string;
}

type RecipeView = {
  name: string;
  revision: number;
  goal: string;
  start_url?: string;
  integration_id: string;
  model: string;
  inputs: string[];
  step_count: number;
  credentials?: string[];
  created_at: string;
  updated_at: string;
};

function recipeOf(v: RecipeView): GregaleBrowserRecipe {
  return {
    name: v.name,
    revision: v.revision,
    goal: v.goal,
    ...(v.start_url ? { startUrl: v.start_url } : {}),
    integrationId: v.integration_id,
    model: v.model,
    inputs: v.inputs,
    stepCount: v.step_count,
    credentials: v.credentials ?? [],
    createdAt: v.created_at,
    updatedAt: v.updated_at,
  };
}

/** The account's browser recipes. */
export class BrowserRecipes {
  constructor(readonly api: SandboxApi) {}

  /**
   * Saves a succeeded run. `inputs` names the values that change from run to
   * run, each exactly as the saved run typed or opened it.
   */
  async save(
    name: string,
    run: Pick<GregaleDesktopRun, 'id' | 'sandboxId'>,
    options: { inputs?: Record<string, string>; replace?: boolean } = {},
  ): Promise<GregaleBrowserRecipe> {
    const json = { name, sandbox_id: run.sandboxId, run_id: run.id, inputs: options.inputs, replace: options.replace };
    return recipeOf(await this.api.control<RecipeView>('POST', '/v1/browser-recipes', { json }));
  }

  async list(): Promise<GregaleBrowserRecipe[]> {
    return (await this.api.control<{ recipes: RecipeView[] }>('GET', '/v1/browser-recipes')).recipes.map(recipeOf);
  }

  async delete(name: string): Promise<void> {
    await this.api.control('DELETE', `/v1/browser-recipes/${encodeURIComponent(name)}`);
  }
}

/** One browser run for each of a list of inputs (ADR-20261226110000). */
export interface GregaleBrowserBatch {
  id: string;
  /** `finished` once no run waits or is active. */
  state: 'active' | 'finished';
  /** The schedule that started it. */
  schedule?: string;
  /** `goalNotReached` counts the succeeded runs that did not reach their goal. */
  runs: { waiting: number; active: number; succeeded: number; failed: number; cancelled: number; goalNotReached: number };
  createdAt: string;
  /** Each run with its result; not in a list. */
  items: GregaleBrowserBatchItem[];
}

export interface GregaleBrowserBatchItem {
  /** Its place in the inputs, from 1. */
  n: number;
  inputs: Record<string, string>;
  state: 'waiting' | GregaleDesktopRun['state'];
  sandboxId?: string;
  runId?: string;
  answer?: string;
  data?: unknown;
  /** The run's own (GregaleDesktopRun.goalReached). */
  goalReached?: boolean;
  goalProblem?: string;
  error?: { code: string; detail: string };
}

type BatchView = {
  id: string;
  state: 'active' | 'finished';
  schedule?: string;
  runs: Omit<GregaleBrowserBatch['runs'], 'goalNotReached'> & { goal_not_reached?: number };
  created_at: string;
  next_after?: number;
  items?: {
    n: number;
    inputs: Record<string, string>;
    state: GregaleBrowserBatchItem['state'];
    sandbox_id?: string;
    run_id?: string;
    answer?: string;
    data?: unknown;
    goal_reached?: boolean;
    goal_problem?: string;
    error?: { code: string; detail: string };
  }[];
};

function batchOf(v: BatchView): GregaleBrowserBatch {
  const { goal_not_reached: goalNotReached = 0, ...runs } = v.runs;
  return {
    id: v.id,
    state: v.state,
    ...(v.schedule ? { schedule: v.schedule } : {}),
    runs: { ...runs, goalNotReached },
    createdAt: v.created_at,
    items: (v.items ?? []).map((i) => ({
      n: i.n,
      inputs: i.inputs,
      state: i.state,
      ...(i.sandbox_id ? { sandboxId: i.sandbox_id } : {}),
      ...(i.run_id ? { runId: i.run_id } : {}),
      ...(i.answer !== undefined ? { answer: i.answer } : {}),
      ...(i.data !== undefined ? { data: i.data } : {}),
      ...(i.goal_reached !== undefined ? { goalReached: i.goal_reached } : {}),
      ...(i.goal_problem ? { goalProblem: i.goal_problem } : {}),
      ...(i.error ? { error: i.error } : {}),
    })),
  };
}

/** Reads and cancels the account's batches of one kind of run. */
export class RunBatches {
  constructor(
    readonly api: SandboxApi,
    protected readonly path: string,
  ) {}

  protected async post(path: string, json?: unknown): Promise<GregaleBrowserBatch> {
    return batchOf(await this.api.control<BatchView>('POST', path, json === undefined ? {} : { json }));
  }

  /** The newest batches; `schedule` keeps the ones it started. */
  async list(options: { schedule?: string } = {}): Promise<GregaleBrowserBatch[]> {
    const query = { schedule: options.schedule };
    return (await this.api.control<{ batches: BatchView[] }>('GET', this.path, { query })).batches.map(batchOf);
  }

  /** A batch with all its items. */
  async get(id: string): Promise<GregaleBrowserBatch> {
    const path = `${this.path}/${encodeURIComponent(id)}`;
    let page = await this.api.control<BatchView>('GET', path);
    const items = page.items ?? [];
    while (page.next_after) {
      page = await this.api.control<BatchView>('GET', path, { query: { after: page.next_after } });
      items.push(...(page.items ?? []));
    }
    return batchOf({ ...page, items });
  }

  /** Cancels the waiting and active runs. */
  async cancel(id: string): Promise<GregaleBrowserBatch> {
    return this.post(`${this.path}/${encodeURIComponent(id)}/cancel`);
  }
}

/** The account's batches of browser runs. */
export class BrowserBatches extends RunBatches {
  constructor(api: SandboxApi) {
    super(api, '/v1/browser-run-batches');
  }

  /**
   * Starts a run for each object of `inputs`: the recipe's inputs or, without
   * one, `{{name}}` in the goal and startUrl. In startUrl write `{{name:path}}`
   * or `{{name:query}}`, which encode the value, unless it is the whole URL.
   */
  async create(run: GregaleBrowserRunOptions, inputs: Record<string, string>[]): Promise<GregaleBrowserBatch> {
    return this.post(this.path, { run: runWire(run), inputs });
  }
}

/** A browser run at set times (ADR-20261226110000 §2). */
export interface GregaleBrowserSchedule {
  name: string;
  cron: string;
  timezone: string;
  paused: boolean;
  nextRunAt?: string;
  /** Why the last due run did not start. */
  lastError?: string;
}

type ScheduleView = { name: string; cron: string; timezone: string; paused: boolean; next_run_at?: string; last_error?: string };

function scheduleOf(v: ScheduleView): GregaleBrowserSchedule {
  return {
    name: v.name,
    cron: v.cron,
    timezone: v.timezone,
    paused: v.paused,
    ...(v.next_run_at ? { nextRunAt: v.next_run_at } : {}),
    ...(v.last_error ? { lastError: v.last_error } : {}),
  };
}

/** When a schedule runs. */
export interface GregaleRunScheduleTimes {
  /** A five-field cron expression, such as `0 9 * * 1-5`. */
  cron: string;
  /** The IANA timezone of `cron` (default UTC). */
  timezone?: string;
  paused?: boolean;
}

/** Lists and deletes the account's schedules of one kind of run. */
export class RunSchedules {
  constructor(
    readonly api: SandboxApi,
    protected readonly path: string,
  ) {}

  protected async put(name: string, times: GregaleRunScheduleTimes, run: unknown): Promise<GregaleBrowserSchedule> {
    const json = { cron: times.cron, timezone: times.timezone, paused: times.paused, run };
    return scheduleOf(await this.api.control<ScheduleView>('PUT', `${this.path}/${encodeURIComponent(name)}`, { json }));
  }

  async list(): Promise<GregaleBrowserSchedule[]> {
    return (await this.api.control<{ schedules: ScheduleView[] }>('GET', this.path)).schedules.map(scheduleOf);
  }

  async delete(name: string): Promise<void> {
    await this.api.control('DELETE', `${this.path}/${encodeURIComponent(name)}`);
  }
}

/** The account's schedules of browser runs. */
export class BrowserSchedules extends RunSchedules {
  constructor(api: SandboxApi) {
    super(api, '/v1/browser-run-schedules');
  }

  /** Creates the schedule or replaces the one with this name. */
  async set(name: string, options: GregaleRunScheduleTimes & { run: GregaleBrowserRunOptions }): Promise<GregaleBrowserSchedule> {
    return this.put(name, options, runWire(options.run));
  }
}

/** The account's browser runs; GregaleSandboxClient wraps them. */
export class BrowserRuns {
  constructor(readonly api: SandboxApi) {}

  /** Saved runs to repeat without the model. */
  get recipes(): BrowserRecipes {
    return new BrowserRecipes(this.api);
  }

  /** A run for each of a list of inputs. */
  get batches(): BrowserBatches {
    return new BrowserBatches(this.api);
  }

  /** Runs at set times. */
  get schedules(): BrowserSchedules {
    return new BrowserSchedules(this.api);
  }

  /** Opens the session and queues the run. */
  async start(options: GregaleBrowserRunOptions): Promise<GregaleDesktopRun> {
    return runOf(await this.api.control<RunView>('POST', '/v1/browser-runs', { json: runWire(options) }));
  }

  /** The runs of one session, to read or cancel a run by the session it names. */
  of(run: Pick<GregaleDesktopRun, 'sandboxId'>): DesktopRuns {
    return new DesktopRuns(this.api, run.sandboxId);
  }

  /** Starts a run and waits for it to end, as DesktopRuns.run does. */
  async run(options: GregaleBrowserRunOptions & RunWaitOptions): Promise<GregaleDesktopRun> {
    const run = await this.start(options);
    return this.of(run).wait(run, options);
  }
}
