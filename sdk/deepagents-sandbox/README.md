# @gregale/deepagents-sandbox

Gregale sandbox sessions as a [Deep Agents](https://github.com/langchain-ai/deepagentsjs) sandbox backend for TypeScript. Your agent's model calls stay in your process. Its commands and file tools run in a Firecracker microVM on Gregale. The Python twin is [`langchain-gregale`](https://github.com/poyrazK/faas/tree/main/sdk/langchain-gregale).

> In beta. [Install it and get a key](https://gregale.dev/docs/sandbox-beta#pick-a-client).

```ts
import { createDeepAgent } from 'deepagents';
import { Sandbox } from '@gregale/sandbox-e2b';
import { GregaleSandbox } from '@gregale/deepagents-sandbox';

const sandbox = await Sandbox.create('ubuntu', { network: 'registries' }); // GREGALE_API_KEY
const agent = createDeepAgent({ backend: new GregaleSandbox({ sandbox }) });
// …
await sandbox.kill();
```

The backend does not own the session: kill it when the agent is done, or let its idle timeout end it. `backend.sandbox` is the `@gregale/sandbox-e2b` session for what Deep Agents has no tool for (ports, the browser, pause, checkpoints).

## Mapping

| Deep Agents | Gregale |
|---|---|
| `execute(command, { timeout })` | `POST /v1/sandboxes/{id}/exec` running `bash -l -c` in `/workspace`. `timeout` is in seconds; unset or 0 uses the backend's default, 300 s (the Hobby cap), because a Gregale command always has a limit and apid refuses one above the plan's cap (1,800 s Pro, 3,600 s Scale). Pass `timeout` to the constructor for a longer default. Output is stdout, then stderr in a `<stderr>` tag. A non-zero exit is a result, not an exception; a timed-out command answers exit code 124 with its partial output; output the guest cut at the plan's cap comes back `truncated: true`; an API refusal answers `Error: …` with exit code 1 |
| `uploadFiles(files)` | `PUT …/files` inside `/workspace`, parents created. Elsewhere it goes through a command, up to 256 KiB a file. One result per file; a relative path is `invalid_path` |
| `downloadFiles(paths)` | `GET …/files`, with the same split. A missing file is `file_not_found`. If the session has ended, the error says so instead, so the agent does not try to recreate the file |
| `ls`, `read`, `write`, `edit`, `delete`, `glob`, `grep` | Deep Agents' own `BaseSandbox` implementations over the three above |

## Tests

`make test-deepagents-sandbox` runs the backend through the real `@gregale/sandbox-e2b` client against a fake API, and Deep Agents' own file tools through it against a local shell, on the pinned `deepagents` release.
