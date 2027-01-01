// Desktop runs in one call (ADR-20261215080439 amendment 7): give a goal, and
// Gregale opens a desktop session, runs the computer-use loop on it through
// one of the account's Anthropic or OpenAI AI gateway integrations and closes it.

import { createHash } from 'node:crypto';

import { GregaleApiError, type SandboxApi } from './api.js';
import {
  RunBatches,
  RunSchedules,
  type GregaleBrowserBatch,
  type GregaleBrowserRunCredential,
  type GregaleBrowserSchedule,
  type GregaleRunScheduleTimes,
} from './browser-runs.js';
import { DesktopRuns, runOf, type GregaleDesktopRun, type GregaleDesktopRunOptions, type RunView, type RunWaitOptions } from './desktop-runs.js';
import { gzipped, tar } from './tar.js';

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
  /**
   * Files the goal is about, by their path in the desktop's /workspace. They
   * are uploaded as one workspace snapshot (ADR-20261215080439 amendment 9).
   */
  files?: Record<string, string | Uint8Array>;
  /** A workspace snapshot to start with instead, and which of its files to tell the model of. */
  snapshot?: { id: string; files?: string[] };
}

/** The waits for another upload of the same files to finish, about a minute together. */
const UPLOAD_RETRY_DELAYS_S = [1, 2, 4, 8, 16, 30];

/** Uploads files, unless the account still has a snapshot of the same ones. */
async function uploadFiles(api: SandboxApi, files: Record<string, string | Uint8Array>): Promise<string> {
  const encoder = new TextEncoder();
  const entries = Object.keys(files).sort().map((path) => {
    const data = files[path]!;
    return { type: 'file' as const, path, data: typeof data === 'string' ? encoder.encode(data) : data };
  });
  const body = gzipped(tar(entries));
  const sha256 = createHash('sha256').update(body).digest('hex');
  const query = { bytes: body.length, sha256 };
  const headers = { 'X-Content-SHA256': sha256 };
  for (let attempt = 0; ; attempt++) {
    try {
      return (await api.control<{ id: string }>('GET', '/v1/sandbox-snapshots/source/lookup', { query })).id;
    } catch (err) {
      if (!(err instanceof GregaleApiError) || err.status !== 404) throw err;
    }
    try {
      return (await api.control<{ id: string }>('POST', '/v1/sandbox-snapshots/source', { body, contentType: 'application/gzip', headers })).id;
    } catch (err) {
      const delay = UPLOAD_RETRY_DELAYS_S[attempt];
      if (!(err instanceof GregaleApiError) || err.code !== 'sandbox_not_ready' || delay === undefined) throw err;
      await new Promise((resolve) => setTimeout(resolve, delay * 1000));
    }
  }
}

/** The run as the API takes it, with its files uploaded. */
async function runWire(api: SandboxApi, options: GregaleDesktopOneCallRunOptions): Promise<Record<string, unknown>> {
  const names = Object.keys(options.files ?? {});
  if (names.length > 0 && options.snapshot) throw new Error('give files or snapshot, not both');
  const snapshot = names.length > 0 ? { id: await uploadFiles(api, options.files!), files: names } : options.snapshot;
  return {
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
    snapshot_id: snapshot?.id,
    files: snapshot?.files,
  };
}

/** The account's batches of desktop runs (ADR-20261215080439 amendment 10). */
export class DesktopRunBatches extends RunBatches {
  constructor(api: SandboxApi) {
    super(api, '/v1/desktop-run-batches');
  }

  /**
   * Starts a run for each object of `inputs`, whose values fill `{{name}}` in
   * the goal. Every run's desktop starts with the same files, so have the goal
   * name the one it is about: `Enter invoices/{{file}}`.
   */
  async create(run: GregaleDesktopOneCallRunOptions, inputs: Record<string, string>[]): Promise<GregaleBrowserBatch> {
    return this.post(this.path, { run: await runWire(this.api, run), inputs });
  }
}

/** The account's schedules of desktop runs (ADR-20261215080439 amendment 10). */
export class DesktopRunSchedules extends RunSchedules {
  constructor(api: SandboxApi) {
    super(api, '/v1/desktop-run-schedules');
  }

  /**
   * Creates the schedule or replaces the one with this name. Its files are
   * kept until 30 days on Pro and 90 on Scale after its next run.
   */
  async set(name: string, options: GregaleRunScheduleTimes & { run: GregaleDesktopOneCallRunOptions }): Promise<GregaleBrowserSchedule> {
    return this.put(name, options, await runWire(this.api, options.run));
  }
}

/** The account's one-call desktop runs; GregaleSandboxClient wraps them. */
export class DesktopOneCallRuns {
  constructor(readonly api: SandboxApi) {}

  /** A run for each of a list of inputs. */
  get batches(): DesktopRunBatches {
    return new DesktopRunBatches(this.api);
  }

  /** Runs at set times. */
  get schedules(): DesktopRunSchedules {
    return new DesktopRunSchedules(this.api);
  }

  /** Opens the session and queues the run. */
  async start(options: GregaleDesktopOneCallRunOptions): Promise<GregaleDesktopRun> {
    return runOf(await this.api.control<RunView>('POST', '/v1/desktop-runs', { json: await runWire(this.api, options) }));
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
