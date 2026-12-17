// Mastra's background-process tools over Gregale background commands.
//
// spawn starts a background command (POST …/exec with background: true) and
// follows its output from the start, so a later get(pid) reads what the
// process printed even if nobody waited on it. Gregale gives a background
// command the same time limit as any command: the plan's cap, 60 s unless
// the spawn (or the sandbox's processTimeoutMs) sets one.
//
// A pid is @gregale/sandbox-e2b's number for the command, which counts from
// 1 per session connection. When the sandbox reconnects or replaces its
// session the manager forgets the old handles, so a pid never names two
// processes; a command still running from before is listed under its new
// number and get() adopts it.

import {
  ProcessHandle,
  SandboxProcessManager,
  type CommandResult,
  type ProcessInfo,
  type SpawnProcessOptions,
} from '@mastra/core/workspace';
import { CommandExitError, type CommandHandle, type Sandbox } from '@gregale/sandbox-e2b';
import type { GregaleSandbox } from './sandbox.js';

/** The command time limit Gregale applies when a command sets none, in ms. */
export const DEFAULT_COMMAND_TIMEOUT_MS = 60_000;

function definedEnv(env: Record<string, string | undefined> | NodeJS.ProcessEnv | undefined): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(env ?? {})) if (v !== undefined) out[k] = v;
  return out;
}

/** One Gregale background command as a Mastra process. */
export class GregaleProcessHandle extends ProcessHandle {
  readonly #sandbox: Sandbox;
  #pid = '';
  #command?: CommandHandle;
  #result?: Promise<number>;
  #started = Date.now();
  #limitMs = DEFAULT_COMMAND_TIMEOUT_MS;
  #killed = false;

  constructor(sandbox: Sandbox, options: SpawnProcessOptions = {}) {
    super(options);
    this.#sandbox = sandbox;
  }

  /** The shim's number for the command, as a string; set once it starts. */
  get pid(): string {
    return this.#pid;
  }

  /** Starts the command; called once by the manager before the handle is returned. */
  async start(command: string, options: SpawnProcessOptions, timeoutMs: number | undefined): Promise<void> {
    const envs = definedEnv(options.env);
    if (timeoutMs) this.#limitMs = timeoutMs;
    this.#follow(
      await this.#sandbox.commands.run(command, {
        background: true,
        ...(options.cwd ? { cwd: options.cwd } : {}),
        ...(Object.keys(envs).length ? { envs } : {}),
        ...(timeoutMs ? { timeoutMs } : {}),
        onStdout: (data) => this.emitStdout(data),
        onStderr: (data) => this.emitStderr(data),
      }),
    );
  }

  /**
   * Follows a command this client did not start (another client, or a
   * session it reconnected to). Its output is read from the start of what
   * the guest still holds; its time limit is unknown, so a signal ending it
   * is not reported as a timeout.
   */
  async adopt(pid: number, command: string): Promise<void> {
    this.command = command;
    this.#limitMs = Number.POSITIVE_INFINITY;
    this.#follow(
      await this.#sandbox.commands.connect(pid, {
        onStdout: (data) => this.emitStdout(data),
        onStderr: (data) => this.emitStderr(data),
      }),
    );
  }

  #follow(command: CommandHandle): void {
    this.#command = command;
    this.#pid = String(command.pid);
    this.#started = Date.now();
    this.#result = command.wait().then(
      (r) => r.exitCode,
      (err: unknown) => {
        if (err instanceof CommandExitError) return err.exitCode;
        throw err;
      },
    );
    this.#result.then(
      () => this.notifyExited(),
      () => this.notifyExited(),
    );
  }

  get exitCode(): number | undefined {
    return this.#command?.exitCode;
  }

  override async wait(): Promise<CommandResult> {
    if (!this.#result) throw new Error('the process has not started');
    const exitCode = await this.#result;
    const elapsed = Date.now() - this.#started;
    const signalled = this.#command?.signal !== undefined;
    // Gregale ends a command at its limit with a signal; one ending it at or
    // past the limit, not by our kill, is the timeout.
    const timedOut = signalled && !this.#killed && elapsed >= this.#limitMs;
    return {
      success: exitCode === 0,
      exitCode,
      stdout: this.stdout,
      stderr: this.stderr,
      executionTimeMs: elapsed,
      ...(timedOut ? { timedOut: true } : {}),
      ...(this.#killed ? { killed: true } : {}),
    };
  }

  async kill(): Promise<boolean> {
    if (!this.#command || this.exitCode !== undefined) return false;
    const killed = await this.#command.kill();
    if (killed) this.#killed = true;
    return killed;
  }

  async sendStdin(data: string): Promise<void> {
    if (!this.#command) throw new Error('the process has not started');
    await this.#command.sendStdin(data);
  }

  override async closeStdin(): Promise<void> {
    await this.#sandbox.commands.closeStdin(Number(this.pid));
  }
}

/** Mastra's process manager for a GregaleSandbox. */
export class GregaleProcessManager extends SandboxProcessManager<GregaleSandbox> {
  /** The session connection the tracked pids belong to. */
  #instance?: Sandbox;

  /** The current session; forgets handles numbered by a previous connection. */
  #current(): Sandbox {
    const instance = this.sandbox.instance;
    if (this.#instance !== instance) {
      this._tracked.clear();
      this._dismissed.clear();
      this.#instance = instance;
    }
    return instance;
  }

  override async spawn(command: string, options: SpawnProcessOptions = {}): Promise<ProcessHandle> {
    const handle = new GregaleProcessHandle(this.#current(), options);
    const cwd = options.cwd ?? this.sandbox.workingDirectory;
    await handle.start(command, { ...options, ...(cwd ? { cwd } : {}) }, options.timeout ?? this.sandbox.processTimeoutMs);
    this._tracked.set(handle.pid, handle);
    return handle;
  }

  override async list(): Promise<ProcessInfo[]> {
    const instance = this.#current();
    const out: ProcessInfo[] = [];
    for (const [pid, h] of this._tracked) {
      out.push({ pid, ...(h.command ? { command: h.command } : {}), running: h.exitCode === undefined, ...(h.exitCode !== undefined ? { exitCode: h.exitCode } : {}) });
    }
    // Background commands this client did not spawn (another client, or one
    // from before a reconnect) are listed too while they run; get() adopts them.
    for (const p of await instance.commands.list()) {
      const pid = String(p.pid);
      if (!this._tracked.has(pid)) out.push({ pid, command: [p.cmd, ...p.args].join(' '), running: true });
    }
    return out;
  }

  /** A tracked process, or a running background command adopted by its listed pid. */
  override async get(pid: string, options?: { release?: boolean }): Promise<ProcessHandle | undefined> {
    const instance = this.#current();
    const tracked = await super.get(pid, options);
    if (tracked) return tracked;
    const running = (await instance.commands.list()).find((p) => String(p.pid) === pid);
    if (!running) return undefined;
    const handle = new GregaleProcessHandle(instance);
    await handle.adopt(running.pid, [running.cmd, ...running.args].join(' '));
    this._tracked.set(handle.pid, handle);
    return handle;
  }
}
