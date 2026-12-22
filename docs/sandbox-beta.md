# Gregale sandboxes: beta guide

This guide is for accounts invited to the sandbox beta. It shows how to get
going, what the beta includes, the limits per plan, and what is still rough.
For the full reference, see [Move to Gregale sandboxes](sandbox-migration.md)
and the [sandbox API](api-sandboxes.md).

A sandbox session is a Firecracker microVM with its own kernel, root inside
the guest, a `/workspace` disk and a network mode you choose. Your agent
runs commands, reads and writes files, serves ports and drives a browser in
it. A session freezes when it goes quiet and thaws on the next call, and
frozen time is free.

## Get access

1. Your account is on the beta once we turn on the `agents` capability for
   it. `gregale feature list` shows it as enabled.
2. Create a key for your agent. A key that only drives sandboxes needs one
   scope:

   ```sh
   gregale key create my-agent --scopes sandboxes:write
   ```

   It prints the key once. Store it as `GREGALE_API_KEY` where your agent
   runs. An agent that also deploys apps needs `deploy:write` as well. An
   agent that connects through Gregale MCP needs an agent key:
   `--scopes agent,apps:read,sandboxes:write`.

3. Try a session from the CLI:

   ```sh
   gregale sandbox session create --kind ephemeral --json
   gregale sandbox session exec <id> -- uname -a
   gregale sandbox session delete <id>
   ```

## Pick a client

| You use | Install | Then |
|---|---|---|
| The E2B SDK (TypeScript) | `@gregale/sandbox-e2b` | Change `import { Sandbox } from 'e2b'` to `'@gregale/sandbox-e2b'` |
| The E2B SDK (Python) | `gregale-sandbox-e2b` | Change `from e2b import Sandbox` to `from gregale_sandbox_e2b import Sandbox` (`AsyncSandbox` from `gregale_sandbox_e2b.aio`) |
| OpenAI Agents SDK (TypeScript) | `@gregale/agents-sandbox` | `new GregaleSandboxClient()` as the run's sandbox client |
| OpenAI Agents SDK (Python) | `openai-agents-gregale` | `GregaleSandboxClient()` in `SandboxRunConfig` |
| LangChain Deep Agents (Python) | `langchain-gregale` | A `GregaleSandbox` as the agent's backend |
| LangChain Deep Agents (TypeScript) | `@gregale/deepagents-sandbox` | A `GregaleSandbox` as the agent's backend |
| Mastra | `@gregale/mastra-sandbox` | A `GregaleSandbox` as the workspace sandbox |
| Plain HTTP | none | [Sandbox API](api-sandboxes.md) |

Each package's README has a full example. Every client reads
`GREGALE_API_KEY`.

**Installing during the beta.** The packages are not on npm or PyPI yet.
Download them with the CLI, all at version `0.1.0-beta.1` (`0.1.0b1` for
Python). The CLI checks each file's checksum:

```sh
gregale sandbox sdk list
gregale sandbox sdk download --kind npm      # or --kind python, or file names
```

The framework packages need the E2B client at the same version, so
install them together in one command:

```sh
npm install ./gregale-sandbox-e2b-0.1.0-beta.1.tgz ./gregale-mastra-sandbox-0.1.0-beta.1.tgz
```

```sh
pip install ./gregale_sandbox_e2b-0.1.0b1-py3-none-any.whl ./openai_agents_gregale-0.1.0b1-py3-none-any.whl
```

`@gregale/agents-sandbox` stands alone and needs no E2B client file.
npm and pip fetch the framework itself (Mastra, Deep Agents, the Agents
SDK) from their public registries.

## What the beta includes

- **Sessions.** Ephemeral sessions end after 10 minutes without a call and
  at the plan's longest lifetime. Persistent sessions (Hobby and up) pause
  when idle and keep their memory, `/workspace` and running processes. Pause,
  resume and fork them.
- **Commands.** Commands run in the foreground or the background, as the
  session's user or as root (`sudo` works). Commands with a terminal take
  input.
- **Files.** Read, write, list and watch files in `/workspace`. File links let
  something outside upload or download one file. Workspace snapshots save
  `/workspace` for a later session.
- **Networks.**
  - `none`: no egress.
  - `registries` (default): package registries and Git hosts.
  - `web` (Hobby and up): public HTTP and HTTPS, narrowed by your domain
    rules.
- **Ports.** Exposed ports get preview URLs, private behind a token by
  default. In a browser, open the URL with `?gregale_preview_token=`. From
  code, send the token as `Authorization: Bearer`. The CLI forwards a local
  port to a TCP port in the session (`gregale sandbox session port-forward`).
- **Browser** (Hobby and up, `web` network, at least 1024 MB):
  - Chromium over CDP, and browser actions.
  - A live view you can watch or take over.
  - Saved profiles and recordings.
  - Network and console capture, PDFs.
- **Docker** (`docker: true`, at least 1024 MB): Docker Engine with compose and
  buildx.
- **Templates.** Build one from a Dockerfile with
  `gregale sandbox template publish`, or start from your own OCI image.
- **Jobs.** Run commands in a fresh sandbox that closes itself, and keep the
  logs, files and outputs. See [Run a sandbox job](#run-a-sandbox-job).
- **Usage and stats.** `gregale sandbox session usage|stats <id>` shows
  measured running time, what it would cost, and live CPU, memory, network
  and disk.
- **Events.** Sessions publish `sandbox.ready`, `paused`, `resumed` and
  `ended` to account webhooks and the event bus.

## Run a sandbox job

A job starts a sandbox, runs your commands on your source and closes the
sandbox. You do not need to stay connected: read the state, logs and saved
files later by job ID.

```sh
gregale sandbox job run --source . --artifact test-results -- npm test
gregale sandbox job run --repo acme/api --ref main --detach -- npm test
gregale sandbox job list
gregale sandbox job logs <id>
gregale sandbox job cancel <id>
```

For more than one command, write a job file and run it with
`gregale sandbox job run --file sandbox-job.json`. Add `--check` to validate it
without starting anything:

```json
{
  "version": 1,
  "source": ".",
  "timeout_seconds": 300,
  "steps": [
    {"name": "install", "command": ["npm", "ci", "--cache", ".npm"]},
    {"name": "test", "command": ["npm", "test"]}
  ],
  "cache": [{"key": "npm-v1-${hashFiles(package-lock.json)}", "paths": [".npm"]}],
  "artifacts": ["coverage"],
  "output_file": "report.json",
  "concurrency": {"group": "service-tests", "policy": "queue"}
}
```

- **Steps.** Up to 16, in order, in one sandbox. Files carry over between
  steps; the working directory and exported variables do not.
- **Cache.** Later jobs with the same key start with the saved files.
- **Results.** Save up to 4 directories as artifacts. A JSON `output_file` of
  up to 16 KiB comes back as the job's `outputs`.
- **Queue.** Jobs in one `queue` group run one at a time, in order. A waiting
  job can be cancelled.
- **Secrets.** `gregale sandbox job secret set PROJECT/ENVIRONMENT/KEY
  --from-stdin` stores a credential that only sandbox jobs can use. Pass it with
  `--secret ENV=PROJECT/ENVIRONMENT/KEY`. The key that starts the job needs the
  `secrets:read` scope. Commands can print the value, so take care with logs.
- **Templates.** `--template NAME` runs the job in one of your sandbox
  templates.
- **Pipelines.** A stored workflow can run saved job definitions as stages and
  hand files and outputs from one to the next.

A job counts as one of your running sessions, and the limits and prices below
apply to it.

## Limits by plan

| | Hobby | Pro | Scale |
|---|---:|---:|---:|
| Sessions running at once (shared with agent runs) | 2 | 5 | 20 |
| Longest session lifetime | 1 h | 4 h | 24 h |
| Longest command | 5 min | 30 min | 60 min |
| Command output kept | 1 MiB | 4 MiB | 16 MiB |
| Ephemeral `/workspace` disk | 2 GB | 4 GB | 10 GB |
| Persistent sessions | 2 | 10 | 50 |
| Persistent session RAM | 2 GB | 8 GB | 16 GB |
| A persistent session pauses after it is idle | 5 min | 10 min | 30 min |
| Forks per request | 1 | 10 | 100 |
| Exposed ports per session | 2 | 5 | 10 |
| Browser actions per session | 200 | 500 | 500 |
| Saved browser profiles | 5 | 50 | 200 |
| Free sandbox storage (paused sessions) | 10 GiB | 50 GiB | 250 GiB |

The Free plan has no sandbox sessions. A request past a limit fails with an
error that names the limit, the value it saw and a docs link.

## Billing during the beta

`gregale sandbox session usage <id>` shows what a session used and cost.

- Running time is compute: the session's memory (256 MB floor, plus 8 MB),
  billed per running second against your plan's included GB-hours, then at
  $0.05 per GB-hour. It counts toward your spend cap.
- Paused and frozen time is free.
- Paused-session storage is measured but not billed yet. Once it is, storage
  beyond the free amount above costs $0.03 per GiB-month.

See [plans](plans.md#sandbox-running-time).

## Not in the beta yet

These are built but switched off. Ask us if you need one.

- The `code-interpreter` preset (Jupyter kernels behind `runCode` /
  `run_code`). Until it is on, run Python with commands and files.
- The `desktop` preset (Xfce, computer-use actions, noVNC live view) and the
  `ubuntu` preset.
- Public TCP ports (a raw TCP address on the edge, for Postgres or SSH).
  `gregale sandbox session port-forward` works.
- Checkpoints and named volumes.
- Static egress addresses. A session created with
  `network.static_egress: "shared"` (Hobby and up) leaves from a short,
  published list of addresses you can allowlist. `GET
  /v1/sandbox-egress-addresses` returns the list. It needs `web` or
  `registries` and does not combine with an egress proxy.
- Browser request rules (block, change or mock requests), form actions by
  selector, and structured extraction.

## Known rough edges

- Live stats can show a session's disk use from before its last write. A fix
  is merged and ships with the next release.
- The E2B clients refuse calls Gregale does not have yet, with
  `UnsupportedException` naming the call and what to use instead. Two
  examples: `beta_pause` on an ephemeral session, and MCP.
- A command without a terminal takes no input in the Agents SDK clients.
  Start it with `tty: true` to type into it.
- GPU workloads, Windows and custom kernels are out of scope.

## Tell us

Reply to your invite email with what you ran, what broke and what was
missing. Include the session id, which `gregale sandbox session list` shows.
`gregale sandbox session doctor <id>` checks a session's state, egress and
reachability, and its output helps us most.
