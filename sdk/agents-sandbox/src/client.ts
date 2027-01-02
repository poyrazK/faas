// GregaleSandboxClient: an OpenAI Agents SDK SandboxClient whose sessions
// are Gregale sandbox sessions (ADR-20261027090013 §8). The model call
// stays in the developer's process; commands and files run in a microVM on
// Gregale.

import { randomBytes } from 'node:crypto';
import { BrowserRuns } from './browser-runs.js';
import { DesktopOneCallRuns } from './desktop-one-call-runs.js';
import {
  Manifest,
  SandboxConfigurationError,
  SandboxLifecycleError,
  SandboxUnsupportedFeatureError,
  isNoopSnapshotSpec,
  normalizeSandboxClientCreateArgs,
  type SandboxClient,
  type SandboxClientCreateArgs,
  type SandboxClientOptions,
  type SandboxClientResumeOptions,
  type SandboxSessionResumeValidationInput,
} from '@openai/agents-core/sandbox';
import { GregaleApiError, SandboxApi, type ApiOptions, type SandboxView } from './api.js';
import { browserRecording, type BrowserRecordingView, type GregaleBrowserRecording } from './recording.js';
import {
  checkpoint,
  volume,
  volumesWire,
  volumeVersion,
  type CheckpointView,
  type GregaleCheckpoint,
  type GregaleVolume,
  type GregaleVolumeAttach,
  type GregaleVolumeVersion,
  type VolumeVersionView,
  type VolumeView,
} from './storage.js';
import { VolumeFiles } from './volume-files.js';
import {
  GregaleSandboxSession,
  requestRulesWire,
  validateManifest,
  type GregaleRequestRule,
  type GregaleSandboxSessionState,
  type GregaleSessionOptions,
  type GregaleStorageState,
} from './session.js';

export interface GregaleSandboxClientOptions extends SandboxClientOptions {
  /** The harness preset: codex (default), opencode or claude-code. */
  preset?: string;
  /** VM memory, a multiple of 512 within the plan's AgentRunRAMMBMax. */
  ramMb?: number;
  /** Egress: none, registries (default: package registries over 443) or web. */
  network?: 'none' | 'registries' | 'web';
  /**
   * The account's egress proxy a web session leaves through, by name
   * (gregale sandbox browser proxies). Implies network web.
   */
  egressProxy?: string;
  /**
   * Use one of the account's named network policies (gregale sandbox network
   * policy). An edit of the policy reaches the running session. Implies
   * network web.
   */
  networkPolicy?: string;
  /**
   * Leave from a published static address (GET /v1/sandbox-egress-addresses):
   * 'shared' is the pool on paid plans, 'dedicated' the account's own address.
   * Implies network web; not with egressProxy.
   */
  staticEgress?: 'shared' | 'dedicated';
  /** Idle seconds before the session freezes, within the plan's limits. */
  idleTimeoutS?: number;
  /** Seconds the session may live, within SandboxMaxLifetimeSec. */
  lifetimeS?: number;
  labels?: Record<string, string>;
  /** A platform tenant to run the session for. */
  tenant?: string;
  /** Start from a workspace persisted with persistSnapshot(). */
  snapshotId?: string;
  /**
   * Start from a ready checkpoint, by name or ID (ADR-20261209094558 §1):
   * its memory, root filesystem and /workspace are restored, and it fixes
   * the session's shape, so preset, image, size and network are not given.
   */
  checkpoint?: string;
  /**
   * Named volumes to attach (ADR-20261209094558 §2): one read-write (the
   * session takes the writer lease), or a stored version read-only.
   */
  volumes?: GregaleVolumeAttach[];
  /**
   * On resume: accept that a paused session whose named volume's newer copy
   * was lost with its node boots from the newest stored version, without
   * its memory, losing what it wrote since (ADR-20261209094558 amendment 1).
   * Without it such a resume throws sandbox_volume_version_behind.
   */
  acceptOlderVolumeVersions?: boolean;
  /**
   * Boot with the sandbox browser running: the session is ready once
   * Chromium answers, and startBrowser() returns at once. Needs ramMb of at
   * least 1024.
   */
  browser?: boolean;
  /**
   * Boot with Docker Engine running in the session, so `docker build` and
   * `docker run` work; container ports can be exposed like any other port.
   * A session left at its default RAM is raised to 1024 MB; a smaller ramMb
   * is refused. Image data lives on the session's disk, or on its volume in
   * a persistent session.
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
   * Start the browser on a saved, account-scoped profile (needs browser).
   * read_write (default) saves it back at close, on saveBrowserProfile()
   * and when a person hands back control in the live view; one live session
   * at a time may hold a profile read_write.
   */
  browserProfile?: {
    name: string;
    mode?: 'read_write' | 'read_only';
    /** The organization that owns the profile, by slug; yours when omitted. */
    org?: string;
  };
  /**
   * Start a preset desktop session on a saved desktop profile, the desktop
   * user's home without caches (ADR-20261124075005 amendment 10). read_write
   * (default) saves it back at close, on saveDesktopProfile() and when a
   * person leaves the live view; one live session at a time may hold a
   * profile read_write. Desktop and browser profiles share names.
   */
  desktopProfile?: { name: string; mode?: 'read_write' | 'read_only' };
  /**
   * Record the browser session (needs browser), or the desktop of a preset
   * desktop session: its frames, paused while a person holds control, and a
   * timeline of its actions, kept for the plan's retention days.
   * session.recording() reads it.
   */
  record?: boolean;
  /**
   * The most browser or desktop actions the session runs, below the plan's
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
   * The browser also keeps response and request bodies in its network
   * capture, for `browserNetworkBody` and HAR files (ADR-20261206083500).
   */
  captureBodies?: boolean;
  /**
   * Agents may type into payment providers' frames (Stripe, Adyen, PayPal
   * and the like). Without it they read those frames, and type and select
   * there are refused (ADR-20261128180713 §4).
   */
  allowPaymentFrames?: boolean;
  /**
   * How the browser answers pages' JavaScript dialogs (ADR-20261206152828
   * §2): `accept`, `dismiss` or `leave` (answer each with an action's
   * `dialog`). Unset: OK on alerts, Cancel on questions.
   */
  dialogs?: 'accept' | 'dismiss' | 'leave';
  /**
   * Request rules from the browser's first page (ADR-20261214102716):
   * block, modify or mock requests; change them later with
   * `setBrowserRequestRules`.
   */
  requestRules?: GregaleRequestRule[];
  /** Resource types the browser blocks from its first page, e.g. `['image', 'media', 'font']`. */
  blockResourceTypes?: string[];
  /**
   * Logins to load into the browser once it runs (ADR-20261206194509): a
   * Playwright storageState or its JSON text. Applied on top of a
   * browserProfile's; Gregale keeps no copy.
   */
  storageState?: GregaleStorageState | string;
  /** Visibility of ports resolveExposedPort exposes; private by default. */
  portVisibility?: 'private' | 'public';
  /**
   * The only client addresses and CIDR ranges that reach the ports
   * resolveExposedPort and exposeTcpPort expose; a private port still needs
   * its token. Left out, a port keeps the list it has. A network with IPv6
   * needs its IPv6 range in the list too.
   */
  portAllowedIps?: string[];
  /** How long create and resume wait for the VM; 120 s by default. */
  readyTimeoutMs?: number;
  /**
   * persistent keeps the session's memory and /workspace volume across
   * pauses (ADR-20261122132055): session.stop() and session.pause() pause
   * it, and resume() resumes it. ephemeral (the default) ends with its
   * lifetime. A persistent session takes no lifetimeS.
   */
  kind?: 'ephemeral' | 'persistent';
  /** A persistent session's /workspace volume in GB, within the plan. */
  volumeGb?: number;
  /** A persistent session's vCPUs, within the plan. */
  vcpu?: number;
  /**
   * How long a persistent session stays paused before it is deleted, in
   * seconds: 1 hour to 100 years. Left out, the plan's 7, 30 or 90 days
   * apply. session.setPausedRetention changes it (ADR-20261227171500).
   */
  pausedRetentionS?: number;
  /**
   * Brokered credentials (ADR-20261208174206): the session sees a
   * placeholder in each env variable, and the egress gateway swaps the real
   * value in only on HTTPS requests to the credential's hosts. Implies
   * network 'web' unless network is 'registries'.
   */
  credentials?: (GregaleSandboxCredential | GregaleTypedCredential)[];
  /**
   * Rules for the npm and PyPI packages the session installs
   * (ADR-20270101150000). They can only be stricter than the account's
   * (gregale sandbox package policy).
   */
  packages?: GregalePackageRules;
  /**
   * A name the account's other open sessions do not have
   * (ADR-20261224200000 §1); free again once this session closes.
   * createMany names its sessions name-1, name-2 and so on. getOrCreate
   * returns the session that has the name instead.
   */
  name?: string;
}

/** One kind of request a credential allows (ADR-20261224200000 §3); every part given must match. */
export type GregaleSandboxCredentialRule = {
  methods?: string[];
  /** Absolute paths: `*` is one segment, a final `**` is the rest. */
  paths?: string[];
  query?: Record<string, string>;
  headers?: Record<string, string>;
};

/** One brokered credential (ADR-20261208174206 §1). */
export type GregaleSandboxCredential = {
  /**
   * What the credential is for: a header or query value when omitted, a
   * package registry's reads (`npm`), one AI integration (`model`),
   * requests sent on to your own service (`forward`), or no value at all,
   * only the requests `allow` lets reach the hosts (`rules`)
   * (ADR-20261224200000).
   */
  use?: 'npm' | 'model' | 'forward' | 'rules';
  /** The guest variable that holds the placeholder; needed without use. */
  env?: string;
  /** Where the value may go: api.example.com, or *.example.com. */
  hosts?: string[];
  /** A secret group value; give this or value, and neither with use 'rules'. */
  secret?: { group: string; key: string };
  /** The value itself, sealed at once and never returned. */
  value?: string;
  /** Request headers the placeholder is swapped in besides Authorization. */
  headers?: string[];
  /** Query parameters the placeholder is swapped in. */
  query?: string[];
  /** Only these requests may go to the hosts; any other gets a 403. */
  allow?: GregaleSandboxCredentialRule[];
  /** use 'model': the AI integration's ID. */
  integration?: string;
  /** use 'forward': your service's https URL. It gets the placeholder, never the value. */
  url?: string;
};

/**
 * A credential a browser or desktop session's type_secret action types by
 * name into a page on one of its hosts (ADR-20261202083459 amendment 2). The
 * session's agent and code are never given the value.
 */
export type GregaleTypedCredential = {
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

/** A saved browser profile (ADR-20261128180713 §2). */
export type GregaleBrowserProfile = {
  name: string;
  bytes: number;
  generation: number;
  createdAt: string;
  updatedAt: string;
  lastUsedAt: string;
  /** The live session holding it read_write. */
  inUseBy?: string;
  /** When it is deleted if no session uses it before then; absent while a live session holds it. */
  expiresAt?: string;
};

type BrowserProfileView = {
  name: string;
  bytes: number;
  generation: number;
  created_at: string;
  updated_at: string;
  last_used_at: string;
  in_use_by?: string;
  expires_at?: string;
};

const SANDBOX_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

export class GregaleSandboxClient implements SandboxClient<GregaleSandboxClientOptions, GregaleSandboxSessionState> {
  readonly backendId = 'gregale';
  readonly #api: SandboxApi;
  readonly #defaults: GregaleSandboxClientOptions;

  constructor(options: GregaleSandboxClientOptions & ApiOptions = {}) {
    const { apiKey, apiBase, fetch, ...defaults } = options;
    this.#api = new SandboxApi({ apiKey, apiBase, fetch });
    this.#defaults = defaults;
  }

  get apiBase(): string {
    return this.#api.apiBase;
  }

  async create(
    args?: SandboxClientCreateArgs<GregaleSandboxClientOptions> | Manifest,
    manifestOptions?: GregaleSandboxClientOptions,
  ): Promise<GregaleSandboxSession> {
    const { normalized, options, environment } = await this.#prepare(args, manifestOptions);
    const view = await this.#api.control<SandboxView>('POST', '/v1/sandboxes', { json: createBody(options) });
    const session = this.#session(
      { backendId: 'gregale', sandboxId: view.id, apiBase: this.#api.apiBase, manifest: normalized.manifest, environment, workspaceReady: false },
      options,
    );
    try {
      await startSession(session, normalized.manifest, options);
    } catch (err) {
      await session.delete().catch(() => undefined);
      throw err;
    }
    return session;
  }

  /**
   * Gregale only: the account's open session named `name`, or a new one with
   * these arguments when there is none (ADR-20261224200000 §1). Two calls at
   * once get the same session. The arguments shape only a new session: an
   * open one is returned as it is, resumed first when it is paused, and the
   * manifest's files are not written into it. The manifest's environment
   * applies to the commands this client runs in either.
   *
   * A session another getOrCreate is still filling is returned once its
   * manifest's files and storageState are in it. If they are not within
   * readyTimeoutMs, or that call failed, this one throws: it never returns a
   * half-filled workspace. A new session with files or storageState to load
   * gets the label gregale-workspace and the file .gregale-workspace for that.
   */
  async getOrCreate(
    name: string,
    args?: SandboxClientCreateArgs<GregaleSandboxClientOptions> | Manifest,
    manifestOptions?: GregaleSandboxClientOptions,
  ): Promise<GregaleSandboxSession> {
    if (!name) throw new SandboxConfigurationError('getOrCreate needs a name', { name });
    const { normalized, options, environment } = await this.#prepare(args, manifestOptions);
    // What a second caller must wait for: the label says there is something,
    // and the file, holding the label's value, that it is done. The value is
    // this call's own, as a fork, checkpoint or snapshot keeps the file.
    const fills = Object.keys(normalized.manifest.validatedEntries()).length > 0 || options.storageState !== undefined;
    const setup = fills ? randomBytes(8).toString('hex') : undefined;
    const labels = setup ? { ...(await this.#labelsFor(options)), [SETUP_LABEL]: setup } : options.labels;
    const view = await this.#api.control<SandboxView>('POST', '/v1/sandboxes', {
      json: { ...createBody({ ...options, name, labels }), get_or_create: true },
    });
    const session = this.#session(
      { backendId: 'gregale', sandboxId: view.id, apiBase: this.#api.apiBase, manifest: normalized.manifest, environment, workspaceReady: view.reused === true },
      options,
    );
    if (view.reused) {
      // Someone else's work may be in it: a failure here never deletes it.
      await session.resumeIfPaused({ acceptOlderVolumeVersions: options.acceptOlderVolumeVersions === true });
      await session.waitReady();
      const filling = view.labels?.[SETUP_LABEL];
      if (filling) await waitForSetup(session, filling, options.readyTimeoutMs ?? 120_000);
      return session;
    }
    try {
      await startSession(session, normalized.manifest, options);
      if (setup) await session.writeFile(SETUP_FILE, setup);
    } catch (err) {
      // With nothing to fill, another getOrCreate may already work in it.
      // Otherwise the others are still waiting, and a half-filled session
      // under the name would only make them wait in vain.
      if (setup) await session.delete().catch(() => undefined);
      throw err;
    }
    return session;
  }

  /** The labels a new session would get: a checkpoint's own when none are given. */
  async #labelsFor(options: GregaleSandboxClientOptions): Promise<Record<string, string> | undefined> {
    if (options.labels || !options.checkpoint) return options.labels;
    return (await this.#api.control<CheckpointView>('GET', `/v1/sandbox-checkpoints/${encodeURIComponent(options.checkpoint)}`)).labels;
  }

  /**
   * Gregale only: creates `count` sessions alike in one request
   * (POST /v1/sandboxes:batch_create, ADR-20261027090013 item 16), for eval
   * harnesses, and applies the manifest to each. The batch is admitted whole
   * or not at all, so a plan cap reached partway starts none; if one session
   * then fails to start, every session of the batch is deleted and the error
   * is thrown.
   */
  async createMany(
    count: number,
    args?: SandboxClientCreateArgs<GregaleSandboxClientOptions> | Manifest,
    manifestOptions?: GregaleSandboxClientOptions,
  ): Promise<GregaleSandboxSession[]> {
    if (!Number.isInteger(count) || count < 1) throw new SandboxConfigurationError('count must be a whole number of at least 1', { count });
    const { normalized, options, environment } = await this.#prepare(args, manifestOptions);
    const page = await this.#api.control<{ sandboxes: SandboxView[] }>('POST', '/v1/sandboxes:batch_create', {
      json: { ...createBody(options), count },
    });
    const sessions = page.sandboxes.map((view) =>
      this.#session(
        { backendId: 'gregale', sandboxId: view.id, apiBase: this.#api.apiBase, manifest: normalized.manifest, environment, workspaceReady: false },
        options,
      ),
    );
    const started = await Promise.allSettled(sessions.map((s) => startSession(s, normalized.manifest, options)));
    const failed = started.find((r): r is PromiseRejectedResult => r.status === 'rejected');
    if (failed) {
      await Promise.all(sessions.map((s) => s.delete().catch(() => undefined)));
      throw failed.reason;
    }
    return sessions;
  }

  /** Normalizes create's arguments and refuses what cannot be built before a VM is started for it. */
  async #prepare(args?: SandboxClientCreateArgs<GregaleSandboxClientOptions> | Manifest, manifestOptions?: GregaleSandboxClientOptions) {
    const normalized = normalizeSandboxClientCreateArgs(args, manifestOptions);
    const options = { ...this.#defaults, ...normalized.options };
    if (normalized.snapshot && !isNoopSnapshotSpec(normalized.snapshot)) {
      throw new SandboxUnsupportedFeatureError(
        `Gregale sessions do not take ${normalized.snapshot.type} snapshots; persist with session.persistSnapshot() and create with options.snapshotId`,
        { type: normalized.snapshot.type },
      );
    }
    validateManifest(normalized.manifest);
    const environment = await normalized.manifest.resolveEnvironment();
    return { normalized, options, environment };
  }

  async resume(
    state: GregaleSandboxSessionState,
    options?: SandboxClientResumeOptions<GregaleSandboxClientOptions>,
  ): Promise<GregaleSandboxSession> {
    this.#checkState(state);
    const session = this.#session(
      { ...state, backendId: 'gregale', environment: await state.manifest.resolveEnvironment() },
      { ...this.#defaults, ...options?.clientOptions },
    );
    const acceptOlder = (options?.clientOptions ?? this.#defaults).acceptOlderVolumeVersions === true;
    try {
      // A paused persistent session is resumed, then waited for.
      await session.resumeIfPaused({ acceptOlderVolumeVersions: acceptOlder });
      await session.waitReady();
    } catch (err) {
      if (err instanceof GregaleApiError && err.status === 404) {
        throw new SandboxLifecycleError(`Gregale sandbox ${state.sandboxId} no longer exists`, { sandboxId: state.sandboxId });
      }
      throw err;
    }
    return session;
  }

  /** The account's checkpoints. */
  async listCheckpoints(): Promise<GregaleCheckpoint[]> {
    const list = await this.#api.control<{ items: CheckpointView[] }>('GET', '/v1/sandbox-checkpoints');
    return list.items.map(checkpoint);
  }

  /** A checkpoint by name or ID. */
  async getCheckpoint(nameOrId: string): Promise<GregaleCheckpoint> {
    return checkpoint(await this.#api.control<CheckpointView>('GET', `/v1/sandbox-checkpoints/${encodeURIComponent(nameOrId)}`));
  }

  /** Deletes a checkpoint; sessions started from it keep running. */
  async deleteCheckpoint(nameOrId: string): Promise<void> {
    await this.#api.control('DELETE', `/v1/sandbox-checkpoints/${encodeURIComponent(nameOrId)}`);
  }

  /**
   * Gregale only: starts `count` sessions (1 by default, at most the plan's
   * SandboxForkMax) from a ready checkpoint, each with its memory and disk,
   * and resolves once they all run. If one fails to start, all of them are
   * deleted and the error is thrown. `name` names the session, or several
   * sessions name-1, name-2 and so on; if one is taken, none starts.
   */
  async startCheckpoint(
    nameOrId: string,
    options: { count?: number; name?: string; kind?: 'ephemeral' | 'persistent'; labels?: Record<string, string> } = {},
  ): Promise<GregaleSandboxSession[]> {
    const count = options.count ?? 1;
    if (!Number.isInteger(count) || count < 1) throw new SandboxConfigurationError('count must be a whole number of at least 1', { count });
    const page = await this.#api.control<{ sessions: SandboxView[] }>('POST', `/v1/sandbox-checkpoints/${encodeURIComponent(nameOrId)}/start`, {
      json: { count, name: options.name || undefined, kind: options.kind, labels: options.labels },
    });
    const sessions = page.sessions.map((view) =>
      this.#session(
        { backendId: 'gregale', sandboxId: view.id, apiBase: this.#api.apiBase, manifest: new Manifest(), workspaceReady: true },
        this.#defaults,
      ),
    );
    const started = await Promise.allSettled(sessions.map((s) => s.waitReady()));
    const failed = started.find((r): r is PromiseRejectedResult => r.status === 'rejected');
    if (failed) {
      await Promise.all(sessions.map((s) => s.delete().catch(() => undefined)));
      throw failed.reason;
    }
    return sessions;
  }

  /**
   * Creates a named volume: empty, of sizeGb, or from a stored version of
   * another of the account's volumes (it shares that version's chunks, and
   * attaches once the copy is stored).
   */
  async createVolume(
    name: string,
    options: { sizeGb?: number; fromVersion?: string; labels?: Record<string, string> } = {},
  ): Promise<GregaleVolume> {
    if (!options.sizeGb && !options.fromVersion) throw new SandboxConfigurationError('createVolume needs sizeGb or fromVersion', { name });
    return volume(
      await this.#api.control<VolumeView>('POST', '/v1/sandbox-volumes', {
        json: { name, size_gb: options.sizeGb, from_version: options.fromVersion, labels: options.labels },
      }),
    );
  }

  /** The account's named volumes. */
  async listVolumes(): Promise<GregaleVolume[]> {
    const list = await this.#api.control<{ items: VolumeView[] }>('GET', '/v1/sandbox-volumes');
    return list.items.map(volume);
  }

  /** A named volume by name or ID. */
  async getVolume(nameOrId: string): Promise<GregaleVolume> {
    return volume(await this.#api.control<VolumeView>('GET', `/v1/sandbox-volumes/${encodeURIComponent(nameOrId)}`));
  }

  /** A named volume's stored versions, newest first. */
  async listVolumeVersions(nameOrId: string): Promise<GregaleVolumeVersion[]> {
    const list = await this.#api.control<{ items: VolumeVersionView[] }>('GET', `/v1/sandbox-volumes/${encodeURIComponent(nameOrId)}/versions`);
    return list.items.map(volumeVersion);
  }

  /**
   * Asks the session writing a named volume to store a version now, so
   * sessions that attach it read-only afterwards see its writes, and
   * resolves with the volume once that version is its latestVersion. A
   * volume no session writes resolves at once: its newest version already
   * is its state. With wait false it resolves at once, versionRequestedAt
   * set while the version is pending.
   */
  async publishVolumeVersion(nameOrId: string, options: { wait?: boolean; timeoutMs?: number } = {}): Promise<GregaleVolume> {
    const path = `/v1/sandbox-volumes/${encodeURIComponent(nameOrId)}`;
    let v = volume(await this.#api.control<VolumeView>('POST', `${path}/versions`));
    if (options.wait === false) return v;
    const timeout = options.timeoutMs ?? 120_000;
    const deadline = Date.now() + timeout;
    for (let delay = 250; v.versionRequestedAt; delay = Math.min(delay * 2, 2_000)) {
      if (Date.now() >= deadline) {
        throw new SandboxLifecycleError(`volume ${nameOrId} stored no version within ${timeout} ms`, { volume: nameOrId });
      }
      await new Promise((resolve) => setTimeout(resolve, delay));
      v = volume(await this.#api.control<VolumeView>('GET', path));
    }
    return v;
  }

  /**
   * Makes a named volume no session writes one of its stored versions again,
   * and resolves once it is. The state before stays a stored version for a
   * day, so rolling back to that undoes it.
   */
  async rollbackVolume(nameOrId: string, version: string, options: { wait?: boolean; timeoutMs?: number } = {}): Promise<GregaleVolume> {
    const path = `/v1/sandbox-volumes/${encodeURIComponent(nameOrId)}`;
    const first = volume(await this.#api.control<VolumeView>('POST', `${path}/rollback`, { json: { version } }));
    if (options.wait === false || !first.copyFromVersion) return first;
    const timeout = options.timeoutMs ?? 300_000;
    const deadline = Date.now() + timeout;
    let v = first;
    for (let delay = 250; v.copyFromVersion; delay = Math.min(delay * 2, 2_000)) {
      if (Date.now() >= deadline) {
        throw new SandboxLifecycleError(`volume ${nameOrId} was not rolled back within ${timeout} ms`, { volume: nameOrId });
      }
      await new Promise((resolve) => setTimeout(resolve, delay));
      v = volume(await this.#api.control<VolumeView>('GET', path));
    }
    if (v.latestVersion?.id === first.latestVersion?.id) {
      throw new SandboxLifecycleError(`version ${version} of volume ${nameOrId} could not be read; the volume is unchanged`, { volume: nameOrId });
    }
    return v;
  }

  /** A named volume's files, without a session. */
  volumeFiles(nameOrId: string): VolumeFiles {
    return new VolumeFiles(this.#api, nameOrId);
  }

  /** Grows a named volume while no session writes it; it never shrinks. */
  async resizeVolume(nameOrId: string, sizeGb: number): Promise<GregaleVolume> {
    return volume(await this.#api.control<VolumeView>('PATCH', `/v1/sandbox-volumes/${encodeURIComponent(nameOrId)}`, { json: { size_gb: sizeGb } }));
  }

  /** Deletes a named volume and its versions; refused while a live session attaches it. */
  async deleteVolume(nameOrId: string): Promise<void> {
    await this.#api.control('DELETE', `/v1/sandbox-volumes/${encodeURIComponent(nameOrId)}`);
  }

  /** Browser runs in one call: a page and a goal in, an answer out. */
  get browserRuns(): BrowserRuns {
    return new BrowserRuns(this.#api);
  }

  /** Desktop runs in one call: a goal in, an answer out; the run's desktop closes with it. */
  get desktopRuns(): DesktopOneCallRuns {
    return new DesktopOneCallRuns(this.#api);
  }

  /** The account's saved browser profiles, by name. */
  async listBrowserProfiles(): Promise<GregaleBrowserProfile[]> {
    const list = await this.#api.control<{ items: BrowserProfileView[] }>('GET', '/v1/browser-profiles');
    return list.items.map(profileView);
  }

  /** Deletes a saved browser profile; refused while a live session holds it. */
  async deleteBrowserProfile(name: string): Promise<void> {
    await this.#api.control('DELETE', `/v1/browser-profiles/${encodeURIComponent(name)}`);
  }

  /** The account's saved desktop profiles, by name. */
  async listDesktopProfiles(): Promise<GregaleBrowserProfile[]> {
    const list = await this.#api.control<{ items: BrowserProfileView[] }>('GET', '/v1/desktop-profiles');
    return list.items.map(profileView);
  }

  /** Deletes a saved desktop profile; refused while a live session holds it. */
  async deleteDesktopProfile(name: string): Promise<void> {
    await this.#api.control('DELETE', `/v1/desktop-profiles/${encodeURIComponent(name)}`);
  }

  /**
   * The account's browser recordings, newest first; pass a page's next as
   * before for older ones.
   */
  async listBrowserRecordings(before?: string): Promise<{ items: GregaleBrowserRecording[]; next?: string }> {
    const q = before ? `?before=${encodeURIComponent(before)}` : '';
    const list = await this.#api.control<{ items: BrowserRecordingView[]; next?: string }>('GET', `/v1/browser-recordings${q}`);
    return { items: list.items.map(browserRecording), ...(list.next ? { next: list.next } : {}) };
  }

  /** Deletes a session's browser recording. */
  async deleteBrowserRecording(sandboxId: string): Promise<void> {
    await this.#api.control('DELETE', `/v1/sandboxes/${encodeURIComponent(sandboxId)}/recording`);
  }

  async delete(state: GregaleSandboxSessionState): Promise<void> {
    this.#checkState(state);
    await this.#session(state, this.#defaults).delete();
  }

  /** Only the session's identity: its token is re-minted on resume. */
  async serializeSessionState(state: GregaleSandboxSessionState): Promise<Record<string, unknown>> {
    return { sandboxId: state.sandboxId, apiBase: state.apiBase };
  }

  async deserializeSessionState(state: Record<string, unknown>): Promise<GregaleSandboxSessionState> {
    const manifest = state.manifest instanceof Manifest ? state.manifest : new Manifest((state.manifest ?? {}) as ConstructorParameters<typeof Manifest>[0]);
    const out: GregaleSandboxSessionState = {
      backendId: 'gregale',
      sandboxId: String(state.sandboxId ?? ''),
      apiBase: String(state.apiBase ?? ''),
      manifest,
      workspaceReady: state.workspaceReady !== false,
    };
    this.#checkState(out);
    return out;
  }

  validateSessionStateForResume(input: SandboxSessionResumeValidationInput<GregaleSandboxSessionState>): void {
    const state = input.state as Partial<GregaleSandboxSessionState>;
    this.#checkState({ sandboxId: String(state.sandboxId ?? ''), apiBase: String(state.apiBase ?? '') });
  }

  /**
   * A serialized state may come from anywhere: it names a session, never
   * where the API key goes. A state for another API origin is refused.
   */
  #checkState(state: Pick<GregaleSandboxSessionState, 'sandboxId' | 'apiBase'>): void {
    if (!SANDBOX_ID.test(state.sandboxId)) {
      throw new SandboxConfigurationError('the session state names no Gregale sandbox', { sandboxId: state.sandboxId });
    }
    if (state.apiBase.replace(/\/+$/, '') !== this.#api.apiBase) {
      throw new SandboxConfigurationError(`the session state is for ${state.apiBase}, not this client's ${this.#api.apiBase}`, {
        apiBase: state.apiBase,
      });
    }
  }

  #session(state: GregaleSandboxSessionState, options: GregaleSandboxClientOptions): GregaleSandboxSession {
    const sessionOptions: GregaleSessionOptions = { portVisibility: options.portVisibility, portAllowedIps: options.portAllowedIps, readyTimeoutMs: options.readyTimeoutMs };
    return new GregaleSandboxSession({ state, api: this.#api, options: sessionOptions });
  }
}

/** A browser or desktop profile as the API lists it. */
function profileView(p: BrowserProfileView): GregaleBrowserProfile {
  return {
    name: p.name,
    bytes: p.bytes,
    generation: p.generation,
    createdAt: p.created_at,
    updatedAt: p.updated_at,
    lastUsedAt: p.last_used_at,
    ...(p.in_use_by ? { inUseBy: p.in_use_by } : {}),
    ...(p.expires_at ? { expiresAt: p.expires_at } : {}),
  };
}

/** Rules for the npm and PyPI packages a session installs (ADR-20270101150000). */
export interface GregalePackageRules {
  /** Packages on the public malware list: 'report' records them, 'block' refuses them. */
  malware?: 'off' | 'report' | 'block';
  /** Refuse versions published less than this many days ago, at most 90. */
  minAgeDays?: number;
  /** Packages the age rule skips: 'npm:@acme/ui', 'pypi:example@1.2'. */
  ageExempt?: string[];
  /** Packages refused whatever their age, in the same form. */
  deny?: string[];
}

/** rules as the API takes them. */
export function packageRulesWire(rules: GregalePackageRules | undefined): Record<string, unknown> | undefined {
  if (rules === undefined) return undefined;
  return { malware: rules.malware, min_age_days: rules.minAgeDays, age_exempt: rules.ageExempt, deny: rules.deny };
}

/** The create request for options, as POST /v1/sandboxes takes it. */
function createBody(options: GregaleSandboxClientOptions): Record<string, unknown> {
  // ADR-20261206194509: logins load into a browser, so refuse before a VM boots.
  if (options.storageState !== undefined && !options.browser) throw new TypeError('storageState needs browser: true');
  let network = options.network;
  if (options.networkPolicy) {
    // A named network policy is for web sessions (ADR-20261230143000 §2).
    if (network !== undefined && network !== 'web') throw new TypeError("networkPolicy needs network 'web'");
    network = 'web';
  }
  if (options.egressProxy) {
    // A customer egress proxy is for web sessions (ADR-20261202083459 §1).
    if (network !== undefined && network !== 'web') throw new TypeError("egressProxy needs network 'web'");
    network = 'web';
  }
  if (options.staticEgress) {
    // ADR-20261220090000 §1: a proxied session leaves from the proxy's address.
    if (options.egressProxy) throw new TypeError('staticEgress and egressProxy exclude each other');
    if (network === 'none') throw new TypeError("staticEgress needs network 'web' or 'registries'");
    network ??= 'web';
  }
  if (options.credentials?.length) {
    // The gateway brokers only where it sees the traffic (ADR-20261208174206 §6).
    if (network === 'none') throw new TypeError("credentials need network 'web' or 'registries'");
    network ??= 'web';
  }
  if (options.checkpoint) return checkpointCreateBody(options);
  return {
    preset: options.preset ?? 'codex',
    volumes: volumesWire(options.volumes),
    ram_mb: options.ramMb,
    network: network
      ? { mode: network, policy: options.networkPolicy || undefined, egress_proxy: options.egressProxy || undefined, static_egress: options.staticEgress || undefined }
      : undefined,
    idle_timeout_s: options.idleTimeoutS,
    lifetime_s: options.lifetimeS,
    labels: options.labels,
    name: options.name,
    tenant: options.tenant,
    snapshot_id: options.snapshotId,
    browser: options.browser || undefined,
    docker: options.docker || undefined,
    registry_credentials: options.registryCredentials
      ? { project: options.registryCredentials.project, registries: options.registryCredentials.registries }
      : undefined,
    kind: options.kind,
    volume_gb: options.volumeGb,
    vcpu: options.vcpu,
    paused_retention_s: options.pausedRetentionS,
    browser_profile: options.browserProfile,
    desktop_profile: options.desktopProfile,
    record: options.record || undefined,
    max_actions: options.maxActions || undefined,
    locale: options.locale || undefined,
    timezone: options.timezone || undefined,
    geolocation: options.geolocation,
    device: options.device || undefined,
    viewport: options.viewport,
    user_agent: options.userAgent || undefined,
    capture_bodies: options.captureBodies || undefined,
    allow_payment_frames: options.allowPaymentFrames || undefined,
    dialogs: options.dialogs || undefined,
    request_rules: requestRulesWire(options.requestRules),
    block_resource_types: options.blockResourceTypes?.length ? options.blockResourceTypes : undefined,
    credentials: options.credentials?.length ? options.credentials : undefined,
    packages: packageRulesWire(options.packages),
  };
}

/** Options a session started from a checkpoint may still take; the rest is the checkpoint's. */
const CHECKPOINT_OPTIONS = new Set(['checkpoint', 'name', 'kind', 'labels', 'idleTimeoutS', 'lifetimeS', 'portVisibility', 'portAllowedIps', 'readyTimeoutMs', 'acceptOlderVolumeVersions']);

/**
 * The create request of a session from a checkpoint: it takes the
 * checkpoint's shape, so apid refuses any other field (ADR-20261209094558
 * §1.1); refuse it before the request.
 */
function checkpointCreateBody(options: GregaleSandboxClientOptions): Record<string, unknown> {
  const extra = Object.entries(options)
    .filter(([k, v]) => v !== undefined && !CHECKPOINT_OPTIONS.has(k))
    .map(([k]) => k);
  if (extra.length) {
    throw new TypeError(`a session from a checkpoint takes the checkpoint's shape; drop ${extra.sort().join(', ')}`);
  }
  return {
    checkpoint: options.checkpoint,
    name: options.name,
    kind: options.kind,
    labels: options.labels,
    idle_timeout_s: options.idleTimeoutS,
    lifetime_s: options.lifetimeS,
  };
}

/** Waits until a new session runs and builds its workspace from the manifest. */
/** Marks a getOrCreate session whose workspace its creator fills. */
const SETUP_LABEL = 'gregale-workspace';
const SETUP_FILE = '/workspace/.gregale-workspace';

/** Waits until the getOrCreate that started the session has filled its workspace. */
async function waitForSetup(session: GregaleSandboxSession, setup: string, timeoutMs: number): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  for (let delay = 250; ; delay = Math.min(delay * 2, 2_000)) {
    if (await session.pathExists(SETUP_FILE)) {
      if (new TextDecoder().decode(await session.readFile({ path: SETUP_FILE })) === setup) return;
    }
    if (Date.now() >= deadline) {
      throw new SandboxLifecycleError(
        `Gregale sandbox ${session.sandboxId} is still being filled by the getOrCreate that started it, or that call stopped partway: delete it to start again, or use it as it is with resume()`,
        { sandboxId: session.sandboxId },
      );
    }
    await new Promise((resolve) => setTimeout(resolve, delay));
    // Throws once the creator has given up and deleted it.
    await session.waitReady();
  }
}

async function startSession(session: GregaleSandboxSession, manifest: Manifest, options: GregaleSandboxClientOptions): Promise<void> {
  await session.waitReady();
  await session.applyManifest(manifest);
  session.state.workspaceReady = true;
  if (options.storageState !== undefined) await session.loadStorageState(options.storageState);
}
