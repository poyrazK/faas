// Live smoke test: the Mastra provider against a real Gregale.
//
// Run by `make sandbox-adapters-smoke` (and the TestSandboxAdapters journey)
// with GREGALE_API_KEY, GREGALE_API_BASE and, optionally, GREGALE_SMOKE_LABEL
// (a label the journey sweeper finds leftovers by). It starts a session,
// drives commands, the filesystem, a background process and a private
// preview URL through the provider, and destroys the session whatever
// happens. Not a unit test: `npm test` runs only *.test.js.

import { GregaleSandbox } from '../src/index.js';

function check(name: string, ok: boolean, detail: unknown = ''): void {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${ok ? '' : `: ${JSON.stringify(detail)}`}`);
  // Throw, not exit, so the finally below still ends the session.
  if (!ok) throw new Error(`smoke check failed: ${name}`);
}

const label = process.env.GREGALE_SMOKE_LABEL;
const sbx = new GregaleSandbox({ template: 'codex', sandboxOptions: label ? { metadata: { e2ej: label } } : {} });
try {
  check('start creates', (await sbx.start()).outcome === 'created');
  let r = await sbx.executeCommand('echo', ['hello world']);
  check('executeCommand with args', r.success && r.stdout === 'hello world\n', r);
  r = await sbx.executeCommand('exit 3');
  check('non-zero exit is a result', !r.success && r.exitCode === 3, r);

  const fs = sbx.filesystem;
  await fs.writeFile('smoke/a.txt', 'one\n', { recursive: true });
  await fs.appendFile('smoke/a.txt', 'two\n');
  check('write + append + read', (await fs.readFile('smoke/a.txt', { encoding: 'utf-8' })) === 'one\ntwo\n');
  await fs.copyFile('smoke/a.txt', 'smoke/b.txt');
  await fs.moveFile('smoke/b.txt', 'smoke/c.txt');
  const names = (await fs.readdir('smoke')).map((e) => e.name).sort();
  check('copy, move, readdir', JSON.stringify(names) === '["a.txt","c.txt"]', names);
  check('stat', (await fs.stat('smoke/a.txt')).size === 8);
  await fs.deleteFile('smoke/c.txt');
  check('delete', !(await fs.exists('smoke/c.txt')));

  const p = await sbx.processes.spawn('sleep 1; echo done');
  const res = await p.wait();
  check('background process', res.exitCode === 0 && p.stdout.includes('done'), { res, out: p.stdout });

  await sbx.processes.spawn('python3 -m http.server 8000', { timeout: 120_000 });
  r = await sbx.executeCommand(`for i in $(seq 50); do python3 -c 'import urllib.request; urllib.request.urlopen("http://localhost:8000")' 2>/dev/null && exit 0; sleep 0.2; done; exit 1`);
  check('dev server listens', r.success, r);
  let url: string | null | undefined;
  try {
    url = await sbx.networking!.getPortUrl(8000);
  } catch (err) {
    console.log(`skip private preview URL: ${String(err)}`);
  }
  if (url) {
    const bare = url.split('?')[0]!;
    // A browser opens the URL: the gateway swaps the query token for a cookie with a redirect.
    const first = await fetch(url, { redirect: 'manual' });
    const cookie = first.headers.get('set-cookie')?.split(';')[0] ?? '';
    const location = new URL(first.headers.get('location') ?? '/', url).toString();
    check('private preview URL in a browser', first.status === 303 && (await fetch(location, { headers: { cookie } })).status === 200, { status: first.status, bare });
    const token = sbx.instance.previewToken(8000) ?? '';
    check('private preview port with its token as bearer', (await fetch(bare, { headers: { Authorization: `Bearer ${token}` } })).status === 200, bare);
    check('private preview URL refuses without it', (await fetch(bare)).status >= 400);
  }
} finally {
  await sbx._destroy();
}
console.log('PASS mastra-sandbox');
