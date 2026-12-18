import { setTimeout as sleep } from 'node:timers/promises';

export class AgentSessionError extends Error {
  constructor(readonly status: number, message: string) { super(message); }
}

export interface SessionStreamOptions {
  /** Last processed event ID for this run. Replay begins after this ID. */
  after?: number;
  signal?: AbortSignal;
  /** Consecutive reconnects without progress. Default four. */
  maxReconnects?: number;
}

export interface SessionApproval {
  approvalId: string;
  runId: string;
  tool: string;
  input: unknown;
}

export interface ApprovalDecision { approvalId: string; approved: boolean }

type ToolEvent = { tool: string; turn: number; index: number };
interface Payloads {
  'run.queued': Record<string, never>;
  'run.started': Record<string, never>;
  'workspace.ready': Record<string, never>;
  'workspace.saved': Record<string, never>;
  'patch.ready': { truncated: boolean };
  'workspace.closed': Record<string, never>;
  'tool.started': ToolEvent;
  'tool.completed': ToolEvent & { ok: boolean; exitCode?: number };
  'workspace.changed': { path: string; turn: number; index: number };
  'approval.requested': ToolEvent & { approvalId: string };
  'approval.resolved': ToolEvent & ApprovalDecision;
  'usage.updated': { turn: number; inputTokens: number; outputTokens: number } |
    { total: { tokens?: number; estimatedCostUSD?: number; toolCalls: number; sandboxJobs: number } };
  /** A new model turn or retry replaces the previous draft. */
  'message.started': { turn: number; invocation: number };
  'message.delta': { turn: number; invocation: number; text: string };
  'message.completed': { text: string };
  'run.completed': { status: 'succeeded'; stopReason: string };
  'run.failed': { status: string; stopReason: string };
  'run.cancelled': { status: 'cancelled'; stopReason: string };
}

export type SessionEvent = {
  [K in keyof Payloads]: { id: number; runId: string; type: K; data: Payloads[K] }
}[keyof Payloads];

function invalid(): never { throw new AgentSessionError(200, 'Invalid session event stream'); }

// Decode only complete SSE records. A dropped connection can split both a
// multi-byte UTF-8 character and a record. Discard its incomplete tail.
async function* records(response: Response, runId: string): AsyncGenerator<SessionEvent> {
  if (!response.body || response.headers.get('content-type')?.split(';')[0]?.trim() !== 'text/event-stream') invalid();
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  try {
    for (;;) {
      // The server sends a heartbeat every 15 seconds. Don't count time
      // spent in the caller's review UI against the connection.
      const idle = setTimeout(() => { void reader.cancel().catch(() => {}); }, 60_000);
      const { done, value } = await reader.read().finally(() => clearTimeout(idle));
      if (done) return;
      buffer += decoder.decode(value, { stream: true });
      for (;;) {
        const boundary = /\r?\n\r?\n/.exec(buffer);
        if ((boundary?.index ?? buffer.length) > 256 * 1024) invalid();
        if (!boundary) break;
        const lines = buffer.slice(0, boundary.index).split(/\r?\n/);
        buffer = buffer.slice(boundary.index + boundary[0].length);
        const data = lines.filter(line => line.startsWith('data:')).map(line => line.slice(5).trimStart());
        if (!data.length) continue;
        const id = Number(lines.find(line => line.startsWith('id:'))?.slice(3));
        const type = lines.find(line => line.startsWith('event:'))?.slice(6).trim();
        let event: SessionEvent;
        try { event = JSON.parse(data.join('\n')); } catch { invalid(); }
        if (!Number.isSafeInteger(id) || id < 1 || !type || event?.id !== id || event.runId !== runId ||
            event.type !== type || !event.data || typeof event.data !== 'object' || Array.isArray(event.data)) invalid();
        yield event;
      }
    }
  } finally {
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}

export async function* sessionEvents(runId: string, connect: (after: number) => Promise<Response>,
  { after = 0, maxReconnects = 4, signal }: SessionStreamOptions): AsyncGenerator<SessionEvent> {
  if (!Number.isSafeInteger(after) || after < 0 || !Number.isSafeInteger(maxReconnects) || maxReconnects < 0) {
    throw new Error('Invalid session stream cursor or retry limit');
  }
  let failures = 0;
  for (;;) {
    signal?.throwIfAborted();
    try {
      const res = await connect(after);
      if (res.status === 204) return;
      for await (const event of records(res, runId)) {
        signal?.throwIfAborted();
        if (event.id <= after) continue;
        after = event.id;
        failures = 0;
        yield event;
        if (['run.completed', 'run.cancelled', 'run.failed'].includes(event.type)) return;
      }
    } catch (error) {
      signal?.throwIfAborted();
      if (error instanceof AgentSessionError) {
        if (error.status !== 0 && error.status < 500 && ![408, 429].includes(error.status)) throw error;
      } else if (!(error instanceof TypeError || error instanceof DOMException)) throw error;
    }
    if (failures >= maxReconnects) throw new AgentSessionError(0, 'Session stream interrupted after event ' + after);
    await sleep(Math.min(4000, 200 * 2 ** failures++), undefined, { signal });
  }
}
