// A workspace belongs to one invocation of a code workflow. The journal
// keeps its ID and checkout receipt. Session tokens live only inside steps.
import { createHash } from 'node:crypto';
import { NonRetryableError, type WorkflowContext } from './workflows.js';
import { boundedSandboxOutput, type SandboxOutputOptions, type WorkflowSandboxJobOptions } from './workflow-sandbox.js';
import { commandMap } from './workflow-sandbox-tool.js';
import type { Tool } from './workflow-agents.js';

type Source =
  | { repository: string; ref: string; snapshotId?: never }
  | { snapshotId: string; repository?: never; ref?: never }
  | { repository?: never; ref?: never; snapshotId?: never };

export type WorkspaceOptions = Source & Pick<WorkflowSandboxJobOptions, 'apiKey' | 'apiURL' | 'fetch' | 'network' | 'template'> & {
  commands?: Readonly<Record<string, readonly string[]>>;
  /** Foreground commands must fit the entry handler timeout. Default 15s. */
  commandTimeoutMs?: number;
  /** Session expiry also bounds abandoned workspaces. Default 15 minutes. */
  lifetimeSeconds?: number;
  /** Prepare an independent Git index for diff(), including archive checkouts. */
  trackChanges?: boolean;
  output?: SandboxOutputOptions;
};

export interface WorkspaceToolOptions {
  name?: string;
  requiresApproval?: boolean;
}

export interface WorkspaceTool extends Tool<unknown> {
  readonly kind: 'workspace';
  readonly action: string;
  readonly command: boolean;
  accepts(input: unknown): boolean;
}

export interface AgentWorkspace {
  readonly id: string;
  readonly workdir: string;
  /** When the sandbox reaches its lifetime, in epoch milliseconds, as journaled at creation. */
  readonly expiresAt: number;
  /** Save the working tree as a restorable snapshot. Call from the workflow, outside a step. */
  persist(): Promise<string>;
  readFile(options?: WorkspaceToolOptions): WorkspaceTool;
  writeFile(options?: WorkspaceToolOptions): WorkspaceTool;
  listFiles(options?: WorkspaceToolOptions): WorkspaceTool;
  search(options?: WorkspaceToolOptions): WorkspaceTool;
  exec(options?: WorkspaceToolOptions): WorkspaceTool;
  diff(options?: WorkspaceToolOptions): WorkspaceTool;
}

const uuid = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i;
const hash = (key: string) => createHash('sha256').update(key).digest('hex');
const validPath = (value: string) => value.length <= 1024 && !/[\\\x00-\x1f]/.test(value) &&
  value.split('/').every(part => !!part && part !== '.' && part !== '..');

type Fields = Record<string, string>;
type Result = { ok: boolean; [key: string]: unknown };

function workspaceTool(name: string, description: string, fields: string[], valid: (input: Fields) => boolean,
  execute: (input: Fields) => Promise<Result>, options?: WorkspaceToolOptions, command = false, aliases?: string[]): WorkspaceTool {
  function accepts(input: unknown): input is Fields {
    return !!input && typeof input === 'object' && !Array.isArray(input) &&
      Object.keys(input).length === fields.length &&
      fields.every(key => Object.hasOwn(input, key) && typeof (input as Fields)[key] === 'string') && valid(input as Fields);
  }
  return {
    kind: 'workspace', action: name, command, name: options?.name ?? name, description, requiresApproval: options?.requiresApproval,
    inputSchema: {
      type: 'object', additionalProperties: false, required: fields,
      properties: Object.fromEntries(fields.map(key => [key, { type: 'string', ...(aliases && { enum: aliases }) }])),
    },
    accepts,
    // A transport failure after dispatch has an uncertain result. Do not
    // automatically rerun a command or a write on an uncertain response.
    retry: { maxAttempts: 1 },
    async run(input) {
      if (!accepts(input)) throw new NonRetryableError('Invalid workspace arguments');
      try { return await execute(input); }
      catch (error) {
        if (error instanceof NonRetryableError) throw error;
        throw new NonRetryableError('Workspace request failed. Check the workspace before retrying.');
      }
    },
  };
}

/** Open a single ephemeral sandbox, reuse it across agent turns, and request closure on exit. */
export async function withWorkspace<T>(wf: WorkflowContext, name: string, options: WorkspaceOptions,
  use: (workspace: AgentWorkspace) => Promise<T>): Promise<T> {
  const { repository, ref, snapshotId, output = {}, lifetimeSeconds = 900, commandTimeoutMs = 15_000 } = options;
  if (!/^[A-Za-z0-9][A-Za-z0-9_-]{0,39}$/.test(name)) throw new Error('Invalid workspace name');
  if (snapshotId !== undefined ? !uuid.test(snapshotId) || repository !== undefined || ref !== undefined
    : (repository !== undefined || ref !== undefined) && (!repository || !ref || !/^[a-f0-9]{40}$/.test(ref))) {
    throw new Error('Provide a repository with a full commit SHA or a snapshotId');
  }
  if (!Number.isSafeInteger(lifetimeSeconds) || lifetimeSeconds < 1 || !Number.isSafeInteger(commandTimeoutMs) ||
      commandTimeoutMs < 1 || commandTimeoutMs > 20_000) throw new Error('Invalid workspace timeouts');
  boundedSandboxOutput('', '', false, output, []); // Validate the output policy before provisioning.
  const commands = options.commands && commandMap(options.commands);
  const prefix = 'workspace.' + name;
  const apiURL = options.apiURL ?? process.env.GREGALE_API_URL ?? 'https://api.gregale.dev';
  const apiKey = options.apiKey ?? process.env.GREGALE_API_KEY;
  const base = '/v1/sandboxes';
  async function request(method: string, path: string, args: {
    token?: string; key?: string; json?: unknown; text?: string; signal?: AbortSignal; archiveAttempt?: string;
  } = {}): Promise<Response> {
    if (!apiKey) throw new NonRetryableError('Workspace needs apiKey or GREGALE_API_KEY');
    const headers: Record<string, string> = {
      Authorization: 'Bearer ' + (args.token ?? apiKey),
      Accept: method === 'GET' && path.includes('/files?') ? 'application/octet-stream' : 'application/json',
    };
    if (args.key) headers['Idempotency-Key'] = hash(args.key);
    if (args.archiveAttempt) headers['X-Gregale-Sandbox-Archive-Attempt'] = args.archiveAttempt;
    if (args.json !== undefined) headers['Content-Type'] = 'application/json';
    if (args.text !== undefined) headers['Content-Type'] = 'application/octet-stream';
    let res: Response;
    try {
      res = await (options.fetch ?? fetch)(new URL(path, apiURL).href, {
        method, headers, body: args.text ?? JSON.stringify(args.json), redirect: 'error',
        signal: args.signal ?? AbortSignal.timeout(18_000),
      });
    } catch { throw new Error('Workspace request did not complete'); }
    if (!res.ok && !(method === 'DELETE' && res.status === 404)) {
      const message = 'Workspace API returned HTTP ' + res.status;
      if (res.status >= 500 || [408, 429].includes(res.status)) throw new Error(message);
      throw new NonRetryableError(message);
    }
    return res;
  }
  async function json(res: Response) {
    try { return await res.json(); }
    catch { throw new Error('Invalid workspace response'); }
  }
  const { id, expiresAt } = await wf.step<{ id: string; expiresAt: number }>(prefix + '.create', async ctx => {
    // Taken before the request, so it never falls after the real expiry.
    const expiresAt = Date.now() + lifetimeSeconds * 1000;
    const session = await json(await request('POST', base, {
      key: ctx.idempotencyKey,
      json: { kind: 'ephemeral', ...(options.template ? { template: options.template } : { preset: 'codex' }),
        snapshot_id: snapshotId, network: options.network ?? { mode: 'none' },
        lifetime_s: lifetimeSeconds, idle_timeout_s: Math.min(lifetimeSeconds, 600) },
    }));
    if (!uuid.test(session?.id)) throw new NonRetryableError('Invalid workspace session ID');
    return { id: session.id as string, expiresAt };
  });
  const path = base + '/' + id;
  async function sessionToken(signal?: AbortSignal): Promise<string> {
    const view = await json(await request('GET', path, { signal }));
    if (view?.id !== id || view.close_requested_at || (snapshotId && view.snapshot_id !== snapshotId.toLowerCase())) {
      throw new NonRetryableError('Workspace session does not match the requested source or is closing');
    }
    if (view.state === 'queued' || view.state === 'starting') throw new Error('Workspace is starting');
    if (!['ready', 'frozen'].includes(view.state) || typeof view.token !== 'string' || !view.token) {
      throw new NonRetryableError('Workspace is unavailable');
    }
    return view.token;
  }
  let closed = false;
  try {
    await wf.step(prefix + '.ready', async () => { await sessionToken(); return true; },
      { retry: { maxAttempts: 25, backoff: 'fixed' } });
    const workdir = repository ? await wf.step<string>(prefix + '.checkout', async ctx => {
      const receipt = await json(await request('POST', path + '/checkout', {
        key: ctx.idempotencyKey, json: { repository, ref },
      }));
      if (receipt?.sandbox_id !== id || receipt.repository !== repository || receipt.commit_sha !== ref ||
          typeof receipt.workdir !== 'string' || !receipt.workdir.startsWith('/workspace/') ||
          !validPath(receipt.workdir.slice('/workspace/'.length))) throw new NonRetryableError('Workspace checkout mismatch');
      return receipt.workdir;
    }) : '/workspace';

    // One time budget covers the token refresh and every request in a tool step.
    const access = async () => {
      if (closed) throw new NonRetryableError('Workspace has closed');
      const signal = AbortSignal.timeout(24_000);
      const token = await sessionToken(signal);
      const bound = (stdout: string, stderr = '', truncated = false) =>
        boundedSandboxOutput(stdout, stderr, truncated, output, [apiKey!, token]);
      const execute = async (cmd: readonly string[], exitCodes = [0]) => {
        const res = await json(await request('POST', path + '/exec', { signal, token, json: {
          cmd, workdir, timeout_ms: commandTimeoutMs, max_output_bytes: 64 * 1024,
        } }));
        if (!Number.isInteger(res?.exit_code) || typeof res.stdout !== 'string' || typeof res.stderr !== 'string') {
          throw new NonRetryableError('Invalid workspace command result');
        }
        return {
          ok: exitCodes.includes(res.exit_code) && !res.timed_out && !res.killed && !res.signal,
          exitCode: res.exit_code as number, timedOut: !!res.timed_out, killed: !!res.killed, signal: res.signal,
          stdout: res.stdout as string, stderr: res.stderr as string, truncated: !!res.output_truncated,
        };
      };
      const run = async (cmd: readonly string[], exitCodes = [0]) => {
        const { stdout, stderr, truncated, ...status } = await execute(cmd, exitCodes);
        return { ...status, ...bound(stdout, stderr, truncated) };
      };
      return { token, signal, run, bound, execute };
    };
    const git = ['git', '--git-dir=/tmp/gregale-' + id, '--work-tree=.', '-c', 'core.hooksPath=/dev/null'];
    const tree = options.trackChanges && await wf.step(prefix + '.baseline', async () => {
      const { execute } = await access();
      for (const cmd of [['git', 'init', '--bare', '/tmp/gregale-' + id], [...git, 'add', '-A', '--', '.']]) {
        if (!(await execute(cmd)).ok) throw new NonRetryableError('Could not prepare workspace diff');
      }
      // The tree ID is internal state, independent of the model's output limit.
      const result = await execute([...git, 'write-tree']);
      if (!result.ok || !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(result.stdout.trim())) {
        throw new NonRetryableError('Missing workspace baseline');
      }
      return result.stdout.trim();
    });
    const filePath = (file: string) => encodeURIComponent(workdir + '/' + file);
    const workspace: AgentWorkspace = {
      id, workdir, expiresAt,
      persist: () => wf.step(prefix + '.persist', async ctx => {
        const { token, signal } = await access();
        const key = hash(ctx.idempotencyKey);
        const archiveAttempt = [key.slice(0, 8), key.slice(8, 12), key.slice(12, 16), key.slice(16, 20), key.slice(20, 32)].join('-');
        // Save only the checkout. Restoring a snapshot extracts its contents at /workspace.
        const directory = workdir === '/workspace' ? '' : workdir.slice('/workspace/'.length);
        const saved = await json(await request('POST', path + '/workspace:persist', {
          token, signal, archiveAttempt, json: { path: directory },
        }));
        if (typeof saved?.snapshot_id !== 'string' || !uuid.test(saved.snapshot_id)) {
          throw new NonRetryableError('Invalid workspace snapshot receipt');
        }
        return saved.snapshot_id as string;
      }, { retry: { maxAttempts: 2, backoff: 'fixed' } }),
      readFile: opts => workspaceTool('read_file', 'Read a text file relative to the workspace.', ['path'],
        input => validPath(input.path!), async input => {
          const { token, signal, bound } = await access();
          const response = await request('GET', path + '/files?path=' + filePath(input.path!), { token, signal });
          const reader = response.body?.getReader();
          const chunks: Buffer[] = [];
          let left = 64 * 1024;
          if (reader) {
            try {
              while (left > 0) {
                const { value, done } = await reader.read();
                if (done) break;
                chunks.push(Buffer.from(value.subarray(0, left)));
                left -= value.length;
              }
            } finally { await reader.cancel(); }
          }
          const result = bound(Buffer.concat(chunks).toString('utf8'), '', left <= 0);
          return { ok: true, content: result.stdout, truncated: result.truncated };
        }, opts),
      writeFile: opts => workspaceTool('write_file', 'Replace a text file relative to the workspace.', ['path', 'content'],
        input => validPath(input.path!) && Buffer.byteLength(input.content!) <= 65536, async input => {
          const { token, signal } = await access();
          await request('PUT', path + '/files?parents=true&path=' + filePath(input.path!), { token, signal, text: input.content });
          return { ok: true, bytes: Buffer.byteLength(input.content!) };
        }, opts),
      listFiles: opts => workspaceTool('list_files', 'List files in a directory. Use . for the root.', ['path'],
        input => input.path === '.' || validPath(input.path!), async input => {
          const { token, signal, bound } = await access();
          const entries = await json(await request('GET', path + '/files:list?depth=1&path=' +
            (input.path === '.' ? encodeURIComponent(workdir) : filePath(input.path!)), { token, signal }));
          if (!Array.isArray(entries?.entries)) throw new NonRetryableError('Invalid directory listing');
          // The guest lists paths relative to /workspace. All tool inputs are relative to workdir.
          const prefix = workdir === '/workspace' ? '' : workdir.slice('/workspace/'.length) + '/';
          const names = entries.entries.map((file: { path: string }) => {
            if (typeof file?.path !== 'string' || !file.path.startsWith(prefix)) {
              throw new NonRetryableError('Invalid workspace listing path');
            }
            return file.path.slice(prefix.length);
          });
          const result = bound(names.join('\n'), '', !!entries.truncated);
          return { ok: true, files: result.stdout, truncated: result.truncated };
        }, opts),
      exec: opts => {
        if (!commands) throw new Error('Workspace exec needs named commands');
        return workspaceTool('exec', 'Run a named command in the workspace.', ['command'],
          input => commands.has(input.command!), async input => (await access()).run(commands.get(input.command!)!),
          opts, true, [...commands.keys()]);
      },
      search: opts => workspaceTool('search', 'Find a literal string in text files.', ['query'],
        input => !!input.query && input.query.length <= 512 && !/[\x00\r\n]/.test(input.query),
        async input => (await access()).run(['grep', '-rFnI', '--', input.query!, '.'], [0, 1]), opts),
      diff: opts => {
        if (!tree) throw new Error('Workspace diff needs trackChanges: true');
        return workspaceTool('diff', 'Show the Git patch since this workspace opened.', [], () => true, async () => {
          const { run } = await access();
          if (!(await run([...git, 'add', '-A', '--', '.'])).ok) throw new NonRetryableError('Could not index changes');
          return run([...git, 'diff', '--cached', '--no-ext-diff', '--no-textconv', tree, '--', '.']);
        }, opts);
      },
    };
    return await use(workspace);
  } finally {
    closed = true;
    await wf.step(prefix + '.close', async () => { await request('DELETE', path); return true; },
      { retry: { maxAttempts: 3, backoff: 'fixed' } });
  }
}
