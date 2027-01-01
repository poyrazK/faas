// @gregale/acp-sandbox: an Agent Client Protocol agent (goose, OpenCode,
// Claude Code or Codex through their ACP adapters) in a Gregale session, with
// your ACP client connected to it.

import type { ClientApp, ClientConnection } from '@agentclientprotocol/sdk';
import { InvalidArgumentError, type Sandbox, type Username } from '@gregale/sandbox-e2b';
import { ACPError, ACPTransport, type ACPAgentResult } from './transport.js';

export { ACPError, type ACPAgentResult };

export const DEFAULT_MAX_MESSAGE_BYTES = 32 * 1024 * 1024;
/** The longest a command may run on every plan; Pro and Scale allow more. */
export const DEFAULT_TIMEOUT_MS = 300_000;
export const DEFAULT_STOP_TIMEOUT_MS = 5_000;

export type ACPAgentOpts = {
  cwd?: string;
  envs?: Record<string, string>;
  /** "root", or by default the session's unprivileged user. */
  user?: Username;
  /** The agent's logs. Its stdout carries the protocol. */
  onStderr?: (data: string) => void | Promise<void>;
  /** The largest message taken from the agent; 32 MiB by default. */
  maxMessageBytes?: number;
  /**
   * How long the agent's process may run: 300,000 ms by default. A plan caps
   * it (Free and Hobby 300 s, Pro 1,800 s, Scale 3,600 s), and Gregale ends
   * the process at that time.
   */
  timeoutMs?: number;
};

export type ACPAgentStopOpts = {
  /** How long the agent may take to exit before it is killed; 5,000 ms by default. */
  timeoutMs?: number;
};

const positive = (name: string, value: number) => {
  if (!Number.isSafeInteger(value) || value <= 0) throw new InvalidArgumentError(`${name} must be a positive integer`);
  return value;
};

/**
 * An ACP agent in a sandbox session, connected to your client app.
 *
 * The agent works with its own tools inside the session. The client's file
 * and terminal capabilities are switched off in `initialize`, and an agent's
 * `fs/*` or `terminal/*` request is refused without reaching your client, so
 * it cannot touch the machine your client runs on.
 */
export class ACPAgent {
  readonly #sandbox: Sandbox;
  readonly #command: string;
  readonly #client: ClientApp;
  readonly #opts: ACPAgentOpts;
  #started = false;
  #transport?: ACPTransport;
  #connection?: ClientConnection;

  /** command starts the agent in ACP mode, such as `goose acp`. */
  constructor(sandbox: Sandbox, command: string, client: ClientApp, opts: ACPAgentOpts = {}) {
    this.#sandbox = sandbox;
    this.#command = command;
    this.#client = client;
    this.#opts = opts;
  }

  /** Starts the agent's process and connects the client to it. */
  async start(): Promise<void> {
    if (this.#started) throw new Error('start() was already called; make a new ACPAgent to start again');
    const { maxMessageBytes = DEFAULT_MAX_MESSAGE_BYTES, timeoutMs = DEFAULT_TIMEOUT_MS, ...rest } = this.#opts;
    positive('maxMessageBytes', maxMessageBytes);
    positive('timeoutMs', timeoutMs);
    this.#started = true;
    try {
      this.#transport = await ACPTransport.start(this.#sandbox, this.#command, { ...rest, maxMessageBytes, timeoutMs });
    } catch (err) {
      this.#started = false;
      throw err;
    }
    const transport = this.#transport;
    this.#connection = this.#client.connect(transport.stream);
    // Closing the connection leaves nobody to talk to the agent.
    void this.#connection.closed.then(() => this.#end(transport, DEFAULT_STOP_TIMEOUT_MS)).catch(() => undefined);
  }

  #running(): ACPTransport {
    if (!this.#transport) throw new Error('the agent has not started; call start() first');
    return this.#transport;
  }

  /** Use `connection.agent` to initialize, open sessions and send prompts. */
  get connection(): ClientConnection {
    this.#running();
    return this.#connection!;
  }

  get pid(): number {
    return this.#running().pid;
  }

  /** Waits for the agent's process to end, and says how it did. */
  async wait(): Promise<ACPAgentResult> {
    return this.#running().exited;
  }

  /** Ends the agent's input, waits for it to exit, and kills it if it does not. */
  async stop(opts: ACPAgentStopOpts = {}): Promise<ACPAgentResult> {
    const transport = this.#running();
    const result = await this.#end(transport, positive('timeoutMs', opts.timeoutMs ?? DEFAULT_STOP_TIMEOUT_MS));
    this.#connection!.close();
    return result;
  }

  /** Kills the agent's process at once. */
  async kill(): Promise<ACPAgentResult> {
    const transport = this.#running();
    await transport.kill();
    return transport.exited;
  }

  async #end(transport: ACPTransport, timeoutMs: number): Promise<ACPAgentResult> {
    let timer: NodeJS.Timeout | undefined;
    const late = new Promise<undefined>((resolve) => (timer = setTimeout(resolve, timeoutMs, undefined)));
    // The process may have ended already, so a refused write is no error.
    transport.closeInput().catch(() => undefined);
    const result = await Promise.race([transport.exited, late]);
    clearTimeout(timer);
    if (result) return result;
    await transport.kill();
    return transport.exited;
  }
}
