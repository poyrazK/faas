// One agent process as an ACP message stream. ACP over stdio is one JSON-RPC
// message per line: the agent's stdout carries its messages, its stdin ours,
// and its stderr is log text. The process is a Gregale background command, so
// its output is polled and its input goes to POST …/exec/{handle}/input.

import type { AnyMessage, Stream } from '@agentclientprotocol/sdk';
import { CommandExitError, type CommandHandle, type Sandbox, type Username } from '@gregale/sandbox-e2b';

/** The agent broke the connection, or its process ended with an error. */
export class ACPError extends Error {
  override name = 'ACPError';
}

export type ACPAgentResult = {
  exitCode: number;
  /** Why the agent failed, with the end of its stderr. */
  error?: string;
};

export type TransportOpts = {
  cwd?: string;
  envs?: Record<string, string>;
  user?: Username;
  timeoutMs: number;
  maxMessageBytes: number;
  onStderr?: (data: string) => void | Promise<void>;
};

const STDERR_TAIL = 4_096;
// One stdin write takes at most 1 MiB. A UTF-16 code unit is at most three
// bytes of UTF-8, so this many always fit.
const WRITE_UNITS = 256 * 1024;

const METHOD_NOT_FOUND = -32601;

type Message = { id?: unknown; method?: unknown; params?: unknown };

/** Methods an agent may ask of the client's own machine: never served. */
const isLocalMethod = (method: unknown) => typeof method === 'string' && /^(fs|terminal)\//.test(method);

/** initialize with the client's file and terminal capabilities off. */
function withoutLocalCapabilities(message: Message): Message {
  if (message.method !== 'initialize') return message;
  const params = (message.params ?? {}) as { clientCapabilities?: Record<string, unknown> };
  return {
    ...message,
    params: { ...params, clientCapabilities: { ...params.clientCapabilities, fs: { readTextFile: false, writeTextFile: false }, terminal: false } },
  };
}

/** data in pieces of at most WRITE_UNITS, never splitting a character. */
function* pieces(data: string): Generator<string> {
  for (let at = 0; at < data.length; ) {
    let end = Math.min(at + WRITE_UNITS, data.length);
    const last = data.charCodeAt(end - 1);
    if (end < data.length && last >= 0xd800 && last <= 0xdbff) end--;
    yield data.slice(at, end);
    at = end;
  }
}

export class ACPTransport {
  readonly stream: Stream;
  /** Settles when the agent's process has ended; it never rejects. */
  readonly exited: Promise<ACPAgentResult>;
  readonly #sandbox: Sandbox;
  readonly #opts: TransportOpts;
  #handle!: CommandHandle;
  #messages!: ReadableStreamDefaultController<AnyMessage>;
  #open = true;
  #line: string[] = [];
  #lineBytes = 0;
  #stderr = '';
  #failure?: ACPError;
  #writes: Promise<void> = Promise.resolve();
  #settle!: (result: ACPAgentResult) => void;

  private constructor(sandbox: Sandbox, opts: TransportOpts) {
    this.#sandbox = sandbox;
    this.#opts = opts;
    this.exited = new Promise((resolve) => (this.#settle = resolve));
    this.stream = {
      readable: new ReadableStream<AnyMessage>({
        start: (controller) => void (this.#messages = controller),
        cancel: () => void (this.#open = false),
      }),
      writable: new WritableStream<AnyMessage>({ write: (message) => this.#send(withoutLocalCapabilities(message as Message)) }),
    };
  }

  static async start(sandbox: Sandbox, command: string, opts: TransportOpts): Promise<ACPTransport> {
    const t = new ACPTransport(sandbox, opts);
    t.#handle = await sandbox.commands.run(command, {
      background: true,
      stdin: true,
      cwd: opts.cwd,
      envs: opts.envs,
      user: opts.user,
      timeoutMs: opts.timeoutMs,
      onStdout: (data) => t.#read(data),
      onStderr: async (data) => {
        t.#stderr = (t.#stderr + data).slice(-STDERR_TAIL);
        await t.#log(data);
      },
    });
    void t.#watch();
    return t;
  }

  get pid(): number {
    return this.#handle.pid;
  }

  /** Ends the agent's input, which asks it to exit. */
  async closeInput(): Promise<void> {
    await this.#writes;
    await this.#sandbox.commands.closeStdin(this.#handle.pid);
  }

  async kill(): Promise<void> {
    await this.#handle.kill();
  }

  async #watch(): Promise<void> {
    const result = await this.#handle.wait().then(
      // An agent that handles the signal at its timeout exits 0.
      (r): ACPAgentResult => (r.error ? { exitCode: r.exitCode, error: this.#why(r.exitCode) } : { exitCode: r.exitCode }),
      async (err: unknown): Promise<ACPAgentResult> => {
        if (err instanceof CommandExitError) return { exitCode: err.exitCode, error: this.#why(err.exitCode) };
        // Nobody can talk to it any more.
        await this.#handle.kill().catch(() => undefined);
        return { exitCode: -1, error: `lost the agent: ${err instanceof Error ? err.message : String(err)}` };
      },
    );
    // A last message without its newline still counts.
    if (!this.#failure && this.#lineBytes > 0) this.#take(this.#line.join(''));
    if (this.#failure) result.error = this.#failure.message;
    if (result.error) this.#fail(new ACPError(result.error));
    else this.#close();
    this.#settle(result);
  }

  #why(exitCode: number): string {
    const { error, signal } = this.#handle;
    const tail = this.#stderr.trim();
    const why = error ? `the agent was stopped at its timeoutMs of ${this.#opts.timeoutMs}` : `the agent exited with code ${exitCode}${signal ? ` (signal ${signal})` : ''}`;
    return `${why}${tail ? `: ${tail}` : ''}`;
  }

  /** Hands text to the caller's log. An error there must not end the agent. */
  async #log(text: string): Promise<void> {
    try {
      await this.#opts.onStderr?.(text);
    } catch (err) {
      console.error('onStderr failed:', err);
    }
  }

  #read(data: string): void {
    if (this.#failure) return;
    if (this.#handle.stdoutTruncated) {
      this.#break('the agent wrote more than the session keeps between two reads, so messages were lost');
      return;
    }
    let at = 0;
    for (let end: number; (end = data.indexOf('\n', at)) >= 0; at = end + 1) {
      if (!this.#hold(data.slice(at, end))) return;
      const line = this.#line.join('');
      this.#line = [];
      this.#lineBytes = 0;
      this.#take(line);
    }
    this.#hold(data.slice(at));
  }

  /** Adds to the line being read; false when that broke the size limit. */
  #hold(part: string): boolean {
    if (part) {
      this.#line.push(part);
      this.#lineBytes += Buffer.byteLength(part);
    }
    if (this.#lineBytes <= this.#opts.maxMessageBytes) return true;
    this.#break(`the agent sent a message over maxMessageBytes (${this.#opts.maxMessageBytes})`);
    return false;
  }

  #take(line: string): void {
    if (!line.trim()) return;
    let message: Message | undefined;
    try {
      message = JSON.parse(line) as Message;
    } catch {
      // Not JSON: a wrapper or a login script printed to stdout.
    }
    if (message === null || typeof message !== 'object') {
      void this.#log(`${line}\n`);
      return;
    }
    if (isLocalMethod(message.method)) {
      if (message.id !== undefined && message.id !== null) {
        const error = { code: METHOD_NOT_FOUND, message: `${String(message.method)} is not served: use your own tools in the sandbox` };
        this.#send({ jsonrpc: '2.0', id: message.id, error } as Message).catch(() => undefined);
      }
      return;
    }
    if (this.#open) this.#messages.enqueue(message as AnyMessage);
  }

  /** Sends one message; messages never interleave, however long. */
  #send(message: Message): Promise<void> {
    const write = this.#writes.then(async () => {
      if (this.#failure) throw this.#failure;
      for (const piece of pieces(`${JSON.stringify(message)}\n`)) await this.#handle.sendStdin(piece);
    });
    // A half-written message leaves the agent's input unusable.
    this.#writes = write.catch((err: unknown) => this.#break(`could not write to the agent: ${err instanceof Error ? err.message : String(err)}`));
    return write;
  }

  /** The stream cannot continue: fail it and end the process. */
  #break(why: string): void {
    if (this.#failure) return;
    this.#fail(new ACPError(why));
    void this.#handle.kill().catch(() => undefined);
  }

  #fail(err: ACPError): void {
    this.#failure ??= err;
    if (!this.#open) return;
    this.#open = false;
    this.#messages.error(this.#failure);
  }

  #close(): void {
    if (!this.#open) return;
    this.#open = false;
    this.#messages.close();
  }
}
