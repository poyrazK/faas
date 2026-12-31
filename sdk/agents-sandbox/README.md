# @gregale/agents-sandbox

Gregale sandbox sessions as an [OpenAI Agents SDK](https://github.com/openai/openai-agents-js) sandbox backend. Your agent's model calls stay in your process; its commands and files run in a Firecracker microVM on Gregale.

> In beta. [Install it and get a key](https://gregale.dev/docs/sandbox-beta#pick-a-client).

```ts
import { run } from '@openai/agents';
import { Manifest, SandboxAgent, shell, filesystem } from '@openai/agents/sandbox';
import { GregaleSandboxClient } from '@gregale/agents-sandbox';

const agent = new SandboxAgent({ name: 'triage', instructions: '…', capabilities: [shell(), filesystem()] });
const client = new GregaleSandboxClient({ network: 'registries' }); // GREGALE_API_KEY
const manifest = new Manifest({ entries: { repo: { type: 'git_repo', repo: 'owner/name', ref: 'refs/pull/42/head' } } });
const result = await run(agent, 'Triage owner/name#42.', { sandbox: { client, manifest } });
```

`examples/pr-triage.ts` is the full example.

## Mapping

| Agents SDK | Gregale |
|---|---|
| `create({ manifest, options })` | `POST /v1/sandboxes`, wait until `ready`, then one `workspace:hydrate` for `file`, `dir`, `local_file` and `local_dir` entries and a `git fetch` in the guest for each `git_repo` |
| `exec` | `POST …/exec` |
| `execCommand` (the shell tool) | a background `POST …/exec`, polled for up to `yieldTimeMs`; a command still running keeps a session ID |
| `writeStdin` | writes `chars` to that command's stdin (`POST …/exec/{handle}/input`), then polls its output. An `execCommand` with `tty: true` runs on a terminal |
| `readFile`, `listDir`, `pathExists`, `directoryExists`, `createEditor` | `…/files`, `…/files:list`, `…/files:stat`, `…/files:remove` inside `/workspace`; reads and existence checks outside it go through a command |
| `persistWorkspace`, `hydrateWorkspace` | a tar built in the guest and downloaded; `…/workspace:hydrate` |
| `session.persistSnapshot()` (Gregale only) | `…/workspace:persist`; create with `options.snapshotId` to start from it |
| `resolveExposedPort` | `POST …/ports`. A private port's endpoint carries its preview token in `query`; it is never written to the session state. The query form is for a browser: the gateway swaps it for a cookie with a 303 redirect, so an HTTP client that keeps no cookies gets 404 there. From code, send the token as `Authorization: Bearer` |
| `session.exposeTcpPort(port)`, `session.releaseTcpPort(port)` (Gregale only) | `POST …/ports` with `tcp: true` / `false`: a public TCP port on the edge, open to anyone with its `address`, for Postgres, Redis or SSH. A paused session refuses its connections |
| `session.startBrowser()` (Gregale only) | starts the session's headless Chromium (`gregale-browser`) and exposes its DevTools protocol on port 9222, privately. Connect with `chromium.connectOverCDP(browser.cdpUrl, { headers: browser.headers })`; the headers carry the preview token and are never written to the session state. Pages reach the web only in `web` network mode |
| `session.browserAction(action)` (Gregale only) | `POST /v1/sandboxes/{id}/actions`, then `GET …/actions/{seq}?wait=` until it ends; answers the page snapshot or why it failed |
| `session.openLiveView({ control })` (Gregale only) | `POST …/live`: a short-lived link for a person to watch, or take over (agent actions are refused while they hold control) |
| `session.desktopRuns.run({ goal, integrationId, model, schema? })` (Gregale only) | `POST …/runs`, then `GET …/runs/{run_id}?wait=` until it ends: Gregale runs the computer-use loop on a desktop session through an Anthropic or OpenAI AI gateway integration and answers the run (`answer`, or `data` matching `schema`). `onWaiting` is called when the run asks a person for help; `start`, `get`, `list` and `cancel` are there too (ADR-20261215080439; off until the platform enables runs) |
| `client.desktopRuns.run({ goal, integrationId, model, schema? })` (Gregale only) | `POST /v1/desktop-runs`, then `GET …/runs/{run_id}?wait=` until it ends: opens a desktop session, runs the computer-use loop on it and closes it. `start` answers at once; `of(run)` reads or cancels it. `run.files` lists what it saved in `/workspace/outputs`, and `readFile(run, name)` reads one, for 7 days. `files: { 'orders.csv': data }` puts files in its `/workspace` (ADR-20261215080439 amendments 7 to 9) |
| `client.desktopRuns.batches`, `client.desktopRuns.schedules` (Gregale only) | `/v1/desktop-run-batches` and `/v1/desktop-run-schedules`: `batches.create(run, inputs)` starts a run for each input, `schedules.set(name, { cron, run })` runs at set times (ADR-20261215080439 amendment 10; off until the platform enables it) |
| `client.browserRuns.run({ startUrl, goal, integrationId, model, schema? })` (Gregale only) | `POST /v1/browser-runs`, then `GET …/runs/{run_id}?wait=` until it ends: opens a browser session, has a model work the page and closes it. `start` answers at once; `of(run)` reads or cancels it (ADR-20261223230500; off until the platform enables runs) |
| `client.browserRuns.recipes`, `run({ recipe, inputs? })` (Gregale only) | `POST` / `GET` / `DELETE /v1/browser-recipes`: `save(name, run, { inputs? })` keeps a succeeded run, and a run of the recipe repeats it without the model, which takes over when a step no longer fits (ADR-20261226090000; off until the platform enables it) |
| `client.browserRuns.batches`, `client.browserRuns.schedules` (Gregale only) | `/v1/browser-run-batches` and `/v1/browser-run-schedules`: `batches.create(run, inputs)` starts a run for each input, `schedules.set(name, { cron, run })` runs at set times (ADR-20261226110000; off until the platform enables it) |
| `session.saveBrowserProfile()` (Gregale only) | `POST …/browser-profile:save` on a session created with `browserProfile` held `read_write` |
| `session.saveDesktopProfile()` (Gregale only) | `POST …/desktop-profile:save` on a `preset: 'desktop'` session created with `desktopProfile` held `read_write` |
| `client.listBrowserProfiles()`, `client.deleteBrowserProfile(name)` (Gregale only) | `GET` / `DELETE /v1/browser-profiles` |
| `running`, `stop`, `shutdown`, `close`, `delete` | `GET` / `DELETE /v1/sandboxes/{id}`; `stop` pauses a persistent session instead |
| `options.kind: 'persistent'` (with `volumeGb`, `vcpu`) | a session whose memory and `/workspace` survive pauses (ADR-20261122132055) |
| `session.pause()` (Gregale only), `client.resume(state)` | `…/pause`; `resume` calls `…/resume` for a paused session, then waits for it |
| `session.checkpoint(name)` (Gregale only) | `POST …/checkpoints`, waited until the checkpoint is `ready`: the running session's memory, root filesystem and `/workspace`, saved for reuse (ADR-20261209094558) |
| `options.checkpoint`, `client.startCheckpoint(name, { count })` (Gregale only) | `POST /v1/sandboxes` with `checkpoint`, or `POST /v1/sandbox-checkpoints/{name}/start`: sessions that start with the checkpoint's memory and disk. `listCheckpoints`, `getCheckpoint` and `deleteCheckpoint` manage them |
| `options.volumes` (Gregale only) | attaches named volumes: `{ volume, mountPath, mode: 'rw' }` for the one writer, `mode: 'ro'` (with an optional `version`) for readers |
| `client.createVolume`, `listVolumes`, `getVolume`, `listVolumeVersions`, `publishVolumeVersion`, `resizeVolume`, `deleteVolume` (Gregale only) | `/v1/sandbox-volumes`: `publishVolumeVersion` asks the writer to store a version now and waits until it is the newest |
| `client.rollbackVolume(name, version)` (Gregale only) | makes a volume no session writes one of its stored versions again, and waits until it is |
| `client.volumeFiles(name)`: `list`, `read`, `diff`, `write`, `delete`, `move`, `mkdir` (Gregale only) | a volume's files without a session: reads and compares stored versions, and changes files (uploads up to 64 MiB) while no session writes the volume. Each change waits until the volume has it, unless `wait: false` |
| `client.resume(state, { clientOptions: { acceptOlderVolumeVersions: true } })` | a paused writer whose node was lost resumes from its volume's newest stored version, losing the writes since; without it the resume throws `sandbox_volume_version_behind` |
| `session.usage()`, `session.stats()` (Gregale only) | `GET …/usage` (measured use and an unbilled estimate); `GET …/stats` on the data plane, `undefined` for a session that is not running, which it never resumes (ADR-20261214155209) |
| `serializeSessionState` | `{ sandboxId, apiBase }` only. `resume` re-mints the session token with your API key, and refuses state for another API origin |

## Options

`preset` (`codex`, `opencode`, `claude-code`), `browser` (boot with the sandbox browser running; `ramMb` ≥ 1024), `ramMb`, `network` (`none`, `registries`, `web`), `idleTimeoutS`, `lifetimeS`, `labels`, `name` (unique among the account's open sessions), `credentials` (brokered; `allow` limits the requests, `use` is `npm`, `model` or `forward`), `tenant`, `snapshotId`, `browserProfile` (`{ name, mode? }`: start the browser on a saved profile; `read_write` by default), `portVisibility`, `readyTimeoutMs`, plus `apiKey` (default `GREGALE_API_KEY`) and `apiBase` (default `GREGALE_API_BASE`, then `https://api.gregale.dev`).

## Not supported yet

Mount entries, manifest users, groups and path grants, a manifest `root` other than `/workspace`, `runAs` other than `app` or `root`, `exec` with `tty` (use `execCommand`), and core SDK snapshots (use `persistSnapshot` and `snapshotId`). Each fails at `create`, or at the call, with an error that names it.
