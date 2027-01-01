// Sandbox: an E2B-style handle on a Gregale sandbox session
// (ADR-20261027090013 §12). Written from E2B's public documentation; code
// moves by changing the import and the API key.

import { randomBytes } from 'node:crypto';
import { Api, toSandboxError, type ApiOptions } from './api.js';
import * as browser from './browser.js';
import { CodeInterpreter, type Context, type Execution, type RunCodeOpts } from './code.js';
import { Commands, Pty } from './commands.js';
import { Connection, PAUSED, sleep, type SandboxView } from './connection.js';
import { InvalidArgumentError, NotFoundError, SandboxError, SandboxNotFoundError, TimeoutError, UnsupportedError } from './errors.js';
import { syncWorkspace, type SyncOpts, type SyncResult } from './sync.js';
import { runSynced, type RunSyncedOpts, type RunSyncedResult } from './syncrun.js';
import { watchWorkspace, type SyncWatch, type SyncWatchOpts } from './syncwatch.js';
import { transfer, type TransferOpts, type TransferResult } from './transfer.js';
import { Filesystem, WORKSPACE, workspaceRelative } from './filesystem.js';
import { ensureTemplate, TemplateBuilder } from './template.js';
import { controlCall, deleted } from './volume.js';

/** The harness presets a template name may be. */
const PRESETS = new Set(['codex', 'opencode', 'claude-code', 'code-interpreter', 'desktop']);
/** Template names E2B code commonly passes for the stock image. */
const DEFAULT_TEMPLATES = new Set(['base', 'default']);

/**
 * How getOrCreate says its session is still being set up (ADR-20261224200000
 * amendment 2): the label holds a value of that call's own, and the file gets
 * it once the setup is done. All the SDKs use the same two.
 */
const SETUP_LABEL = 'gregale-workspace';
const SETUP_FILE = `${WORKSPACE}/.gregale-workspace`;

/** A browser session's viewport (ADR-20261205144118 §1). */
export type Viewport = {
  width: number;
  height: number;
  /** Device pixel ratio; 1 when omitted. */
  scale?: number;
  /** A mobile layout with touch. */
  mobile?: boolean;
};

/** Where a browser session's pages are (ADR-20261204171327 §1). */
export type Geolocation = {
  latitude: number;
  longitude: number;
  /** Metres; 100 when omitted. */
  accuracy?: number;
};

export type ConnectionOpts = ApiOptions & { requestTimeoutMs?: number; signal?: AbortSignal };

/**
 * One MCP server of your own (SandboxOpts.mcp). The sandbox sees each tool as
 * `<name>__<tool>`, and no tool that is not listed.
 */
export interface McpServer {
  /** 1 to 24 lowercase letters, digits and hyphens. */
  name: string;
  /** The ID of the outbound integration that holds the origin and credential. */
  integration: string;
  /** The server's path on that origin, such as /mcp. */
  path: string;
  tools: string[];
}

export type SandboxOpts = ConnectionOpts & {
  /**
   * Gregale only: names the session among the account's open ones (1-63
   * lowercase letters, digits and inner hyphens). A taken name is refused;
   * Sandbox.getOrCreate returns the session that has it instead.
   */
  name?: string;
  /**
   * A preset (codex, opencode, claude-code, code-interpreter for runCode),
   * "base" for the default preset,
   * or the name of a template built with `gregale sandbox template publish`.
   */
  template?: string;
  /**
   * Gregale only: boot an OCI image in place of a template. Its first pull can
   * take minutes, so raise `readyTimeoutMs`.
   */
  image?: string;
  /** Gregale only: domain rules for the `web` network, in force from the start. */
  allow?: string[];
  deny?: string[];
  /** Labels on the session. */
  metadata?: Record<string, string>;
  /**
   * Environment for every command in the session. It is set in the session
   * (PUT …/env) once it runs, so a later Sandbox.connect sees it too.
   */
  envs?: Record<string, string>;
  /** Idle time before the session freezes, in ms (Gregale: idle_timeout_s). */
  timeoutMs?: number;
  /** true asks for the web network mode; false for none. Default: registries. */
  allowInternetAccess?: boolean;
  // Gregale options.
  /** none, registries (the default) or web. Overrides allowInternetAccess. */
  network?: 'none' | 'registries' | 'web';
  /**
   * The account's egress proxy a web session leaves through, by name
   * (gregale sandbox browser proxies). Implies network web.
   */
  egressProxy?: string;
  /**
   * Brokered credentials (ADR-20261208174206): the session sees a
   * placeholder in each env variable, and the egress gateway swaps the
   * value in only on HTTPS requests to the credential's hosts. Implies
   * network web unless network is registries.
   */
  credentials?: (SandboxCredential | TypedCredential)[];
  /** VM memory, a multiple of 512 within the plan's limit. */
  ramMb?: number;
  /** The session's lifetime in ms, within the plan's limit. */
  lifetimeMs?: number;
  /** Ports to expose at create, so getHost(port) answers at once. */
  ports?: number[];
  /** Visibility of exposed ports; private (behind a preview token) by default. */
  portVisibility?: 'private' | 'public';
  /** Start from a snapshot: createSnapshot's id, which also goes as the template. */
  snapshotId?: string;
  /**
   * Gregale only: folders saved with snapshotFolder, each unpacked into this
   * session as its own writable copy before create returns.
   */
  folders?: FolderMount[];
  /**
   * Gregale only: start from a checkpoint's memory and disk
   * (createCheckpoint). The checkpoint fixes the session's shape, so a
   * template is not sent with it.
   */
  checkpoint?: string;
  /**
   * Gregale only: named volumes to attach (ADR-20261209094558 §2). One
   * session writes a volume at a time; any number read a stored version.
   */
  volumes?: VolumeAttach[];
  /** How long create and connect wait for the VM; 120 s by default. */
  readyTimeoutMs?: number;
  /**
   * persistent keeps the session's memory and /workspace volume across
   * pauses (pause(), connect() resumes); ephemeral (the default) ends with
   * its lifetime. A persistent session has no lifetimeMs.
   */
  kind?: 'ephemeral' | 'persistent';
  /** A persistent session's /workspace volume in GB, within the plan. */
  volumeGb?: number;
  /** A persistent session's vCPUs, within the plan. */
  vcpu?: number;
  /**
   * lifecycle.pausedRetentionMs: how long a persistent session stays paused
   * before it is deleted, 1 hour to 100 years in whole seconds; null keeps it
   * until it is killed. Left out, the plan's 7, 30 or 90 days apply
   * (ADR-20261227171500).
   */
  lifecycle?: { pausedRetentionMs?: number | null };
  /** A desktop's screen, [width, height] (template "desktop"; Desktop.create). */
  resolution?: [number, number];
  /**
   * Record a desktop's screen (Desktop.create): frames when it changes,
   * paused while anyone holds the interactive view, and a timeline of
   * windows and actions, kept for the plan's retention days.
   */
  record?: boolean;
  /**
   * Boot with Docker Engine running, so docker build and docker run work in
   * the session (ADR-20261207161113). A session left at its default RAM is
   * raised to 1024 MB; a smaller ramMb is refused.
   */
  docker?: boolean;
  /**
   * With docker: pull private images with a project's stored registry
   * credentials (`gregale registry set --project`). The session sees
   * placeholders the egress proxy swaps on the registry's hosts, never the
   * password. The key needs the registry_credentials:read scope.
   */
  registryCredentials?: { project: string; registries: string[] };
  /**
   * MCP servers of your own that code in the sandbox may call at
   * getMcpUrl() (ADR-20261231093237). Each one names the outbound integration that
   * holds its address and credential, which never enters the sandbox, and the
   * tools to offer. E2B's catalogue of ready-made servers is not available.
   */
  mcp?: { servers: McpServer[]; callsPerDay?: number };
  /**
   * The most desktop or browser actions the session runs, below the plan's
   * SandboxBrowserActionsMax; the plan's when omitted.
   */
  maxActions?: number;
  /**
   * The browser's or desktop's language, a BCP 47 tag such as de-DE; the
   * egress proxy's country's, else en-US, when omitted.
   */
  locale?: string;
  /**
   * The browser's or desktop's IANA timezone such as Europe/Berlin; the
   * egress proxy's country's, else UTC, when omitted.
   */
  timezone?: string;
  /** Where a browser session's pages are, when they ask. */
  geolocation?: Geolocation;
  /**
   * The device a browser session renders as: a preset such as iphone-15 or
   * pixel-8 (`gregale sandbox browser devices list`); 1280x800 desktop when
   * omitted. Exclusive with viewport.
   */
  device?: string;
  /** A browser session's explicit viewport, in place of device. */
  viewport?: Viewport;
  /** The browser's user agent, over the device's; {chrome} is its version. */
  userAgent?: string;
  /**
   * Gregale only: boot with the headless browser running (ADR-20261201180101);
   * `sandbox.browser()` connects to it and the browser* calls drive it. Give
   * the session at least 1024 MB and `network: 'web'` for pages on the web.
   */
  browser?: boolean;
  /** A saved browser profile the browser starts with (and, read_write, saves back to). Needs `browser`. */
  browserProfile?: { name: string; mode?: 'read_write' | 'read_only'; org?: string };
  /** Keep response bodies for `browserNetworkBody` (ADR-20261206083500). Needs `browser`. */
  captureBodies?: boolean;
  /** Let agents type into payment providers' frames; without it they only read them (ADR-20261128180713 §4). Needs `browser`. */
  allowPaymentFrames?: boolean;
  /**
   * How the browser answers pages' JavaScript dialogs (ADR-20261206152828
   * §2): OK on alerts and Cancel on questions when omitted; a Playwright
   * script that answers its own wants `leave`. Needs `browser`.
   */
  dialogs?: 'accept' | 'dismiss' | 'leave';
  /** Request rules from the browser's first page, as `setBrowserRequestRules` takes them (ADR-20261214102716). Needs `browser`. */
  requestRules?: Record<string, unknown>[];
  /** Resource types the browser never loads, such as image or font. Needs `browser`. */
  blockResourceTypes?: string[];
  /** Logins (a Playwright storageState) loaded once the browser runs, on top of a profile's (ADR-20261206194509). Needs `browser`. */
  storageState?: Record<string, unknown> | string | Uint8Array;
};

/**
 * How a pause keeps the session. mode 'full' (the default) keeps memory and
 * files; 'filesystem' keeps the files alone, so processes start again on
 * resume. keepMemory is E2B's older spelling; passing both is an error.
 */
export type PauseOpts = { mode?: 'full' | 'filesystem'; /** @deprecated Use mode. */ keepMemory?: boolean; signal?: AbortSignal };

function pauseMode(opts: PauseOpts): 'full' | 'filesystem' | undefined {
  if (opts.mode !== undefined && opts.keepMemory !== undefined) throw new InvalidArgumentError('pass mode or keepMemory, not both');
  const mode = opts.mode ?? (opts.keepMemory === undefined ? undefined : opts.keepMemory ? 'full' : 'filesystem');
  if (mode !== undefined && mode !== 'full' && mode !== 'filesystem') throw new InvalidArgumentError('mode must be "full" or "filesystem"');
  return mode;
}

export type ForkOpts = ConnectionOpts & Pick<SandboxOpts, 'portVisibility' | 'readyTimeoutMs'> & {
  /**
   * A name the account's other open sessions do not have: the fork's own,
   * or with several forks name-1, name-2 and so on. If one is taken, no
   * fork starts.
   */
  name?: string;
  /** The forks' kind; ephemeral by default. */
  kind?: 'ephemeral' | 'persistent';
  /** Labels on the forks; the source's by default. */
  metadata?: Record<string, string>;
};

export type SandboxConnectOpts = ConnectionOpts &
  Pick<SandboxOpts, 'envs' | 'portVisibility' | 'readyTimeoutMs'> & {
    /**
     * Gregale only: a paused session whose named volume's newer copy was
     * lost with its node resumes from the volume's newest stored version,
     * without its memory, losing what it wrote since. Without it that
     * resume throws VolumeVersionBehindError (ADR-20261209094558
     * amendment 1).
     */
    acceptOlderVolumeVersions?: boolean;
  };

export type SandboxState = 'running' | 'paused';

/** One sampling interval of a running session (E2B's SandboxMetrics). */
export type SandboxMetrics = {
  timestamp: Date;
  /** CPU time used as a share of the session's vCPUs; 100 = all busy. */
  cpuUsedPct: number;
  cpuCount: number;
  /** Private memory in bytes. */
  memUsed: number;
  memTotal: number;
  /** /workspace's filesystem at the guest's last answer; 0 before one. */
  diskUsed: number;
  diskTotal: number;
};

/** Gregale's live stats view (ADR-20261214155209 §2). */
type StatsView = {
  vcpus: number;
  memory_limit_mb: number;
  history: { at: string; cpu_percent: number; memory_bytes: number }[];
  disk?: { used_bytes: number; total_bytes: number };
};

export type SandboxInfo = {
  sandboxId: string;
  templateId: string;
  metadata: Record<string, string>;
  startedAt: Date;
  endAt: Date;
  state: SandboxState;
  cpuCount: number;
  memoryMB: number;
  /** Gregale only: the session's name, when it has one. */
  name?: string;
};

export type SandboxListOpts = ApiOptions & { query?: { metadata?: Record<string, string>; state?: SandboxState[] }; limit?: number };

type PortView = { port: number; url: string; preview_token?: string; tcp_address?: string; allowed_ips?: string[] };

function info(view: SandboxView): SandboxInfo {
  return {
    sandboxId: view.id,
    templateId: view.template ?? view.preset,
    metadata: view.labels ?? {},
    startedAt: new Date(view.created_at),
    endAt: new Date(view.expires_at),
    state: view.state === 'frozen' || PAUSED.has(view.state) ? 'paused' : 'running',
    cpuCount: view.vcpu || Math.max(1, Math.round(view.ram_mb / 1024)),
    memoryMB: view.ram_mb,
    name: view.name || undefined,
  };
}

/** Asks for a paused persistent session's resume; waitReady then waits for it, or throws if it is refused. */
async function resumeIfPaused(conn: Connection, signal?: AbortSignal, acceptOlderVolumeVersions = false): Promise<void> {
  const view = await conn.read({ signal });
  if (view.state !== 'paused' && view.state !== 'pausing') return;
  conn.resumeAsked = true;
  await conn.control('POST', '/resume', { signal, json: acceptOlderVolumeVersions ? { accept_older_volume_versions: true } : {} });
}

/** Pages of the account's live sessions, newest first. */
export class SandboxPaginator {
  readonly #api: Api;
  readonly #opts: SandboxListOpts;
  #before?: string;
  #done = false;

  constructor(opts: SandboxListOpts = {}) {
    this.#api = new Api(opts);
    this.#opts = opts;
  }

  get hasNext(): boolean {
    return !this.#done;
  }

  async nextItems(): Promise<SandboxInfo[]> {
    if (this.#done) return [];
    const query: Record<string, string | number | undefined> = { limit: this.#opts.limit ?? 100, before: this.#before };
    const states = this.#opts.query?.state;
    // A paused session is frozen or paused (persistent): filtered here.
    if (states?.length === 1 && states[0] === 'running') query.state = 'ready';
    for (const [k, v] of Object.entries(this.#opts.query?.metadata ?? {})) query.selector = `${query.selector ? `${query.selector},` : ''}${k}=${v}`;
    let page: { items: SandboxView[]; next_before?: string };
    try {
      page = await this.#api.control('GET', '/v1/sandboxes', { query });
    } catch (err) {
      throw toSandboxError(err, 'Sandbox.list');
    }
    this.#before = page.next_before;
    this.#done = !page.next_before;
    return page.items
      .filter((v) => (v.state === 'ready' || v.state === 'frozen' || v.state === 'starting' || v.state === 'queued' || PAUSED.has(v.state)) && !v.close_requested_at)
      .map(info)
      .filter((i) => !states || states.length === 0 || states.includes(i.state));
  }
}

export class Sandbox {
  readonly sandboxId: string;
  readonly files: Filesystem;
  readonly commands: Commands;
  readonly pty: Pty;
  readonly #code: CodeInterpreter;
  readonly #conn: Connection;
  readonly #portVisibility: 'private' | 'public';
  readonly #ports = new Map<number, PortView>();

  /** Use Sandbox.create or Sandbox.connect. */
  constructor(conn: Connection, portVisibility: 'private' | 'public' = 'private') {
    this.#conn = conn;
    this.sandboxId = conn.sandboxId;
    this.files = new Filesystem(conn);
    this.commands = new Commands(conn);
    this.pty = new Pty(this.commands);
    this.#code = new CodeInterpreter(conn);
    this.#portVisibility = portVisibility;
  }

  /**
   * Gregale only: keeps localDir and a directory of the workspace in step,
   * sending only what changed each way since the last sync
   * (ADR-20261218140941). A path changed on both sides stops the sync and is
   * returned in conflicts (applied: false) unless onConflict says which to
   * keep.
   */
  async sync(localDir: string, opts?: SyncOpts): Promise<SyncResult> {
    return syncWorkspace(this.#conn, localDir, opts);
  }

  /**
   * Gregale only: syncs localDir, runs cmd in the synced directory (cwd by
   * default) as commands.run does, and syncs again to bring back the files it
   * changed. Nothing runs when the first sync is not applied. A non-zero exit
   * is returned in command, not thrown.
   */
  async runSynced(localDir: string, cmd: string | string[], opts?: RunSyncedOpts): Promise<RunSyncedResult> {
    return runSynced(this.#conn, this.commands, localDir, cmd, opts);
  }

  /**
   * Gregale only: syncs localDir as sync does, then again whenever either
   * side changes, until stop() or the session ends. Watching does not keep
   * the session awake; a local change resumes a paused one.
   */
  async syncWatch(localDir: string, opts?: SyncWatchOpts): Promise<SyncWatch> {
    return watchWorkspace(this.#conn, localDir, opts);
  }

  /**
   * Gregale only: brings this sandbox's file changes into target, such as a
   * fork's work back into the sandbox it was forked from
   * (ADR-20261218140941). Only files that changed here since the two last had
   * the same files are written or deleted. A path changed in both stops it
   * and is returned in conflicts (applied: false) unless onConflict says
   * whose to take.
   */
  async transferTo(target: Sandbox, opts?: TransferOpts): Promise<TransferResult> {
    return transfer(this.#conn, target.#conn, opts);
  }

  /**
   * Creates a session and waits until it runs. A Template() is built the
   * first time its content is used and reused after that.
   */
  static async create<S extends typeof Sandbox>(this: S, opts?: SandboxOpts): Promise<InstanceType<S>>;
  static async create<S extends typeof Sandbox>(this: S, template: string | TemplateBuilder, opts?: SandboxOpts): Promise<InstanceType<S>>;
  static async create<S extends typeof Sandbox>(this: S, a?: string | TemplateBuilder | SandboxOpts, b?: SandboxOpts): Promise<InstanceType<S>> {
    return (await Sandbox.#open(this, await sandboxOpts(a, b), false)) as InstanceType<S>;
  }

  /**
   * Gregale only: the account's open session named `name`, or a new one with
   * these options when there is none. Two calls at once get the same session.
   * The options shape only a new session: an open one is returned as it is,
   * resumed first when it is paused.
   *
   * A session another getOrCreate is still setting up (envs, folders, ports,
   * storageState) is returned once that is done. If it is not within
   * readyTimeoutMs, or that call failed, this one throws. A new session with
   * any of those gets the label gregale-workspace and the file
   * /workspace/.gregale-workspace for that.
   */
  static async getOrCreate<S extends typeof Sandbox>(this: S, name: string, opts?: SandboxOpts): Promise<InstanceType<S>>;
  static async getOrCreate<S extends typeof Sandbox>(this: S, name: string, template: string | TemplateBuilder, opts?: SandboxOpts): Promise<InstanceType<S>>;
  static async getOrCreate<S extends typeof Sandbox>(this: S, name: string, a?: string | TemplateBuilder | SandboxOpts, b?: SandboxOpts): Promise<InstanceType<S>> {
    if (!name) throw new InvalidArgumentError('getOrCreate needs a name');
    return (await Sandbox.#open(this, { ...(await sandboxOpts(a, b)), name }, true)) as InstanceType<S>;
  }

  static async #open(cls: typeof Sandbox, opts: SandboxOpts, getOrCreate: boolean): Promise<Sandbox> {
    const setsUp = Object.keys(opts.envs ?? {}).length > 0 || !!opts.folders?.length || !!opts.ports?.length || opts.storageState !== undefined;
    const setup = getOrCreate && setsUp ? randomBytes(8).toString('hex') : undefined;
    const body = createBody(opts);
    if (setup) {
      // A checkpoint's own labels apply only when the request has none.
      const labels = opts.metadata ?? (opts.checkpoint ? (await Sandbox.getCheckpoint(opts.checkpoint, opts)).labels : undefined);
      body.labels = { ...labels, [SETUP_LABEL]: setup };
    }
    const api = new Api(opts);
    let view: SandboxView;
    try {
      view = await api.control<SandboxView>('POST', '/v1/sandboxes', {
        json: { ...body, get_or_create: getOrCreate || undefined },
        signal: opts.signal,
        timeoutMs: opts.requestTimeoutMs,
      });
    } catch (err) {
      throw toSandboxError(err, getOrCreate ? 'Sandbox.getOrCreate' : 'Sandbox.create');
    }
    const conn = new Connection({ api, sandboxId: view.id, readyTimeoutMs: opts.readyTimeoutMs });
    const sandbox = new cls(conn, opts.portVisibility);
    if (view.reused) {
      // Someone else's work may be in it: a failure here never closes it.
      await resumeIfPaused(conn, opts.signal);
      await conn.waitReady({ signal: opts.signal });
      const pending = view.labels?.[SETUP_LABEL];
      if (pending) await sandbox.#waitForSetup(pending, opts.signal);
      await sandbox.#loadPorts();
      return sandbox;
    }
    try {
      await sandbox.#start(opts);
      if (setup) await sandbox.files.write(SETUP_FILE, setup, { signal: opts.signal });
    } catch (err) {
      // With nothing to set up, another getOrCreate may already work in it.
      // Otherwise the others are still waiting, and a half-made session under
      // the name would only make them wait in vain.
      if (setup || !getOrCreate) await sandbox.kill().catch(() => undefined);
      throw err;
    }
    return sandbox;
  }

  /** Waits until the getOrCreate that started the session has set it up. */
  async #waitForSetup(setup: string, signal?: AbortSignal): Promise<void> {
    const deadline = Date.now() + this.#conn.readyTimeoutMs;
    for (let delay = 250; ; delay = Math.min(delay * 2, 2_000)) {
      try {
        if ((await this.files.read(SETUP_FILE, { signal })) === setup) return;
      } catch (err) {
        if (!(err instanceof NotFoundError)) throw err;
      }
      if (Date.now() >= deadline) {
        throw new TimeoutError(
          `sandbox ${this.sandboxId} is still being set up by the getOrCreate that started it, or that call stopped partway: close it to start again, or use it as it is with Sandbox.connect`,
        );
      }
      await sleep(delay);
      // Throws once the call that started it has given up and closed it.
      await this.#conn.waitReady({ signal });
    }
  }

  /**
   * Gregale only: creates `count` sessions alike in one request and waits
   * until they all run. The batch is admitted whole or not at all, so a plan
   * cap reached partway starts none; if one session then fails to start,
   * every session of the batch is closed and the error is thrown. A `name`
   * names them name-1, name-2 and so on.
   */
  static async createMany<S extends typeof Sandbox>(this: S, count: number, opts?: SandboxOpts): Promise<InstanceType<S>[]>;
  static async createMany<S extends typeof Sandbox>(this: S, count: number, template: string | TemplateBuilder, opts?: SandboxOpts): Promise<InstanceType<S>[]>;
  static async createMany<S extends typeof Sandbox>(this: S, count: number, a?: string | TemplateBuilder | SandboxOpts, b?: SandboxOpts): Promise<InstanceType<S>[]> {
    if (!Number.isInteger(count) || count < 1) throw new InvalidArgumentError('count must be a whole number of at least 1');
    const opts = await sandboxOpts(a, b);
    const api = new Api(opts);
    let views: SandboxView[];
    try {
      const page = await api.control<{ sandboxes: SandboxView[] }>('POST', '/v1/sandboxes:batch_create', {
        json: { ...createBody(opts), count },
        signal: opts.signal,
        timeoutMs: opts.requestTimeoutMs,
      });
      views = page.sandboxes;
    } catch (err) {
      throw toSandboxError(err, 'Sandbox.createMany');
    }
    const sandboxes = views.map(
      (view) => new this(new Connection({ api, sandboxId: view.id, readyTimeoutMs: opts.readyTimeoutMs }), opts.portVisibility) as InstanceType<S>,
    );
    const started = await Promise.allSettled(sandboxes.map((s) => s.#start(opts)));
    const failed = started.find((r): r is PromiseRejectedResult => r.status === 'rejected');
    if (failed) {
      await Promise.all(sandboxes.map((s) => s.kill().catch(() => undefined)));
      throw failed.reason;
    }
    return sandboxes;
  }

  /** Waits until a new session runs, then sets its envs and exposes its ports. */
  async #start(opts: SandboxOpts): Promise<void> {
    await this.#conn.waitReady({ signal: opts.signal });
    if (opts.envs && Object.keys(opts.envs).length > 0) await this.setEnvs(opts.envs, { signal: opts.signal });
    for (const f of opts.folders ?? []) await this.mountFolder(f.snapshotId, f.path, { signal: opts.signal });
    for (const port of opts.ports ?? []) await this.exposePort(port);
    if (opts.storageState !== undefined) await this.browserLoadStorageState(opts.storageState);
  }

  /**
   * Connects to a live session; its token is re-minted with your API key. A
   * paused persistent session is resumed first, as E2B's connect does.
   */
  static async connect<S extends typeof Sandbox>(this: S, sandboxId: string, opts: SandboxConnectOpts = {}): Promise<InstanceType<S>> {
    if (!/^[0-9a-f-]{36}$/.test(sandboxId)) throw new InvalidArgumentError(`"${sandboxId}" is not a Gregale sandbox ID`);
    const conn = new Connection({ api: new Api(opts), sandboxId, envs: opts.envs, readyTimeoutMs: opts.readyTimeoutMs });
    await resumeIfPaused(conn, opts.signal, opts.acceptOlderVolumeVersions);
    await conn.waitReady({ signal: opts.signal });
    const sandbox = new this(conn, opts.portVisibility) as InstanceType<S>;
    await sandbox.#loadPorts();
    return sandbox;
  }

  static list(opts?: SandboxListOpts): SandboxPaginator {
    return new SandboxPaginator(opts);
  }

  /** Closes a session by ID; false when there is none. */
  static async kill(sandboxId: string, opts: ConnectionOpts = {}): Promise<boolean> {
    const conn = new Connection({ api: new Api(opts), sandboxId });
    return await new Sandbox(conn).kill();
  }

  static async getInfo(sandboxId: string, opts: ConnectionOpts = {}): Promise<SandboxInfo> {
    return info(await new Connection({ api: new Api(opts), sandboxId }).read({ signal: opts.signal }));
  }

  /** Pauses a persistent session by ID; false when it was already paused. */
  static async betaPause(sandboxId: string, opts: ConnectionOpts & PauseOpts = {}): Promise<boolean> {
    return await new Sandbox(new Connection({ api: new Api(opts), sandboxId })).pause(opts);
  }

  static async pause(sandboxId: string, opts: ConnectionOpts & PauseOpts = {}): Promise<boolean> {
    return await Sandbox.betaPause(sandboxId, opts);
  }

  static async setTimeout(sandboxId: string, timeoutMs: number, opts: ConnectionOpts = {}): Promise<void> {
    await new Sandbox(new Connection({ api: new Api(opts), sandboxId })).setTimeout(timeoutMs);
  }

  /** Sets a persistent session's paused retention by ID; see the instance method. */
  static async setPausedRetention(sandboxId: string, pausedRetentionMs: number | null, opts: ConnectionOpts = {}): Promise<void> {
    await new Sandbox(new Connection({ api: new Api(opts), sandboxId })).setPausedRetention(pausedRetentionMs);
  }

  /** Waits until the session runs, resuming it first if it is paused. */
  async connect(opts: { acceptOlderVolumeVersions?: boolean } = {}): Promise<this> {
    await resumeIfPaused(this.#conn, undefined, opts.acceptOlderVolumeVersions);
    await this.#conn.waitReady();
    return this;
  }

  async isRunning(): Promise<boolean> {
    try {
      const view = await this.#conn.read();
      return (view.state === 'ready' || view.state === 'frozen' || view.state === 'starting' || view.state === 'queued') && !view.close_requested_at;
    } catch (err) {
      if (err instanceof NotFoundError) return false;
      throw err;
    }
  }

  async getInfo(): Promise<SandboxInfo> {
    return info(await this.#conn.read());
  }

  /** Changes the idle time before the session freezes. */
  async setTimeout(timeoutMs: number): Promise<void> {
    await this.#conn.control('PATCH', '', { json: { idle_timeout_s: Math.ceil(timeoutMs / 1000) } });
  }

  /**
   * Sets how long a persistent session stays paused before it is deleted: 1
   * hour to 100 years, in milliseconds. null keeps it until it is killed, as
   * in E2B (100 years here). A paused session's clock starts again from this
   * call; a running one takes it at its next pause.
   */
  async setPausedRetention(pausedRetentionMs: number | null): Promise<void> {
    await this.#conn.control('PATCH', '', { json: { paused_retention_s: pausedRetentionS(pausedRetentionMs) } });
  }

  /**
   * Gregale only: moves the session's end to `lifetimeMs` after its start,
   * within the plan's longest. A persistent session has no lifetime.
   */
  async setLifetime(lifetimeMs: number): Promise<void> {
    await this.#conn.control('PATCH', '', { json: { lifetime_s: Math.ceil(lifetimeMs / 1000) } });
  }

  /**
   * Gregale only: changes the session's domain rules or brokered credentials
   * while it lives (ADR-20261210094342). allow and deny replace the
   * session's rules whole when either is given; credentials replace its
   * credentials whole, and [] removes them. What is not given is kept. A
   * running session applies the change before this resolves, cutting
   * connections to addresses it no longer allows; a paused one takes it
   * when it resumes.
   */
  async updateNetwork(
    update: { allow?: string[]; deny?: string[]; credentials?: SandboxCredential[] },
    opts: { signal?: AbortSignal } = {},
  ): Promise<SandboxNetworkUpdate> {
    const json: Record<string, unknown> = {};
    if (update.allow !== undefined || update.deny !== undefined) json.network = { allow: update.allow ?? [], deny: update.deny ?? [] };
    if (update.credentials !== undefined) json.credentials = update.credentials;
    if (Object.keys(json).length === 0) throw new InvalidArgumentError('give allow, deny or credentials');
    // The control plane waits up to 20 s for the session to apply it.
    return this.#conn.control<SandboxNetworkUpdate>('PATCH', '/network', { json, signal: opts.signal, timeoutMs: 30_000 });
  }

  /**
   * Gregale only: replaces the session's environment, which every later
   * command gets under its own envs. It is kept in the session's memory, not
   * stored; an empty object clears it. Answers the names now set.
   */
  /**
   * Runs code in a code context's Jupyter kernel; the session must come from
   * template 'code-interpreter'. Variables and imports persist between runs
   * of one context.
   */
  async runCode(code: string, opts?: RunCodeOpts): Promise<Execution> {
    return this.#code.runCode(code, opts);
  }

  /** Creates a code context: its own kernel, in cwd (default /workspace). */
  async createCodeContext(opts?: { cwd?: string; language?: string; signal?: AbortSignal }): Promise<Context> {
    return this.#code.createCodeContext(opts);
  }

  async listCodeContexts(opts?: { signal?: AbortSignal }): Promise<Context[]> {
    return this.#code.listCodeContexts(opts);
  }

  async restartCodeContext(ctx: Context | string, opts?: { signal?: AbortSignal }): Promise<void> {
    return this.#code.restartCodeContext(ctx, opts);
  }

  async removeCodeContext(ctx: Context | string, opts?: { signal?: AbortSignal }): Promise<void> {
    return this.#code.removeCodeContext(ctx, opts);
  }

  async setEnvs(envs: Record<string, string>, opts: { signal?: AbortSignal } = {}): Promise<string[]> {
    const res = await this.#conn.json<{ names: string[] }>('PUT', '/env', { json: { env: envs }, signal: opts.signal });
    return res.names;
  }

  /** Closes the session; its VM and workspace go with it. False when it was gone. */
  async kill(): Promise<boolean> {
    try {
      await this.#conn.control('DELETE', '');
      this.#ports.clear();
      return true;
    } catch (err) {
      if (err instanceof NotFoundError) {
        this.#ports.clear();
        return false;
      }
      throw err;
    }
  }

  /**
   * Pauses a persistent session: its memory and /workspace are kept and
   * Sandbox.connect resumes it (ADR-20261122132055). Resolves once it is
   * paused; false when it already was. An ephemeral session cannot pause:
   * it freezes on its own when idle.
   *
   * mode: 'filesystem' keeps the files alone: it pauses faster, whatever the
   * session's memory, and its processes start again on resume.
   */
  async pause(opts: PauseOpts = {}): Promise<boolean> {
    const mode = pauseMode(opts);
    const view = await this.#conn.read({ signal: opts.signal });
    if (view.kind !== 'persistent') {
      throw new UnsupportedError(
        'pause',
        'idle sessions freeze on their own and resume on the next call; create the session with kind: "persistent" to pause it and keep its memory',
      );
    }
    if (view.state === 'paused') return false;
    await this.#conn.control('POST', '/pause', { json: mode ? { mode } : {}, signal: opts.signal });
    const deadline = Date.now() + this.#conn.readyTimeoutMs;
    for (let delay = 250; ; delay = Math.min(delay * 2, 2_000)) {
      const now = await this.#conn.read({ signal: opts.signal });
      if (now.state === 'paused') return true;
      if (!PAUSED.has(now.state) && now.state !== 'ready' && now.state !== 'frozen') {
        throw new SandboxNotFoundError(`sandbox ${this.sandboxId} is ${now.state}${now.outcome ? ` (${now.outcome.code})` : ''}`);
      }
      if (Date.now() >= deadline) throw new TimeoutError(`sandbox ${this.sandboxId} did not pause within ${this.#conn.readyTimeoutMs} ms`);
      await sleep(delay);
    }
  }

  async betaPause(opts: PauseOpts = {}): Promise<boolean> {
    return await this.pause(opts);
  }

  /**
   * Gregale only: starts count new sessions from this one's memory and
   * /workspace as they are now, and waits until they run. A running
   * session is captured without stopping; a paused one forks from its
   * pause. Within the plan's SandboxForkMax. If one fork fails to start,
   * every fork of the call is closed and the error is thrown.
   */
  async fork(count = 1, opts: ForkOpts = {}): Promise<Sandbox[]> {
    const res = await this.#conn.control<{ forks: SandboxView[] }>('POST', '/fork', {
      json: { count, name: opts.name || undefined, kind: opts.kind, labels: opts.metadata },
      signal: opts.signal,
    });
    const api = opts.apiKey || opts.apiBase || opts.fetch ? new Api(opts) : this.#conn.api;
    const forks = res.forks.map(
      (v) => new (this.constructor as typeof Sandbox)(new Connection({ api, sandboxId: v.id, readyTimeoutMs: opts.readyTimeoutMs }), opts.portVisibility ?? this.#portVisibility),
    );
    const started = await Promise.allSettled(forks.map((f) => f.#conn.waitReady({ signal: opts.signal })));
    const failed = started.find((r): r is PromiseRejectedResult => r.status === 'rejected');
    if (failed) {
      // The caller never gets their ids: left open, they would run on and keep their names.
      await Promise.all(forks.map((f) => f.kill().catch(() => undefined)));
      throw failed.reason;
    }
    return forks;
  }

  /**
   * Exposes a port at its preview URL and answers its host. A private
   * port's preview token is what previewToken(port) returns.
   *
   * `tcp: true` also gives the port a public TCP port on the edge, for
   * Postgres, Redis or SSH (getTcpAddress(port) answers it); `tcp: false`
   * gives it up. Left out, a TCP port the port holds is kept. A public TCP
   * port is open to anyone who knows its address, whatever the visibility;
   * a paused session refuses its connections until it resumes.
   *
   * `allowedIps` lets only these client addresses or CIDR ranges reach the
   * port, over its preview and its TCP port; a private port still needs its
   * token. Left out, the port keeps its list; `[]` removes it. A network
   * with IPv6 needs its IPv6 range in the list too.
   */
  async exposePort(port: number, opts: { visibility?: 'private' | 'public'; tcp?: boolean; allowedIps?: string[] } = {}): Promise<string> {
    const json: Record<string, unknown> = { port, visibility: opts.visibility ?? this.#portVisibility };
    if (opts.tcp !== undefined) json.tcp = opts.tcp;
    if (opts.allowedIps !== undefined) json.allowed_ips = opts.allowedIps;
    const view = await this.#conn.control<PortView>('POST', '/ports', { json });
    this.#ports.set(port, view);
    if (opts.allowedIps?.length && !view.allowed_ips?.length) {
      // An apid that ignores allowed_ips leaves the port open.
      throw new SandboxError(`this Gregale did not restrict sandbox port ${port} to allowedIps; the port stays exposed without the restriction`);
    }
    if (opts.tcp === true && !view.tcp_address) {
      throw new SandboxError(`this Gregale gives sandbox port ${port} no public TCP port; the port stays exposed at its preview URL`);
    }
    if (opts.tcp === false && view.tcp_address) {
      // An apid that ignores tcp keeps the port open to anyone.
      throw new SandboxError(`this Gregale did not give up sandbox port ${port}'s public TCP port ${view.tcp_address}`);
    }
    return new URL(view.url).host;
  }

  /**
   * The public TCP address (host:port) of a port exposed with `tcp: true`.
   * An IPv6 host comes in brackets. It is valid while the session runs: once
   * it ends, the public port may go to another session.
   */
  getTcpAddress(port: number): string {
    const address = this.#ports.get(port)?.tcp_address;
    if (!address) {
      throw new SandboxError(`sandbox port ${port} has no public TCP port: await sandbox.exposePort(${port}, { tcp: true }) first`);
    }
    return address;
  }

  /**
   * The preview host of an exposed port. Gregale exposes ports with an API
   * call, so a port must be exposed first: pass `ports` at create, or await
   * exposePort(port).
   */
  getHost(port: number): string {
    const view = this.#ports.get(port);
    if (!view) {
      throw new UnsupportedError(`getHost(${port}) before the port is exposed`, `await sandbox.exposePort(${port}), or pass ports: [${port}] to Sandbox.create`);
    }
    return new URL(view.url).host;
  }

  /** The preview token a private port's requests need (bearer or ?gregale_preview_token=). */
  previewToken(port: number): string | undefined {
    return this.#ports.get(port)?.preview_token;
  }

  /**
   * A short-lived URL that downloads one file in /workspace with no API key
   * or session token. useSignatureExpiration is its lifetime in seconds
   * (default 900, at most 86400); it stops working when the session ends.
   */
  async downloadUrl(path: string, opts: { useSignatureExpiration?: number } = {}): Promise<string> {
    return await this.#fileLink('downloadUrl', path, 'read', opts.useSignatureExpiration);
  }

  /**
   * A short-lived URL that writes one file in /workspace: PUT the bytes, or
   * POST them raw or as a multipart form's file. Parent directories are
   * created. useSignatureExpiration as for downloadUrl.
   */
  async uploadUrl(path: string, opts: { useSignatureExpiration?: number } = {}): Promise<string> {
    return await this.#fileLink('uploadUrl', path, 'write', opts.useSignatureExpiration);
  }

  async #fileLink(call: string, path: string, op: 'read' | 'write', expiresInS?: number): Promise<string> {
    const rel = workspaceRelative(path);
    if (rel === undefined || rel === '.') {
      throw new UnsupportedError(`${call}(${path})`, `links reach one file inside ${WORKSPACE}; copy the file there first`);
    }
    const link = await this.#conn.control<{ url: string }>('POST', '/file-links', { json: { path: rel, op, expires_in_s: expiresInS } });
    // apid answers an absolute path; it goes under the API base as data calls
    // do, so a base with a path prefix (a proxy) keeps it.
    return link.url.startsWith('/') ? `${this.#conn.api.apiBase.replace(/\/+$/, '')}${link.url}` : link.url;
  }

  /** Learns the ports an existing session already exposes. */
  async #loadPorts(): Promise<void> {
    for (const p of await this.#listPorts()) this.#ports.set(p.port, p);
  }

  async #listPorts(): Promise<PortView[]> {
    try {
      return (await this.#conn.control<{ items: PortView[] }>('GET', '/ports')).items;
    } catch {
      // Previews may be off on this installation.
      return [];
    }
  }

  /**
   * The session's samples of the last hour, one per 5 s, oldest first,
   * within start and end when given. A session that is not running has
   * none. Reading them never resumes, thaws or keeps the session awake.
   */
  async getMetrics(opts: { start?: Date | number; end?: Date | number; signal?: AbortSignal } = {}): Promise<SandboxMetrics[]> {
    const view = await this.#conn.read({ signal: opts.signal });
    if (view.state !== 'ready' && view.state !== 'frozen') return [];
    let stats: StatsView;
    try {
      stats = await this.#conn.json<StatsView>('GET', '/stats', { signal: opts.signal });
    } catch (err) {
      // Paused or moved since the read, or a node without live stats.
      if (err instanceof UnsupportedError || (err instanceof SandboxError && err.message.endsWith('(sandbox_not_ready)'))) return [];
      throw err;
    }
    return metricsFrom(stats, opts.start, opts.end);
  }

  /** Gregale only: this account's checkpoints, newest first. */
  static async listCheckpoints(opts: ConnectionOpts = {}): Promise<CheckpointInfo[]> {
    return (await controlCall<{ items: CheckpointInfo[] }>(opts, 'checkpoints', 'GET', '/v1/sandbox-checkpoints')).items;
  }

  /** Gregale only: one checkpoint by name or ID. */
  static async getCheckpoint(name: string, opts: ConnectionOpts = {}): Promise<CheckpointInfo> {
    return await controlCall<CheckpointInfo>(opts, `checkpoint ${name}`, 'GET', `/v1/sandbox-checkpoints/${encodeURIComponent(name)}`);
  }

  /**
   * Gregale only: deletes a checkpoint and its stored memory and disk;
   * false when there is none. Sessions started from it keep running.
   */
  static async deleteCheckpoint(name: string, opts: ConnectionOpts = {}): Promise<boolean> {
    return await deleted(opts, `/v1/sandbox-checkpoints/${encodeURIComponent(name)}`, `checkpoint ${name}`);
  }

  /**
   * The address of the sandbox's MCP gateway, for a sandbox created with
   * `mcp`. Unlike E2B's it answers inside the sandbox only and needs no token:
   * give it to the agent that runs there.
   */
  async getMcpUrl(): Promise<string> {
    const { mcp } = await this.#conn.read();
    if (!mcp?.url) throw new UnsupportedError('getMcpUrl', 'this sandbox has no MCP servers; create it with mcp: { servers: [...] }');
    return mcp.url;
  }

  get #browser(): browser.BrowserDeps {
    return { conn: this.#conn, commands: this.commands, files: this.files, keepPort: (view) => this.#ports.set(view.port, view) };
  }

  /**
   * Gregale only: starts the sandbox's headless Chromium, if it is not
   * running, and exposes its DevTools protocol privately
   * (ADR-20261201180101 §1). Connect with Playwright:
   * `chromium.connectOverCDP(b.cdpUrl, { headers: b.headers })`. Pages reach
   * the web only in a session created with `network: 'web'`; downloads land
   * in /workspace/downloads. Each call mints a fresh preview token. Create
   * the session with `browser: true` (and at least 1024 MB) to boot with the
   * browser running.
   */
  async browser(opts: { timeoutMs?: number } = {}): Promise<browser.BrowserEndpoint> {
    return browser.startBrowser(this.#browser, opts.timeoutMs);
  }

  /**
   * Gregale only: runs one browser action to its end and returns it (`seq`,
   * `kind`, `result` with the page snapshot, `screenshot_url`, …); a failed
   * action throws its output. `fields` are the actions API's, in snake case:
   * url, ref, selector, text, submit, key, direction, values, wait_for,
   * wait_ms, paths, tab, max_chars, screenshot, full_page, dialog, button,
   * click_count, to_ref, to_selector, checked (ADR-20261211201414), and
   * request_help's reason and type_secret's name (ADR-20261202083459
   * amendments 1 and 2). For
   * example `browserAct('click', { selector: '#row', click_count: 2 })` or
   * `browserAct('wait', { wait_for: 'network_idle' })`.
   */
  async browserAct(kind: string, fields: Record<string, unknown> = {}, opts: { signal?: AbortSignal } = {}): Promise<browser.BrowserAction> {
    const body = Object.fromEntries(Object.entries({ ...fields, kind }).filter(([, v]) => v !== undefined));
    return browser.browserAction(this.#browser, body, opts.signal);
  }

  /** Gregale only: a JPEG of the browser's viewport, or with `fullPage` of the whole page (each side at most 16384 px, at most 1 MiB). */
  async browserScreenshot(opts: { fullPage?: boolean } = {}): Promise<Uint8Array> {
    return browser.screenshot(this.#browser, opts.fullPage);
  }

  /**
   * Gregale only: prints the active tab to a PDF with Playwright's
   * page.pdf() options, under /workspace (page.pdf by default); Gregale keeps
   * a copy for a day after the session ends (ADR-20261208072512). Answers
   * `{ path, bytes, pdfUrl, data }`, data being the kept copy.
   */
  async browserPdf(opts: browser.BrowserPdfOpts = {}): Promise<browser.BrowserPdf> {
    return browser.printPdf(this.#browser, opts);
  }

  /**
   * Gregale only: the browser's recent requests in the order they last
   * changed: `{ entries, next_after, dropped, pending }`. Secret header and
   * URL parameter values read [redacted]; page on with `after: next_after`.
   * A request listed while pending is listed again once it ends, so keep
   * entries by seq.
   */
  async browserNetwork(opts: { limit?: number; after?: number; urlContains?: string; errorsOnly?: boolean } = {}): Promise<Record<string, unknown>> {
    return browser.browserCapture(this.#browser, {
      kind: 'network',
      limit: opts.limit,
      after: opts.after || undefined,
      url_contains: opts.urlContains || undefined,
      errors_only: opts.errorsOnly || undefined,
    });
  }

  /** Gregale only: the browser's recent console messages, uncaught exceptions and log entries, oldest first: `{ entries, next_after, dropped }`. */
  async browserConsole(opts: { limit?: number; after?: number; level?: 'all' | 'warning' | 'error' } = {}): Promise<Record<string, unknown>> {
    return browser.browserCapture(this.#browser, { kind: 'console', limit: opts.limit, after: opts.after || undefined, level: opts.level });
  }

  /**
   * Gregale only: one request's response body, at most 128 KiB: `{ entry,
   * mime_type, encoding, body, truncated }`, base64 for binary bodies. Needs
   * a session created with `captureBodies: true`.
   */
  async browserNetworkBody(entry: number): Promise<Record<string, unknown>> {
    return browser.browserCapture(this.#browser, { kind: 'network_body', entry });
  }

  /** Gregale only: writes the captured requests as a HAR 1.2 file under /workspace: `{ path, entries, bytes }`. */
  async browserHar(path?: string): Promise<Record<string, unknown>> {
    return browser.browserCapture(this.#browser, { kind: 'har', path });
  }

  /**
   * Gregale only: answers the JavaScript dialog open on the active tab
   * (ADR-20261206152828 §3), OK with `accept`, and `text` for a prompt.
   * Answers the snapshot action's result; its dialogs list the one answered.
   */
  async browserAnswerDialog(accept: boolean, text?: string): Promise<Record<string, unknown>> {
    return browser.answerDialog(this.#browser, accept, text);
  }

  /**
   * Gregale only: loads logins, a Playwright storageState as an object or
   * its JSON, on top of the browser's own: `{ cookies, origins, skipped }`.
   * The file passes through a temporary /workspace file; Gregale keeps no copy.
   */
  async browserLoadStorageState(state: Record<string, unknown> | string | Uint8Array): Promise<Record<string, unknown>> {
    return browser.loadStorageState(this.#browser, state);
  }

  /**
   * Gregale only: the browser's logins as a Playwright storageState (cookies
   * and the localStorage of visited origins). It holds session cookies: keep
   * it like a password.
   */
  async browserStorageState(): Promise<Record<string, unknown>> {
    return browser.exportStorageState(this.#browser);
  }

  /**
   * Gregale only: has a model read the page, or what `selector` matches, and
   * answer JSON matching `schema`, through one of the account's AI gateway
   * integrations, billed to that integration's provider account
   * (ADR-20261210083758). Answers `{ data, url, title, page_truncated, … }`;
   * data is what a model read and can be wrong.
   */
  async browserExtract(schema: Record<string, unknown>, opts: browser.BrowserExtractOpts): Promise<Record<string, unknown>> {
    return browser.extract(this.#browser, schema, opts);
  }

  /** Gregale only: the browser's request rules and, while it runs, each rule's hits (ADR-20261214102716). */
  async browserRequestRules(): Promise<browser.BrowserRequestRules> {
    return this.#conn.control<browser.BrowserRequestRules>('GET', '/browser/request-rules', { timeoutMs: 30_000 });
  }

  /**
   * Gregale only: replaces the running browser's request rules; with neither
   * field it clears them. Each rule is `{ id, url (glob), resource_types,
   * methods, action }` with modify or mock fields. `applied_revision` below
   * `revision` means the browser takes them once its queued actions end.
   */
  async setBrowserRequestRules(rules: { requestRules?: Record<string, unknown>[]; blockResourceTypes?: string[] } = {}): Promise<browser.BrowserRequestRules> {
    const json: Record<string, unknown> = {};
    if (rules.requestRules?.length) json.request_rules = rules.requestRules;
    if (rules.blockResourceTypes?.length) json.block_resource_types = rules.blockResourceTypes;
    return this.#conn.control<browser.BrowserRequestRules>('PUT', '/browser/request-rules', { json, timeoutMs: 30_000 });
  }

  /**
   * Gregale only: captures this session's memory and disk once as a named
   * checkpoint and waits until it is ready. Start sessions from it with
   * Sandbox.create({ checkpoint: name }); it lives until deleted.
   */
  async createCheckpoint(name: string, opts: { metadata?: Record<string, string>; signal?: AbortSignal; pollMs?: number } = {}): Promise<CheckpointInfo> {
    await this.#conn.control<CheckpointInfo>('POST', '/checkpoints', { json: { name, labels: opts.metadata }, signal: opts.signal });
    for (;;) {
      const k = await this.#conn.api.control<CheckpointInfo>('GET', `/v1/sandbox-checkpoints/${encodeURIComponent(name)}`, { signal: opts.signal });
      if (k.state === 'ready') return k;
      if (k.state === 'failed') throw new SandboxError(`checkpoint ${name} failed: ${k.error ? `${k.error.code}: ${k.error.message}` : 'unknown'}`);
      await new Promise((r) => setTimeout(r, opts.pollMs ?? 2000));
    }
  }

  /**
   * Saves the whole sandbox: its memory, processes, packages and files.
   * Sandbox.create(snapshotId) starts any number of sessions from it, and it
   * is kept until deleteSnapshot. It is a checkpoint under a generated name,
   * so it counts toward the plan's checkpoints.
   *
   * Gregale only: workspaceOnly saves the files in /workspace alone; that
   * snapshot expires with the plan's snapshot retention.
   */
  async createSnapshot(opts: { workspaceOnly?: boolean; signal?: AbortSignal } = {}): Promise<SnapshotInfo> {
    if (opts.workspaceOnly) {
      const res = await this.#conn.json<{ snapshot_id: string }>('POST', '/workspace:persist', { json: {}, signal: opts.signal });
      return { snapshotId: res.snapshot_id };
    }
    if ('mode' in opts) throw new UnsupportedError('createSnapshot({ mode })', 'a snapshot always keeps the memory; createSnapshot({ workspaceOnly: true }) saves the files in /workspace');
    const name = `snapshot-${randomBytes(12).toString('hex')}`;
    try {
      await this.createCheckpoint(name, { signal: opts.signal });
    } catch (err) {
      if (err instanceof UnsupportedError) {
        throw new UnsupportedError('createSnapshot', `${err.cause instanceof Error ? err.cause.message : err.message}. createSnapshot({ workspaceOnly: true }) saves the files in /workspace`);
      }
      // Half a snapshot has no id anyone holds, and it counts toward the plan.
      await this.#conn.api.control('DELETE', `/v1/sandbox-checkpoints/${name}`).catch(() => undefined);
      throw err;
    }
    return { snapshotId: name };
  }

  /** The snapshots createSnapshot made of this session, newest first. */
  listSnapshots(): SnapshotPaginator {
    return new SnapshotPaginator(this.#conn.api, this.sandboxId);
  }

  /** The account's snapshots createSnapshot made, newest first; sandboxId narrows it. They come as one page. */
  static listSnapshots(opts: ConnectionOpts & { sandboxId?: string } = {}): SnapshotPaginator {
    return new SnapshotPaginator(new Api(opts), opts.sandboxId);
  }

  /**
   * Deletes a snapshot createSnapshot made; false when there is none.
   * Sessions started from it keep running.
   */
  static async deleteSnapshot(snapshotId: string, opts: ConnectionOpts = {}): Promise<boolean> {
    if (!SNAPSHOT.test(snapshotId)) throw new InvalidArgumentError(`"${snapshotId}" is not a createSnapshot id; a workspace or folder snapshot expires on its own`);
    return await Sandbox.deleteCheckpoint(snapshotId, opts);
  }

  /**
   * Gregale only: saves one folder of /workspace, such as node_modules, and
   * answers an id that mountFolder and create's folders take. It is kept for
   * the plan's snapshot retention.
   */
  async snapshotFolder(path: string): Promise<{ snapshotId: string }> {
    if (!path) throw new InvalidArgumentError('path is required');
    const res = await this.#conn.json<{ snapshot_id: string }>('POST', '/workspace:persist', { json: { path } });
    return { snapshotId: res.snapshot_id };
  }

  /**
   * Gregale only: unpacks a saved folder at path, a new or empty directory
   * inside /workspace. This session gets its own writable copy: its changes
   * never reach the snapshot or another session.
   */
  async mountFolder(snapshotId: string, path: string, opts: { signal?: AbortSignal } = {}): Promise<{ path: string }> {
    const res = await this.#conn.control<{ path: string }>('POST', '/folders', {
      json: { snapshot_id: snapshotId, path },
      signal: opts.signal,
      timeoutMs: FOLDER_MOUNT_TIMEOUT_MS,
    });
    return { path: res.path };
  }
}

/** A mount copies the files into the session within 90 s, or fails. */
const FOLDER_MOUNT_TIMEOUT_MS = 100_000;

/** A saved folder mounted at create. */
export type FolderMount = {
  /** The id snapshotFolder (or createSnapshot) answered. */
  snapshotId: string;
  /** A new or empty directory inside /workspace. */
  path: string;
};

/** A named volume attached at create. */
export type VolumeAttach = {
  volume: string;
  /** Absolute path in the guest, such as /data. */
  mountPath: string;
  /** 'rw' (default) takes the volume's one writer; 'ro' reads a stored version. */
  mode?: 'rw' | 'ro';
  /** For 'ro': the version to read; the newest by default. */
  version?: string;
};

/** The ids createSnapshot answers: a checkpoint's generated name. */
const SNAPSHOT = /^snapshot-[0-9a-f]{24}$/;

export type SnapshotInfo = { snapshotId: string };

/** The snapshots createSnapshot made, newest first, as one page. */
export class SnapshotPaginator {
  readonly #api: Api;
  readonly #sandboxId?: string;
  #done = false;

  constructor(api: Api, sandboxId?: string) {
    this.#api = api;
    this.#sandboxId = sandboxId;
  }

  get hasNext(): boolean {
    return !this.#done;
  }

  async nextItems(): Promise<SnapshotInfo[]> {
    if (this.#done) return [];
    let items: CheckpointInfo[];
    try {
      items = (await this.#api.control<{ items: CheckpointInfo[] }>('GET', '/v1/sandbox-checkpoints')).items;
    } catch (err) {
      throw toSandboxError(err, 'Sandbox.listSnapshots');
    }
    this.#done = true;
    return items
      .filter((k) => SNAPSHOT.test(k.name) && k.state === 'ready' && (!this.#sandboxId || k.source_sandbox_id === this.#sandboxId))
      .map((k) => ({ snapshotId: k.name }));
  }
}

/** A checkpoint as GET /v1/sandbox-checkpoints/{name} answers it. */
export type CheckpointInfo = {
  id: string;
  name: string;
  state: 'saving' | 'ready' | 'failed';
  error?: { code: string; message: string };
  source_sandbox_id?: string;
  labels?: Record<string, string>;
  stored_bytes?: number;
  shape?: { kind: string; preset: string; image?: string; ram_mb: number; vcpu?: number; network_mode: string; volume_gb?: number; browser?: boolean; docker?: boolean };
  created_at?: string;
  ready_at?: string;
};

/** The options of one call; a template in code is built first, or found. */
async function sandboxOpts(a?: string | TemplateBuilder | SandboxOpts, b?: SandboxOpts): Promise<SandboxOpts> {
  if (a instanceof TemplateBuilder) return { ...b, template: await ensureTemplate(a, b) };
  return fromSnapshot(typeof a === 'string' ? { ...b, template: a } : (a ?? {}));
}

/**
 * A snapshot of the whole sandbox is a checkpoint: given as the template, as
 * E2B does, or as snapshotId, it is what the session starts from.
 */
function fromSnapshot(opts: SandboxOpts): SandboxOpts {
  const ref = [opts.template, opts.snapshotId].find((r) => r !== undefined && SNAPSHOT.test(r));
  if (!ref) return opts;
  return { ...opts, checkpoint: ref, template: undefined, snapshotId: opts.snapshotId === ref ? undefined : opts.snapshotId };
}

/** A network change as the session took it (ADR-20261210094342). */
export type SandboxNetworkUpdate = {
  sandbox_id: string;
  revision: number;
  /** live: the running session applied it; next_start: it applies when the session next starts. */
  applied: 'live' | 'next_start';
  network: { mode: string; allow?: string[]; deny?: string[] };
  credentials: { use?: string; env?: string; hosts: string[]; source: string; placeholder?: string }[];
};

/** One brokered credential (ADR-20261208174206 §1). */
export type SandboxCredential = {
  /**
   * broker (the default) puts a placeholder in `env`. npm sends a registry
   * token with package reads; hosts defaults to registry.npmjs.org. model
   * gives the session one AI gateway integration, with an access token as
   * the value. forward sends the requests `allow` names to your own HTTPS
   * `url`, signed with the value, which is never sent. rules holds no value:
   * only the requests `allow` names reach `hosts`.
   */
  use?: 'broker' | 'npm' | 'model' | 'forward' | 'rules';
  /** The guest variable that holds the placeholder (broker only). */
  env?: string;
  /** Where the value may go: api.example.com, or *.example.com. */
  hosts?: string[];
  /** The only requests let through to `hosts`; another one gets a 403. */
  allow?: SandboxCredentialRule[];
  /** The AI integration's id (model only). */
  integration?: string;
  /** Where forwarded requests go (forward only). */
  url?: string;
  /** A secret group value; give this or value, and neither with use rules. */
  secret?: { group: string; key: string };
  /** The value itself, sealed at once and never returned. */
  value?: string;
  /** Request headers the placeholder is swapped in besides Authorization. */
  headers?: string[];
  /** Query parameters the placeholder is swapped in. */
  query?: string[];
};

/** One kind of request a credential allows; every part that is set must match. */
export type SandboxCredentialRule = {
  /** HTTP methods in capitals. */
  methods?: string[];
  /** Absolute paths; `*` is one segment and a final `**` is the rest. */
  paths?: string[];
  /** Query parameters and headers that must be sent with exactly this value. */
  query?: Record<string, string>;
  headers?: Record<string, string>;
};

/**
 * A credential a browser or desktop session's type_secret action types by
 * name into a page on one of its hosts (ADR-20261202083459 amendment 2). The
 * session's agent and code are never given the value.
 */
export type TypedCredential = {
  use: 'type';
  /** The name type_secret takes: lower-case letters, digits, - and _. */
  name: string;
  /** The sites whose https pages it may be typed into. */
  hosts: string[];
  /** A secret group value; give this or value. */
  secret?: { group: string; key: string };
  /** The value itself, sealed at once and never returned. */
  value?: string;
  /** The value is a TOTP seed (base32): its current code is typed. */
  totp?: boolean;
};

/** 100 years of 365 days, the longest paused retention: E2B's "until you kill it". */
const PAUSED_RETENTION_MAX_S = 100 * 365 * 86_400;

/** A paused retention in the API's seconds, null being the longest; the API checks its range. */
function pausedRetentionS(ms: number | null): number {
  if (ms === null) return PAUSED_RETENTION_MAX_S;
  if (!Number.isInteger(ms) || ms % 1000 !== 0 || ms <= 0) {
    throw new InvalidArgumentError(`pausedRetentionMs must be a positive whole number of seconds in milliseconds; got ${ms}`);
  }
  return ms / 1000;
}

function mcpBody(mcp: SandboxOpts['mcp']): Record<string, unknown> | undefined {
  if (!mcp) return undefined;
  if (!Array.isArray(mcp.servers)) {
    throw new UnsupportedError('mcp', "E2B's ready-made MCP servers are not available; name your own with mcp: { servers: [{ name, integration, path, tools }] }");
  }
  return { servers: mcp.servers, calls_per_day: mcp.callsPerDay || undefined };
}

/** The create request for opts, as POST /v1/sandboxes takes it. */
function createBody(opts: SandboxOpts): Record<string, unknown> {
  checkBrowserOpts(opts);
  const template = opts.template ?? 'base';
  // A name that is not a preset is one of the account's templates.
  if (opts.image && opts.template) throw new InvalidArgumentError('give a template or an image, not both');
  const source = opts.checkpoint
    ? { checkpoint: opts.checkpoint }
    : opts.image
    ? { image: opts.image }
    : PRESETS.has(template)
      ? { preset: template }
      : DEFAULT_TEMPLATES.has(template)
        ? { preset: 'codex' }
        : { template };
  let network = opts.network ?? (opts.allowInternetAccess === true ? 'web' : opts.allowInternetAccess === false ? 'none' : undefined);
  if (opts.egressProxy) {
    // A customer egress proxy is for web sessions (ADR-20261202083459 §1).
    if (network !== undefined && network !== 'web') throw new InvalidArgumentError("egressProxy needs network 'web'");
    network = 'web';
  }
  if (opts.credentials?.length) {
    // The gateway brokers only where it sees the traffic (ADR-20261208174206 §6).
    if (network === 'none') throw new InvalidArgumentError("credentials need network 'web' or 'registries'");
    network ??= 'web';
  }
  if (opts.allow?.length || opts.deny?.length) {
    if (network !== undefined && network !== 'web') throw new InvalidArgumentError("allow and deny need network 'web'");
    network = 'web';
  }
  return {
    ...source,
    name: opts.name || undefined,
    ram_mb: opts.ramMb,
    network: network ? { mode: network, egress_proxy: opts.egressProxy || undefined, allow: opts.allow?.length ? opts.allow : undefined, deny: opts.deny?.length ? opts.deny : undefined } : undefined,
    idle_timeout_s: opts.timeoutMs ? Math.ceil(opts.timeoutMs / 1000) : undefined,
    lifetime_s: opts.lifetimeMs ? Math.ceil(opts.lifetimeMs / 1000) : undefined,
    labels: opts.metadata,
    snapshot_id: opts.snapshotId,
    kind: opts.kind,
    volume_gb: opts.volumeGb,
    vcpu: opts.vcpu,
    paused_retention_s: opts.lifecycle?.pausedRetentionMs === undefined ? undefined : pausedRetentionS(opts.lifecycle.pausedRetentionMs),
    resolution: opts.resolution ? `${opts.resolution[0]}x${opts.resolution[1]}` : undefined,
    record: opts.record || undefined,
    docker: opts.docker || undefined,
    registry_credentials: opts.registryCredentials
      ? { project: opts.registryCredentials.project, registries: opts.registryCredentials.registries }
      : undefined,
    mcp: mcpBody(opts.mcp),
    max_actions: opts.maxActions || undefined,
    locale: opts.locale || undefined,
    timezone: opts.timezone || undefined,
    geolocation: opts.geolocation,
    device: opts.device || undefined,
    viewport: opts.viewport,
    user_agent: opts.userAgent || undefined,
    browser: opts.browser || undefined,
    browser_profile: opts.browserProfile
      ? { name: opts.browserProfile.name, mode: opts.browserProfile.mode || undefined, org: opts.browserProfile.org || undefined }
      : undefined,
    capture_bodies: opts.captureBodies || undefined,
    allow_payment_frames: opts.allowPaymentFrames || undefined,
    dialogs: opts.dialogs || undefined,
    request_rules: opts.requestRules?.length ? opts.requestRules : undefined,
    block_resource_types: opts.blockResourceTypes?.length ? opts.blockResourceTypes : undefined,
    volumes: opts.volumes?.length
      ? opts.volumes.map((v) => ({ volume: v.volume, mount_path: v.mountPath, mode: v.mode ?? 'rw', version: v.version || undefined }))
      : undefined,
    credentials: opts.credentials?.length ? opts.credentials : undefined,
  };
}

/** Maps live stats to E2B's metrics, keeping samples within [start, end]. */
export function metricsFrom(stats: StatsView, start?: Date | number, end?: Date | number): SandboxMetrics[] {
  const from = start === undefined ? -Infinity : +start;
  const to = end === undefined ? Infinity : +end;
  return stats.history
    .map((s) => ({
      timestamp: new Date(s.at),
      cpuUsedPct: s.cpu_percent,
      cpuCount: stats.vcpus,
      memUsed: s.memory_bytes,
      memTotal: stats.memory_limit_mb * 1024 * 1024,
      diskUsed: stats.disk?.used_bytes ?? 0,
      diskTotal: stats.disk?.total_bytes ?? 0,
    }))
    .filter((m) => +m.timestamp >= from && +m.timestamp <= to);
}

/** Refuses browser options on a session without the browser, as apid would. */
function checkBrowserOpts(opts: SandboxOpts): void {
  if (opts.dialogs !== undefined && !['accept', 'dismiss', 'leave'].includes(opts.dialogs)) {
    throw new InvalidArgumentError("dialogs is 'accept', 'dismiss' or 'leave'");
  }
  if (opts.browser) return;
  const needs = (
    [
      ['browserProfile', opts.browserProfile],
      ['captureBodies', opts.captureBodies],
      ['allowPaymentFrames', opts.allowPaymentFrames],
      ['dialogs', opts.dialogs],
      ['requestRules', opts.requestRules?.length],
      ['blockResourceTypes', opts.blockResourceTypes?.length],
      ['storageState', opts.storageState !== undefined],
    ] as const
  ).filter(([, v]) => v);
  if (needs.length) throw new InvalidArgumentError(`${needs.map(([k]) => k).join(', ')} need browser: true`);
}
