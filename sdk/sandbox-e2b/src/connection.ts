// One session's connection: its token, re-minted from the API key as it
// nears expiry, and its data-plane calls.

import { Api, ApiError, toSandboxError, type RequestArgs } from './api.js';
import { SandboxError, SandboxNotFoundError, TimeoutError, VolumeVersionBehindError } from './errors.js';

/** A session as the API shows it. */
export type SandboxView = {
  mcp?: { url?: string };
  id: string;
  name?: string;
  /** A get_or_create answered with a session that was already open. */
  reused?: boolean;
  state: 'queued' | 'starting' | 'ready' | 'frozen' | 'pausing' | 'paused' | 'resuming' | 'closed' | 'expired' | 'failed';
  /** ephemeral or persistent (ADR-20261122132055). */
  kind?: 'ephemeral' | 'persistent';
  preset: string;
  /** The sandbox template the session boots, if any. */
  template?: string;
  ram_mb: number;
  network: { mode: string };
  idle_timeout_s: number;
  expires_at: string;
  labels: Record<string, string>;
  outcome?: { code: string; message?: string };
  close_requested_at?: string;
  created_at: string;
  token?: string;
  token_expires_at?: string;
  vcpu?: number;
  volume_gb?: number;
  resume_requested_at?: string;
  paused_at?: string;
  durability?: 'node' | 'remote';
  forked_from?: string;
  checkpoint_id?: string;
  stored_bytes?: number;
};

// A paused persistent session is live: it resumes (ADR-20261122132055).
export const LIVE = new Set(['queued', 'starting', 'ready', 'frozen', 'pausing', 'paused', 'resuming']);
/** The states of a persistent session that has no running VM. */
export const PAUSED = new Set(['pausing', 'paused', 'resuming']);
export const PLACED = new Set(['ready', 'frozen']);
// A call's token works in these: a paused session's token names no VM, and
// the data plane resumes the session on the call (ADR-20261122132055).
const CALLABLE = new Set([...PLACED, ...PAUSED]);
const MARGIN_MS = 60_000;
/**
 * A data-plane answer whose call resumed the session, or found it moved,
 * carries a fresh token and its expiry (ADR-20261122132055 §1).
 */
export const TOKEN_HEADER = 'X-Gregale-Sandbox-Token';
export const TOKEN_EXPIRES_HEADER = 'X-Gregale-Sandbox-Token-Expires-At';

export const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

export class Connection {
  readonly api: Api;
  readonly sandboxId: string;
  /** The session's environment, sent with every command. */
  readonly envs: Record<string, string>;
  readonly readyTimeoutMs: number;
  /** Set once a resume was asked for, so a refusal ends the wait. */
  resumeAsked = false;
  #token?: { value: string; expires: number };

  constructor(args: { api: Api; sandboxId: string; envs?: Record<string, string>; readyTimeoutMs?: number }) {
    this.api = args.api;
    this.sandboxId = args.sandboxId;
    this.envs = args.envs ?? {};
    this.readyTimeoutMs = args.readyTimeoutMs ?? 120_000;
  }

  get path(): string {
    return `/v1/sandboxes/${this.sandboxId}`;
  }

  /** Reads the session, keeping the token the read minted. */
  async read(args: RequestArgs = {}): Promise<SandboxView> {
    let view: SandboxView;
    try {
      view = await this.api.control<SandboxView>('GET', this.path, args);
    } catch (err) {
      throw toSandboxError(err, `sandbox ${this.sandboxId}`);
    }
    this.#token = view.token && view.token_expires_at ? { value: view.token, expires: Date.parse(view.token_expires_at) } : undefined;
    return view;
  }

  /** Waits until the session runs on a node; fails if it has ended. */
  async waitReady(args: RequestArgs = {}): Promise<SandboxView> {
    return this.#waitFor(PLACED, args);
  }

  /** Waits until a read mints a token in one of states; fails if the session has ended. */
  async #waitFor(states: Set<string>, args: RequestArgs = {}): Promise<SandboxView> {
    const deadline = Date.now() + this.readyTimeoutMs;
    let delay = 250;
    for (;;) {
      const view = await this.read(args);
      if (!LIVE.has(view.state) || view.close_requested_at) {
        throw new SandboxNotFoundError(
          `sandbox ${this.sandboxId} is ${view.close_requested_at ? 'closing' : view.state}${view.outcome ? ` (${view.outcome.code})` : ''}`,
        );
      }
      if (states.has(view.state) && this.#token) return view;
      if (this.resumeAsked && view.state === 'paused' && !view.resume_requested_at && view.outcome) {
        // The resume was refused and the session is back to paused, saying
        // why (ADR-20261209094558 amendment 1).
        const why = `sandbox ${this.sandboxId} did not resume: ${view.outcome.code}${view.outcome.message ? ` (${view.outcome.message})` : ''}`;
        throw view.outcome.code === 'sandbox_volume_version_behind' ? new VolumeVersionBehindError(why) : new SandboxError(why);
      }
      if (Date.now() >= deadline) throw new TimeoutError(`sandbox ${this.sandboxId} did not start within ${this.readyTimeoutMs} ms`);
      await sleep(delay);
      delay = Math.min(delay * 2, 2_000);
    }
  }

  /** A token the data plane takes, for a call that names this session in its body. */
  async token(): Promise<string> {
    return this.#token_();
  }

  async #token_(): Promise<string> {
    // Not waitReady: a paused session would never get there, while its fresh
    // token makes the call resume it.
    if (!this.#token || this.#token.expires - MARGIN_MS <= Date.now()) await this.#waitFor(CALLABLE);
    return this.#token!.value;
  }

  /**
   * A data-plane call. A fresh token an answer carries is kept for the next
   * calls; a token the data plane no longer takes is re-minted once, unless
   * the refusal itself carried a fresh one (an upload that met the session's
   * old VM), which the retry uses.
   */
  async call(method: string, sub: string, args: RequestArgs = {}): Promise<Response> {
    const path = this.path + sub;
    try {
      try {
        return this.#adopt(await this.api.data(method, path, await this.#token_(), args));
      } catch (err) {
        if (!(err instanceof ApiError)) throw err;
        const fresh = this.#adoptHeaders(err.headers);
        const stale = (err.status === 404 && err.code === '') || err.code === 'sandbox_not_ready';
        if (!stale) throw err;
        if (!fresh) this.#token = undefined;
        return this.#adopt(await this.api.data(method, path, await this.#token_(), args));
      }
    } catch (err) {
      throw toSandboxError(err, `${method} ${sub}`);
    }
  }

  #adopt(res: Response): Response {
    this.#adoptHeaders(res.headers);
    return res;
  }

  /** Keeps a fresh token from an answer's headers; reports whether there was one. */
  #adoptHeaders(headers?: Headers): boolean {
    const value = headers?.get(TOKEN_HEADER);
    const expires = Date.parse(headers?.get(TOKEN_EXPIRES_HEADER) ?? '');
    if (!value || Number.isNaN(expires)) return false;
    this.#token = { value, expires };
    return true;
  }

  async json<T>(method: string, sub: string, args: RequestArgs = {}): Promise<T> {
    return (await (await this.call(method, sub, args)).json()) as T;
  }

  async controlBytes(method: string, sub: string, args: RequestArgs = {}): Promise<Uint8Array> {
    try {
      return await this.api.controlBytes(method, this.path + sub, args);
    } catch (err) {
      throw toSandboxError(err, `${method} ${this.path + sub}`);
    }
  }

  async control<T>(method: string, sub: string, args: RequestArgs = {}): Promise<T> {
    try {
      return await this.api.control<T>(method, this.path + sub, args);
    } catch (err) {
      throw toSandboxError(err, `${method} ${this.path + sub}`);
    }
  }
}
