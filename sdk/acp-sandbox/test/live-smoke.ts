// Live smoke test: an ACP agent in a real Gregale session.
//
// Run by `make sandbox-adapters-smoke` (and the TestSandboxAdapters journey)
// with GREGALE_API_KEY, GREGALE_API_BASE and, optionally, GREGALE_SMOKE_LABEL
// (a label the journey sweeper finds leftovers by). Its small agent needs no
// model key and runs on the python3 every preset has. Not a unit test:
// `npm test` runs only *.test.js.

import { client, methods, PROTOCOL_VERSION } from '@agentclientprotocol/sdk';
import { Sandbox } from '@gregale/sandbox-e2b';
import { ACPAgent } from '../src/index.js';

const AGENT = `
import json, sys
def send(**m):
    print(json.dumps({"jsonrpc": "2.0", **m}), flush=True)
def say(text):
    send(method="session/update", params={"sessionId": "s1", "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": text}}})
while line := sys.stdin.readline():
    m = json.loads(line)
    if m["method"] == "initialize":
        send(id=m["id"], result={"protocolVersion": m["params"]["protocolVersion"], "agentCapabilities": {}, "authMethods": []})
    elif m["method"] == "session/new":
        send(id=m["id"], result={"sessionId": "s1"})
    elif m["method"] == "session/prompt":
        text = m["params"]["prompt"][0]["text"]
        if text == "read my disk":
            send(id="a1", method="fs/read_text_file", params={"sessionId": "s1", "path": "/etc/passwd"})
            say("refused %s" % json.loads(sys.stdin.readline())["error"]["code"])
        else:
            say("echo %d %s" % (len(text), text[:20]))
        send(id=m["id"], result={"stopReason": "end_turn"})
`;

function check(name: string, ok: boolean, detail: unknown = ''): void {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${ok ? '' : `: ${JSON.stringify(detail)}`}`);
  // Throw, not exit, so the finally below still ends the session.
  if (!ok) throw new Error(`smoke check failed: ${name}`);
}

const label = process.env.GREGALE_SMOKE_LABEL;
const sbx = await Sandbox.create('codex', label ? { metadata: { e2ej: label } } : {});
try {
  await sbx.files.write('/workspace/agent.py', AGENT);
  let said = '';
  const app = client().onNotification(methods.client.session.update, ({ params }) => {
    said += (params.update as { content?: { text?: string } }).content?.text ?? '';
  });
  const agent = new ACPAgent(sbx, 'python3 /workspace/agent.py', app);
  await agent.start();
  const remote = agent.connection.agent;
  const init = await remote.request(methods.agent.initialize, { protocolVersion: PROTOCOL_VERSION, clientCapabilities: {} });
  check('initialize', init.protocolVersion === PROTOCOL_VERSION, init);
  const { sessionId } = await remote.request(methods.agent.session.new, { cwd: '/workspace', mcpServers: [] });
  const prompt = async (text: string) => {
    said = '';
    const res = await remote.request(methods.agent.session.prompt, { sessionId, prompt: [{ type: 'text', text }] });
    check(`prompt ${text.slice(0, 12)} ends its turn`, res.stopReason === 'end_turn', res);
    return said;
  };
  check('update', (await prompt('héllo')) === 'echo 5 héllo', said);
  check('a 2 MB prompt', (await prompt('x'.repeat(2_000_000))).startsWith('echo 2000000 '), said);
  check('no access to this machine', (await prompt('read my disk')) === 'refused -32601', said);
  check('stop', (await agent.stop()).exitCode === 0);
} finally {
  await sbx.kill();
}
console.log('PASS acp-sandbox');
