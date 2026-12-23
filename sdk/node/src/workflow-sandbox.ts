// A sandbox job is a composition of journal operations. The control plane owns
// the link to the parent even when the submit response never reaches this app.
import { createHash } from 'node:crypto';
import { NonRetryableError, parseDuration, type Duration, type WorkflowContext } from './workflows.js';

export interface SandboxOutputOptions {
  /** Combined UTF-8 budget for stdout and stderr, 1–12288 bytes. Default 8192. */
  maxBytes?: number;
  /** Additional exact strings to replace before journaling. */
  redact?: readonly string[];
}

export interface SandboxOutput {
  stdout: string;
  stderr: string;
  truncated: boolean;
}

function outputLimit(options: SandboxOutputOptions): number {
  const limit = options.maxBytes ?? 8192;
  if (!Number.isInteger(limit) || limit < 1 || limit > 12 * 1024) throw new Error('output.maxBytes must be 1–12288');
  if (options.redact !== undefined && (!Array.isArray(options.redact) ||
      options.redact.some(s => typeof s !== 'string' || !s))) throw new Error('output.redact requires nonempty strings');
  return limit;
}

// Bound the serialized content too. Control characters can expand sixfold
// in JSON. Never split a UTF-8 codepoint or truncate the JSON envelope.
export function boundedSandboxOutput(stdout: string, stderr: string, truncated: boolean,
  options: SandboxOutputOptions, credentials: readonly string[]): SandboxOutput {
  const limit = outputLimit(options);
  for (const value of [...credentials, ...(options.redact ?? [])]) {
    if (!value) continue;
    stdout = stdout.replaceAll(value, '[redacted]');
    stderr = stderr.replaceAll(value, '[redacted]');
  }
  function clip(value: string, bytes: number) {
    let length = 0;
    let end = 0;
    for (const char of value) {
      const size = Buffer.byteLength(JSON.stringify(char)) - 2;
      if (length + size > bytes) break;
      length += size;
      end += char.length;
    }
    return { value: value.slice(0, end), length };
  }
  // Reserve half for diagnostics, then reclaim anything either stream did not use.
  const reserved = clip(stderr, Math.ceil(limit / 2));
  const out = clip(stdout, limit - reserved.length);
  const err = clip(stderr, limit - out.length);
  return { stdout: out.value, stderr: err.value, truncated: truncated || out.value !== stdout || err.value !== stderr };
}

function logText(data: unknown): string {
  if (data === null || data === '') return '';
  if (typeof data !== 'string' || data.length > 65536) throw new Error('Invalid sandbox log page');
  const bytes = Buffer.from(data, 'base64');
  if (bytes.toString('base64') !== data) throw new Error('Invalid sandbox log encoding');
  return bytes.toString('utf8');
}

async function jobOutput(id: string, options: WorkflowSandboxJobOptions, output: SandboxOutputOptions): Promise<SandboxOutput> {
  const key = options.apiKey ?? process.env.GREGALE_API_KEY;
  if (!key) throw new Error('Missing sandbox credentials');
  const base = options.apiURL ?? process.env.GREGALE_API_URL ?? 'https://api.gregale.dev';
  const signal = AbortSignal.timeout(12_000);
  async function page(query = '') {
    const url = new URL('/v1/sandbox-jobs/' + id + '/logs' + query, base);
    const res = await (options.fetch ?? fetch)(url.href, {
      method: 'GET', headers: { Authorization: 'Bearer ' + key, Accept: 'application/json' }, redirect: 'error', signal,
    });
    if (!res.ok) throw new Error('Could not retrieve sandbox logs');
    return res.json();
  }
  // The API fills the page with stdout first. Skip that stream on the
  // second request so noisy builds cannot hide the failure on stderr.
  const first = await page();
  const stdout = logText(first.stdout);
  const last = first.done === false ? await page('?stdout_offset=2147483647') : first;
  const stderr = logText(last.stderr);
  return boundedSandboxOutput(stdout, stderr, first.done === false || first.truncated === true || last.truncated === true,
    output, [key]);
}

export type WorkflowSandboxJobOptions = (
  | { repository: string; ref: string; snapshotId?: never }
  | { snapshotId: string; repository?: never; ref?: never }
) & {
  /** argv, executed in the pinned checkout or workspace snapshot. */
  command: readonly string[];
  template?: string;
  artifact?: string;
  /** Opt in to recording command output, failure details and archive metadata. */
  output?: SandboxOutputOptions;
  network?: { mode: 'none' | 'registries' | 'web'; allow?: readonly string[]; deny?: readonly string[] };
  /** Guest command limit, in seconds. Defaults to 180. */
  timeoutSeconds?: number;
  /** Includes queueing and cleanup. Defaults to the command limit plus two minutes. */
  waitTimeout?: Duration;
  /** Optional absolute deadline in Unix milliseconds. Used by the agent loop. */
  deadlineMs?: number;
  /** Defaults to GREGALE_API_KEY, scoped to sandboxes:write. */
  apiKey?: string;
  apiURL?: string;
  fetch?: typeof fetch;
};

interface Receipt {
  id: string;
  commit?: string;
  snapshotId?: string;
  exitCode?: number;
  failure?: string;
  archiveId?: string;
  output?: SandboxOutput | { unavailable: true };
  failureInfo?: { phase?: string; message: string; nextAction: string };
  outcome?: { category: string; commandStatus: string; retryDisposition: string };
  archive?: { snapshotId: string; bytes?: number; entries?: number; sha256?: string };
}

export type WorkflowSandboxJobResult = Receipt & {
  state: 'succeeded' | 'failed' | 'cancelled' | 'cancellation_requested';
};

type Job = WorkflowSandboxJobResult | (Receipt & { state: 'active' });
const uuid = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i;

/** Run a child job and park across its completion. Call outside wf.step. */
export async function runSandboxJob(wf: WorkflowContext, name: string, options: WorkflowSandboxJobOptions): Promise<WorkflowSandboxJobResult> {
  const { repository, ref, snapshotId, command, template, artifact, network, timeoutSeconds = 180, output } = options;
  if (output) outputLimit(output);
  async function finish(receipt: WorkflowSandboxJobResult): Promise<WorkflowSandboxJobResult> {
    if (!output || receipt.state === 'cancellation_requested') return receipt;
    const logs = await wf.step(name + '.logs', async () => {
      // Diagnostics cannot invalidate an already authenticated terminal receipt.
      try { return await jobOutput(receipt.id, options, output); }
      catch { return { unavailable: true } as const; }
    });
    return { ...receipt, output: logs };
  }
  if (snapshotId !== undefined ? !uuid.test(snapshotId) || repository !== undefined || ref !== undefined
    : !repository || !ref || !/^[a-f0-9]{40}$/.test(ref)) {
    throw new Error('sandboxJob needs a repository with a full commit SHA or a snapshotId');
  }
  if (!command?.length || !command[0] || !command.every(arg => typeof arg === 'string')) throw new Error('sandboxJob needs command argv');
  if (options.deadlineMs !== undefined && !Number.isSafeInteger(options.deadlineMs)) {
    throw new Error('sandboxJob needs a deadline in Unix milliseconds');
  }
  const waitMs = parseDuration(options.waitTimeout ?? (timeoutSeconds + 120) * 1000);
  if (!Number.isSafeInteger(timeoutSeconds) || timeoutSeconds < 1 || !Number.isSafeInteger(waitMs) || waitMs < 1) {
    throw new Error('sandboxJob needs positive timeouts');
  }

  async function call(method: 'POST' | 'GET', id?: string, key?: string): Promise<Job> {
    const apiKey = options.apiKey ?? process.env.GREGALE_API_KEY;
    if (!apiKey) throw new NonRetryableError('sandboxJob needs apiKey or GREGALE_API_KEY with sandboxes:write');
    const base = options.apiURL ?? process.env.GREGALE_API_URL ?? 'https://api.gregale.dev';
    const path = id ? '/' + id + (method === 'POST' ? '/cancel' : '') : '';
    const headers: Record<string, string> = { Authorization: 'Bearer ' + apiKey, Accept: 'application/json' };
    if (key) {
      // Even a long step name must fit the API's 128-byte idempotency key limit.
      headers['Idempotency-Key'] = createHash('sha256').update(key).digest('hex');
      headers['Content-Type'] = 'application/json';
    }
    const res = await (options.fetch ?? fetch)(new URL('/v1/sandbox-jobs' + path, base).href, {
      method, headers, redirect: 'error', signal: AbortSignal.timeout(20_000),
      ...(key && { body: JSON.stringify({
        workflow_run_id: wf.runId, repository, ref, snapshot_id: snapshotId, command, template,
        artifact, network, timeout_seconds: timeoutSeconds,
      }) }),
    });
    if (!res.ok) {
      // Do not put response bodies, which can contain diagnostics, into the journal.
      const message = 'Sandbox job API returned HTTP ' + res.status;
      if (res.status >= 500 || [408, 429].includes(res.status)) throw new Error(message);
      throw new NonRetryableError(message);
    }
    const job = await res.json();
    if (!uuid.test(job?.id) || (id && job.id !== id) || job.workflow_run_id !== wf.runId ||
        (snapshotId ? job.source_snapshot?.id !== snapshotId.toLowerCase()
          : job.repository !== repository || (job.checkout && job.checkout.commit_sha !== ref)) ||
        (job.state === 'succeeded' && ((!snapshotId && !job.checkout) || job.exit_code !== 0))) {
      throw new NonRetryableError('Sandbox receipt does not match the job, workflow and pinned source');
    }
    const state = job.state === 'succeeded' || job.state === 'failed' || job.state === 'cancelled' ? job.state : 'active';
    const receipt: Job = {
      id: job.id, state, commit: job.checkout?.commit_sha, snapshotId: job.source_snapshot?.id,
      exitCode: job.exit_code, failure: job.failure?.code, archiveId: job.archive?.snapshot_id,
    };
    if (output && state !== 'active') {
      if (job.failure) {
        const details = boundedSandboxOutput(String(job.failure.message ?? ''), String(job.failure.next_action ?? ''),
          false, { ...output, maxBytes: 1024 }, [apiKey]);
        receipt.failureInfo = { phase: job.failure.phase, message: details.stdout, nextAction: details.stderr };
      }
      if (job.outcome) receipt.outcome = {
        category: job.outcome.category, commandStatus: job.outcome.command_status, retryDisposition: job.outcome.retry_disposition,
      };
      if (job.archive?.snapshot_id) receipt.archive = {
        snapshotId: job.archive.snapshot_id, bytes: job.archive.bytes,
        entries: job.archive.entries_unknown ? undefined : job.archive.entries, sha256: job.archive.sha256,
      };
    }
    return receipt;
  }

  const { job, deadline, initialWait } = await wf.step(name + '.submit', async ctx => {
    if (options.deadlineMs !== undefined && Date.now() >= options.deadlineMs) {
      throw new NonRetryableError('sandbox job deadline reached before submission');
    }
    const job = await call('POST', undefined, ctx.idempotencyKey);
    const now = Date.now();
    const deadline = Math.min(now + waitMs, options.deadlineMs ?? Infinity);
    return { job, deadline, ...(options.deadlineMs !== undefined && { initialWait: deadline - now }) };
  });
  if (job.state !== 'active') return finish(job);
  const event = 'sandbox.job.' + job.id;
  // The event is only a wake-up. Read the authenticated job even on timeout.
  // An unrelated early signal must never authorize a result or early cancellation.
  let remaining = initialWait ?? waitMs;
  for (let attempt = 0; remaining > 0; attempt++) {
    await wf.waitForEvent(name + '.wait', { event, timeout: remaining });
    const { current, observed } = await wf.step(name + '.status', async () => ({
      current: await call('GET', job.id), observed: Date.now(),
    }));
    if (current.state !== 'active') return finish(current);
    remaining = deadline - observed;
    // A JSON null payload looks just like a timeout. Only the recorded
    // deadline can authorize cancellation, never an event's payload.
    if (remaining <= 0) break;
    if (attempt === 1) {
      // Stop consuming spurious signals. A final durable sleep bounds journal use.
      await wf.sleep(name + '.backoff', remaining);
      const last = await wf.step(name + '.recheck', () => call('GET', job.id));
      if (last.state !== 'active') return finish(last);
      break;
    }
  }
  const last = await wf.step(name + '.cancel', () => call('POST', job.id));
  return last.state === 'active' ? { ...last, state: 'cancellation_requested' } : finish(last);
}
