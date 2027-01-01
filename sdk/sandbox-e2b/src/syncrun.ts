// sandbox.runSynced(): send the local edits, run one command in the synced
// directory, and bring back the files it changed (ADR-20261218140941
// amendment 14).

import { type CommandResult, type CommandStartOpts, type Commands } from './commands.js';
import { type Connection } from './connection.js';
import { CommandExitError } from './errors.js';
import { type SyncOpts, type SyncResult, syncWorkspace } from './sync.js';

export type RunSyncedOpts = Omit<SyncOpts, 'direction' | 'dryRun' | 'only'> & Pick<CommandStartOpts, 'cwd' | 'envs' | 'user' | 'timeoutMs' | 'onStdout' | 'onStderr'>;

export type RunSyncedResult = {
  /** The sync that sent your edits. When its applied is false nothing ran. */
  before: SyncResult;
  /** What the command answered; a non-zero exit code is here, not thrown. */
  command?: CommandResult;
  /** The sync that brought the command's files back; its planned pulls name them. applied is false when a conflict or held deletes stopped it. */
  after?: SyncResult;
  /** Why the second sync failed. The command ran: call sync() for its files rather than run it again. */
  afterError?: Error;
};

export async function runSynced(conn: Connection, commands: Commands, localDir: string, cmd: string | string[], opts: RunSyncedOpts = {}): Promise<RunSyncedResult> {
  const { cwd, envs, user, timeoutMs, onStdout, onStderr, ...sync } = opts;
  const before = await syncWorkspace(conn, localDir, sync);
  if (!before.applied) return { before };
  const handle = await commands.run(cmd, { background: true, cwd: cwd ?? before.remote, envs, user, timeoutMs, onStdout, onStderr, signal: opts.signal });
  const stop = () => void handle.kill().catch(() => {});
  opts.signal?.addEventListener('abort', stop, { once: true });
  let command: CommandResult;
  try {
    if (opts.signal?.aborted) stop();
    command = await handle.wait().catch((err: unknown) => {
      if (err instanceof CommandExitError) {
        const { exitCode, stdout, stderr, error, truncated } = err;
        return { exitCode, stdout, stderr, ...(error ? { error } : {}), ...(truncated ? { truncated } : {}) };
      }
      throw err;
    });
  } finally {
    opts.signal?.removeEventListener('abort', stop);
  }
  opts.signal?.throwIfAborted();
  try {
    return { before, command, after: await syncWorkspace(conn, localDir, sync) };
  } catch (err) {
    opts.signal?.throwIfAborted();
    return { before, command, afterError: err as Error };
  }
}
