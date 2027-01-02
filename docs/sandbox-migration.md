# Move sandbox workloads to Gregale

> Internal until sandbox sessions launch (ADR-20261027090013). This page is not in `docs/customer-pages.json`, so it is not published.

Gregale sandbox sessions are Firecracker microVMs with a `/workspace`, root inside the guest, exposed ports, and persisted workspaces. You are billed while they run; idle sessions freeze on their own and cost nothing while frozen. This page maps what you run on other sandbox providers today to Gregale, and how to move it.

## What lands where

| What you run today | On Gregale | Status |
|---|---|---|
| Coding agents: clone, install, edit, test, open a PR | Agent runs, or sandbox sessions | Available at launch |
| A tool sandbox for a harness running elsewhere (OpenAI Agents SDK) | Sandbox sessions and `@gregale/agents-sandbox` (TypeScript) or `openai-agents-gregale` (Python) | Available at launch |
| A LangChain Deep Agents (LangGraph) or Mastra agent's sandbox | `langchain-gregale` and `@gregale/deepagents-sandbox` (Deep Agents backends for Python and TypeScript) and `@gregale/mastra-sandbox` (a Mastra workspace sandbox) | Available at launch |
| A coding agent driven over the Agent Client Protocol (ACP) | `@gregale/acp-sandbox` (TypeScript) and `acp-gregale` (Python) | Available at launch |
| Harbor evals (Terminal-Bench) | `harbor-gregale`, a Harbor environment | Available at launch |
| `verifiers` RL environments | `verifiers-gregale`, a custom runtime | Available at launch |
| Code written against the E2B SDK | E2B-compatible clients: `@gregale/sandbox-e2b` (TypeScript) and `gregale-sandbox-e2b` (Python) | Available at launch |
| OS package installs at run time (`apk`, `apt`, `sudo`) | Root inside the guest, in `registries` network mode | Available at launch |
| Dev servers and previews | Exposed ports with preview URLs, private behind a token by default | Available at launch |
| Short untrusted code (playgrounds, judges, user scripts) | Sandbox sessions, or functions and image runs | Available at launch |
| Custom templates (`e2b.Dockerfile`, `e2b.toml`) | `gregale sandbox template publish` builds the template; sessions start from it by name, or from your own OCI image (`image` on create) | Available at launch |
| Open internet egress | The `web` network mode: public hosts over HTTP and HTTPS (TCP 80 and 443), with account and session domain rules | Available |
| Headless browser agents | `"browser": true` in `web` mode, Hobby and up: CDP, browser actions, live view, profiles and recordings | Available |
| Code interpreter: stateful Python, JavaScript, TypeScript and Bash cells, and charts | `Sandbox.create('code-interpreter')`: Jupyter kernels behind `runCode` / `run_code` | Built; off until the operator publishes the code-interpreter image. Until then, run Python with `commands.run` and files |
| Evals and RL rollouts, hundreds or thousands in parallel | Sessions fanned out from one snapshot | By contract, above the plan's concurrency |
| Long-lived agents with memory-keeping pause and volumes | Persistent sessions: pause, resume, fork and a `/workspace` volume, Hobby and up (ADR-20261122132055) | Available |
| Docker inside the sandbox | `"docker": true`: Docker Engine with compose and buildx (ADR-20261207161113) | Available |
| Desktop and computer use (VNC) | Preset `desktop`: Xfce on a virtual screen, `gregale-desktop` actions, a noVNC live view (ADR-20261124075005), Pro and Scale | Built; off until the operator publishes the desktop image |
| GPU workloads | Out of scope: no GPU passthrough | — |
| Windows, or custom kernels | Out of scope | — |

## Move E2B code

1. Install `@gregale/sandbox-e2b` and change the import:

   ```ts
   // import { Sandbox } from 'e2b';
   import { Sandbox } from '@gregale/sandbox-e2b';
   ```

   In Python, install `gregale-sandbox-e2b` and change the import the same way:

   ```python
   # from e2b import Sandbox
   from gregale_sandbox_e2b import Sandbox
   ```

2. Set `GREGALE_API_KEY` (or pass `apiKey`, `api_key` in Python) in place of the E2B key.
3. Check the differences below against your code. The Python client keeps the same calls under their Python names (`commands.run(cmd, background=True, on_stdout=...)`, `files.make_dir`, `get_host`, `expose_port`), with times in seconds; the differences are listed after the table.

| E2B call | On Gregale |
|---|---|
| `Sandbox.create({ template, timeoutMs, envs, metadata })` | `template` is a preset (`base` means the default preset) or a template you built with `gregale sandbox template publish`, as `name` or `name:tag`; `timeoutMs` is the idle time before the session freezes; `envs` are set in the session once it runs, so `Sandbox.connect` from another process sees them too, and a command's own `envs` win over them; `metadata` become labels. `sandbox.setEnvs(envs)` (Gregale only) replaces them later |
| `Sandbox.connect(id)`, `Sandbox.list()`, `Sandbox.kill(id)` | The same. `connect` mints a fresh session token with your API key |
| `sandbox.setTimeout(ms)`, `sandbox.kill()`, `sandbox.isRunning()`, `sandbox.getInfo()` | The same |
| `commands.run(cmd, { background, cwd, envs, user, timeoutMs, onStdout, onStderr })` | The same. `user: 'root'` runs as root; with callbacks the output streams; a non-zero exit throws `CommandExitError` |
| `commands.list()`, `commands.kill(pid)`, `commands.connect(pid)`, `handle.wait()` | The same. A pid is local to the client object; `commands.list()` names the running commands |
| `files.read/write/list/exists/getInfo/makeDir/rename/remove` | The same, anywhere in the sandbox and with files of up to 1 GB. Relative paths are relative to `/workspace`; `/home/user` works as in E2B. Outside `/workspace`, `user: 'root'` acts as root, and other calls have the permissions of the session's user. In a session started before this shipped, reads and writes outside `/workspace` are capped at 256 KB, and `list`, `getInfo` and `rename` work inside it only |
| `getHost(port)` | Gregale exposes a port with an API call: pass `ports: [3000]` to `create`, or `await sandbox.exposePort(3000)` first. A private port needs `sandbox.previewToken(port)` as a bearer token, or once as `?gregale_preview_token=` in a browser. A request to a private port of a paused persistent session resumes it (up to 30 s); a public port does not |
| `downloadUrl(path)`, `uploadUrl(path)` | The same inside `/workspace`: a short-lived link with no key or token (`useSignatureExpiration` in seconds, default 900, at most 86,400). GET a download link; PUT the bytes or POST them raw or as a form's file to an upload link. A link stops working when the session ends, and a request on it resumes a paused persistent session |
| `createSnapshot()`, `Sandbox.listSnapshots()`, `Sandbox.deleteSnapshot(id)` | The same: the whole sandbox, with its memory, processes, packages and files. `Sandbox.create(snapshotId)` starts from it. A snapshot is a [checkpoint](#snapshots-and-checkpoints): it counts toward your plan's checkpoints, and checkpoints are switched on per account during the beta. Until yours has them the call throws. `mode: 'filesystem'` is not supported |
| `pause`, `betaPause` | On a session created with `kind: 'persistent'`: pauses it with its memory and `/workspace` kept; `Sandbox.connect(id)` resumes it. `pause({ mode: 'filesystem' })` (or `keepMemory: false`) keeps the files alone and is off until it is switched on. An ephemeral session cannot pause (it throws `UnsupportedError`): it freezes on its own when idle and resumes on the next call |
| `sandbox.fork()` | `sandbox.fork(n)` starts `n` sessions from this one's memory and `/workspace`. It takes a count, answers a list of sandboxes, and throws if one does not start. Forks are ephemeral unless `kind` says otherwise; see [Pause, resume and fork](#pause-resume-and-fork) |
| `pty.create({ cols, rows, onData })`, `pty.sendInput`, `pty.resize`, `pty.kill` | The same. The terminal is a background command; `onData` receives its output as it is written. Its timeout defaults to 60 s within the plan's cap, and `timeoutMs: 0` means that default, not no limit |
| `commands.run(cmd, { background: true, stdin: true })`, `commands.sendStdin(pid, data)`, `commands.closeStdin(pid)` | The same for background commands, which always take input. A foreground command takes none |
| Code Interpreter: `Sandbox.create('code-interpreter')`, `runCode(code, { language, context, envs, onStdout, onStderr, onResult, onError, timeoutMs })`, `createCodeContext`, `listCodeContexts`, `restartCodeContext`, `removeCodeContext` | The same, from the one `@gregale/sandbox-e2b` package. `language` is `python`, `javascript`, `typescript` or `bash` (no R or Java); each context is a Jupyter kernel, and `envs` apply to one run. JavaScript and TypeScript share a default context and run on Deno, with `require` for Node modules; a run that passes its timeout loses that context's variables. A matplotlib figure comes as `png` and as `chart`, its type, labels and values (line, scatter, bar, pie, box and whisker, or `superchart` for several). Results (`text`, `html`, `png`, `chart`, `json`, …) reach `onResult` as the kernel sends each one, as in E2B; `Execution.results` lists them all once the run ends. A session started before streamed results hands them over when the run ends |
| E2B Desktop: `Sandbox.create({ resolution })`, `screenshot`, `leftClick`, `rightClick`, `middleClick`, `doubleClick`, `moveMouse`, `mousePress`, `mouseRelease`, `drag`, `scroll`, `write`, `press`, `getCursorPosition`, `getScreenSize`, `launch`, `open`, `getApplicationWindows`, `getCurrentWindowId`, `getWindowTitle`, `wait`, `stream.start`, `stream.getUrl({ viewOnly })`, `stream.stop` | `Desktop` from the same package (`Desktop.create({ resolution: [1280, 800] })`), on Pro and Scale with at least 1536 MB. `stream.getUrl()` is the noVNC page of a private preview port with its token in the URL; `viewOnly: true` is a separate port whose server takes no input, safe to share. `stream.start` and `stop` expose and unexpose both views. A screenshot is a PNG |
| `files.watchDir` | Supported inside `/workspace` (ADR-20261212122259). A session started before files watch shipped answers `sandbox_unsupported`; start a new one |
| `Sandbox.create({ mcp })`, `getMcpUrl`, `getMcpToken` | **Works differently, and is off until it is switched on.** `mcp: { servers: [{ name, integration, path, tools }] }` offers tools of your own MCP servers. Each one names an [outbound integration](outbound-integrations.md), whose credential never enters the sandbox. `getMcpUrl()` answers inside the sandbox only and needs no token, so there is no `getMcpToken`. E2B's ready-made servers are not available and throw `UnsupportedError` |

**Other differences:**

- The default network mode is `registries`, not the open internet. `allowInternetAccess: false` means `none`.
- Mail ports (25, 465, 587) and private, link-local and metadata addresses are always blocked.
- Plan limits apply: concurrent sessions, memory, lifetime, exposed ports and preview rate.
- Only background commands and terminals take input.

**Python client differences:**

- `AsyncSandbox` works as in E2B: `await AsyncSandbox.create(...)`, `await sbx.commands.run(...)`, `async with`. Output handlers may be `async def`; they run on your event loop.
- A background command's `on_stdout` and `on_stderr` run while you `wait()` on the handle or iterate it (`for stdout, stderr, _ in handle`), not on a thread of their own.
- A terminal from `pty.create(PtySize(rows, cols))` gives its output the same way: as the third item when you iterate the handle, or to `handle.wait(on_pty=...)`.
- Pass `api_base` instead of `domain`. Unsupported calls raise `UnsupportedException`; a non-zero exit raises `CommandExitException`.

## Move an OpenAI Agents SDK harness

Use `GregaleSandboxClient` from `@gregale/agents-sandbox` as the run's sandbox client:

```ts
const result = await run(agent, input, { sandbox: { client: new GregaleSandboxClient(), manifest } });
```

The model call stays in your process. `file`, `dir`, `local_file`, `local_dir` and `git_repo` manifest entries are supported; mounts are not yet.

In Python, use `GregaleSandboxClient` from `openai-agents-gregale` in the run's `SandboxRunConfig`:

```python
from agents.run import RunConfig
from agents.sandbox import SandboxRunConfig
from openai_agents_gregale import GregaleSandboxClient, GregaleSandboxClientOptions

run_config = RunConfig(sandbox=SandboxRunConfig(client=GregaleSandboxClient(), options=GregaleSandboxClientOptions(network="registries")))
result = await Runner.run(agent, input, run_config=run_config)
```

It takes the place of `E2BSandboxClient` and `E2BSandboxClientOptions`. Mounts and manifest users are not supported yet.

## Move a Deep Agents or Mastra agent

Deep Agents (LangChain's agent harness on LangGraph) takes a sandbox backend. Pass `GregaleSandbox` from `langchain-gregale`, wrapping a session from the Python client:

```python
from deepagents import create_deep_agent
from gregale_sandbox_e2b import Sandbox
from langchain_gregale import GregaleSandbox

agent = create_deep_agent(backend=GregaleSandbox(sandbox=Sandbox.create("ubuntu")))
```

The agent's shell commands and file tools (`ls`, `read_file`, `write_file`, `edit_file`, `glob`, `grep`) run in the session. A command's default timeout is 300 seconds, the Hobby plan's cap; pass `timeout=` for longer on Pro or Scale.

In TypeScript, the `deepagents` package takes the same backend from `@gregale/deepagents-sandbox`:

```ts
import { createDeepAgent } from 'deepagents';
import { Sandbox } from '@gregale/sandbox-e2b';
import { GregaleSandbox } from '@gregale/deepagents-sandbox';

const agent = createDeepAgent({ backend: new GregaleSandbox({ sandbox: await Sandbox.create('ubuntu') }) });
```

Pass `timeout` (seconds) to the constructor for a longer default on Pro or Scale.

Mastra takes a workspace sandbox. Pass `GregaleSandbox` from `@gregale/mastra-sandbox` in place of `E2BSandbox`:

```ts
import { Agent } from '@mastra/core/agent';
import { Workspace } from '@mastra/core/workspace';
import { GregaleSandbox } from '@gregale/mastra-sandbox';

const sandbox = new GregaleSandbox({ sandboxOptions: { network: 'registries' } });
const workspace = new Workspace({ sandbox, filesystem: sandbox.filesystem });
const agent = new Agent({ name: 'coder', instructions: '…', model, workspace });
```

The agent gets Mastra's execute-command, background-process and file tools; with `template: 'desktop'` (Pro and Scale) it also gets the computer-use tools. Preview URLs come from `networking.getPortUrl`. A background process ends at the plan's command time cap like any Gregale command; set `processTimeoutMs` up to that cap for dev servers. `sandbox.instance` is the `@gregale/sandbox-e2b` session for the rest (the browser, checkpoints, forks).

## Move an ACP agent or a Harbor eval

An agent that speaks the [Agent Client Protocol](https://agentclientprotocol.com) runs in a session as one background command. `ACPAgent` from `@gregale/acp-sandbox` (Python: `AsyncACPAgent` from `gregale_acp`) starts it and connects your ACP client. The agent gets no access to your client's files or terminal.

[Harbor](https://www.harborframework.com) runs a dataset's trials in sessions when you pass the environment class:

```sh
harbor run -d terminal-bench@2.0 -a claude-code -m anthropic/claude-opus-5-6 --env harbor_gregale:GregaleEnvironment
```

A task needs a prebuilt image or a `Dockerfile`. For a `Dockerfile`, add `--ek build=true`: the first trial builds a template with the `gregale` CLI, so log in first, and later runs reuse it. Each such task uses one of your plan's templates until you delete it. A task whose network allowlist names hosts also needs `--ek allow_subdomains=true`, because a Gregale rule for a host opens its subdomains too. In both packages the agent is one command, so the plan's command time cap applies (300 s on Hobby, 1,800 s on Pro, 3,600 s on Scale).

## Batch create

`POST /v1/sandboxes:batch_create` with a create's body plus `count` starts `count` sessions alike in one call, for eval harnesses. It answers `{ "sandboxes": [...] }`, each with its token. The batch is admitted whole or not at all: if the queued or persistent cap would be reached partway, no session starts and the answer is the same `agent_limit` problem as one create's. `count` is at most `SandboxBatchCreateMax` (Hobby 5, Pro 20, Scale 50, the plan's running sessions, since the clients wait for every session of a batch to run).

In the clients: `Sandbox.createMany(5, 'base', opts)` (TypeScript) and `Sandbox.create_many(5, "base", **opts)` (Python) take create's options and return the sessions once they all run; `client.createMany(5, { manifest })` in `@gregale/agents-sandbox`; `gregale sandbox session create --count 5` in the CLI. If one session of the batch fails to start, the clients close the whole batch and throw.

## Name a session

Give a session a name and ask for it by that name instead of storing its ID:

```sh
gregale sandbox session create --name triage --get-or-create --kind persistent
```

```ts
const sandbox = await Sandbox.getOrCreate('triage', { kind: 'persistent' });
```

```python
sandbox = Sandbox.get_or_create("triage", kind="persistent")
```

The API takes `name` and `get_or_create` on `POST /v1/sandboxes`, and `GET /v1/sandboxes?name=triage` finds the session.

- **One open session per name.** A name is unique among the account's open sessions. It is free again as soon as its session is closed or ends.
- **An open session is returned as it is.** The other options shape only a new session. The answer is `200` with `reused: true`, or `201` for a new one. The SDKs resume a paused one first.
- **The caller needs access to it.** A session with an identity needs a key with `sandboxes:identity`. If you ask for an identity and the open session has another one or none, the answer is 409 `sandbox_name_taken`.
- **Two calls at once get the same session.** Both then use it, so take turns if that matters.
- **The SDKs wait for a session to be set up.** If another SDK call started the session and is still loading its envs, folders, ports, files or browser login, yours returns once they are in place. It throws if that takes longer than the ready timeout or the other call failed. For this, such a session gets the label `gregale-workspace` and the file `/workspace/.gregale-workspace`. Keep the file: without it, later calls wait in vain. `sync` leaves it alone.
- **Without `get_or_create`** a taken name is refused with 409 `sandbox_name_taken`.
- A name is 1-63 lowercase letters, digits and inner hyphens.

`client.getOrCreate('triage', { manifest })` in `@gregale/agents-sandbox` does the same for the OpenAI Agents SDK. It writes the manifest's files into a new session only.

Forks, batches and starts from a checkpoint take a `name` too. One session gets the name itself; several get `name-1`, `name-2` and so on:

```sh
gregale sandbox session fork $SANDBOX_ID --count 3 --name idea      # idea-1, idea-2, idea-3
gregale sandbox session create --count 5 --name eval                # eval-1 to eval-5
gregale sandbox checkpoint start warm-env --name reviewer           # reviewer
```

If an open session has one of the names, the answer is 409 `sandbox_name_taken`, which says which, and nothing starts. If a fork made with an SDK's `fork` then fails to start, the SDK closes all the forks of that call, so you can retry under the same name. `get_or_create` finds one session, so a fork, a batch and `checkpoint start` do not take it. To get a named session from a checkpoint or make it, use `gregale sandbox session create --checkpoint warm-env --name reviewer --get-or-create`.

## Keep a session longer

An ephemeral session publishes `sandbox.expiring` when its end is a minute away: its lifetime, or its idle timeout when that comes first. With an idle timeout under two minutes, the warning comes at half of it. Move the end within your plan's longest lifetime, which counts from the session's start:

```sh
gregale sandbox session update $SANDBOX_ID --lifetime 3h
```

The SDKs have `sandbox.setLifetime(ms)` and `sandbox.set_lifetime(seconds)`. Any call moves an idle end. A persistent session pauses instead of ending, so it is not warned about.

## Tell your app who opened a private port

A private port answers only requests with its preview token. Mint one per user, with your own data about them, and the app on that port knows who is calling without a login of its own:

```sh
curl -X POST "$API_BASE/v1/sandboxes/$SANDBOX_ID/ports/3000/tokens" \
  -H "Authorization: Bearer $GREGALE_API_KEY" -H "Content-Type: application/json" \
  -d '{"user_data": {"user_id": "u_42", "role": "editor"}, "ttl_seconds": 900}'
```

The answer has the `token` (send it as `Authorization: Bearer`) and an `open_url` to open once in a browser. In the CLI: `gregale sandbox session token create <id> 3000 --user-data '{"user_id":"u_42"}' --ttl 15m`.

Your app reads the object from the `Gregale-Preview-User-Data` request header, as JSON. The preview gateway sets that header from the signed token and removes any copy a caller sends.

- `user_data` is a JSON object of at most 512 bytes. It is stored compact and in ASCII, so `é` arrives as `\u00e9` and counts as 6 bytes; any JSON parser reads it back.
- The token is signed, not encrypted. Whoever holds it can read `user_data`, so put no secrets in it.
- A token lasts at most an hour (`ttl_seconds`, 3600 by default) and never past the session. One token cannot be revoked alone; removing the port stops them all.
- Requests with a token minted without `user_data`, and every request to a public port, arrive without the header. Treat them as unknown users.
- Trust the header only on requests that come through the preview URL. Code inside the sandbox, `port-forward` and a public TCP port reach the app directly and can send any header.

## TCP ports

Where you ran `e2b sandbox port-forward`, run `gregale sandbox session port-forward <id> 5432`. It forwards a local port to a TCP port inside the session (Postgres, Redis, a language server, sshd), one tunnel per connection, authorized by the session token. Under it is `GET /v1/sandboxes/{id}/tcp/{port}`, a WebSocket of subprotocol `gregale.sandbox-tcp.v1` with the session token as bearer: binary messages carry the bytes each way, and an empty message half-closes. A paused persistent session resumes on the first connection. A session holds at most 32 tunnels.

A port can also take a public TCP port, for a client that cannot run the CLI: `POST /v1/sandboxes/{id}/ports` with `{"port": 5432, "tcp": true}` answers `tcp_address`, a `host:port` from 50000–59999 anyone can connect to, without a token, whatever the port's preview visibility. Exposing the port again keeps its TCP port when `tcp` is left out (so an SDK helper that exposes the port again does not drop the address); `"tcp": false`, removing the port, or ending the session gives it up. A paused session refuses public TCP connections until it is resumed. Plans hold 0 / 2 / 10 / 50 public TCP ports per account (`SandboxTCPPublicPortsMax`).

The SDKs ask for one the same way:

- E2B client, TypeScript: `await sbx.exposePort(5432, { tcp: true })`, then `sbx.getTcpAddress(5432)`. `{ tcp: false }` gives it up.
- E2B client, Python: `sbx.expose_port(5432, tcp=True)`, then `sbx.get_tcp_address(5432)`. `tcp=False` gives it up.
- Agents SDK client: `await session.exposeTcpPort(5432)` answers `{ host, publicPort, address }`. `session.releaseTcpPort(5432)` gives it up.

## Limit who reaches a port by IP address

On paid plans, a port can answer only the addresses you list: your office, a VPN, or a webhook provider's published ranges. Send `allowed_ips` when you expose it:

```
POST /v1/sandboxes/{id}/ports
{"port": 3000, "allowed_ips": ["203.0.113.0/24", "2001:db8:12::/48"]}
```

- The list covers the port's preview URL and its public TCP port. `POST /v1/sandboxes/{id}/live` takes `allowed_ips` for a browser's live view.
- It is an extra check. A private port still needs its preview token, and a public port answers anyone on the list without one.
- An address that is not on the list gets a 404, as if the port did not exist, and cannot wake a paused session. A TCP connection is closed.
- Leave `allowed_ips` out to keep the port's list when you expose it again. Send `[]` to remove it. A change takes effect within about 5 seconds; connections that are already open stay open.
- **List IPv6 too.** A network with IPv6 usually connects over it, so a list with only your IPv4 address blocks you.
- A list holds up to 8 ranges on Hobby, 16 on Pro and 64 on Scale (`SandboxPreviewAllowedIPsMax`).

To cover every port of every session, set the account's list. Running sessions take it too, and a client must then be on both lists, so a port can narrow the account's list but not widen it:

```
gregale sandbox preview policy set --allow-ip 203.0.113.0/24 --allow-ip 2001:db8:12::/48
gregale sandbox preview policy get
gregale sandbox preview policy clear
```

The API is `GET` and `PUT /v1/sandbox-preview-policy` with `{"allowed_ips": [...]}`.

The SDKs take a port's list the same way:

- E2B client, TypeScript: `await sbx.exposePort(3000, { allowedIps: ['203.0.113.0/24'] })`. Expose the port this way rather than with `ports` at create, which takes no list.
- E2B client, Python: `sbx.expose_port(3000, allowed_ips=["203.0.113.0/24"])`.
- Agents SDK client: the `portAllowedIps` option, for every port the session exposes.

`gregale sandbox session port-forward` and the session's own API are authorized by your key, so the lists do not apply to them.

The SDKs do not open the tunnel yet; use the CLI's `port-forward` for it.

## Serve previews on your own domain

On Pro and Scale, your sandboxes can answer on a domain you own instead of ours: `https://3000-<sandbox id>.preview.example-sandboxes.com`. One registration covers every sandbox of the account.

```
gregale sandbox preview domain create preview.example-sandboxes.com
```

The answer lists three DNS records to publish:

| Type | Name | What it does |
|---|---|---|
| TXT | `_faas-verify.<domain>` | Proves you own the domain |
| CNAME | `*.<domain>` | Sends previews to Gregale |
| CNAME | `_acme-challenge.<domain>` | Lets Gregale get and renew the wildcard certificate |

Then run `gregale sandbox preview domain verify <domain>`, or wait: Gregale checks a new domain every few minutes. The state goes from `pending` to `issuing` to `active`, usually within a few minutes of the records being visible. Once it is active, a port's answer lists its addresses on your domains in `custom_urls`, beside the `url` that keeps working.

To give a port a fixed name, expose it with `hostname`: `POST /v1/sandboxes/{id}/ports` with `{"port": 3000, "hostname": "demo.preview.example.com"}`. The name must be one label under a verified preview domain. It stays with the port until you close the port, end the session, or send `"hostname": ""`; then another sandbox can take it. A private port still needs its token on that name.

- **Use a separate domain, not one under your main site.** Code in a sandbox on `preview.example.com` receives every cookie your site sets for `.example.com`, and can set cookies there.
- Keep all three records. Without the `_acme-challenge` record the certificate cannot renew. A domain whose TXT record is gone for 7 days stops serving.
- With a DNS proxy such as Cloudflare's, set the `*` record to DNS only.
- Preview tokens, public ports and IP allowlists work as they do on the platform address. Public TCP ports keep their own address.
- Pro has 2 domains and Scale 10 (`SandboxPreviewDomainsMax`).

The API is `GET` and `POST /v1/sandbox-preview-domains`, `GET` and `DELETE /v1/sandbox-preview-domains/{domain}`, and `POST /v1/sandbox-preview-domains/{domain}/verify`.

## Snapshots and checkpoints

`createSnapshot()` captures the whole sandbox, as in E2B. It makes a checkpoint under a generated name; `createCheckpoint(name)` makes one under a name you choose.

| | `createSnapshot()` | `createSnapshot({ workspaceOnly: true })` |
|---|---|---|
| Files in `/workspace` | Kept | Kept |
| Packages and files elsewhere | Kept | Not kept |
| Memory and running processes | Kept | Not kept |
| Start from it | `Sandbox.create(snapshotId)` | `Sandbox.create({ snapshotId })` |
| How long it lives | Until `Sandbox.deleteSnapshot(id)` | Your plan's snapshot retention |
| Counts toward | Your plan's checkpoints and sandbox storage | Your plan's snapshot storage |

A session with session environment variables set (`envs` on `create`) cannot be captured. Checkpoints are switched on per account during the beta; until yours has them, `createSnapshot()` throws instead of saving less, and `workspaceOnly` works. A session from a snapshot has its source's size and network, so give `create` only a name, `kind`, `metadata`, `timeoutMs` and `lifetimeMs` with it. See [Reuse a prepared sandbox and share data](sandbox-checkpoints-volumes.md).

## Pause, resume and fork

A persistent session keeps its memory and its `/workspace` volume when it pauses, for days, and picks up where it was when it resumes: a running dev server, a loaded model or a REPL's state is still there. Ephemeral sessions (the default) end with their lifetime. Persistent sessions are off until they are switched on.

```json
POST /v1/sandboxes
{ "preset": "codex", "kind": "persistent", "volume_gb": 5, "vcpu": 2, "ram_mb": 4096 }
```

| Call | What it does |
|---|---|
| `POST /v1/sandboxes/{id}/pause` | Pauses the session. Its memory is captured on the node, then copied to object storage; the view shows `paused_at` and `durability` (`node`, then `remote`). `{ "mode": "filesystem" }` keeps the files alone; see below |
| `POST /v1/sandboxes/{id}/resume` | Resumes it, on its node when it can, anywhere once its pause is in object storage. A data-plane call to a paused session also resumes it: the call waits up to 30 s, then answers 503 with `Retry-After`. The answer carries a fresh token in `X-Gregale-Sandbox-Token`, which the clients use for the next calls |
| `POST /v1/sandboxes/{id}/fork` `{ "count": 3, "kind": "ephemeral" }` | Starts `count` new sessions from this one's memory and `/workspace` as they are now: a running session is captured without stopping, a paused one forks from its pause. Each fork gets its own network address and tokens, and its kernel random state and clock are reseeded; forks are ephemeral unless `kind` says otherwise |
| `POST /v1/sandboxes/{id}/checkpoints` `{ "name": "warm-env" }` | Saves a running session as a reusable checkpoint: its memory, root filesystem and `/workspace` volume are captured without stopping it. `POST /v1/sandboxes` `{ "checkpoint": "warm-env" }` starts one session from it, and `POST /v1/sandbox-checkpoints/warm-env/start` `{ "count": 10 }` starts many, with installed packages and running processes in place, for as long as the checkpoint exists. The session must have no session environment variables set (`session_env_set` otherwise). The checkpoint is `saving` until its capture is in object storage, then `ready`; its `stored_bytes` bill as sandbox storage until `DELETE /v1/sandbox-checkpoints/warm-env`. See [Reuse a prepared sandbox and share data](sandbox-checkpoints-volumes.md) |
| `PATCH /v1/sandboxes/{id}` `{ "volume_gb": 10 }` | Grows the volume |
| `PATCH /v1/sandboxes/{id}` `{ "paused_retention_s": 15552000 }` | Keeps the session 180 days while paused; see below |
| `GET /v1/sandboxes?state=paused` | Lists paused sessions |

- A persistent session pauses on its own after `SandboxPersistentIdlePauseSec` without calls, and after running `SandboxPersistentRunMaxSec`. A paused session is deleted after `SandboxPausedRetentionDays` (7, 30 or 90 days by plan), unless it sets its own time.
- **Paused retention** (off until it is switched on; `sandbox_unsupported` until then). `paused_retention_s`, at create or with `PATCH`, is how long this session stays paused before it is deleted: 3,600 (1 hour) to 3,153,600,000 (100 years). `0` goes back to the plan's. For a paused session the time counts again from the change; a running one takes it at its next pause, and a resume stops the clock. A paused session's `expires_at` is when it is deleted. A persistent fork, or a persistent session from a checkpoint, starts with its source's. Stored bytes count for as long as the session is kept. Once an account moves to Free or is suspended, its paused sessions are kept 90 more days at most.
  - A session paused for a long time may resume without its memory (`resumed_cold`): a memory capture restores only on the platform version that made it. The files in `/workspace` are kept.
  - In the clients: `lifecycle: { pausedRetentionMs }` and `setPausedRetention(ms)` in `@gregale/sandbox-e2b`, `lifecycle={"paused_retention": seconds}` and `set_paused_retention(seconds)` in Python; `null` / `None` keeps the session until you kill it, as in E2B. **Unlike E2B, a session that sets nothing is deleted after the plan's days.** `pausedRetentionS` and `session.setPausedRetention(seconds)` in `@gregale/agents-sandbox`; `gregale sandbox session create --kind persistent --paused-retention 180d` and `gregale sandbox session update <id> --paused-retention 180d`.
- **Filesystem pause** (off until it is switched on; `sandbox_unsupported` until then). A pause with `mode: "filesystem"` keeps the root filesystem and `/workspace` without the memory, so it takes about the same time whatever the session's memory. The resume is a fresh boot (`resumed_cold`): installed packages and files are there; processes and session environment variables are not, nor is `/tmp` unless the session started from an image or a template, and a template's start commands run again. Finish writing files before you pause. If the session cannot flush its files, its memory is kept too, and `pause_mode` in the view says `full`. Pauses on idle always keep the memory.
- Plan limits: `SandboxPersistentMax` persistent sessions per account, `SandboxVolumeMaxGB` per volume (Hobby 5, Pro 10, Scale 20 GB; 5 GB by default), `SandboxPersistentRAMMBMax` and `SandboxPersistentVCPUMax` per session, `SandboxForkMax` forks per request. Free has none.
- Sessions above 4 GB or 2 vCPUs run on large nodes only.
- The volume is backed up every 10 minutes while the session runs and at each pause. If the node is lost while the session runs, the session loses its memory since its last pause and up to the last 10 minutes of `/workspace` writes; it resumes from its last pause in object storage, or boots fresh on its newest volume backup (`resumed_cold`).
- Forks share what was in memory at the capture: files in `/tmp`, caches, and random state a process seeded itself. A process that keeps its own random generator must reseed it in each fork.
- A paused session's stored bytes (`stored_bytes` in its view, `GET /v1/sandbox-storage` per hour) are metered but not billed yet. Running time is billed as for any session.
- In the clients: `Sandbox.create({ kind: 'persistent' })`, `sandbox.betaPause()`, `Sandbox.connect(id)` and `sandbox.fork(n)` in the E2B clients (`kind="persistent"`, `beta_pause()` in Python); `options.kind`, `session.stop()` (which pauses a persistent session) and `client.resume(state)` in `@gregale/agents-sandbox`.
- Named volumes (one writer, many readers of a stored version) share data between sessions; a paused writer whose node is lost resumes only once you accept its volume's older version. See [Reuse a prepared sandbox and share data](sandbox-checkpoints-volumes.md).
- In the CLI: `gregale sandbox session list --paused`, `gregale sandbox session pause <id>` (`--mode filesystem` keeps the files alone), `resume <id>`, `fork <id> --count N` and `delete <id>`.

## Know why a session ended

A session that has ended answers `ended_in_error` and an `outcome` with a `code`. Read `ended_in_error` to decide whether to retry or alert: it is `true` only when the session broke, and `false` when it was closed, expired or hit a limit you or your plan set. It is absent until the session ends. `GET /v1/sandboxes/{id}` returns both, and so does the list; `gregale sandbox session get <id>` prints them.

`ended_in_error` is `true` exactly when `state` is `failed`, so a `sandbox.ended` event carries the same answer in its `state`. A command's exit code never counts: a session whose command failed and that you then closed did not end in error.

| `outcome.code` | `state` | Why it ended |
|---|---|---|
| `closed` | `closed` | You closed it, or the job, tool or template build that owned it did. |
| `task_done` | `closed` | Its one-shot command finished, whatever the exit code. |
| `run_ended` | `closed` | The agent run that opened it ended. |
| `key_revoked` | `closed` | The API key that created it was revoked or expired. |
| `budget_exhausted` | `closed` | The API key that created it used up its monthly budget. |
| `allowance_exhausted` | `closed` | The account used up its Free plan's monthly allowance. |
| `operator_closed` | `closed` | Gregale closed it; the message says why. |
| `account_suspended` | `closed` | The account was suspended. |
| `account_abuse_hold` | `closed` | The account was put on hold for review; contact support. |
| `account_deleted` | `closed` | The account is being deleted. |
| `egress_fanout` | `closed` | It connected to more new addresses in a minute than the plan allows. |
| `egress_flood` | `closed` | It flooded a destination with new connections. |
| `idle` | `expired` | It had no calls for its idle timeout. |
| `lifetime` | `expired` | It reached its lifetime, or never started within it. |
| `retention` | `expired` | It stayed paused past its retention: its own `paused_retention_s`, or its plan's. |
| `vm_lost` | `failed` | Its VM ended unexpectedly. |
| `lease_lost` | `failed` | The platform lost track of its VM. |
| `node_evacuated` | `failed` | Its node stopped serving sessions. |
| `unsupported_node` | `failed` | Its node could not start it from the checkpoint's disk alone. |
| `base_unsupported` | `failed` | Its node could not boot its base. |
| `rejected` | `failed` | It is outside the account's plan. |
| `plan_has_no_sessions` | `failed` | The account's plan has no sandbox sessions. |
| `image_unavailable` | `failed` | Its image could not be pulled, or was deleted before it started. |
| `sandbox_template_build_unavailable` | `failed` | Its template has no usable build. |
| `workspace_unavailable` | `failed` | The snapshot it starts from is gone or could not be unpacked. |
| `fork_source_ended` | `failed` | The session it was forked from ended before the fork started. |
| `fork_volume_unavailable` | `failed` | Its own copy of a volume its source was writing could not be made. Fork again. |
| `browser_profile_unavailable` | `failed` | Its browser profile could not be read. |
| `docker_unavailable` | `failed` | It asked for Docker, and Docker did not start. |
| `private_unavailable` | `failed` | It asked for private access, and its node or guest could not give it. |
| `credential_broker_unsupported` | `failed` | Its node could not keep its credentials outside the VM. |
| `egress_policy_unsupported` | `failed` | Its node could not enforce its network rules. |
| `egress_proxy_unavailable` | `failed` | Its egress proxy was deleted or could not be used. |
| `network_update_failed` | `failed` | A change to its network could not be applied. |
| `task_failed` | `failed` | Its one-shot command could not run or timed out. |

New codes may be added, so treat one you do not know by its `ended_in_error`. A paused session can also carry an `outcome`: it says why its last resume did not start.

## See what a session uses

`GET /v1/sandboxes/{id}/usage` (`sandboxes:read`) shows the memory a session's VM measured so far, added up across pauses and resumes, and what it costs:

```json
{"sandbox_id": "…", "running_seconds": 5400, "paused_seconds": 3600, "frozen_seconds": 2400,
 "gb_hours": 3, "peak_memory_mb": 2100, "final": true, "updated_at": "2026-12-14T16:00:00Z",
 "charge": {"amount_millicents": 0, "rate_millicents_per_gb_hour": 5000, "basis": "included", "billed": false},
 "estimate": {"amount_millicents": 15000, "rate_millicents_per_gb_hour": 5000, "basis": "overage_rate", "billed": false}}
```

- **What a GB-hour measures.** `gb_hours` counts the session's private memory (GiB held for an hour) while it runs. Paused and frozen time count nothing.
- **The charge.** Running time draws on your plan's included GB-hours first ([plans](plans.md#sandbox-running-time)). `basis` is `included` while the month's allowance covers the session, with `amount_millicents` 0, and `overage` once part of it is past the allowance; that part costs $0.05 per GB-hour, in integer millicents (100,000 per dollar). The session is priced as the month's newest use. `billed` is `true` while running time is billed; when it is `false`, the charge is what the session would cost.
- **The estimate is deprecated.** `estimate` prices all of `gb_hours` at the overage rate and is never billed; it goes away after one release. An agent key's monthly budget is charged that amount for the sessions the key starts.
- **How current it is.** The figures lag a running session by up to a minute. A session that has not reported yet reads as zeros, with no `updated_at`. `final` is `true` once the session has ended and its last report is in.
- **CLI.** `gregale sandbox session usage <id>` prints the same figures.

`GET /v1/sandboxes/{id}/stats`, called with the session token like exec and files, shows a running session's live use. Its node samples the VM every 5 seconds and keeps the last hour:

- **`current`** is the newest sample and **`history`** holds up to 720, oldest first.
- **Each sample** has `cpu_percent` (a share of the session's vCPUs, 100 = all busy) and `memory_bytes` (private memory). It also has `rx_bytes` and `tx_bytes`, the bytes received and sent in that interval.
- **`disk`** is how full `/workspace`'s filesystem was at the guest's last answer. The guest is asked every 30 seconds while the session is awake.
- **Reading stats changes nothing.** It never resumes a paused session, thaws a frozen one or keeps one from idling out.
  - A paused session answers `sandbox_not_ready`; use `/usage` for it.
  - The history starts again after a pause and resume.
- **CLI.** `gregale sandbox session stats <id> [--watch]` prints the same figures.

To send these numbers to Grafana, Datadog or your own collector every minute,
see [Export sandbox telemetry](sandbox-telemetry.md).

### Compare use by label

Label sessions when you create them (`"labels": {"team": "search"}`), then ask what each value used:

```sh
gregale sandbox session usage --by team --from 2026-12-01
curl "$API_BASE/v1/sandbox-usage?group_by=team&from=2026-12-01T00:00:00Z" -H "Authorization: Bearer $GREGALE_API_KEY"
```

Each group has `gb_hours`, `sessions` and `value_millicents`, most use first, and the answer has the same three as totals. Without `group_by` you get the totals alone. Sessions without the label are one group marked `unlabelled`.

- The window is at most 31 days, `from` included and `to` not, and defaults to this UTC month so far.
- `value_millicents` is the use at the GB-hour overage rate. Your plan's included GB-hours are shared by the whole account, so they are not taken off per group: use it to compare teams, and read your invoice for what you pay.
- The figures are billed running time, so use from before sandbox billing went live is not in them. Paused and stored bytes are in `GET /v1/sandbox-storage`.
- A session counts under the labels it has now.
- At most 1000 values are listed; `groups_omitted` says how many more the totals include.

## Desktops and computer use

`preset: "desktop"` (Pro and Scale) boots a Linux desktop (Xfce) on a virtual screen, with Chromium, a terminal and a text editor. Computer-use agents drive it with screenshots, clicks and keys; people watch it, or take it over, in a browser. Desktops are off until the operator publishes the desktop image.

```ts
import { Desktop } from '@gregale/sandbox-e2b';

const desktop = await Desktop.create({ resolution: [1280, 800], network: 'web' });
await desktop.launch('chromium', 'https://example.com');
await desktop.wait(2000);
const png = await desktop.screenshot();          // Uint8Array, PNG
await desktop.leftClick(640, 400);
await desktop.write('hello');
await desktop.press(['ctrl', 'a']);
console.log(await desktop.stream.getUrl());                  // watch and take over
console.log(await desktop.stream.getUrl({ viewOnly: true })); // watch only, safe to share
await desktop.kill();
```

- **Size:** a desktop gets the plan's vCPUs and 2048 MB of RAM by default; you can lower that to 1536 MB. An idle desktop uses about 500 MB, and about 950 MB with Chromium open. It is billed like any session: RAM + 8 MB per running second.
- **Screen:** `resolution` is from 640x480 to 1920x1080, 1024x768 by default. Computer-use models work best near 1024x768. Agents on a larger screen get it scaled down to fit 1280x800 (a 1920x1080 screen is answered at 1280x720), both through `gregale_desktop` and the MCP desktop tools: they click in the screenshot's pixels and the tools map them to the screen, and the tree's positions are scaled to match. `scale: false` gives full-size screenshots and takes screen pixels. Any action screenshot takes `?fit=WIDTHxHEIGHT` (`GET /v1/sandboxes/{id}/actions/{seq}/screenshot?fit=1280x800`) to be served scaled down to fit that box, and `?crop=X,Y,WIDTH,HEIGHT` (in that screenshot's pixels) to be served that region, scaled down only to fit 1280x800. To read small text on a scaled screenshot, zoom: `gregale_desktop` action `zoom` and the MCP screenshot tool's `zoom` take a region of the last screenshot, `x`, `y`, `width`, `height`, and answer it at the screen's own pixels.
- **Actions:** every SDK call runs `gregale-desktop` in the session: `screenshot`, `click X Y`, `move`, `down`/`up`, `drag`, `scroll`, `type -- TEXT`, `key ctrl+c`, `cursor`, `size`, `launch APP`, `open FILE_OR_URL`, `windows`, `window`, and `clipboard get` / `clipboard set -- TEXT` (at most 8192 characters). You can run it yourself through `commands.run` or `/exec`. Your own GUI programs need `DISPLAY=:0`.
- **Several actions in one call:** agents can send up to 10 actions they planned from one screenshot (click a field, type, press tab, type, press enter) in one call: `action: "steps"` with `steps`, each an action and its fields, in `gregale_desktop` and the MCP act tool. They run in order, the screen settling after each, and the answer has the screen after the last. A call stops at the first step that fails and says which (`failed_step`), how many ran (`steps_done`) and why (`error`), with the screen then.
- **Live view:** the desktop exposes two private preview ports: 6080 (interactive) and 6081 (view only, its server ignores input). Each URL carries its own preview token, and a token opens only its port. A tab left open keeps the session from freezing; close it to let the session idle. `stream.stop()` unexposes both views; `stream.start()` brings them back.
- **Accessibility tree:** `gregale-desktop tree` lists the focused window's buttons, fields, menus and text as numbered lines (`[12] button "Save" @120,40 80x24 actions=press`), with values, states such as `focused` or `checked`, and actions; `--scope all` reads every window and `--app chromium` narrows it. `gregale-desktop element 12 click` acts on one without guessing pixels: `click`, `mouse_click`, `focus`, `set_text -- TEXT` or an action the tree lists, such as `press` or `toggle`. A number holds until the next `tree`; if its element changed, the command fails and says to take a new tree. GTK programs, Chromium pages and Qt programs are in the tree; a password field's value never is. In the SDK: `desktop.tree({ scope, app })` and `desktop.element(ref, action, text)`; agents get `tree` and `element` in `gregale_desktop`, and the MCP screenshot tool takes `tree: true`.
- **Clipboard and files:** in the interactive view, text copied on the desktop lands in your clipboard, and your clipboard reaches the desktop when the tab gains focus (the browser asks once) or when you paste. Drop files on the screen to copy them into `~/Desktop` (at most 1 GiB each; a preview behind Cloudflare takes at most 100 MB per request), and **Files on the desktop** downloads what is there. The view-only port shares neither the clipboard nor files.
- **Pause and fork:** with `kind: 'persistent'`, a paused desktop resumes with its windows open, and forks start with the same screen.
- **Keep the desktop's home between sessions:** create it with `"desktop_profile": {"name": "work"}` (agents SDK `desktopProfile: { name: 'work' }`). The desktop starts with the profile's home (browser and app logins, settings, `~/Desktop`, `~/Documents`), and a `read_write` session (the default) saves home back when it closes, when the last person leaves the interactive live view, and on `POST …/desktop-profile:save` (`session.saveDesktopProfile()`). Caches, the trash and links are left out, and so are session cookies, which Chromium never writes to disk. Profiles are sealed at rest; one live session at a time may hold one `read_write`, any number `read_only`. Desktop and browser profiles share names. `gregale sandbox desktop profiles list` and `rm <name>` manage them. They count toward the snapshot storage quota, with a count and size limit per plan (`SandboxDesktopProfilesMax`, `SandboxDesktopProfileMaxMB`: 250 MB on Hobby, 500 MB on Pro, 1 GB on Scale), and one unused for `SandboxBrowserProfileIdleDays` is deleted.
- **Record and replay:** create the desktop with `"record": true` (`Desktop.create({ record: true })`) to keep its screen, two frames a second and only when it changes, with a timeline of focused windows and `gregale-desktop act` actions. Recording pauses while anyone is connected to the interactive live view (6080), never for the view-only one, so what a person types there is not kept. It is read, replayed and limited like a browser recording (below).
- **[Hosted computer-use runs](desktop-runs.md) (beta):** `POST /v1/sandboxes/{id}/runs` with a `goal` and one of your Anthropic or OpenAI AI gateway `integration_id`s has Gregale drive the desktop until the goal is done, asking a person when it is stuck (`gregale sandbox desktop run`, MCP `gregale_start_sandbox_desktop_run`). `POST /v1/desktop-runs` opens a desktop for the run, with your files on it if you give any, and closes it with the run; `/v1/desktop-run-batches` and `/v1/desktop-run-schedules` do so for a list of inputs or at set times. A session runs one at a time, and an account has at most `SandboxDesktopRunsActiveMax` active runs across its desktops (5 on Pro, 20 on Scale); one more answers 429 `agent_limit`.
- **Start time:** a new desktop is ready in about 5 s; a resume or fork restores in about 2–3 s.

## Move workspaces

Upload a tar.gz of an existing workspace with `POST /v1/sandboxes/{id}/workspace:hydrate`, or `hydrateWorkspace` in either client. To keep a workspace between sessions, persist it (`workspace:persist`, `createSnapshot()` or `persistSnapshot()`) and create the next session with its `snapshot_id`.

To save one folder and place it in other sessions, see [Share a folder between sandbox sessions](sandbox-folders.md).

## Start from your own image

Create a session with `image` in place of `preset` to boot any OCI image as the session's root filesystem:

```json
POST /v1/sandboxes
{ "image": "ghcr.io/acme/agent-tools:1.4", "ram_mb": 2048 }
```

- The session answers `queued` until the image is pulled and cached, then starts. If the pull fails, the session ends with outcome `image_unavailable` and the registry's error.
- A private image takes `registry_auth` (`{"username", "password"}`; prefer a short-lived read-only token). It is stored sealed for the image's registry and never returned. `"pull": "always"` pulls a cached image again, so a moved tag such as `latest` resolves to its new image.
- Images share the image-run cache and its plan limit. A cached image a live session uses is never evicted; when every cached image is in use, create answers `image_run_cache_full`.
- Commands run as `app` (uid 1000) in `/workspace`, or as root with `user: 'root'`. The image needs a shell (`/bin/sh`) for commands.
- `/tmp` is a directory on the image's disk, as in Docker. In a preset session it is in memory, and holds up to half the session's RAM.

## Build a template

To write the image in your program instead, as with E2B's `Template()`, see
[Write a sandbox image in code](sandbox-images-in-code.md).

Run `gregale sandbox template publish` in a directory with an `e2b.Dockerfile` (or a `Dockerfile`) and, optionally, an `e2b.toml`:

```bash
gregale sandbox template publish ./my-template
```

- The build runs in a builder microVM, like an app build. The command waits for it and prints the template's name; `gregale sandbox template list`, `get <name>` and `rm <name>` manage templates.
- From `e2b.toml` Gregale reads `template_name`, `dockerfile`, `start_cmd` and `ready_cmd`; flags of the same names override them. `cpu_count` and `memory_mb` are ignored: pick memory per session with `ram_mb`.
- `start_cmd` runs in the background, as `app`, each time a session boots; its output goes to `/tmp/gregale-start.log`. The session is ready once `ready_cmd` exits 0, polled each second for up to `--ready-timeout` seconds (60 by default, at most 600). If it never passes, the session fails.
- E2B snapshots a running start command into the template. Gregale restores the booted template from a warm snapshot and then runs the start command in each session, so no two sessions share a process's memory or random state. A session starts as fast as your start command gets ready.
- Start a session with `{ "template": "my-template" }`, or `Sandbox.create('my-template')`. Sessions boot the newest finished build; a rebuild leaves running sessions alone. To keep a build, or go back to one, [tag it](#name-and-roll-back-template-builds).
- The image needs a shell (`/bin/sh`) for commands and for `start_cmd` and `ready_cmd`.
- Each plan has a template limit (`SandboxTemplatesMax`): Free 0, Hobby 3, Pro 20, Scale 100. Template builds do not count as apps.

### Name and roll back template builds

A tag names one build of a template. Publish with one to try a build while everyone else stays on the last:

```bash
gregale sandbox template publish ./my-template --tag v2   # my-template:v2
gregale sandbox template version list my-template         # every build, and its tags
gregale sandbox template tag set my-template:v2 production
```

Start the build with `{ "template": "my-template:production" }` or `Sandbox.create('my-template:production')`. `my-template:<build id>` works too.

- **The plain name** starts the newest build. Publishing with `--tag` leaves what it starts unchanged; publishing without a tag moves it to the new build.
- **Roll back** with the tag `default`, which decides what the plain name starts: `gregale sandbox template tag set my-template:v1 default`. Delete it (`tag delete my-template default`) to follow the newest build again.
- **A tagged build is kept** until no tag names it. Without a tag, the newest three are kept. A session keeps the build it started from.
- **Start and ready commands** are the ones the template had when that build was made.
- Each template has a tag limit (`SandboxTemplateTagsMax`): Hobby 5, Pro 20, Scale 50. `default` does not count.

In the SDKs, `Template.build(image, 'my-template:v2')` builds and tags, and `Template.assignTags('my-template:v2', 'production')`, `removeTags` and `getTags` work as in E2B. `Template.listBuilds('my-template')` lists the builds (Gregale only). In the API: `GET /v1/sandbox-templates/{name}/builds`, and `PUT` or `DELETE /v1/sandbox-templates/{name}/tags/{tag}` with `{ "build_id": "…" }`.

## Drive the sandbox browser

A session created with `"browser": true` runs Chromium. Besides its DevTools port (TypeScript `startBrowser()`, Python `sbx.browser()`), you can:

- **Drive it from Python.** In `gregale-sandbox-e2b`, `Sandbox.create(network="web", ram_mb=1024, browser=True)` boots with the browser running, and `b = sbx.browser()` returns `b.cdp_url` and `b.headers` for `playwright.chromium.connect_over_cdp(b.cdp_url, headers=b.headers)` or browser-use's CDP option. `browser_profile="shop"` and `record=True` work as below.
- **Drive it from TypeScript E2B code.** In `@gregale/sandbox-e2b`, `Sandbox.create({ network: 'web', ramMb: 1024, browser: true })` boots with the browser running (`browserProfile`, `captureBodies`, `dialogs`, `requestRules`, `blockResourceTypes` and `storageState` work as below), and `const b = await sbx.browser()` returns `b.cdpUrl` and `b.headers` for `chromium.connectOverCDP(b.cdpUrl, { headers: b.headers })`. The same calls as the Python shim's, in camel case: `browserAct(kind, fields)`, `browserScreenshot({ fullPage })`, `browserPdf(opts)`, `browserNetwork()`, `browserConsole()`, `browserNetworkBody(entry)`, `browserHar()`, `browserAnswerDialog(accept, text)`, `browserLoadStorageState(state)`, `browserStorageState()`, `browserExtract(schema, { integrationId, model })`, `browserRequestRules()` and `setBrowserRequestRules()`.
- **Download files.** The browser saves downloads into the workspace's `downloads/`, where the files API reads them (`sbx.files.read("downloads/report.pdf")`, `session.readFile`). An action that starts a download lists it in its result's `downloads` (`path`, `bytes`, `state`; a canceled one says why: `too_large` past the plan's `SandboxBrowserDownloadMaxMB`, or `workspace_full`). Downloads count toward the workspace size like any file. A Playwright client that turns on its own download handling for its context keeps it.

- **Act on the page over HTTP.** `POST /v1/sandboxes/{id}/actions` takes one action (`navigate`, `click`, `type`, `press`, `scroll`, `back`, `snapshot`, `select`, `hover`, `wait`, `upload`, `tab_open`, `tab_switch`, `tab_close`) and answers its `seq`; `GET …/actions/{seq}?wait=30` returns the page snapshot once it ends. In the SDK, `await session.browserAction({ kind: 'click', ref: 4 })` does both.
- **Let a person watch or take over.** `POST /v1/sandboxes/{id}/live` (`{"control": true}` to allow takeover), `session.openLiveView({ control: true })` or `gregale sandbox browser watch <id> --control` returns a short-lived link. Agent actions are refused (`browser_human_control`) while the person holds control; retry them after the hand-back. The link carries a token: give it to the person, not to a model.
- **Keep logins with a browser profile.** Create the session with `"browser_profile": {"name": "shop"}` (SDK `browserProfile: { name: 'shop' }`). The browser starts with the profile's cookies and storage, and a `read_write` session (the default) saves it back when it closes, when a person hands back control, and on `POST …/browser-profile:save` (`session.saveBrowserProfile()`). Profiles are sealed at rest and belong to your account; one live session at a time may hold a profile `read_write`, any number `read_only`. `gregale sandbox browser profiles list` and `rm <name>` manage them. Profiles count toward the snapshot storage quota, and each plan has a profile count and size limit (`SandboxBrowserProfilesMax`, `SandboxBrowserProfileMaxMB`); a profile unused for 30 days on Hobby or 90 days on Pro and Scale is deleted. Your account (for an organization's profile, its owners and admins) gets an email about a week before, and `profiles list` and `expires_at` in the API show the date; starting a session with the profile keeps it.
- **Bring logins in and take them out as Playwright storageState.** A session loads a Playwright `storageState` file (cookies, and localStorage per origin) on top of its own, a profile's included: `gregale sandbox session create --browser --storage-state state.json`, `gregale sandbox browser state import <id> state.json`, SDK `storageState` on create or `session.loadStorageState(state)`, Python `storage_state=` or `browser_load_storage_state(state)`. `gregale sandbox browser state export <id> --output state.json`, `session.storageState()` and `browser_storage_state()` return the browser's cookies and the localStorage of the origins it has visited, in the same format, for Playwright's `newContext({ storageState })`. The file passes through a temporary `/workspace` file that is deleted once read; Gregale keeps no copy. Over the API it is the `storage_state_import` and `storage_state_export` actions with `storage_state: {"path": "/workspace/...", "remove": true}`; on the hosted MCP server, `gregale_sandbox_browser_storage_state_import` and `_export`, which answer counts and the path, never cookie values. A file is at most 4 MiB, 3000 cookies and 200 origins (`SandboxBrowserStorageState*`). It holds session cookies: keep it like a password (ADR-20261206194509).
- **Print to PDF and capture the whole page.** The `pdf` action prints the active tab with Playwright's `page.pdf()` options in snake case (`format` Letter–A6, or `width`/`height`; `landscape`, `scale`, `print_background`, `page_ranges`, `margin`, `display_header_footer` with `header_template`/`footer_template`, `prefer_css_page_size`, `outline`, `tagged`). It writes the file into `/workspace` (`pdf.path`, `/workspace/page.pdf` by default) and Gregale keeps a copy for a day after the session ends, served as `application/pdf` at the action's `pdf_url` (`GET /v1/sandboxes/{id}/actions/{seq}/pdf`). A PDF is at most 25 MiB. Any page action that takes `screenshot: true` also takes `full_page: true` for the whole page instead of the viewport: each side at most 16,384 CSS pixels (a longer page is cut and the result says `screenshot_clipped`), within the 1 MiB screenshot cap (one over it is not kept and the result says `screenshot_too_large`). Use the CLI (`gregale sandbox browser pdf generate <id> --format A4 --print-background --margin 1cm --output invoice.pdf`, `gregale sandbox browser screenshot capture <id> --full-page --output page.jpg`), the SDKs (`session.pdf({ format: 'A4' })` and `fullPage` on `browserAction`; Python `browser_pdf(format="A4")` and `browser_screenshot(full_page=True)`), `gregale_browser` (`pdf` action, `full_page`) or the hosted MCP tools (`gregale_sandbox_browser_pdf`, `full_page` on `gregale_sandbox_browser_screenshot`) (ADR-20261208072512).
- **Extract structured data.** The `extract` action has a model read the page and answer JSON that matches your JSON Schema: `extract.integration_id` (one of your AI gateway integrations; its provider bills your account, and its budgets and guardrails apply), `extract.model`, `extract.schema` (an object at the top level, at most 16 KiB, no remote `$ref`), and optionally `extract.instruction` and `extract.selector` (a CSS selector; only the matching elements are read). The page is read as text and structure, not pixels, cut at 100,000 characters (`page_truncated`). An answer that does not match the schema is asked for once more; a second miss ends the action with `sandbox_extract_invalid_output`. The result is `{data, url, title, page_truncated, integration_id, model, ai_request_id, usage}`; a session runs at most 50 extracts, and each has 120 seconds for the model's answer. `data` is page content a model read: it can be wrong. Use the CLI (`gregale sandbox browser data extract <id> --integration <id> --model gpt-4o-mini --schema @schema.json`), the SDKs (`session.extract({ integrationId, model, schema })`; Python `browser_extract(schema, integration_id=..., model=...)`), `gregale_browser` (`extract` action) or the hosted MCP tool `gregale_sandbox_browser_extract` (ADR-20261210083758).
- **Form and page actions.** Any action that takes a `ref` can instead take `selector`, a CSS selector (at most 500 characters; the first rendered match is used), never both. `click` takes `button` (`left`, `right`, `middle`) and `click_count` (1–3, so 2 is a double click). `drag` moves `ref`/`selector` onto `to_ref`/`to_selector`, for both HTML5 draggable elements and pointer-driven ones. `check` sets a checkbox, radio or ARIA switch to `checked` (true or false) and leaves it alone when it already is. `wait` takes `wait_for: "selector"` (until `selector` matches a rendered element) and `wait_for: "network_idle"` (no request in flight for 500 ms). Use the CLI (`gregale sandbox browser action run <id> drag --selector '#card' --to-selector '#done'`), the SDKs (`session.browserAction({ kind: 'check', selector: '#terms', checked: true })`; Python `browser_act("click", ref=4, click_count=2)`), `gregale_browser` or the hosted MCP tool `gregale_sandbox_browser_drag`. These need `FAAS_SANDBOX_BROWSER_FORM_ACTIONS` on the control plane; without it they are refused with `sandbox_browser_form_actions_unavailable` (ADR-20261211201414).
- **Embedded and third-party frames.** Snapshots include the page's iframes, cross-origin ones too (embedded checkouts, CAPTCHAs, sign-in widgets): their elements come after the page's, numbered on, with `frame` set to the frame's origin (the CLI prints `(in frame <origin>)`), and their text follows the page's under `[frame <url>]`. Every action that takes a `ref` or a `selector` works inside them, and `wait` for `text`, `selector` and `ref_gone` checks them too; `extract` reads the top page only. Up to 16 cross-origin frames, 3 levels deep, are read. Payment providers' frames (Stripe, Adyen, Braintree, PayPal, Checkout.com, Square and others) are read and can be clicked, but `type` and `select` in them are refused unless the session is created with `allow_payment_frames: true` (CLI `--allow-payment-frames`, SDK `allowPaymentFrames`, Python `allow_payment_frames`); a person can fill them in the live view (`watch --control`). The same goes for card fields (card number, CVC, expiry) on a provider's own page, such as a hosted Stripe Checkout, and text snapshots, Playwright MCP's included, never show those fields' values. Screenshots, PDFs and recordings draw them as dots; when that cannot be done, no screenshot is taken and the result says `screenshot_withheld: true`. The session read shows `allow_payment_frames` when it is set (ADR-20261128180713 §4).
- **Share logins across an organization.** In an organization that owns its resources, an owner or admin creates a shared profile with `gregale sandbox browser profiles create crm --org acme` (`POST /v1/orgs/acme/browser-profiles`). Owners, admins and developers then start sessions on it with `"browser_profile": {"name": "crm", "org": "acme"}` (CLI `gregale sandbox session create --browser --profile crm --profile-org acme`, SDK `browserProfile: { name: 'crm', org: 'acme' }`, Python `browser_profile="crm", browser_profile_org="acme"`). The session is still yours; the profile, its storage and its limits are the organization's. One session at a time saves it, as with your own. `profiles list --org acme` and `rm crm --org acme` manage them.
- **Cap a session.** `lifetime_s` ends a session sooner than the plan's longest, and `max_actions` stops a browser or desktop session's actions below the plan's `SandboxBrowserActionsMax` (CLI `--lifetime 30m --max-actions 50`, SDK `maxActions`, Python `max_actions`; `gregale_browser` `open` takes `lifetime_s` and `max_actions`). A session past its actions stays readable until it idles out. The session read (`GET /v1/sandboxes/{id}`, `gregale sandbox session get`) shows its `max_actions`, and `record` when it is recorded.
- **Locale, timezone and location.** A browser or desktop session takes `locale` (BCP 47, such as `de-DE`), `timezone` (IANA, such as `Europe/Berlin`) and, for browser sessions, `geolocation` `{latitude, longitude, accuracy}` (metres, 100 by default): Chromium's language and `Accept-Language`, `Intl` and `Date`, and what the Geolocation API answers (CLI `--locale de-DE --timezone Europe/Berlin --geolocation 52.52,13.405`, SDK `locale`/`timezone`/`geolocation`, Python `geolocation=(lat, long)`; `gregale_browser` `open` takes them too). An egress proxy added with `--country DE` gives its sessions that country's locale and timezone unless they name their own; a location is never derived. Unset, a session is en-US in UTC with no location (ADR-20261204171327).
- **Viewport and device.** A browser session takes `device`, a preset (`desktop`, `desktop-hd`, `laptop-hidpi`, `iphone-15`, `iphone-se`, `pixel-8`, `galaxy-s24`, `ipad`; `gregale sandbox browser devices list` lists them). A preset sets the size, the device scale, whether it is mobile (with touch) and a matching user agent. Instead of a preset, a session can take an explicit `viewport` `{width, height, scale, mobile}`: 240–3840 × 240–2160 CSS pixels, scale 1–4. `user_agent` overrides the user agent, and `{chrome}` in it is the browser's version. Use the CLI (`--device iphone-15`, `--viewport 768x1024@2 --mobile`, `--user-agent`), the SDKs (`device`/`viewport`/`userAgent`; Python `viewport=(w, h, scale)`, `mobile=True`) or `gregale_browser` `open`. The device applies to the browser's own pages; a Playwright context you create keeps its own viewport and user agent, out-of-process iframes and workers keep the desktop user agent. Screenshots of high-density devices are one pixel per CSS pixel. Desktop sessions keep their `resolution`. Unset, a session is a 1280×800 desktop (ADR-20261205144118).
- **Network and console capture.** Every browser session keeps its last 1000 requests (method, URL, status, type, timing, sizes, headers) and its last 1000 console messages, uncaught exceptions and browser log entries. This covers its pages, their iframes and dedicated workers, in every context, including ones a Playwright client created. Secret header and URL parameter values (`Cookie`, `Authorization`, `access_token=`, signatures and the like) are stored as `[redacted]`. Read the capture with the `network`, `console`, `network_body` and `har` browser actions (`POST /v1/sandboxes/{id}/actions`), the CLI (`gregale sandbox browser requests|logs|read|export <id>`, `--follow` to keep reading), the SDKs (`browserNetwork()`/`browserConsole()`/`browserNetworkBody()`/`browserHar()`; Python `browser_network()` and the rest), `gregale_browser` or the hosted MCP tools. Reads page with `after` set to the last read's `next_after`. A request read while it was still loading is listed again once it ends, so keep entries by `seq`. Reads count against the session's capture reads (2000 on Hobby, 5000 on Pro and Scale), not its action cap. Response and request bodies are kept only when the session is created with `capture_bodies` (`--capture-bodies`), up to 1 MiB each and the plan's budget in all. `har` writes a HAR 1.2 file into `/workspace`. The capture lives in the session's memory and ends with it (ADR-20261206083500).
- **JavaScript dialogs.** A page's `alert`, `confirm`, `prompt` or "Leave site?" never hangs a session: by default it answers OK on alerts, Cancel on questions and Leave on "Leave site?", and the action's result lists each one under `dialogs` (type, message, answer). Create the session with `dialogs: accept`, `dismiss` or `leave` (CLI `--dialogs`, SDK `dialogs`) to change that; with `leave` an action that hits a dialog answers `dialog_open` and you answer it with the next action's `dialog: {"accept": true, "text": "..."}`, `gregale sandbox browser respond <id> accept|dismiss [--text]`, Python `browser_answer_dialog()` or the MCP tool `gregale_sandbox_browser_handle_dialog`. A Playwright client's own contexts get 10 s to answer their dialogs before the session's policy does. While a person holds control in live view, dialogs wait for them in the viewer (ADR-20261206152828).
- **Block, change or mock requests.** Create a browser session with `request_rules` (CLI `gregale sandbox session create --request-rules rules.json`, SDK `requestRules`, Python `request_rules=`, `gregale_browser` `open` with `request_rules`) or `block_resource_types` (`--block image,media,font`) to control what its pages fetch. Rules match in order on a URL glob (`**` anything, `*` anything but `/`), resource types and methods. `block` fails the request, `modify` sets or removes headers or redirects it, and `mock` answers it with your `status`, `headers` and `body` (or `body_path`, a file in `/workspace`). Change them while the session runs with `PUT /v1/sandboxes/{id}/browser/request-rules`, `gregale sandbox browser rule set <id> --file rules.json` (`get`, `clear`), `setBrowserRequestRules()` or the MCP tool `gregale_sandbox_browser_request_rules`; the read shows each rule's hits. Egress rules still apply: a redirect or a mock never reaches a host the session may not, and a secret header (`Authorization`, `Cookie`, …) takes only a brokered credential placeholder. The network capture marks each request a rule handled (ADR-20261214102716).
- **Record and replay a session.** Create it with `"record": true` (SDK `record: true`, `gregale_browser` `open` with `record`). Gregale keeps the browser's frames (two a second, paused while a person holds control) and a timeline of navigations and actions, in 10-second segments. `GET /v1/sandboxes/{id}/recording` (`session.recording()`) lists them; `…/recording/player` replays them in a browser; `…/recording/timeline` joins each action to its result. `gregale sandbox browser recordings list`, `get <id>`, `download <id>` (with an offline replay page) and `rm <id>` manage them. A recording past its plan's `SandboxBrowserRecordingMaxMB` keeps its timeline but no more frames; recordings are kept `SandboxBrowserRecordingRetentionDays` after the session ends and count toward `SandboxBrowserRecordingGBPerAccount`. Pages can show personal data: record only the sessions you need to review.
- **Leave through your own proxy.** On a paid plan, register an HTTP(S) proxy with `gregale sandbox browser proxies add office --accept-aup < proxy-url.txt` (the URL is read from stdin, may carry credentials, is sealed at rest and never shown again; `POST /v1/sandbox-egress-proxies`). A `web` session created with `"network": {"mode": "web", "egress_proxy": "office"}` (CLI `gregale sandbox session create --egress-proxy office`, SDK `egressProxy: 'office'` or Python `egress_proxy="office"`, `gregale_browser` `open` with `egress_proxy`) sends all its port 80 and 443 traffic through it, after Gregale's own blocked ranges and mail ports apply. The proxy must allow `CONNECT` to ports 80 and 443. A node that cannot use the proxy ends the session with `egress_proxy_unavailable`. `proxies list` and `rm <name>` manage them; a proxy is not deleted while a session that has not ended uses it.
- **Get CAPTCHA alerts.** Gregale does not solve CAPTCHAs. When a browser action lands on one, its result carries `challenge` and the account's verified email gets the session and how to open the live view, at most once per session every 15 minutes. `gregale sandbox browser captcha-channels set ops-slack` (`PUT /v1/sandbox-browser-challenge-channels`) also sends the alert to your notification channels; `clear` goes back to email only.
- **Let the agent ask for help.** At a checkout, a sign-in, a code or a confirmation, an agent sends the `request_help` action with a `reason` (`payment`, `sign_in`, `verification_code`, `captcha`, `confirmation` or `other`). You get an email, and a message on your CAPTCHA alert channels, naming the session, the site and how to open the live view, at most once per session every 15 minutes. Take control, do what it needs and hand back; the agent's actions are refused (`browser_human_control`) until you do. Use `gregale_browser`'s `request_help`, the hosted MCP tool `gregale_sandbox_browser_request_help`, `session.browserAction({ kind: 'request_help', reason: 'payment' })`, Python `browser_act("request_help", reason="payment")` or `gregale sandbox browser action run <id> request_help --reason payment`. It needs a plan with the live view and `FAAS_SANDBOX_BROWSER_HELP` on the control plane; without the switch it is refused with `sandbox_browser_help_unavailable`.
- **Let the agent sign in without seeing the password.** Create the session with a credential that has `"use": "type"`, a `name`, the site as `hosts`, and a secret group value (`"secret": {"group": "crm", "key": "PASSWORD"}`; CLI `--type-credential crm-password=crm/PASSWORD@crm.example.com`). Then send `type_secret` with that `name` and the field's `ref` or `selector`: Gregale types the value into the field, and the action's result, screenshot, recording and network captures leave it out. It works only in a text or password field of an https page on one of the credential's hosts. With `"totp": true` the value is an authenticator seed and its current code is typed. Use `gregale_browser`'s `type_secret`, the hosted MCP tool `gregale_sandbox_browser_type_secret`, `session.browserAction({ kind: 'type_secret', ref: 4, name: 'crm-password', submit: true })`, Python `browser_act("type_secret", ref=4, name="crm-password")` or `gregale sandbox browser action run <id> type_secret --ref 4 --name crm-password`. Code you run inside the session can still read the page, so run only code you trust there. It needs `FAAS_SANDBOX_BROWSER_TYPE_SECRET` on the control plane

## Run Docker in a session

Create the session with `"docker": true` (CLI `gregale sandbox session create --docker`, Agents SDK `docker: true`, E2B shims `Sandbox.create('base', { docker: true })` or Python `docker=True`, MCP `gregale_create_sandbox` with `docker`). The session is ready once Docker Engine answers, so `docker build`, `docker run`, `docker compose up` and Testcontainers work at once. The `app` user is in the `docker` group, so `docker ps` needs no `sudo` (ADR-20261207161113). For compose, ports, Testcontainers and persistent images step by step, see [Run Docker in a sandbox](sandbox-docker.md).

- **RAM.** Docker needs at least 1024 MB. A session left at its default RAM is raised to that; a smaller `ram_mb` is refused. The daemon and its containers share the session's RAM.
- **Images.** Agent and Ubuntu sessions ship Docker Engine with compose and buildx. An image or template session needs its own `dockerd` on `PATH` (build `FROM` a Gregale base, or install docker-ce); without one the session ends `failed` with `sandbox_docker_unavailable` and the reason. The desktop and code-interpreter images have no Docker.
- **Pulls.** `registries` mode reaches Docker Hub, GHCR, Quay, Google (`gcr.io`, `pkg.dev`), Microsoft (`mcr.microsoft.com`) and public ECR. In `registries` and `web` mode, Docker Hub pulls go through the node's cache when the operator turns it on, so they do not count against Docker Hub's per-IP limit. A private image works after `docker login` inside the session; private images are never cached. A `network: none` session is offline and gets no cache: only `docker load` and images already in the template work.
- **If Docker stops.** dockerd is restarted if it exits, at most 5 times in 5 minutes. After that it stays down until the session restarts, and `/var/log/gregale/dockerd.log` ends with why.
- **Disk.** In an ephemeral session, images and containers share the session's disk (2 GB on Hobby, 4 GB on Pro, 10 GB on Scale), so Hobby fits small images only. In a persistent session they live on its volume (`volume_gb`) and survive pause, resume and a restart; a fork copies them. They are kept out of the files API, workspace snapshots and exports.
- **Ports.** Publish a container port on the session (`docker run -p 3000:3000 …`) and expose 3000 like any other port. A port published to a container address only (`-p 172.30.0.2:3000:3000`) cannot be exposed.
- **Network rules.** Containers leave through the session, so its network mode, egress policy and domain rules apply to them too.
- **Privileges.** `--privileged` containers are allowed: the VM is the boundary, and they reach nothing the session's root cannot.
- **Jobs.** A sandbox job takes `"docker": true` too (CLI `gregale sandbox job run --docker -- docker compose up --abort-on-container-exit`, MCP `gregale_start_sandbox_job` with `docker`). Docker is up before the checkout, a rerun and `sandbox job debug` keep it, and a daemon that does not start fails the job in `provisioning` with `sandbox_docker_unavailable` and the reason.

## Choose a network mode

| Mode | Egress |
|---|---|
| `none` | Nothing |
| `registries` (default) | npm, PyPI, crates.io, the Go module proxy, GitHub, the Alpine, Debian and Ubuntu mirrors, and the container registries Docker pulls from, over HTTPS only |
| `web` | Public hosts over HTTP and HTTPS (TCP 80 and 443) only. Private, link-local and metadata ranges, mail ports and QUIC stay blocked. An account's domain policy and a session's `allow`/`deny` lists narrow it |

## React to sandbox events

A session that becomes ready, pauses, resumes, is about to end or ends, and a sandbox job,
action or browser recording that finishes, publishes an event. Receive them
on a signed account webhook, or subscribe an app to the `gregale.sandboxes`
source:

```sh
gregale webhooks account add --target-url https://agents.example.com/hooks \
  --event sandbox.job.finished --event sandbox.ended
```

```yaml
event_triggers:
  - source: gregale.sandboxes
    type: sandbox.job.finished
```

Each event carries the sandbox ID and the session's labels (from `--label`
or the SDK's `metadata`), so a receiver can route on them. Keep secrets out of
labels. Events never carry logs, commands, or messages. See
[account webhooks](account-webhooks-preview-events.md#sandbox-events) for every type
and field.

## Keep API keys out of the sandbox

A brokered credential reaches the session only as a placeholder. Gregale's egress proxy swaps the placeholder for the real value on requests to the hosts you name, so code in the sandbox can use the key but never read it.

```sh
# A value from a secret group.
gregale sandbox session create --network web \
  --credential GITHUB_TOKEN=ci/GITHUB_TOKEN@github.com,api.github.com

# A value from your local environment. It never goes in argv.
OPENAI_API_KEY=sk-... gregale sandbox session create --credential-value OPENAI_API_KEY@api.openai.com
```

The API takes `credentials` on `POST /v1/sandboxes`:

```json
{"preset": "codex", "network": {"mode": "web"},
 "credentials": [{"env": "OPENAI_API_KEY", "hosts": ["api.openai.com"], "value": "sk-..."}]}
```

- **What the guest sees.** `$OPENAI_API_KEY` holds `gregale_ph_…`. SDKs and CLIs read it as usual.
- **Where the swap happens.** The proxy swaps the placeholder in the `Authorization` header, including inside the base64 of a `Basic` value. That covers git over HTTPS with `x-access-token:$GITHUB_TOKEN`. It also swaps in the headers you list in `headers` and the query parameters you list in `query`. A placeholder anywhere else, or one sent to another host, goes out unchanged and is worthless there.
- **Hosts.** `api.example.com` matches that name only. `*.example.com` matches every name below `example.com`. With an egress allow list, credential hosts are added to it. They must fall under the account's allow rules, and a deny rule that covers one refuses the session.
- **TLS.** For credential hosts only, the proxy terminates TLS with a certificate from the session's own CA. That CA is limited to those hosts, and the session trusts it: system bundles, `NODE_EXTRA_CA_CERTS`, `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE`, and Chromium in browser and desktop sessions. Clients that pin certificates, and Java's default trust store, cannot reach a credential host.
- **Echoes.** Response headers and trailers that echo a value, raw, URL-escaped or inside a `Basic` token, are scrubbed back to the placeholder. Response bodies are not. Broker a value only to hosts you trust with it.
- **Limits.** A session takes up to 20 credentials, each with up to 10 hosts and up to 8 header and 8 query names. A value is 8 to 4,096 bytes of printable ASCII, with no line breaks; a secret group value that is not is refused when the session is created. With `network.mode registries`, every credential host must be a registry or git host; use `web` for anything else.
- **Templates.** A template's start and ready commands, code-interpreter kernels and every command see the placeholders, on a cold boot too.
- **Plain HTTP.** The proxy never sends a credential over plain HTTP.

### Allow only some requests

> Request rules and the npm, model, forward and rules credentials below are off until the platform enables them. Until then they answer `sandbox_unsupported`.

`allow` narrows a credential to the requests you name:

```json
{"env": "GITHUB_TOKEN", "hosts": ["api.github.com"],
 "secret": {"group": "ci", "key": "GITHUB_TOKEN"},
 "allow": [
   {"methods": ["GET"], "paths": ["/repos/acme/**"]},
   {"methods": ["POST"], "paths": ["/repos/acme/*/pulls"]}]}
```

- **What matches.** Every part a rule sets must match: `methods`, `paths`, `query` and `headers`. In a path, `*` is one whole segment and a final `**` is the rest.
- **What does not.** Any other request to those hosts gets a 403 with code `sandbox_request_not_allowed`. It names the request and what the rules allow, and it never leaves Gregale.
- **Hosts you list.** A redirect to a host you did not list is an ordinary request without the credential.
- **Ambiguous requests are refused.** These are paths with `..` or doubly encoded parts, and headers such as `X-HTTP-Method-Override`. Plain HTTP to these hosts is closed.
- **Bodies are not read.** A GraphQL API is one path, so a rule cannot tell its queries apart.

A host you hold no credential for takes rules too. `"use": "rules"` has no secret, only hosts and what they accept:

```json
{"use": "rules", "hosts": ["api.github.com"],
 "allow": [{"methods": ["GET"], "paths": ["/repos/acme/**"]}]}
```

- **Together with a credential.** A request goes out when the host's rules or a credential's own `allow` allows it. A credential without `allow` does not open a host that has rules.
- **Use an allow list with it.** The proxy knows a host by the name the connection asks for. Some networks serve one site under another's name, so set `network.allow` to the hosts the session needs. Rules open no host themselves: with an allow list, it must already open each host that has rules.

The CLI reads credentials like this from a JSON array: `gregale sandbox session create --credentials-file credentials.json`.

### Install private npm packages

```sh
gregale sandbox session create --npm-credential ci/NPM_TOKEN
```

npm, pnpm, yarn and bun then install your private packages. The sandbox needs no `.npmrc`, and the token never enters it. In the API: `{"use": "npm", "secret": {"group": "ci", "key": "NPM_TOKEN"}}`.

The token goes only with package reads, so code in the sandbox cannot publish. For another registry, add its host (`ci/GH_PACKAGES@npm.pkg.github.com`) and keep the `@acme:registry=https://npm.pkg.github.com` line in the project's `.npmrc`.

### Call a model without a key

Give a session one of your [AI gateway](ai-gateway.md) integrations. Create an access token with `gregale ai tokens create`, store it in a secret group, then:

```sh
gregale sandbox session create --network web --model $INTEGRATION_ID=ci/AI_TOKEN
```

The sandbox gets `OPENAI_BASE_URL` and `OPENAI_API_KEY`, or `ANTHROPIC_BASE_URL` and `ANTHROPIC_API_KEY`, with a placeholder as the key. The SDKs read them as usual. The token reaches that integration only, and the integration's budgets and logs apply.

### Send chosen requests to your own service

A forward sends the requests you name to your HTTPS service instead of their host, for example to approve or record them:

```json
{"use": "forward", "hosts": ["api.stripe.com"],
 "url": "https://approvals.example.com/sandbox",
 "secret": {"group": "ci", "key": "FORWARD_KEY"},
 "allow": [{"methods": ["POST"], "paths": ["/v1/refunds"]}]}
```

- **What your service gets.** The method, path, query, headers and body the sandbox sent, with the path added to your URL. Credentials are still placeholders: your service never sees a value.
- **How it knows the request is ours.** `Gregale-Forward-Signature` signs the request with the secret you gave, which is never sent. `Gregale-Forward-Url` is what the sandbox asked for, `Gregale-Forward-Host` its host, and `Gregale-Forward-Sandbox-Id` the session.
- **What the sandbox gets.** Your service's answer. If your service cannot be reached, the sandbox gets a 502; the request never goes to the original host.
- **Choosing requests.** `allow` takes methods and paths. Without it every request to the hosts is forwarded. A path that differs only in upper or lower case, a trailing slash or `;parameters` is forwarded too. If the host also answers other spellings of a path, such as `/v1/refunds.json`, list them or leave out `allow`.

Before you act on a request, check three things: the signature, that it was signed less than five minutes ago, and that the signed URL is the one you received. `target` is the path and query as they arrived, undecoded, and `base` is the path of the URL you gave (`/sandbox` above):

```python
import hashlib, hmac, time
from urllib.parse import urlsplit

def from_gregale(method, target, headers, key, base=""):
    h = lambda name: headers.get("Gregale-Forward-" + name, "")
    text = "\n".join(["v1", h("Id"), h("Timestamp"), h("Sandbox-Id"), method, h("Url")])
    want = "v1=" + hmac.new(key.encode(), text.encode(), hashlib.sha256).hexdigest()
    if not hmac.compare_digest(want, h("Signature")) or abs(time.time() - int(h("Timestamp"))) >= 300:
        return False
    asked = urlsplit(h("Url"))
    return target == base.rstrip("/") + asked.path + ("?" + asked.query if asked.query else "")
```

Also keep each `Gregale-Forward-Id` for ten minutes and refuse one you have seen, so that a captured request cannot be sent to you again.

The signature does not cover the body, which is passed on as it arrives.

## Use a cloud role without a key

Create the session with `--identity NAME` and run
`gregale identity-token --audience AUD` in it to get a five-minute OIDC token
that AWS, GCP and others accept. See
[sandbox identities](workload-identity.md#sandbox-sessions) for the subject to
trust and the key scope it needs.

## Change a running session's network

A session's domain rules and brokered credentials can change while it lives (ADR-20261210094342). Its network mode and egress proxy cannot; start a new session for those.

```sh
gregale sandbox session network $SANDBOX_ID --allow github.com --allow pypi.org
gregale sandbox session network $SANDBOX_ID --clear-credentials
```

The API is `PATCH /v1/sandboxes/{id}/network` with `network` (`allow`, `deny`), `credentials`, or both. The TypeScript SDK has `sandbox.updateNetwork({ allow, deny, credentials })` the Python SDK `sandbox.update_network(allow=..., deny=..., credentials=...)`, and the OpenAI Agents SDK sandbox `session.updateNetwork({ allow, deny, credentials })`.

- **Replacement.** `allow` and `deny` replace the session's rules whole; `credentials` replaces its credentials whole, and `[]` removes them. What you leave out is kept. Replacing credentials alone is refused with 400 while the allow list still names a host of a credential you replace that no new credential keeps; send `network.allow` with the credentials to say whether the session keeps reaching it.
- **Bounds.** The account's egress policy still bounds every rule. You can widen a session's rules up to the account's, never past them.
- **Running sessions.** The call returns once the session applies the change, with `applied: "live"`. Connections to addresses no allowed name still covers are cut, and so are connections to hosts whose credentials or request rules changed. A session that cannot apply a change ends with `network_update_failed`, never on the old rules.
- **Queued and paused sessions.** The change is recorded and applies when the session next starts: `applied: "next_start"`.
- **Pending.** If the session has not applied the change within 20 seconds, the call answers 504 `sandbox_network_update_pending`; the change still applies, or the session ends.
- **Older sessions.** A session running on a node from before this feature answers 409 `sandbox_network_update_unsupported` and nothing changes.
- **Adding credentials.** A running session that started without the egress gateway that brokers credentials answers 409 `sandbox_network_update_unsupported` to a change that gives it credentials. Pause it, change its credentials, then resume it, or start a new session with them.
- **Starting sessions and concurrent changes.** While a session's VM is starting or resuming, and when another change lands first, the call answers 409 `conflict` and nothing changes; retry once the session is ready, or after reading it again.
- **History.** `GET /v1/sandboxes/{id}/egress` shows `revision`, `applied_revision` and `ipv6`, whether the running VM has IPv6 egress. Each change is audited as `sandbox.network.updated`, with credential names and hosts but never values.

## Call internal apps and other sessions

A session can call internal apps that allow it, and sessions of a named group can reach each other on any TCP port, in every network mode. A session can also reach services of your own network through a connector you run there. See [Call apps and other sandboxes privately](sandbox-private-calls.md).

## Reach your own hosts and ports

On a paid plan, a `web` session's rules can open other TCP ports and public IPv4 ranges (ADR-20261211105334). Use them for your own database, SSH host or partner network:

```sh
gregale sandbox session network update $SANDBOX_ID \
  --allow github.com --allow db.example.com:5432 --allow 203.0.113.0/24:22
```

| Rule | Opens |
|---|---|
| `example.com` | `example.com` and every name below it, ports 80 and 443 |
| `db.example.com:5432` | the same names, port 5432 only |
| `203.0.113.0/24` or `203.0.113.7` | that range (an address is a `/32`), ports 80 and 443 |
| `203.0.113.0/24:22` | that range, port 22 only |
| `203.0.113.7:3478/udp` | that one address, UDP port 3478 only |

- **One port per rule.** Write one rule per port. A rule with a port does not open 80 or 443 too; add the bare rule for those.
- **Ports.** Any TCP port but mail (25, 465, 587, 2525) and DNS (53, 853), which stays on Gregale's resolver.
- **Ranges.** Public IPv4 only, no wider than `/16`. Private, loopback, link-local, carrier-grade NAT, multicast and reserved ranges are refused, as are Gregale's own. Range traffic is not checked against DNS: every host in the range is reachable on that port. Gregale shows ranges canonically (`203.0.113.7` becomes `203.0.113.7/32`).
- **UDP.** `203.0.113.7:3478/udp` opens one UDP port of one public address, for a TURN server, a game server or a metrics collector of yours. Names and ranges cannot open UDP, so HTTP/3 to websites stays off and clients use HTTP/2. A policy takes 20 UDP rules, and a session sends at most 1,000 UDP packets a second to all of them together; more are dropped.
- **Deny.** `deny` takes names and ranges, without a port, and closes them on every port.
- **Bounds.** When the account's egress policy has an allow list, a rule with a port or a range must fall under an account rule with the same port.
- **Not with a proxy.** A session that leaves through an egress proxy refuses rules with a port or a range: that traffic would leave beside the proxy.
- **Free plan.** Domain rules on ports 80 and 443 only; other rules answer 403 `agent_limit` naming `SandboxEgressAddressRules`.
- **IPv6.** Public IPv6 ranges are taken where Gregale has turned IPv6 on; elsewhere they are refused. A running session reaches IPv6 only when its node gives it IPv6 egress: `GET /v1/sandboxes/{id}/egress` says so in `ipv6`.

The account's egress policy holds the same rule forms. Web sessions started afterwards take it, and their own rules must stay inside its allow list:

```sh
gregale sandbox egress policy set --allow github.com --allow db.example.com:5432
gregale sandbox egress policy get
gregale sandbox egress policy clear    # each session's own rules decide again
```

`set` replaces the whole policy; running sessions keep the one they started with.

## Leave from a fixed address

On a paid plan, a session can leave from a short, published list of addresses, so you can open a firewall to it (ADR-20261220090000):

```sh
gregale sandbox egress address list
gregale sandbox session create --network web --static-egress shared
```

The API is `network.static_egress: "shared"` on `POST /v1/sandboxes`, and `GET /v1/sandbox-egress-addresses` returns the list.

- **Allow every address.** A session leaves from any one of the shared addresses: IPv4 traffic from an address in `shared`, IPv6 traffic from one in `shared6`.
- **IPv6.** If your host has an IPv6 address (an AAAA record), a session may reach it over IPv6, so allow the `shared6` addresses there too. If the list has no `shared6`, connect over IPv4, for example with `curl -4` or a hostname that has only an A record.
- **Shared.** Other customers' sandboxes leave from the same addresses. Keep your own authentication in place; the address alone does not prove a request is yours.
- **Network mode.** It needs `web` or `registries`, and it does not combine with an egress proxy.
- **Free plan.** Not included; the create answers 403 `agent_limit`.
