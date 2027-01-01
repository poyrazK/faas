# @gregale/mastra-sandbox

Gregale sandbox sessions as a [Mastra](https://mastra.ai) workspace sandbox. Your agent's model calls stay in your process. Its commands run in a Firecracker microVM on Gregale.

> In beta. [Install it and get a key](https://gregale.dev/docs/sandbox-beta#pick-a-client).

```ts
import { Agent } from '@mastra/core/agent';
import { Workspace } from '@mastra/core/workspace';
import { GregaleSandbox } from '@gregale/mastra-sandbox';

const sandbox = new GregaleSandbox({ template: 'ubuntu', sandboxOptions: { network: 'registries' } }); // GREGALE_API_KEY
const workspace = new Workspace({ sandbox, filesystem: sandbox.filesystem });
const agent = new Agent({ name: 'coder', instructions: 'Work in /workspace.', model, workspace });
```

`sandboxOptions` takes every create option of [`@gregale/sandbox-e2b`](https://github.com/poyrazK/faas/tree/main/sdk/sandbox-e2b): `apiKey`, `network`, `kind: 'persistent'`, `ports`, `portVisibility`, `credentials`, `timeoutMs`, a checkpoint.

## Mapping

| Mastra | Gregale |
|---|---|
| `start()` | `Sandbox.create(template)` the first time (`outcome: 'created'`). Later starts, or a first start with `sandboxId`, run `Sandbox.connect` instead, which resumes a paused session (`outcome: 'connected'`). If a session this sandbox created has ended (idle expiry, lifetime, a kill elsewhere), start creates a new one. A `sandboxId` you named that has ended fails the start |
| `executeCommand(command, args, { cwd, env, timeout, onStdout, onStderr, abortSignal })` | `POST /v1/sandboxes/{id}/exec` running `bash -l -c`, with `args` shell-quoted, `cwd` or the `workingDirectory`, and the `setEnv` overlay merged under `env`. Output streams to the callbacks. A non-zero exit returns `success: false`. A timed-out command returns `exitCode: 124, timedOut: true`. Output cut at the plan's cap sets `stdoutTruncated` and `stderrTruncated` and notes it in `stderr` |
| `processes.spawn(command, { cwd, env, timeout })` | a background command (`POST …/exec` with `background: true`), its output followed from the start, so Mastra's get-process-output tool reads it later. `get`, `list`, `kill`, `sendStdin` and `closeStdin` work on it; `list` also shows background commands other clients (or this one before a reconnect) started, and `get` adopts them. A pid is numbered per session connection, so after a reconnect old handles are forgotten and a pid never names two processes. `wait()` reports `killed` for a process this client killed, and `timedOut` for one a signal ended at or past its time limit. Gregale ends a background command at a time limit like any command: 60 s unless the spawn or `processTimeoutMs` sets one, at most the plan's cap (300 s Hobby, 1,800 s Pro, 3,600 s Scale) |
| `filesystem` | the session's disk as a Mastra `WorkspaceFilesystem`. Pass it as the Workspace's `filesystem` for Mastra's file tools. Relative paths resolve against `/workspace`. `readFile` and `writeFile` use the file API (outside `/workspace`, up to 256 KiB a file); `stat`, `readdir`, `copyFile`, `moveFile`, `deleteFile`, `mkdir`, `rmdir` and `appendFile` run a small Python script in the session, so they work on any path and raise Mastra's errors (`FileNotFoundError`, `FileExistsError`, `IsDirectoryError`, `DirectoryNotEmptyError`, `StaleFileError` for `expectedMtime`; anything else, including a timeout, as a `FilesystemError`). Copy and move check everything before they replace a destination, and never copy a directory into itself. `appendFile` stages the bytes in `/workspace` and appends in `O_APPEND` mode, so concurrent appends both land. `readdir` answers at most 10,000 entries. Copy, move, delete, append and listing get 300 s in the guest. Every call starts a stopped sandbox again |
| `computer` (with `template: 'desktop'`, Pro and Scale) | Mastra's computer-use tools: screenshot, clicks, drag, scroll, typing and keys run `gregale-desktop` in the session through `Desktop`. `streamUrl()` is the view-only live view; its URL carries a short-lived preview token that opens no other port |
| `writeFiles(files)` | `PUT …/files` inside `/workspace`, parents created. Elsewhere it goes through a command, up to 256 KiB a file. A `mode` is set with `chmod` |
| `networking.getPortUrl(port)` | `POST …/ports`. A private port's URL carries its short-lived preview token as `?gregale_preview_token=`, so treat the URL as a credential until the token expires. The query form is for a browser: the gateway swaps it for a cookie with a 303 redirect, so an HTTP client that keeps no cookies gets 404 there. From code, send the token as `Authorization: Bearer` (`sandbox.instance.previewToken(port)`) |
| `stop()` | pauses a `kind: 'persistent'` session. An ephemeral session cannot pause, so stop leaves it to freeze when idle |
| `destroy()` | `DELETE /v1/sandboxes/{id}` |
| `getInfo()` | the session's end time, vCPUs and memory |
| `sandboxId` | the Gregale session id. Persist it and pass `sandboxId` to reattach |
| `instance` | the `@gregale/sandbox-e2b` session (a `Desktop` for the desktop preset), for what Mastra has no tool for: the browser, checkpoints, forks, file watching |

## Tests

`make test-mastra-sandbox` builds `@gregale/sandbox-e2b`, installs the pinned `@mastra/core` and runs the tests. They drive the provider against a fake Gregale API, which runs the filesystem's commands on the test machine, and run Mastra's own execute-command, file and process tools through it.
