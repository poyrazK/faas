// adr: 20261027090013 §12 — the Mastra provider's processes, filesystem and
// computer: a spawned process is a Gregale background command whose output
// is followed from the start and which can be listed, given input and
// killed; the filesystem's operations keep Mastra's semantics and errors
// (here run on this machine through the guest helper) and back Mastra's own
// file tools; a desktop session gets Mastra's computer-use tools, which
// drive gregale-desktop.

import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, realpathSync, rmSync, utimesSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, test } from 'node:test';
import {
  DirectoryNotEmptyError,
  FileExistsError,
  FileNotFoundError,
  FilesystemError,
  IsDirectoryError,
  NotDirectoryError,
  StaleFileError,
  WORKSPACE_TOOLS,
  Workspace,
  createWorkspaceTools,
} from '@mastra/core/workspace';
import { FakeGregale, sandbox } from './fake.js';

type Tools = Record<string, { execute?: (input: unknown, ctx?: unknown) => Promise<unknown> }>;

const root = realpathSync(mkdtempSync(join(tmpdir(), 'gregale-mastra-')));
after(() => rmSync(root, { recursive: true, force: true }));

test('a spawned process is a background command, followed from the start', async () => {
  const fake = new FakeGregale();
  fake.backgroundOutput = 'listening on 3000\n';
  const sbx = sandbox(fake, { workingDirectory: '/workspace/app', processTimeoutMs: 300_000, env: { A: '1' } });
  const handle = await sbx.processes.spawn('npm run dev', { env: { B: '2' } });
  assert.equal(handle.pid, '1');
  const req = fake.execs.at(-1)!;
  assert.equal(req.background, true);
  assert.deepEqual(req.cmd, ['/bin/bash', '-l', '-c', 'npm run dev']);
  assert.equal(req.workdir, '/workspace/app');
  assert.equal(req.timeout_ms, 300_000);
  assert.deepEqual(req.env, { A: '1', B: '2' });
  const result = await handle.wait();
  assert.deepEqual([result.success, result.exitCode, result.stdout], [true, 0, 'listening on 3000\n']);
  // Read back after it ended, as Mastra's get-process-output tool does.
  const again = await sbx.processes.get('1', { release: false });
  assert.equal(again?.stdout, 'listening on 3000\n');
  assert.deepEqual(await sbx.processes.list(), [{ pid: '1', command: 'npm run dev', running: false, exitCode: 0 }]);
});

test('a process takes input and can be killed', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  const handle = await sbx.processes.spawn('cat');
  await handle.sendStdin('hello\n');
  await handle.closeStdin();
  const c = fake.background.get('h1')!;
  assert.deepEqual(c.inputs, [{ data: Buffer.from('hello\n').toString('base64') }, { eof: true }]);
  assert.equal(await sbx.processes.kill(handle.pid), true);
  assert.equal(c.killed, true);
});

test('the workspace offers the process tools', async () => {
  const sbx = sandbox(new FakeGregale());
  const tools = (await createWorkspaceTools(new Workspace({ sandbox: sbx }))) as Tools;
  for (const name of [WORKSPACE_TOOLS.SANDBOX.GET_PROCESS_OUTPUT, WORKSPACE_TOOLS.SANDBOX.KILL_PROCESS]) {
    assert.ok(tools[name], `missing ${name}; have ${Object.keys(tools).join(', ')}`);
  }
  assert.equal(tools[WORKSPACE_TOOLS.COMPUTER.SCREENSHOT], undefined);
});

test('the filesystem keeps Mastra semantics and errors', async () => {
  const fake = new FakeGregale();
  fake.local = true;
  fake.workspace = join(root, 'ws-semantics');
  const fs = sandbox(fake).filesystem;
  const dir = join(root, 'fs');
  await fs.writeFile(`${dir}/src/a.ts`, 'export const a = 1;\n');
  assert.equal(await fs.readFile(`${dir}/src/a.ts`, { encoding: 'utf8' }), 'export const a = 1;\n');
  assert.ok(Buffer.isBuffer(await fs.readFile(`${dir}/src/a.ts`)));
  await fs.appendFile(`${dir}/src/a.ts`, 'export const b = 2;\n');
  assert.equal(readFileSync(`${dir}/src/a.ts`, 'utf8'), 'export const a = 1;\nexport const b = 2;\n');

  await assert.rejects(fs.writeFile(`${dir}/src/a.ts`, 'x', { overwrite: false }), FileExistsError);
  utimesSync(`${dir}/src/a.ts`, 1_000, 1_000);
  await assert.rejects(fs.writeFile(`${dir}/src/a.ts`, 'x', { expectedMtime: new Date(2_000_000) }), StaleFileError);
  await fs.writeFile(`${dir}/src/a.ts`, 'y', { expectedMtime: new Date(1_000_000) });

  const st = await fs.stat(`${dir}/src/a.ts`);
  assert.deepEqual([st.name, st.path, st.type, st.size], ['a.ts', `${dir}/src/a.ts`, 'file', 1]);
  assert.equal((await fs.stat(`${dir}/src`)).type, 'directory');
  assert.equal(await fs.exists(`${dir}/src/a.ts`), true);
  assert.equal(await fs.exists(`${dir}/nope`), false);
  await assert.rejects(fs.readFile(`${dir}/nope.ts`), FileNotFoundError);
  await assert.rejects(fs.readFile(`${dir}/src`), IsDirectoryError);

  await fs.mkdir(`${dir}/src/lib/deep`);
  writeFileSync(`${dir}/src/lib/b.js`, 'b');
  writeFileSync(`${dir}/src/lib/c.md`, 'c');
  const flat = await fs.readdir(`${dir}/src`);
  assert.deepEqual(flat.map((e) => [e.name, e.type]), [['a.ts', 'file'], ['lib', 'directory']]);
  const deep = await fs.readdir(`${dir}/src`, { recursive: true, extension: ['.ts', 'js'] });
  assert.deepEqual(deep.map((e) => e.name), ['a.ts', 'lib', 'lib/b.js', 'lib/deep']);
  await assert.rejects(fs.readdir(`${dir}/src/a.ts`), NotDirectoryError);

  await fs.copyFile(`${dir}/src/a.ts`, `${dir}/out/a.ts`);
  await assert.rejects(fs.copyFile(`${dir}/src/a.ts`, `${dir}/out/a.ts`, { overwrite: false }), FileExistsError);
  await assert.rejects(fs.copyFile(`${dir}/src/lib`, `${dir}/out/lib`), IsDirectoryError);
  await fs.copyFile(`${dir}/src/lib`, `${dir}/out/lib`, { recursive: true });
  assert.equal(readFileSync(`${dir}/out/lib/b.js`, 'utf8'), 'b');
  await fs.moveFile(`${dir}/out/a.ts`, `${dir}/moved/a.ts`);
  assert.equal(await fs.exists(`${dir}/out/a.ts`), false);
  assert.equal(readFileSync(`${dir}/moved/a.ts`, 'utf8'), 'y');

  await assert.rejects(fs.deleteFile(`${dir}/src/lib`), IsDirectoryError);
  await assert.rejects(fs.deleteFile(`${dir}/gone.ts`), FileNotFoundError);
  await fs.deleteFile(`${dir}/gone.ts`, { force: true });
  await fs.deleteFile(`${dir}/moved/a.ts`);
  await assert.rejects(fs.rmdir(`${dir}/out`), DirectoryNotEmptyError);
  await fs.rmdir(`${dir}/out`, { recursive: true });
  assert.equal(await fs.exists(`${dir}/out`), false);
});

test('relative paths resolve against /workspace', () => {
  const fs = sandbox(new FakeGregale()).filesystem;
  assert.equal(fs.resolveAbsolutePath('src/a.ts'), '/workspace/src/a.ts');
  assert.equal(fs.resolveAbsolutePath('/etc/hosts'), '/etc/hosts');
  assert.equal(fs.basePath, '/workspace');
});

test("Mastra's file tools run through the filesystem", async () => {
  const fake = new FakeGregale();
  fake.local = true;
  const sbx = sandbox(fake);
  const workspace = new Workspace({ sandbox: sbx, filesystem: sbx.filesystem });
  await workspace.init();
  const tools = (await createWorkspaceTools(workspace)) as Tools;
  const file = join(root, 'tools', 'notes.txt');
  await tools[WORKSPACE_TOOLS.FILESYSTEM.WRITE_FILE]!.execute!({ path: file, content: 'from the agent\n' }, { workspace });
  assert.equal(readFileSync(file, 'utf8'), 'from the agent\n');
  const read = await tools[WORKSPACE_TOOLS.FILESYSTEM.READ_FILE]!.execute!({ path: file }, { workspace });
  assert.match(JSON.stringify(read), /from the agent/);
  const list = await tools[WORKSPACE_TOOLS.FILESYSTEM.LIST_FILES]!.execute!({ path: join(root, 'tools') }, { workspace });
  assert.match(JSON.stringify(list), /notes\.txt/);
});

test('a desktop session gets the computer-use tools, which drive gregale-desktop', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake, { template: 'desktop' });
  assert.ok(sbx.computer);
  const tools = (await createWorkspaceTools(new Workspace({ sandbox: sbx }))) as Tools;
  assert.ok(tools[WORKSPACE_TOOLS.COMPUTER.SCREENSHOT]);
  const computer = sbx.computer!;
  const shot = await computer.screenshot();
  assert.equal(shot.mediaType, 'image/png');
  assert.equal(Buffer.from(shot.data).toString(), 'PNG fake');
  assert.equal(fake.creates.length, 1);
  assert.equal(fake.creates[0]!.preset ?? fake.creates[0]!.template, 'desktop');
  await computer.leftClick(5, 6);
  await computer.drag({ x: 1, y: 2 }, { x: 3, y: 4 });
  await computer.scroll('down', 3);
  await computer.type('hi');
  await computer.press(['ctrl', 's']);
  await computer.press('Enter');
  assert.deepEqual(await computer.getScreenSize(), { width: 1024, height: 768 });
  assert.deepEqual(await computer.getCursorPosition(), { x: 10, y: 20 });
  const verbs = fake.desktop.map((a) => a[0]);
  for (const v of ['screenshot', 'drag', 'scroll', 'type', 'key', 'size', 'cursor']) assert.ok(verbs.includes(v), `no ${v} in ${verbs.join(',')}`);
  assert.deepEqual(fake.desktop.filter((a) => a[0] === 'key'), [['key', '--', 'ctrl+s'], ['key', '--', 'Enter']]);
  assert.equal(sandbox(new FakeGregale()).computer, undefined);
});

// Review findings (#8893).

test('copy and move never delete what they cannot replace', async () => {
  const fake = new FakeGregale();
  fake.local = true;
  const fs = sandbox(fake).filesystem;
  const dir = join(root, 'safe');
  await fs.writeFile(`${dir}/a.txt`, 'keep me');
  await fs.moveFile(`${dir}/a.txt`, `${dir}/./a.txt`);
  assert.equal(readFileSync(`${dir}/a.txt`, 'utf8'), 'keep me');
  await assert.rejects(fs.copyFile(`${dir}/a.txt`, `${dir}/a.txt`));
  assert.equal(readFileSync(`${dir}/a.txt`, 'utf8'), 'keep me');
  await fs.writeFile(`${dir}/tree/x.txt`, 'x');
  await fs.writeFile(`${dir}/dest/y.txt`, 'y');
  await assert.rejects(fs.copyFile(`${dir}/tree`, `${dir}/dest`), IsDirectoryError);
  assert.equal(readFileSync(`${dir}/dest/y.txt`, 'utf8'), 'y');
  await assert.rejects(fs.copyFile(`${dir}/a.txt`, `${dir}/dest`), IsDirectoryError);
  assert.equal(readFileSync(`${dir}/dest/y.txt`, 'utf8'), 'y');
  await assert.rejects(fs.moveFile(`${dir}/tree`, `${dir}/a.txt`), NotDirectoryError);
  assert.equal(readFileSync(`${dir}/a.txt`, 'utf8'), 'keep me');
  await assert.rejects(fs.copyFile(`${dir}/tree`, `${dir}/tree/inner`, { recursive: true }));
});

test('a guest failure or a cut answer is a Mastra filesystem error', async () => {
  const fake = new FakeGregale();
  fake.local = true;
  const fs = sandbox(fake).filesystem;
  fake.failCommands = /python3/;
  await assert.rejects(fs.stat(join(root, 'any')), (err: Error) => err instanceof FilesystemError && err.code === 'EIO' && /python3: command not found/.test(err.message));
  fake.failCommands = undefined;
  fake.truncate = true;
  await assert.rejects(fs.readdir(root, { recursive: true }), (err: Error) => err instanceof FilesystemError && err.code === 'EFBIG');
});

test('appendFile appends in the guest, concurrently and past the command path limit', async () => {
  const fake = new FakeGregale();
  fake.local = true;
  fake.workspace = join(root, 'ws');
  const fs = sandbox(fake).filesystem;
  const log = join(root, 'append', 'log.txt');
  await Promise.all(Array.from({ length: 5 }, (_, i) => fs.appendFile(log, `line ${i}\n`)));
  assert.deepEqual(readFileSync(log, 'utf8').trim().split('\n').sort(), ['line 0', 'line 1', 'line 2', 'line 3', 'line 4']);
  const big = 'x'.repeat(300 << 10);
  await fs.appendFile(log, big);
  assert.equal(readFileSync(log, 'utf8').length, 5 * 7 + big.length);
  // The temporary files are gone.
  const left = await fs.readdir(fake.workspace);
  assert.deepEqual(left.filter((e) => e.name.startsWith('.gregale-append-')), []);
});

test('the filesystem restarts a stopped sandbox, as commands do', async () => {
  const fake = new FakeGregale();
  fake.local = true;
  fake.kind = 'persistent';
  const sbx = sandbox(fake);
  const file = join(root, 'restart.txt');
  await sbx.filesystem.writeFile(file, 'one');
  await sbx._stop();
  assert.equal(sbx.status, 'stopped');
  assert.equal(fake.paused, 1);
  assert.equal(await sbx.filesystem.readFile(file, { encoding: 'utf8' }), 'one');
  assert.equal(sbx.status, 'running');
});

test('a timed-out or killed process says so', async () => {
  const fake = new FakeGregale();
  fake.backgroundEnd = { exitCode: 137, signal: 9 };
  const sbx = sandbox(fake, { processTimeoutMs: 1 });
  const slow = await sbx.processes.spawn('sleep 999');
  const res = await slow.wait();
  assert.deepEqual([res.success, res.exitCode, res.timedOut, res.killed], [false, 137, true, undefined]);

  const fake2 = new FakeGregale();
  fake2.backgroundPolls = 1_000;
  const sbx3 = sandbox(fake2, { processTimeoutMs: 600_000 });
  const server = await sbx3.processes.spawn('npm start');
  assert.equal(await server.kill(), true);
  const killed = await server.wait();
  assert.deepEqual([killed.success, killed.killed, killed.timedOut], [false, true, undefined]);
});

test('pids never collide across a reconnect, and an untracked command can be adopted', async () => {
  const fake = new FakeGregale();
  fake.backgroundPolls = 1_000;
  const sbx = sandbox(fake);
  const a = await sbx.processes.spawn('serve a');
  assert.equal(a.pid, '1');
  await sbx._stop();
  await sbx.start(); // a new connection numbers commands from 1 again
  const b = await sbx.processes.spawn('serve b');
  assert.equal(b.pid, '1');
  assert.equal((await sbx.processes.get('1', { release: false }))?.command, 'serve b');
  const listed = await sbx.processes.list();
  const old = listed.find((p) => p.command?.includes('serve a'));
  assert.ok(old, JSON.stringify(listed));
  assert.equal(old.running, true);
  assert.notEqual(old.pid, '1');
  // get adopts it; kill reaches the guest command that started first.
  assert.equal(await sbx.processes.kill(old.pid), true);
  assert.equal(fake.background.get('h1')!.killed, true);
  assert.equal(fake.background.get('h2')!.killed, false);
  await sbx.processes.kill('1');
});
