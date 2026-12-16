// A Mastra workspace sandbox over a Gregale sandbox session.
//
// Mastra's Workspace gives an agent its execute-command, background-process
// and computer-use tools, preview URLs and file uploads through a
// WorkspaceSandbox. This provider implements one with the E2B-compatible
// Gregale client (@gregale/sandbox-e2b): start() creates a session, or
// reconnects to the one it already has (or the one named by sandboxId);
// executeCommand runs through bash in the session; processes are background
// commands; filesystem is the session's disk; computer drives a desktop
// session; stop() pauses a persistent session; destroy() ends the session.

import {
  MastraSandbox,
  SandboxAbortError,
  type CommandResult,
  type ExecuteCommandOptions,
  type MastraSandboxOptions,
  type ProviderStatus,
  type SandboxFileInput,
  type SandboxComputer,
  type SandboxInfo,
  type SandboxNetworking,
  type SandboxStartResult,
  type WriteFilesOptions,
} from '@mastra/core/workspace';
import { CommandExitError, Desktop, Sandbox, SandboxNotFoundError, UnsupportedError, type SandboxOpts } from '@gregale/sandbox-e2b';
import { GregaleComputer } from './computer.js';
import { GregaleSandboxFilesystem } from './filesystem.js';
import { GregaleProcessManager } from './processes.js';
import { shellQuote } from './quote.js';
import { randomUUID } from 'node:crypto';

export interface GregaleSandboxOptions extends Omit<MastraSandboxOptions, 'processes'> {
  /** Mastra's logical id for this sandbox; a random one by default. */
  id?: string;
  /** Reattach to this Gregale session on the first start instead of creating one. */
  sandboxId?: string;
  /**
   * The session's preset: ubuntu (the default), code-interpreter, desktop,
   * or a template. desktop (Pro and Scale) also gives the agent Mastra's
   * computer-use tools.
   */
  template?: string;
  /**
   * How long a spawned background process may run, in ms, when the spawn
   * sets no timeout. Gregale ends every command at a limit: 60 s by default,
   * at most the plan's cap (300 s Hobby, 1,800 s Pro, 3,600 s Scale).
   */
  processTimeoutMs?: number;
  /**
   * Options for Sandbox.create and Sandbox.connect: apiKey (GREGALE_API_KEY
   * by default), network, kind, ports, portVisibility, credentials, timeoutMs
   * and the rest of @gregale/sandbox-e2b's SandboxOpts.
   */
  sandboxOptions?: SandboxOpts;
  /** Replaces the instructions the agent's tools describe the sandbox with. */
  instructions?: string;
}

/** The exit code a timed-out command reports, as Mastra's local sandbox does. */
export const TIMED_OUT_EXIT_CODE = 124;

const DEFAULT_TEMPLATE = 'ubuntu';

function definedEnv(env: Record<string, string | undefined> | NodeJS.ProcessEnv | undefined): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(env ?? {})) if (v !== undefined) out[k] = v;
  return out;
}

function isAbort(err: unknown): boolean {
  return err instanceof Error && err.name === 'AbortError';
}

/** A Gregale sandbox session as a Mastra WorkspaceSandbox. */
export class GregaleSandbox extends MastraSandbox<Sandbox> {
  readonly id: string;
  readonly name = 'GregaleSandbox';
  readonly provider = 'gregale';
  status: ProviderStatus = 'pending';
  override readonly networking: SandboxNetworking;
  override readonly processes: GregaleProcessManager;
  /** The session's disk; pass it as the Workspace's filesystem for Mastra's file tools. */
  readonly filesystem: GregaleSandboxFilesystem;
  override readonly computer?: SandboxComputer = undefined;
  /** A spawned process's default time limit in ms; see GregaleSandboxOptions. */
  readonly processTimeoutMs?: number;

  readonly #template: string;
  readonly #opts: SandboxOpts;
  readonly #instructions?: string;
  #preferredId?: string;
  #sandbox?: Sandbox;
  #createdAt?: Date;

  constructor(options: GregaleSandboxOptions = {}) {
    const processes = new GregaleProcessManager();
    super({ ...options, name: 'GregaleSandbox', processes });
    this.processes = processes;
    this.processTimeoutMs = options.processTimeoutMs;
    this.id = options.id ?? `gregale-${randomUUID()}`;
    this.#template = options.template ?? DEFAULT_TEMPLATE;
    this.#opts = { ...options.sandboxOptions };
    this.#instructions = options.instructions;
    this.#preferredId = options.sandboxId;
    this.networking = { getPortUrl: (port) => this.#portUrl(port) };
    this.filesystem = new GregaleSandboxFilesystem(this);
    if (this.#template === 'desktop') {
      this.computer = new GregaleComputer(async () => {
        await this.ensureRunning();
        return this.instance as Desktop;
      });
    }
  }

  /** A desktop session is a Desktop, so computer-use calls reach gregale-desktop. */
  get #class(): typeof Sandbox {
    return this.#template === 'desktop' ? Desktop : Sandbox;
  }

  /** The Gregale session id once started; persist it to reattach with sandboxId. */
  get sandboxId(): string | undefined {
    return this.#sandbox?.sandboxId ?? this.#preferredId;
  }

  /**
   * The @gregale/sandbox-e2b session, for what Mastra has no tool for: the
   * browser, checkpoints, forks, file watching.
   */
  get instance(): Sandbox {
    if (!this.#sandbox) throw new Error(`GregaleSandbox ${this.id} has not started; call start() first`);
    return this.#sandbox;
  }

  /**
   * Creates a session, or reconnects to the one this sandbox already had
   * (or sandboxId named). Sandbox.connect resumes a paused session. A
   * session this sandbox created that has since ended (idle expiry, its
   * lifetime, a kill elsewhere) is replaced with a new one; a sandboxId the
   * caller named that has ended fails the start.
   */
  override async start(): Promise<SandboxStartResult> {
    const own = this.#sandbox?.sandboxId;
    const existing = own ?? this.#preferredId;
    if (existing) {
      try {
        this.#sandbox = await this.#class.connect(existing, this.#opts);
        this.#preferredId = undefined;
        this.#createdAt ??= new Date();
        return { outcome: 'connected' };
      } catch (err) {
        if (!own || !(err instanceof SandboxNotFoundError)) throw err;
        this.#sandbox = undefined;
      }
    }
    this.#sandbox = await this.#class.create(this.#template, this.#opts);
    this.#createdAt = new Date();
    return { outcome: 'created' };
  }

  /**
   * Pauses a persistent session (its memory and /workspace are kept and the
   * next start resumes it). An ephemeral session cannot pause; it freezes on
   * its own when idle, so stop leaves it to do that.
   */
  override async stop(): Promise<void> {
    if (!this.#sandbox) return;
    try {
      await this.#sandbox.pause();
    } catch (err) {
      if (!(err instanceof UnsupportedError)) throw err;
    }
  }

  /** Ends the session; its /workspace goes with it unless it was persisted. */
  override async destroy(): Promise<void> {
    if (this.#sandbox) {
      // Forget the session only once it is gone, so a failed kill can be retried.
      await this.#sandbox.kill();
      this.#sandbox = undefined;
      return;
    }
    if (this.#preferredId) {
      await Sandbox.kill(this.#preferredId, this.#opts);
      this.#preferredId = undefined;
    }
  }

  override async executeCommand(command: string, args: string[] = [], options: ExecuteCommandOptions = {}): Promise<CommandResult> {
    await this.ensureRunning();
    const full = args.length ? `${command} ${args.map(shellQuote).join(' ')}` : command;
    const timeoutMs = options.timeout ?? this.defaultCommandTimeout;
    const cwd = options.cwd ?? this.workingDirectory;
    const envs = { ...definedEnv(this.getEnv()), ...definedEnv(options.env) };
    const started = Date.now();
    let res: { exitCode: number; stdout: string; stderr: string; error?: string; truncated?: boolean };
    try {
      res = await this.instance.commands.run(full, {
        ...(cwd ? { cwd } : {}),
        ...(Object.keys(envs).length ? { envs } : {}),
        ...(timeoutMs ? { timeoutMs } : {}),
        ...(options.onStdout ? { onStdout: options.onStdout } : {}),
        ...(options.onStderr ? { onStderr: options.onStderr } : {}),
        ...(options.abortSignal ? { signal: options.abortSignal } : {}),
      });
    } catch (err) {
      if (err instanceof CommandExitError) {
        res = { exitCode: err.exitCode, stdout: err.stdout, stderr: err.stderr, error: err.error, truncated: err.truncated };
      } else if (options.abortSignal?.aborted || isAbort(err)) {
        throw new SandboxAbortError('command', options.abortSignal?.reason ?? err);
      } else {
        throw err;
      }
    }
    const result: CommandResult = {
      success: res.exitCode === 0,
      exitCode: res.exitCode,
      stdout: res.stdout,
      stderr: res.stderr,
      executionTimeMs: Date.now() - started,
      command: full,
      ...(args.length ? { args: [...args] } : {}),
    };
    if (res.truncated) {
      // The guest cut the output at the plan's cap; say so where the model reads it.
      result.stderr = `${result.stderr}\n[output truncated: the command printed more than the plan's output cap]`;
      result.stdoutTruncated = true;
      result.stderrTruncated = true;
    }
    if (res.error === 'the command timed out') {
      return { ...result, success: false, exitCode: TIMED_OUT_EXIT_CODE, timedOut: true, stderr: `${res.stderr}\nProcess timed out after ${timeoutMs ?? 60_000}ms` };
    }
    if (res.error === 'the command was killed') return { ...result, success: false, killed: true };
    return result;
  }

  /** Writes each file through the session's file API; parent directories are created. */
  override async writeFiles(files: SandboxFileInput[], options: WriteFilesOptions = {}): Promise<void> {
    await this.ensureRunning();
    for (const f of files) {
      options.abortSignal?.throwIfAborted();
      const data = typeof f.content === 'string' ? f.content : new Uint8Array(f.content.buffer, f.content.byteOffset, f.content.byteLength);
      await this.instance.files.write(f.path, data);
      if (f.mode !== undefined) {
        await this.instance.commands.run(`chmod ${f.mode.toString(8)} ${shellQuote(f.path)}`);
      }
    }
  }

  override async getInfo(): Promise<SandboxInfo> {
    const info: SandboxInfo = {
      id: this.id,
      name: this.name,
      provider: this.provider,
      status: this.status,
      createdAt: this.#createdAt ?? new Date(),
      metadata: { sandboxId: this.sandboxId, template: this.#template },
    };
    if (this.#sandbox && this.status === 'running') {
      const live = await this.#sandbox.getInfo();
      info.timeoutAt = live.endAt;
      info.resources = { cpuCores: live.cpuCount, memoryMB: live.memoryMB };
    }
    return info;
  }

  override getInstructions(): string {
    if (this.#instructions !== undefined) return this.#instructions;
    return [
      'Commands run in a Gregale sandbox: a Linux microVM with bash, git, python3 and node.',
      'Work in /workspace, which persists for the session. Commands run as an unprivileged user.',
      'A command has a time limit (60 s unless the tool sets one), within the plan\'s cap.',
    ].join(' ');
  }

  /**
   * The preview URL of a port in the session, exposing it first. A private
   * port's URL carries its short-lived preview token as
   * ?gregale_preview_token=, which sets a cookie on the preview host; treat
   * the URL as a credential until it expires.
   */
  async #portUrl(port: number): Promise<string | null> {
    await this.ensureRunning();
    const host = await this.instance.exposePort(port);
    const url = new URL(`https://${host}/`);
    const token = this.instance.previewToken(port);
    if (token) url.searchParams.set('gregale_preview_token', token);
    return url.toString();
  }
}
