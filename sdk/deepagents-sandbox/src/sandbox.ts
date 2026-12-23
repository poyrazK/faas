// A Deep Agents sandbox backend over a Gregale sandbox session.
//
// Deep Agents' BaseSandbox derives ls, read, write, edit, glob, grep and
// delete from three primitives: execute, uploadFiles and downloadFiles. This
// module implements them with the E2B-compatible Gregale client
// (@gregale/sandbox-e2b), so a session made with Sandbox.create is all a deep
// agent needs:
//
//   import { createDeepAgent } from 'deepagents';
//   import { Sandbox } from '@gregale/sandbox-e2b';
//   import { GregaleSandbox } from '@gregale/deepagents-sandbox';
//
//   const backend = new GregaleSandbox({ sandbox: await Sandbox.create('ubuntu') });
//   const agent = createDeepAgent({ backend });

import { BaseSandbox, type ExecuteResponse, type FileDownloadResponse, type FileOperationError, type FileUploadResponse } from 'deepagents';
import { CommandExitError, NotFoundError, SandboxError, SandboxNotFoundError, type Sandbox } from '@gregale/sandbox-e2b';

/**
 * A command's default timeout in seconds: the Hobby plan's cap
 * (SandboxExecTimeoutMaxSec in pkg/api/limits.go), so it holds on every plan
 * that has sandboxes. Gregale refuses a timeout above the plan's cap rather
 * than shortening it.
 */
export const DEFAULT_TIMEOUT_S = 300;

/** The exit code a timed-out command reports, as timeout(1) and the other Deep Agents backends do. */
export const TIMED_OUT_EXIT_CODE = 124;

export interface GregaleSandboxOptions {
  /** A session from Sandbox.create or Sandbox.connect in @gregale/sandbox-e2b. */
  sandbox: Sandbox;
  /**
   * A command's limit in seconds when execute() is called without one; it
   * must be within the plan's cap (300 s Hobby, 1,800 s Pro, 3,600 s Scale).
   */
  timeout?: number;
}

export interface ExecuteOptions {
  /** This command's limit in seconds; undefined or 0 uses the backend's default, since a Gregale command always has one. */
  timeout?: number;
}

type Result = { exitCode: number; stdout: string; stderr: string; error?: string; truncated?: boolean };

/** One string for the model: stdout, then any stderr in a tag. */
function output(stdout: string, stderr: string): string {
  let out = stdout ?? '';
  if (stderr && stderr.trim()) out += `\n<stderr>${stderr.trim()}</stderr>`;
  return out;
}

function message(err: unknown): string {
  return err instanceof Error ? err.message || err.name : String(err);
}

/** A Deep Agents file error code where one fits, else the message. */
function fileError(err: unknown): FileOperationError {
  if (err instanceof SandboxNotFoundError) {
    // The session has ended: not a missing file the agent should recreate.
    // Deep Agents prints the error text, so the reason reaches the model.
    return `the sandbox session has ended: ${message(err)}` as FileOperationError;
  }
  if (err instanceof NotFoundError) return 'file_not_found';
  const text = message(err).toLowerCase();
  if (text.includes('permission denied')) return 'permission_denied';
  if (text.includes('is a directory')) return 'is_directory';
  if (text.includes('no such file') || text.includes('not found')) return 'file_not_found';
  return message(err) as FileOperationError;
}

/**
 * A Gregale sandbox session as a Deep Agents SandboxBackendProtocolV2.
 *
 * Commands run through bash in the session as its unprivileged user, in
 * /workspace unless they cd elsewhere. Files inside /workspace go through
 * Gregale's file API; files elsewhere through a command, up to 256 KiB. The
 * backend does not own the session: kill it (or let its idle timeout end it)
 * when the agent is done.
 */
export class GregaleSandbox extends BaseSandbox {
  readonly #sandbox: Sandbox;
  readonly #timeout: number;

  constructor(options: GregaleSandboxOptions) {
    super();
    const timeout = options.timeout ?? DEFAULT_TIMEOUT_S;
    if (!(timeout > 0)) throw new RangeError('timeout must be a positive number of seconds');
    this.#sandbox = options.sandbox;
    this.#timeout = timeout;
  }

  /** The Gregale session id. */
  get id(): string {
    return this.#sandbox.sandboxId;
  }

  /** The wrapped session, for calls Deep Agents has no tool for (ports, the browser, pause). */
  get sandbox(): Sandbox {
    return this.#sandbox;
  }

  /** Runs a shell command and answers its combined output and exit code. */
  async execute(command: string, options: ExecuteOptions = {}): Promise<ExecuteResponse> {
    const limit = options.timeout ? options.timeout : this.#timeout;
    let res: Result;
    try {
      res = await this.#sandbox.commands.run(command, { timeoutMs: limit * 1000 });
    } catch (err) {
      if (err instanceof CommandExitError) {
        res = { exitCode: err.exitCode, stdout: err.stdout, stderr: err.stderr, error: err.error, truncated: err.truncated };
      } else if (err instanceof SandboxError) {
        return { output: `Error: ${message(err)}`, exitCode: 1, truncated: false };
      } else {
        throw err;
      }
    }
    let out = output(res.stdout, res.stderr);
    // The guest cut the output at the plan's cap (SandboxExecOutputMaxBytes).
    const truncated = Boolean(res.truncated);
    if (res.error === 'the command timed out') {
      const prefix = `Command timed out after ${limit} seconds`;
      return { output: out ? `${prefix}\n${out}` : prefix, exitCode: TIMED_OUT_EXIT_CODE, truncated };
    }
    if (res.error && res.exitCode < 0) out = out ? `${out}\nError: ${res.error}` : `Error: ${res.error}`;
    return { output: out, exitCode: res.exitCode, truncated };
  }

  /** Writes each file, creating its parent directories; one failure does not stop the rest. */
  async uploadFiles(files: Array<[string, Uint8Array]>): Promise<FileUploadResponse[]> {
    const responses: FileUploadResponse[] = [];
    for (const [path, content] of files) {
      if (!path.startsWith('/')) {
        responses.push({ path, error: 'invalid_path' });
        continue;
      }
      try {
        await this.#sandbox.files.write(path, content);
        responses.push({ path, error: null });
      } catch (err) {
        responses.push({ path, error: fileError(err) });
      }
    }
    return responses;
  }

  /** Reads each file as bytes; one failure does not stop the rest. */
  async downloadFiles(paths: string[]): Promise<FileDownloadResponse[]> {
    const responses: FileDownloadResponse[] = [];
    for (const path of paths) {
      if (!path.startsWith('/')) {
        responses.push({ path, content: null, error: 'invalid_path' });
        continue;
      }
      try {
        const content = await this.#sandbox.files.read(path, { format: 'bytes' });
        responses.push({ path, content, error: null });
      } catch (err) {
        responses.push({ path, content: null, error: fileError(err) });
      }
    }
    return responses;
  }
}
