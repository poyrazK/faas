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

export interface GregaleBrowserRunOptions {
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
  /** Model turns the run may take, 1-100 (default 40). */
  maxSteps?: number;
  /** Start signed in from a saved browser profile. */
  browserProfile?: { name: string; mode?: 'read_write' | 'read_only' };
  credentials?: GregaleBrowserRunCredential[];
  record?: boolean;
  lifetimeS?: number;
  labels?: Record<string, string>;
}

/** The account's browser runs; GregaleSandboxClient wraps them. */
export class BrowserRuns {
  constructor(readonly api: SandboxApi) {}

  /** Opens the session and queues the run. */
  async start(options: GregaleBrowserRunOptions): Promise<GregaleDesktopRun> {
    const json = {
      start_url: options.startUrl,
      goal: options.goal,
      integration_id: options.integrationId,
      model: options.model,
      view: options.view,
      confirm: options.confirm,
      schema: options.schema,
      max_steps: options.maxSteps,
      browser_profile: options.browserProfile,
      credentials: options.credentials?.map((c) => ({ use: 'type', ...c })),
      record: options.record,
      lifetime_s: options.lifetimeS,
      labels: options.labels,
    };
    return runOf(await this.api.control<RunView>('POST', '/v1/browser-runs', { json }));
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
