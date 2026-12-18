// Session turns are independent code workflow runs. The server serializes
// admission and stores the user-visible exchange and snapshot after success.
import { randomUUID } from 'node:crypto';
import { publishModelText } from './workflow-model-publisher.js';
import {
  AgentSessionError, sessionEvents, type SessionEvent, type SessionStreamOptions, type SessionApproval, type ApprovalDecision,
} from './workflow-session-events.js';
export { AgentSessionError, type SessionEvent, type SessionStreamOptions, type SessionApproval, type ApprovalDecision };
import { defineWorkflow, NonRetryableError, parseDuration, type WorkflowContext } from './workflows.js';
import { defineAgent, runAgent, type Agent, type AgentBudget } from './workflow-agents.js';
import { withWorkspace, type AgentWorkspace, type WorkspaceOptions } from './workflow-workspace.js';

export interface SessionLimits extends Pick<AgentBudget, 'maxCostUSD' | 'maxTokens' | 'maxToolCalls' | 'maxSandboxJobs'> {
  /** Default 10, maximum 32. */
  maxRuns?: number;
}

export interface SessionTurn {
  runId: string;
  retryOf?: string;
  message: string;
  status: string;
  text?: string;
  stopReason?: string;
}

export interface SessionView {
  id: string;
  state: 'ready' | 'running' | 'exhausted' | 'incomplete' | 'closed' | 'expired';
  expiresAt: string;
  budget: SessionLimits;
  used: { tokens: number; estimatedCostUSD: number; toolCalls: number; sandboxJobs: number };
  snapshotId?: string;
  turns: SessionTurn[];
}

export interface SessionConnection {
  app: string;
  apiURL?: string;
  apiKey?: string;
  fetch?: typeof fetch;
}

export interface SessionSendOptions {
  idempotencyKey?: string;
  signal?: AbortSignal;
}

export interface AgentSession {
  readonly id: string;
  get(signal?: AbortSignal): Promise<SessionView>;
  /** Returns the workflow ID immediately. */
  submit(message: string, options?: SessionSendOptions): Promise<SessionTurn>;
  /** Wait without submitting another turn. Aborting a wait leaves the workflow running. */
  wait(runId: string, signal?: AbortSignal): Promise<SessionTurn>;
  send(message: string, options?: SessionSendOptions): Promise<SessionTurn>;
  stream(runId: string, options?: SessionStreamOptions): AsyncIterable<SessionEvent>;
  /** Read the bounded Git patch when the workflow enables savePatch. */
  patch(runId: string, signal?: AbortSignal): Promise<{ patch: string; truncated: boolean }>;
  approval(approvalId: string, signal?: AbortSignal): Promise<SessionApproval>;
  approve(approvalId: string, options?: SessionSendOptions): Promise<ApprovalDecision>;
  reject(approvalId: string, reason?: string, options?: SessionSendOptions): Promise<ApprovalDecision>;
  cancel(runId: string, options?: SessionSendOptions): Promise<SessionTurn>;
  /** Submit a new run for the most recent failed or cancelled turn. */
  retry(runId: string, options?: SessionSendOptions): Promise<SessionTurn>;
  close(signal?: AbortSignal): Promise<SessionView>;
}

export interface SessionInput {
  sessionId: string;
  message: string;
  history: SessionTurn[];
  snapshotId?: string;
  remaining: SessionLimits;
}

const uuid = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i;
const active = new Set(['pending', 'running', 'awaiting_event']);


function part(value: string) {
  if (!value || value === '.' || value === '..' || /[\\/]/.test(value)) throw new Error('Invalid app or workflow name');
  return encodeURIComponent(value);
}

/** Connect to a deployed session workflow. Credentials stay with the client. */
export function agentSessions(options: SessionConnection & { agent: string }) {
  const base = '/v1/apps/' + part(options.app) + '/workflows/' + part(options.agent) + '/agent-sessions';
  async function response(method: string, path: string, body?: unknown, opts: SessionSendOptions = {}, cursor?: number): Promise<Response> {
    const key = options.apiKey ?? process.env.GREGALE_API_KEY;
    if (!key) throw new NonRetryableError('Agent sessions need apiKey or GREGALE_API_KEY');
    const headers: Record<string, string> = { Authorization: 'Bearer ' + key, Accept: 'application/json' };
    if (method === 'POST') {
      headers['Idempotency-Key'] = opts.idempotencyKey ?? randomUUID();
      headers['Content-Type'] = 'application/json';
    }
    const url = new URL(base + path, options.apiURL ?? process.env.GREGALE_API_URL ?? 'https://api.gregale.dev');
    if (cursor !== undefined) {
      headers.Accept = 'text/event-stream';
      if (cursor) headers['Last-Event-ID'] = String(cursor);
    }
    // A stream can stay open for an entire approval wait. Only time out the
    // handshake here. The reader tracks silence between heartbeat frames.
    const handshake = cursor === undefined ? undefined : new AbortController();
    const timer = handshake && setTimeout(() => handshake.abort(), 18_000);
    const timeout = handshake?.signal ?? AbortSignal.timeout(18_000);
    let res: Response;
    try {
      res = await (options.fetch ?? fetch)(url.href, { method, headers, redirect: 'error', body: JSON.stringify(body),
        signal: opts.signal ? AbortSignal.any([timeout, opts.signal]) : timeout });
    } catch {
      opts.signal?.throwIfAborted();
      throw new AgentSessionError(0, 'Session request did not complete. Check session state before retrying.');
    } finally {
      clearTimeout(timer);
    }
    if (!res.ok) {
      await res.body?.cancel().catch(() => {});
      throw new AgentSessionError(res.status, 'Session API returned HTTP ' + res.status);
    }
    return res;
  }
  async function request<T>(method: string, path: string, body?: unknown, opts?: SessionSendOptions): Promise<T> {
    const res = await response(method, path, body, opts);
    try { return await res.json() as T; }
    catch { throw new AgentSessionError(res.status, 'Invalid session response'); }
  }
  function open(id: string): AgentSession {
    if (!uuid.test(id)) throw new Error('Invalid session ID');
    const path = '/' + id;
    async function get(signal?: AbortSignal) {
      const result = await request<SessionView>('GET', path, undefined, { signal });
      if (result?.id !== id || !Array.isArray(result.turns)) throw new NonRetryableError('Invalid session receipt');
      return result;
    }
    async function submit(message: string, opts?: SessionSendOptions) {
      const turn = await request<SessionTurn>('POST', path + '/messages', { message }, opts);
      if (!uuid.test(turn?.runId) || turn.message !== message) throw new Error('Invalid session turn');
      return turn;
    }
    async function wait(runId: string, signal = AbortSignal.timeout(600_000)) {
      if (!uuid.test(runId)) throw new Error('Invalid workflow run ID');
      let delay = 250;
      for (;;) {
        signal.throwIfAborted();
        const turn = (await get(signal)).turns.find(t => t.runId === runId);
        if (!turn) throw new AgentSessionError(404, 'Run does not belong to this session');
        if (!active.has(turn.status)) return turn;
        await new Promise<void>((resolve, reject) => {
          const abort = () => { clearTimeout(timer); reject(signal.reason); };
          const timer = setTimeout(() => { signal.removeEventListener('abort', abort); resolve(); }, delay);
          signal.addEventListener('abort', abort, { once: true });
          if (signal.aborted) abort();
        });
        delay = Math.min(2500, delay * 2);
      }
    }
    function runPath(runId: string) {
      if (!uuid.test(runId)) throw new Error('Invalid workflow run ID');
      return path + '/runs/' + runId;
    }
    function approvalPath(approvalId: string) {
      const [runId, event, extra] = approvalId.split(':');
      if (!runId || !event || extra !== undefined || !/^agent\.[A-Za-z0-9_-]{1,40}\.approval\.[1-9]\d{0,3}\.\d{1,5}$/.test(event)) {
        throw new Error('Invalid session approval ID');
      }
      return runPath(runId) + '/approvals/' + event;
    }
    return {
      id, get, submit, wait,
      stream(runId, opts = {}) {
        const events = runPath(runId) + '/events';
        return sessionEvents(runId, after => response('GET', events, undefined, opts, after), opts);
      },
      patch: (runId, signal) => request<{ patch: string; truncated: boolean }>('GET', runPath(runId) + '/patch', undefined, { signal }),
      approval: (key, signal) => request<SessionApproval>('GET', approvalPath(key), undefined, { signal }),
      approve: (key, opts) => request<ApprovalDecision>('POST', approvalPath(key), { approved: true }, opts),
      reject: (key, reason, opts) => request<ApprovalDecision>('POST', approvalPath(key), { approved: false, reason }, opts),
      cancel: (runId, opts) => request<SessionTurn>('POST', runPath(runId) + '/cancel', {}, opts),
      retry: (runId, opts) => request<SessionTurn>('POST', runPath(runId) + '/retry', {}, opts),
      async send(message, opts) {
        const turn = await submit(message, opts);
        return active.has(turn.status) ? wait(turn.runId, opts?.signal) : turn;
      },
      close: signal => request<SessionView>('DELETE', path, undefined, { signal }),
    };
  }
  return {
    open,
    async create(config: { lifetimeSeconds?: number; budget?: SessionLimits } = {}, opts?: SessionSendOptions) {
      const view = await request<SessionView>('POST', '', config, opts);
      return open(view.id);
    },
  };
}

// Time a workspace session keeps after the agent loop to save a patch and
// persist the workspace.
const WORKSPACE_SAVE_MARGIN_MS = 120_000;

// A turn parks while it waits for approvals, but the sandbox lifetime keeps
// running. End the loop (and so every approval wait, which the loop clamps
// to its deadline) while the workspace can still be saved. The limit is
// persisted when the loop starts, so a replay never recomputes it.
function withinWorkspace(agent: Agent, workspace: AgentWorkspace): Agent {
  const left = Math.max(1, workspace.expiresAt - WORKSPACE_SAVE_MARGIN_MS - Date.now());
  const configured = agent.budget?.maxDuration === undefined ? Infinity : parseDuration(agent.budget.maxDuration);
  return { ...agent, budget: { ...agent.budget, maxDuration: Math.min(configured, left) } };
}

function applyLimits(agent: Agent, remaining: SessionLimits): Agent {
  const budget: AgentBudget = { ...agent.budget };
  // Fail before any paid work, and without retries: no attempt can succeed.
  // The run spent nothing, so the session stays usable once this is fixed.
  if (remaining.maxCostUSD !== undefined && !budget.pricing) {
    throw new NonRetryableError('This session has a maxCostUSD budget, but agent "' + agent.name +
      '" has no budget.pricing to estimate cost. Add pricing to the agent or create the session without maxCostUSD.');
  }
  for (const key of ['maxTokens', 'maxCostUSD', 'maxToolCalls', 'maxSandboxJobs'] as const) {
    const left = remaining[key];
    if (left !== undefined) {
      if (!Number.isFinite(left) || left <= 0) throw new NonRetryableError('Session budget exhausted');
      budget[key] = Math.min(left, budget[key] ?? Infinity);
    }
  }
  return defineAgent({ ...agent, budget });
}

export type SessionAgentOptions = SessionConnection & {
  /** Publish live assistant text from supported models. Requires deploy write access. */
  streamText?: boolean;
} & (
  | { workspace: WorkspaceOptions; agent: (workspace: AgentWorkspace) => Agent; savePatch?: boolean }
  | { workspace?: undefined; agent: Agent }
);

/** Deploy as a code workflow. A direct, unlinked invocation cannot open a sandbox. */
export function defineSessionAgent(name: string, options: SessionAgentOptions) {
  const sessions = agentSessions({ ...options, agent: name });
  return defineWorkflow(name, async (input: SessionInput, wf: WorkflowContext) => {
    const { sessionId, message, snapshotId, history, remaining } = input;
    // Earlier SDK versions recorded true. Preserve their journal order on replay.
    const protocol = await wf.step<number | boolean>('session.verify', async () => {
      const view = await sessions.open(sessionId).get();
      const turn = view.turns.at(-1);
      if (view.state !== 'running' || turn?.runId !== wf.runId || turn.message !== message || view.snapshotId !== snapshotId) {
        throw new NonRetryableError('Workflow run does not match the active session turn');
      }
      return options.streamText ? 3 : 2;
    });
    async function respond(agent: Agent, workspace?: AgentWorkspace) {
      const messages = history.flatMap(t => [
        agent.model.userMessage(t.message), { role: 'assistant', content: t.text || '(no text reply)' },
      ]);
      messages.push(agent.model.userMessage(message));
      const limited = applyLimits(workspace ? withinWorkspace(agent, workspace) : agent, remaining);
      const result = await runAgent(wf, limited, messages, {
        sessionProgress: protocol === 2 || protocol === 3,
        streamModel: protocol === 3 ? (step, call) => publishModelText(options,
          '/v1/apps/' + part(options.app) + '/workflows/' + part(name) + '/agent-sessions/' + part(sessionId) +
          '/runs/' + part(wf.runId) + '/model-stream', wf.invocation, step, call) : undefined,
      });
      // Keep full traces in the workflow journal. Carry only a bounded reply between runs.
      let text = result.text;
      if (Buffer.byteLength(text) > 16384) {
        text = Buffer.from(text).subarray(0, 16360).toString('utf8').replace(/\uFFFD$/, '') + '… [truncated]';
      }
      if ((protocol === 2 || protocol === 3) && workspace && options.workspace && options.savePatch) {
        await wf.step('session.patch', async ctx => {
          // A failed optional diff must not discard a recoverable workspace.
          try {
            const diff = await workspace.diff().run({}, ctx) as { ok: boolean; stdout: string; truncated: boolean };
            if (diff.ok) return { patch: diff.stdout, truncated: diff.truncated };
          } catch { /* The patch endpoint will report that no patch is available. */ }
          return null;
        });
      }
      return { sessionId, text, stopReason: result.stopReason, used: result.budget!.used,
        snapshotId: workspace ? await workspace.persist() : undefined };
    }
    if (!options.workspace) {
      if (snapshotId) throw new NonRetryableError('Session requires a workspace');
      return respond(options.agent);
    }
    const { agent, apiKey, apiURL, fetch } = options;
    const workspace = { apiKey, apiURL, fetch, ...options.workspace,
      ...((protocol === 2 || protocol === 3) && options.savePatch && { trackChanges: true }) };
    const config: WorkspaceOptions = snapshotId ?
      { ...workspace, repository: undefined, ref: undefined, snapshotId } : workspace;
    return withWorkspace(wf, 'session', config, ws => respond(agent(ws), ws));
  });
}
