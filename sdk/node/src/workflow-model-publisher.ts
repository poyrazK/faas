import { NonRetryableError } from './workflows.js';
import type { ModelStream, ModelTurn } from './workflow-agents.js';
import type { SessionConnection } from './workflow-sessions.js';

// The preview is optional. When the session cannot open or keep it (rate
// limit, a busy draft, a deploy), the model call runs or keeps running
// without it. Only an explicit cancellation from the session stops a call.
function unpublished(call: (stream: ModelStream) => Promise<ModelTurn>): Promise<ModelTurn> {
  return call({ signal: new AbortController().signal, onText() {} });
}

// One authenticated request per model step. Node's duplex fetch lets the
// server stop an idle provider even if no text has arrived yet.
export async function publishModelText(connection: SessionConnection, path: string, invocation: number, step: string,
  call: (stream: ModelStream) => Promise<ModelTurn>): Promise<ModelTurn> {
  const key = connection.apiKey ?? process.env.GREGALE_API_KEY;
  if (!key) throw new NonRetryableError('Streaming needs a session API key');
  const url = new URL(path, connection.apiURL ?? process.env.GREGALE_API_URL ?? 'https://api.gregale.dev');
  const channel = new AbortController();
  const provider = new AbortController();
  let writer!: ReadableStreamDefaultController<Uint8Array>;
  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      writer = controller;
      writer.enqueue(Buffer.from(JSON.stringify({ invocation, step }) + '\n'));
    },
  });
  const init: RequestInit & { duplex: 'half' } = {
    method: 'POST', body, duplex: 'half', redirect: 'error', signal: channel.signal,
    headers: { Authorization: 'Bearer ' + key, 'Content-Type': 'application/x-ndjson', Accept: 'text/event-stream' },
  };
  const handshake = setTimeout(() => channel.abort(), 5000);
  let res: Response;
  try {
    res = await (connection.fetch ?? fetch)(url.href, init);
  } catch {
    channel.abort();
    return unpublished(call);
  } finally {
    clearTimeout(handshake);
  }
  if (!res.ok || !res.body || !res.headers.get('content-type')?.startsWith('text/event-stream')) {
    channel.abort();
    await res.body?.cancel().catch(() => {});
    const refused = 'Session refused the model stream (HTTP ' + res.status + ')';
    // A key or route the session rejects will fail every turn the same way.
    if ([400, 401, 403, 404].includes(res.status)) throw new NonRetryableError(refused);
    // 409 is the only answer that has checked this invocation is current. A
    // superseded invocation must not spend, so never call the provider then;
    // a step retry gets past a draft that is briefly busy.
    if (res.status === 409) throw new Error(refused);
    // Rate limits and capacity errors say nothing about the turn itself.
    return unpublished(call);
  }
  const reader = res.body.getReader();
  let finished = false;
  // Set once the preview channel is gone. The paid call keeps running and
  // its result stays authoritative; only the live text stops.
  let detached = false;
  const stopped = new NonRetryableError('Session cancelled the model call');
  const monitor = (async () => {
    const decoder = new TextDecoder();
    let buffer = '';
    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        const lines = buffer.split('\n');
        buffer = lines.pop()!;
        if (buffer.length > 4096) break;
        for (const line of lines) {
          if (line.trim() === 'data: saved' && finished) return;
          if (line.trim() === 'data: cancelled') return provider.abort(stopped);
        }
      }
    } catch { /* Connection closed. Never start a second paid call here. */ }
    detached = true;
  })();
  let left = 16384;
  try {
    const result = await call({
      signal: provider.signal,
      onText(text) {
        provider.signal.throwIfAborted();
        if (detached || !left || !text) return;
        const bytes = Buffer.from(text);
        let end = Math.min(left, bytes.length);
        while (end && end < bytes.length && (bytes[end]! & 0xc0) === 0x80) end--;
        left = Math.max(0, left - bytes.length);
        try {
          if (end) writer.enqueue(Buffer.from(JSON.stringify(bytes.toString('utf8', 0, end)) + '\n'));
        } catch { detached = true; }
      },
    });
    provider.signal.throwIfAborted();
    finished = true;
    try { writer.close(); } catch { /* The preview channel is already gone. */ }
    // Keep the final model result even if the preview acknowledgement is lost.
    const drain = setTimeout(() => channel.abort(), 1500);
    try { await monitor; } finally { clearTimeout(drain); }
    provider.signal.throwIfAborted();
    return result;
  } catch (error) {
    provider.signal.throwIfAborted();
    throw error;
  } finally {
    channel.abort();
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}
