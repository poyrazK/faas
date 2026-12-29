// Desktop runs in one call (ADR-20261215080439 amendment 7): give a goal, and
// Gregale opens a desktop session, runs the computer-use loop on it through
// one of the account's Anthropic or OpenAI AI gateway integrations and closes it.

import type { SandboxApi } from './api.js';
import type { GregaleBrowserRunCredential } from './browser-runs.js';
import { DesktopRuns, runOf, type GregaleDesktopRun, type GregaleDesktopRunOptions, type RunView, type RunWaitOptions } from './desktop-runs.js';

export interface GregaleDesktopOneCallRunOptions extends GregaleDesktopRunOptions {
  /** The desktop's screen, such as `1280x800` (default 1024x768). */
  resolution?: string;
  /** Start from a saved desktop profile. */
  desktopProfile?: { name: string; mode?: 'read_write' | 'read_only' };
  /** `web` (default) or `none`. */
  network?: 'web' | 'none';
  /** Logins the run may type into web pages and never sees. */
  credentials?: GregaleBrowserRunCredential[];
  record?: boolean;
  lifetimeS?: number;
  labels?: Record<string, string>;
}

/** The account's one-call desktop runs; GregaleSandboxClient wraps them. */
export class DesktopOneCallRuns {
  constructor(readonly api: SandboxApi) {}

  /** Opens the session and queues the run. */
  async start(options: GregaleDesktopOneCallRunOptions): Promise<GregaleDesktopRun> {
    const json = {
      goal: options.goal,
      integration_id: options.integrationId,
      model: options.model,
      schema: options.schema,
      max_steps: options.maxSteps,
      resolution: options.resolution,
      desktop_profile: options.desktopProfile,
      network: options.network && { mode: options.network },
      credentials: options.credentials?.map((c) => ({ use: 'type', ...c })),
      record: options.record,
      lifetime_s: options.lifetimeS,
      labels: options.labels,
    };
    return runOf(await this.api.control<RunView>('POST', '/v1/desktop-runs', { json }));
  }

  /** The runs of one session, to read or cancel a run by the session it names. */
  of(run: Pick<GregaleDesktopRun, 'sandboxId'>): DesktopRuns {
    return new DesktopRuns(this.api, run.sandboxId);
  }

  /** The contents of a file the run left (GregaleDesktopRun.files), kept for 7 days. */
  async readFile(run: Pick<GregaleDesktopRun, 'id' | 'sandboxId'>, name: string): Promise<Uint8Array> {
    return this.of(run).readFile(run.id, name);
  }

  /** Starts a run and waits for it to end, as DesktopRuns.run does. */
  async run(options: GregaleDesktopOneCallRunOptions & RunWaitOptions): Promise<GregaleDesktopRun> {
    const run = await this.start(options);
    return this.of(run).wait(run, options);
  }
}
