// Translate provider SSE into the same complete response shapes used by the
// JSON adapters. Only visible assistant text is forwarded during generation.
export interface ModelStream {
  readonly signal: AbortSignal;
  onText(text: string): void;
}

function invalid(): never { throw new Error('Incomplete or invalid model stream'); }

function parse(value: string): any {
  try { return JSON.parse(value); } catch { invalid(); }
}

async function* frames(response: Response, signal: AbortSignal): AsyncGenerator<string> {
  if (!response.body || response.headers.get('content-type')?.split(';')[0]?.trim() !== 'text/event-stream') {
    await response.body?.cancel().catch(() => {});
    invalid();
  }
  const reader = response.body.getReader();
  const decoder = new TextDecoder('utf8', { fatal: true });
  let buffer = '';
  let bytes = 0;
  const abort = () => { void reader.cancel().catch(() => {}); };
  signal.addEventListener('abort', abort, { once: true });
  try {
    for (;;) {
      signal.throwIfAborted();
      const { done, value } = await reader.read();
      signal.throwIfAborted();
      if (done) return;
      bytes += value.byteLength;
      if (bytes > 8 * 1024 * 1024) invalid();
      buffer += decoder.decode(value, { stream: true });
      for (;;) {
        const boundary = /\r?\n\r?\n/.exec(buffer);
        if ((boundary?.index ?? buffer.length) > 1024 * 1024) invalid();
        if (!boundary) break;
        const lines = buffer.slice(0, boundary.index).split(/\r?\n/);
        buffer = buffer.slice(boundary.index + boundary[0].length);
        const data = lines.filter(line => line.startsWith('data:')).map(line => line.slice(5).trimStart());
        if (data.length) yield data.join('\n');
      }
    }
  } finally {
    signal.removeEventListener('abort', abort);
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}

type Call = { id: string; type: 'function'; function: { name: string; arguments: string } };

export async function readOpenAI(response: Response, stream: ModelStream) {
  const calls = new Map<number, Call>();
  let text = '';
  let finish: string | undefined;
  let usage;
  for await (const data of frames(response, stream.signal)) {
    if (data.trim() === '[DONE]') {
      if (!finish) invalid();
      const tools = Array.from({ length: calls.size }, (_, index) => {
        const call = calls.get(index);
        // Like the JSON adapter, accept tool calls under any finish reason:
        // compatible providers and forced tool_choice may report 'stop'.
        if (!call?.id || !call.function.name) invalid();
        // Never dispatch a partial argument object, even on a normal EOF.
        parse(call.function.arguments);
        return call;
      });
      if (finish === 'tool_calls' && !tools.length) invalid();
      const message = { content: text || null, ...(tools.length && { tool_calls: tools }) };
      return { choices: [{ message, finish_reason: finish }], usage };
    }
    const part = parse(data);
    if (part?.error || !Array.isArray(part?.choices)) invalid();
    if (part.usage) usage = part.usage;
    for (const choice of part.choices) {
      if (choice.index !== undefined && choice.index !== 0) continue;
      if (finish) invalid();
      const delta = choice.delta ?? {};
      if (delta.content != null) {
        if (typeof delta.content !== 'string') invalid();
        text += delta.content;
        if (delta.content) stream.onText(delta.content);
      }
      for (const piece of delta.tool_calls ?? []) {
        if (!Number.isInteger(piece.index) || piece.index < 0 || piece.index > 1023) invalid();
        const call: Call = calls.get(piece.index) ?? { type: 'function', id: '', function: { name: '', arguments: '' } };
        if (piece.id) call.id += piece.id;
        if (piece.function?.name) call.function.name += piece.function.name;
        if (piece.function?.arguments) call.function.arguments += piece.function.arguments;
        calls.set(piece.index, call);
      }
      if (typeof choice.finish_reason === 'string') finish = choice.finish_reason;
    }
  }
  invalid();
}

const KNOWN_DELTAS = new Set(['text_delta', 'input_json_delta', 'thinking_delta', 'signature_delta', 'citations_delta']);

// tool_use, server_tool_use, mcp_tool_use and similar blocks carry an input.
function hasInput(block: any): boolean {
  return 'input' in block || /(^|_)tool_use$/.test(block.type);
}

export async function readAnthropic(response: Response, stream: ModelStream) {
  const content: any[] = [];
  let block: any;
  let args = '';
  let stop: string | undefined;
  let started = false;
  let usage;
  for await (const data of frames(response, stream.signal)) {
    const part = parse(data);
    if (part?.type === 'ping') continue;
    if (part?.type === 'message_start' && !started) {
      started = true;
      usage = part.message?.usage;
      continue;
    }
    if (!started || typeof part?.type !== 'string') invalid();
    switch (part.type) {
      case 'message_start':
        invalid(); // Only one message per stream.
      case 'content_block_start':
        if (block || stop || part.index !== content.length || !part.content_block?.type) invalid();
        block = part.content_block;
        args = '';
        if (block.type === 'text' && block.text) stream.onText(block.text);
        break;
      case 'content_block_delta': {
        if (!block || part.index !== content.length) invalid();
        const d = part.delta;
        if (d?.type === 'text_delta' && block.type === 'text' && typeof d.text === 'string') {
          block.text = (block.text ?? '') + d.text;
          if (d.text) stream.onText(d.text);
        } else if (d?.type === 'input_json_delta' && hasInput(block) && typeof d.partial_json === 'string') {
          args += d.partial_json;
        } else if (d?.type === 'thinking_delta' && block.type === 'thinking') {
          block.thinking = (block.thinking ?? '') + d.thinking;
        } else if (d?.type === 'signature_delta' && block.type === 'thinking') {
          block.signature = (block.signature ?? '') + d.signature;
        } else if (d?.type === 'citations_delta' && block.type === 'text') {
          (block.citations ??= []).push(d.citation);
        } else if (KNOWN_DELTAS.has(d?.type)) {
          invalid(); // A known delta on the wrong kind of block.
        }
        // Pass newer delta types through, as the JSON adapter keeps their blocks.
        break;
      }
      case 'content_block_stop':
        if (!block || part.index !== content.length) invalid();
        if (block.type === 'tool_use' && (!block.id || !block.name)) invalid();
        // Server and MCP tool blocks stream their input the same way.
        if (args) block.input = parse(args);
        content.push(block);
        block = undefined;
        break;
      case 'message_delta':
        if (block) invalid();
        if (part.delta?.stop_reason) stop = part.delta.stop_reason;
        usage = { ...usage, ...part.usage };
        break;
      case 'message_stop':
        if (block || !stop || (stop !== 'tool_use' && content.some(b => b.type === 'tool_use'))) invalid();
        return { content, usage, stop_reason: stop };
      case 'error':
        invalid();
      // Anthropic may add event types; ignore ones this reader does not know.
    }
  }
  invalid();
}
