# @gregale/sandbox-e2b

An E2B-compatible client for Gregale sandbox sessions. Code written against the E2B SDK moves by changing the import and the API key; supported calls keep their names and signatures.

> In beta. [Install it and get a key](https://gregale.dev/docs/sandbox-beta#pick-a-client). Written from E2B's public documentation; it copies no E2B code, and "E2B" is used only to describe compatibility.

```ts
import { Sandbox } from '@gregale/sandbox-e2b';

const sbx = await Sandbox.create({ timeoutMs: 300_000, ports: [3000] }); // GREGALE_API_KEY
await sbx.files.write('app/index.js', 'console.log("hi")');
const { stdout } = await sbx.commands.run('node app/index.js');
const server = await sbx.commands.run('npx serve -l 3000', { background: true });
console.log(`https://${sbx.getHost(3000)}`, sbx.previewToken(3000));
await server.kill();
await sbx.kill();
```

[The migration guide](https://github.com/poyrazK/faas/blob/main/docs/sandbox-migration.md) lists every call and difference. In short:

- `getHost(port)` answers only for exposed ports: pass `ports` to `create`, or `await sandbox.exposePort(port)`.
- `await sandbox.exposePort(5432, { tcp: true })` also gives the port a public TCP port (Gregale only); `sandbox.getTcpAddress(5432)` answers its `host:port`.
- `await sandbox.exposePort(3000, { allowedIps: ['203.0.113.0/24'] })` lets only those addresses reach the port (Gregale only, paid plans).
- Files inside `/workspace` use Gregale's files API; other paths go through commands and are capped at 256 KB.
- The default network mode is `registries`; `allowInternetAccess: false` is `none`.
- `Sandbox.create('code-interpreter')` boots the code interpreter: `runCode` runs Python in a Jupyter kernel and answers an `Execution` (results with `text`, `png`, `html`, …, logs, error, `executionCount`); `createCodeContext`, `listCodeContexts`, `restartCodeContext` and `removeCodeContext` manage kernels.
- `Sandbox.create({ envs })` sets the envs in the session once it runs (`PUT …/env`, kept in the session's memory only), so `Sandbox.connect` from another process sees them; `sandbox.setEnvs(envs)` replaces them.
- `pty.create` starts a login shell on a terminal as a background command; `sendInput`, `resize` and `kill` drive it, and `onData` receives its output, polled about every 200 ms. Background commands take input with `commands.sendStdin` and `closeStdin`; a foreground command takes none.
- `pause`/`betaPause` work on sessions created with `kind: 'persistent'` (memory and `/workspace` kept; `Sandbox.connect` resumes); `fork(n)` is Gregale-only. In a fork, commands see `GREGALE_FORKED_FROM`, and a background command run with `reseedOnFork: true` gets `SIGUSR2` to reseed its own random state. An ephemeral session freezes on its own instead.
- A session that writes a named volume and paused on a node that is gone for 30 minutes refuses `Sandbox.connect` with `VolumeVersionBehindError`. Wait for the node, or pass `{ acceptOlderVolumeVersions: true }` to boot on the newest stored version without its memory (its newer writes are lost).
- Gregale only: `await sandbox.sync('./repo', { to, direction, onConflict, dryRun })` keeps a local directory and a `/workspace` directory in step (ADR-20261218140941): two-way by default, three-way against the base the last sync agreed on (the same file `gregale sandbox session sync` keeps, so the two can take turns). A path both sides changed fails the sync and comes back in `result.conflicts` with nothing changed; `onConflict: 'local' | 'remote' | 'keep-both'` resolves it. A sync that would lose more than 50 files on one side, or over a quarter of the synced files, changes nothing and reports them in `result.heldDeletes`; `allowDeletes: true` makes the deletes. A text file under 256 KiB edited on both sides is merged when the edits are on different lines (`result.merged`; `merge: false` makes it a conflict). The local files a sync replaces or deletes are kept for 7 days: `await undoSync('./repo', { from: result.keptAs })` brings them back, and `keptSyncs('./repo')` lists those syncs. It skips `node_modules/` and the like, `.gitignore` / `.gregaleignore` patterns and `.git`. Empty directories are made and removed too, with a session started since the sandbox image learned of them. A file of 256 KiB or more travels as chunks, so an edit sends only what is around it, either way (`result.pushed.chunks`). A pull holds up to `SYNC_MAX_TRANSFER_BYTES` (1 GiB) of changed files in memory, and so do the smaller files of a push; the CLI streams bigger ones and adds the git fast path. `const watch = await sandbox.syncWatch('./repo', { onSync, onError })` takes the same options and syncs again whenever either side changes, until `watch.stop()` or the session ends (`watch.done` then rejects). It does not keep the session awake; a local change resumes a paused one. The first sync of a fork, or of a session started from a checkpoint, starts from the last sync of the session it came from (`inheritedFrom`), so an edit made in the fork is not a conflict. `await sandbox.runSynced('./repo', 'npm test')` syncs, runs the command in the synced directory and syncs again, answering `{ before, command, after }`; a failing command is in `command`, not thrown. `only: ['src', { path, version }]` syncs just those files or directories and lists the other changes in `result.leftOut`; with the `version` a dry run planned, it throws if the sandbox changed the file since.
- Gregale only: checkpoints and named volumes (ADR-20261209094558, while released to the account). `sandbox.createCheckpoint(name)` waits until ready; `Sandbox.create({ checkpoint })` starts from one; `Sandbox.listCheckpoints()`, `getCheckpoint(name)`, `deleteCheckpoint(name)` manage them. `Volume.create(name, { sizeGb })`, `get`, `list`, `listVersions`, `publish`, `grow` and `delete` manage named volumes; `Sandbox.create({ volumes: [{ volume, mountPath, mode }] })` attaches them. Not released to the account, calls throw `UnsupportedError` or `NotFoundError`.
- `Desktop.create({ resolution: [1280, 800] })` (Pro and Scale) is E2B Desktop's sandbox: `screenshot()`, `leftClick(x, y)`, `write`, `press(['ctrl', 'c'])`, `scroll`, `drag`, `launch('chromium', url)`, windows, and `stream.getUrl({ viewOnly })` for the noVNC live view behind a private preview token. Every action runs `gregale-desktop` in the session as an argv, never shell text.
- `files.watchDir` streams changes inside /workspace once the watch is ready (ADR-20261212122259); `timeoutMs` defaults to 60 s, and 0 watches as long as the plan lets one command run.
- Gregale only: `Sandbox.create({ browser: true, network: 'web', ramMb: 1024 })` boots with Chromium running; `await sandbox.browser()` answers `{ cdpUrl, headers }` for Playwright's `connectOverCDP`, and `browserAct`, `browserScreenshot`, `browserPdf`, `browserNetwork`, `browserConsole`, `browserHar`, `browserAnswerDialog`, `browserLoadStorageState`/`browserStorageState`, `browserExtract` and `setBrowserRequestRules` drive it through the actions API, as the Python shim's `browser_*` calls do.
- Gregale only: `Sandbox.getOrCreate('reviewer', opts)` returns the account's open session of that name or creates it, and `sandbox.setLifetime(ms)` moves its end, counted from its start and within the plan's longest. `credentials` take `allow` rules and the uses `npm`, `model` and `forward` (ADR-20261224200000).
- `getMetrics({ start, end })` returns a running session's 5-second samples of the last hour (CPU, memory, disk at the guest's last answer); a session that is not running returns `[]` and is never resumed (ADR-20261214155209).
- Unsupported calls (`pause` on an ephemeral session, MCP) throw `UnsupportedError` naming the call and the alternative.

Gregale options: `network`, `ramMb`, `lifetimeMs`, `ports`, `portVisibility`, `snapshotId`, `readyTimeoutMs`, `apiBase` (default `GREGALE_API_BASE`, then `https://api.gregale.dev`).
