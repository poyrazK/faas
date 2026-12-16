# @gregale/mastra-sandbox

Gregale sandbox sessions as a [Mastra](https://mastra.ai) workspace sandbox. Your agent's model calls stay in your process. Its commands run in a Firecracker microVM on Gregale.

> Not published yet. Sandbox sessions are behind the internal agents capability until launch (ADR-20261027090013).

```ts
import { Agent } from '@mastra/core/agent';
import { Workspace } from '@mastra/core/workspace';
import { GregaleSandbox } from '@gregale/mastra-sandbox';

const sandbox = new GregaleSandbox({ template: 'ubuntu', sandboxOptions: { network: 'registries' } }); // GREGALE_API_KEY
const workspace = new Workspace({ sandbox });
const agent = new Agent({ name: 'coder', instructions: 'Work in /workspace.', model, workspace });
```

`sandboxOptions` takes every create option of [`@gregale/sandbox-e2b`](../sandbox-e2b): `apiKey`, `network`, `kind: 'persistent'`, `ports`, `portVisibility`, `credentials`, `timeoutMs`, a checkpoint.

## Mapping

| Mastra | Gregale |
|---|---|
| `start()` | `Sandbox.create(template)` the first time (`outcome: 'created'`). Later starts, or a first start with `sandboxId`, run `Sandbox.connect` instead, which resumes a paused session (`outcome: 'connected'`). If a session this sandbox created has ended (idle expiry, lifetime, a kill elsewhere), start creates a new one. A `sandboxId` you named that has ended fails the start |
| `executeCommand(command, args, { cwd, env, timeout, onStdout, onStderr, abortSignal })` | `POST /v1/sandboxes/{id}/exec` running `bash -l -c`, with `args` shell-quoted, `cwd` or the `workingDirectory`, and the `setEnv` overlay merged under `env`. Output streams to the callbacks. A non-zero exit returns `success: false`. A timed-out command returns `exitCode: 124, timedOut: true`. Output cut at the plan's cap sets `stdoutTruncated` and `stderrTruncated` and notes it in `stderr` |
| `writeFiles(files)` | `PUT …/files` inside `/workspace`, parents created. Elsewhere it goes through a command, up to 256 KiB a file. A `mode` is set with `chmod` |
| `networking.getPortUrl(port)` | `POST …/ports`. A private port's URL carries its short-lived preview token as `?gregale_preview_token=`, so treat the URL as a credential until the token expires |
| `stop()` | pauses a `kind: 'persistent'` session. An ephemeral session cannot pause, so stop leaves it to freeze when idle |
| `destroy()` | `DELETE /v1/sandboxes/{id}` |
| `getInfo()` | the session's end time, vCPUs and memory |
| `sandboxId` | the Gregale session id. Persist it and pass `sandboxId` to reattach |
| `instance` | the `@gregale/sandbox-e2b` session, for what Mastra has no tool for: background commands, the browser, checkpoints, forks |

Not built yet: Mastra's `processes` (background-process tools), `filesystem` (direct file tools) and `computer` (the desktop preset's computer-use tools).

## Tests

`make test-mastra-sandbox` builds `@gregale/sandbox-e2b`, installs the pinned `@mastra/core` and runs the tests. They drive the provider against a fake Gregale API, and run Mastra's own execute-command workspace tool through it.
