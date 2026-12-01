// GregaleSandboxClient: an OpenAI Agents SDK SandboxClient whose sessions
// are Gregale sandbox sessions (ADR-20261027090013 §8). The model call
// stays in the developer's process; commands and files run in a microVM on
// Gregale.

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
import { GregaleSandboxSession, validateManifest, type GregaleSandboxSessionState, type GregaleSessionOptions } from './session.js';

export interface GregaleSandboxClientOptions extends SandboxClientOptions {
  /** The harness preset: codex (default), opencode or claude-code. */
  preset?: string;
  /** VM memory, a multiple of 512 within the plan's AgentRunRAMMBMax. */
  ramMb?: number;
  /** Egress: none, registries (default: package registries over 443) or web. */
  network?: 'none' | 'registries' | 'web';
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
   * Boot with the sandbox browser running: the session is ready once
   * Chromium answers, and startBrowser() returns at once. Needs ramMb of at
   * least 1024.
   */
  browser?: boolean;
  /**
   * Start the browser on a saved, account-scoped profile (needs browser).
   * read_write (default) saves it back at close, on saveBrowserProfile()
   * and when a person hands back control in the live view; one live session
   * at a time may hold a profile read_write.
   */
  browserProfile?: { name: string; mode?: 'read_write' | 'read_only' };
  /**
   * Record the browser session (needs browser): its frames, paused while a
   * person holds control, and a timeline of its actions, kept for the
   * plan's retention days. session.recording() reads it.
   */
  record?: boolean;
  /** Visibility of ports resolveExposedPort exposes; private by default. */
  portVisibility?: 'private' | 'public';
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
}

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
};

type BrowserProfileView = {
  name: string;
  bytes: number;
  generation: number;
  created_at: string;
  updated_at: string;
  last_used_at: string;
  in_use_by?: string;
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
    const normalized = normalizeSandboxClientCreateArgs(args, manifestOptions);
    const options = { ...this.#defaults, ...normalized.options };
    if (normalized.snapshot && !isNoopSnapshotSpec(normalized.snapshot)) {
      throw new SandboxUnsupportedFeatureError(
        `Gregale sessions do not take ${normalized.snapshot.type} snapshots; persist with session.persistSnapshot() and create with options.snapshotId`,
        { type: normalized.snapshot.type },
      );
    }
    // Refuse what cannot be built before a VM is started for it.
    validateManifest(normalized.manifest);
    const environment = await normalized.manifest.resolveEnvironment();
    const view = await this.#api.control<SandboxView>('POST', '/v1/sandboxes', {
      json: {
        preset: options.preset ?? 'codex',
        ram_mb: options.ramMb,
        network: options.network ? { mode: options.network } : undefined,
        idle_timeout_s: options.idleTimeoutS,
        lifetime_s: options.lifetimeS,
        labels: options.labels,
        tenant: options.tenant,
        snapshot_id: options.snapshotId,
        browser: options.browser || undefined,
        kind: options.kind,
        volume_gb: options.volumeGb,
        vcpu: options.vcpu,
        browser_profile: options.browserProfile,
        record: options.record || undefined,
      },
    });
    const session = this.#session(
      { backendId: 'gregale', sandboxId: view.id, apiBase: this.#api.apiBase, manifest: normalized.manifest, environment, workspaceReady: false },
      options,
    );
    try {
      await session.waitReady();
      await session.applyManifest(normalized.manifest);
      session.state.workspaceReady = true;
    } catch (err) {
      await session.delete().catch(() => undefined);
      throw err;
    }
    return session;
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
    try {
      // A paused persistent session is resumed, then waited for.
      await session.resumeIfPaused();
      await session.waitReady();
    } catch (err) {
      if (err instanceof GregaleApiError && err.status === 404) {
        throw new SandboxLifecycleError(`Gregale sandbox ${state.sandboxId} no longer exists`, { sandboxId: state.sandboxId });
      }
      throw err;
    }
    return session;
  }

  /** The account's saved browser profiles, by name. */
  async listBrowserProfiles(): Promise<GregaleBrowserProfile[]> {
    const list = await this.#api.control<{ items: BrowserProfileView[] }>('GET', '/v1/browser-profiles');
    return list.items.map((p) => ({
      name: p.name,
      bytes: p.bytes,
      generation: p.generation,
      createdAt: p.created_at,
      updatedAt: p.updated_at,
      lastUsedAt: p.last_used_at,
      ...(p.in_use_by ? { inUseBy: p.in_use_by } : {}),
    }));
  }

  /** Deletes a saved browser profile; refused while a live session holds it. */
  async deleteBrowserProfile(name: string): Promise<void> {
    await this.#api.control('DELETE', `/v1/browser-profiles/${encodeURIComponent(name)}`);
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
    const sessionOptions: GregaleSessionOptions = { portVisibility: options.portVisibility, readyTimeoutMs: options.readyTimeoutMs };
    return new GregaleSandboxSession({ state, api: this.#api, options: sessionOptions });
  }
}
