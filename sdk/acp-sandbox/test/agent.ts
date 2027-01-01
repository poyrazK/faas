// An ACP agent for the tests, spoken to over stdio. A prompt's text picks
// what it does.

import { createInterface } from 'node:readline';

type Message = { id?: number | string; method?: string; params?: any; result?: unknown; error?: { code: number } };
const send = (message: object) => process.stdout.write(`${JSON.stringify({ jsonrpc: '2.0', ...message })}\n`);
let capabilities: unknown;
let pending: ((reply: Message) => void) | undefined;

const say = (text: string) => send({ method: 'session/update', params: { sessionId: 's1', update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text } } } });
const ask = (method: string, params: object) =>
  new Promise<Message>((resolve) => {
    pending = resolve;
    send({ id: 'agent-1', method, params: { sessionId: 's1', ...params } });
  });

async function prompt(id: number | string, text: string): Promise<void> {
  if (text === 'capabilities') say(JSON.stringify(capabilities));
  else if (text === 'read my disk') say(`refused ${(await ask('fs/read_text_file', { path: '/etc/passwd' })).error?.code}`);
  else if (text === 'permission') {
    const toolCall = { toolCallId: 't1', title: 'rm', kind: 'delete', status: 'pending' };
    const reply = await ask('session/request_permission', { toolCall, options: [{ optionId: 'yes', name: 'Allow', kind: 'allow_once' }] });
    say(JSON.stringify((reply.result as { outcome: unknown }).outcome));
  } else if (text === 'crash') {
    process.stderr.write('no API key set\n');
    process.exit(3);
  } else if (text === 'hang') return;
  else {
    if (text === 'log') process.stderr.write('a log line\n');
    say(`echo ${text.length} ${text.slice(0, 40)}`);
  }
  send({ id, result: { stopReason: 'end_turn' } });
}

if (process.env.NOISE) process.stdout.write('welcome to the shell\n');
if (process.env.IGNORE_EOF) setInterval(() => undefined, 1_000);
for await (const line of createInterface({ input: process.stdin })) {
  const m = JSON.parse(line) as Message;
  if (!m.method) pending?.(m);
  else if (m.method === 'initialize') {
    capabilities = m.params.clientCapabilities;
    send({ id: m.id, result: { protocolVersion: m.params.protocolVersion, agentCapabilities: {}, authMethods: [] } });
  } else if (m.method === 'session/new') send({ id: m.id, result: { sessionId: 's1' } });
  else if (m.method === 'session/prompt') void prompt(m.id!, m.params.prompt[0].text);
}
