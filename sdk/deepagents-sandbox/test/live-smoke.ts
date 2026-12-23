// Live smoke test: the Deep Agents backend against a real Gregale.
//
// Run by `make sandbox-adapters-smoke` (and the TestSandboxAdapters journey)
// with GREGALE_API_KEY, GREGALE_API_BASE and, optionally, GREGALE_SMOKE_LABEL
// (a label the journey sweeper finds leftovers by). It opens one session,
// drives Deep Agents' primitives and file tools through the backend, and
// kills the session whatever happens. Not a unit test: `npm test` runs only
// *.test.js.

import { Sandbox } from '@gregale/sandbox-e2b';
import { GregaleSandbox } from '../src/index.js';

function check(name: string, ok: boolean, detail: unknown = ''): void {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${ok ? '' : `: ${JSON.stringify(detail)}`}`);
  // Throw, not exit, so the finally below still ends the session.
  if (!ok) throw new Error(`smoke check failed: ${name}`);
}

const label = process.env.GREGALE_SMOKE_LABEL;
const sandbox = await Sandbox.create('codex', label ? { metadata: { e2ej: label } } : {});
try {
  const b = new GregaleSandbox({ sandbox });
  let r = await b.execute('echo hello; id -u');
  check('execute', r.exitCode === 0 && r.output.startsWith('hello'), r);
  r = await b.execute('echo oops >&2; exit 3');
  check('non-zero exit is a result', r.exitCode === 3 && r.output.includes('<stderr>oops</stderr>'), r);
  const path = '/workspace/smoke/app.py';
  check('write', (await b.write(path, "print('hi')\n")).error === undefined);
  const e = await b.edit(path, 'hi', 'gregale');
  check('edit', e.error === undefined && e.occurrences === 1, e);
  const rd = await b.read(path);
  check('read', rd.error === undefined && String(rd.content).includes('gregale'), rd);
  const g = await b.grep('gregale', '/workspace/smoke');
  check('grep', g.error === undefined && g.matches?.length === 1 && g.matches[0]!.path === path, g);
  const gl = await b.glob('*.py', '/workspace/smoke');
  check('glob', gl.error === undefined && gl.files?.length === 1, gl);
  r = await b.execute(`python3 ${path}`);
  check('run what was written', r.exitCode === 0 && r.output.trim() === 'gregale', r);
  const down = await b.downloadFiles([path, '/workspace/smoke/missing.txt']);
  check('download', new TextDecoder().decode(down[0]!.content!) === "print('gregale')\n" && down[1]!.error === 'file_not_found', down.map((d) => d.error));
  const up = await b.uploadFiles([['/tmp/smoke-outside.txt', new TextEncoder().encode('outside')]]);
  check('upload outside /workspace', up[0]!.error === null && (await b.execute('cat /tmp/smoke-outside.txt')).output === 'outside', up);
  check('delete', (await b.delete(path)).error === undefined && (await b.execute(`test -e ${path}`)).exitCode === 1);
} finally {
  await sandbox.kill();
}
console.log('PASS deepagents-sandbox');
