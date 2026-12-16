// Mastra's background-process tools over Gregale background commands.
//
// spawn starts a background command (POST …/exec with background: true) and
// follows its output from the start, so a later get(pid) reads what the
// process printed even if nobody waited on it. Gregale gives a background
// command the same time limit as any command: the plan's cap, 60 s unless
// the spawn (or the sandbox's processTimeoutMs) sets one.

import {
  ProcessHandle,
  SandboxProcessManager,
  type CommandResult,
  type ProcessInfo,
  type SpawnProcessOptions,
} from '@mastra/core/workspace';
import { CommandExitError, type CommandHandle, type Sandbox } from '@gregale/sandbox-e2b';
import type { GregaleSandbox } from './sandbox.js';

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
  #result?: Promise<{ exitCode: number; error?: string }>;
  readonly #started = Date.now();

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
    this.#command = await this.#sandbox.commands.run(command, {
      background: true,
      ...(options.cwd ? { cwd: options.cwd } : {}),
      ...(Object.keys(envs).length ? { envs } : {}),
      ...(timeoutMs ? { timeoutMs } : {}),
      onStdout: (data) => this.emitStdout(data),
      onStderr: (data) => this.emitStderr(data),
    });
    this.#pid = String(this.#command.pid);
    const handle = this.#command;
    this.#result = handle.wait().then(
      (r) => ({ exitCode: r.exitCode }),
      (err: unknown) => {
        if (err instanceof CommandExitError) return { exitCode: err.exitCode, ...(err.error ? { error: err.error } : {}) };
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
    const { exitCode, error } = await this.#result;
    const timedOut = error === 'the command timed out';
    return {
      success: exitCode === 0,
      exitCode,
      stdout: this.stdout,
      stderr: this.stderr,
      executionTimeMs: Date.now() - this.#started,
      ...(timedOut ? { timedOut: true } : {}),
      ...(error === 'the command was killed' ? { killed: true } : {}),
    };
  }

  async kill(): Promise<boolean> {
    if (!this.#command || this.exitCode !== undefined) return false;
    return await this.#command.kill();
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
  override async spawn(command: string, options: SpawnProcessOptions = {}): Promise<ProcessHandle> {
    const sandbox = this.sandbox.instance;
    const handle = new GregaleProcessHandle(sandbox, options);
    const cwd = options.cwd ?? this.sandbox.workingDirectory;
    await handle.start(command, { ...options, ...(cwd ? { cwd } : {}) }, options.timeout ?? this.sandbox.processTimeoutMs);
    this._tracked.set(handle.pid, handle);
    return handle;
  }

  override async list(): Promise<ProcessInfo[]> {
    const out: ProcessInfo[] = [];
    for (const [pid, h] of this._tracked) {
      out.push({ pid, ...(h.command ? { command: h.command } : {}), running: h.exitCode === undefined, ...(h.exitCode !== undefined ? { exitCode: h.exitCode } : {}) });
    }
    // Background commands this client did not spawn (another client, or a
    // reconnect) are listed too, while they run.
    for (const p of await this.sandbox.instance.commands.list()) {
      const pid = String(p.pid);
      if (!this._tracked.has(pid)) out.push({ pid, command: [p.cmd, ...p.args].join(' '), running: true });
    }
    return out;
  }
}
