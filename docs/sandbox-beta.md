# Gregale sandboxes: beta guide

Sandboxes are in open beta on every plan, Free included. This guide shows
how to get going, what the beta includes, the limits per plan, and what is
still rough.
For the full reference, see [Move to Gregale sandboxes](sandbox-migration.md).
To call the API without a client, see [Plain HTTP](#plain-http).

A sandbox session is a Firecracker microVM with its own kernel, root inside
the guest, a `/workspace` disk and a network mode you choose. Your agent
runs commands, reads and writes files, serves ports and drives a browser in
it. A session freezes when it goes quiet and thaws on the next call, and
frozen time is free.

If your agent only needs to run one piece of code and read the answer, a
[code run](executions.md#run-or-sandbox) is simpler: there is no session to
create or close. Code runs need the Hobby, Pro or Scale plan.

## Get access

1. Every account has sandboxes: `gregale feature list` shows the `agents`
   capability as enabled. Starting a session needs a verified email
   address, so confirm yours first if you have not.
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
| An Agent Client Protocol client (TypeScript) | `@gregale/acp-sandbox` | `new ACPAgent(sandbox, "opencode acp", client)` |
| An Agent Client Protocol client (Python) | `acp-gregale` | `AsyncACPAgent(sandbox, "opencode acp", client)` |
| Harbor (Terminal-Bench) | `harbor-gregale` | `harbor run … --env harbor_gregale:GregaleEnvironment` |
| verifiers (RL environments) | `verifiers-gregale` | `import_path = "verifiers_gregale.GregaleBackend"` in the agent's runtime |
| Plain HTTP | none | [Plain HTTP](#plain-http) |

For the Claude Agent SDK, Vercel AI SDK, Pydantic AI, CrewAI or Google ADK, see
[Use a sandbox from your agent framework](sandbox-agent-frameworks.md).

Each package's README has a full example. Every client reads
`GREGALE_API_KEY`.

**Installing during the beta.** The packages are not on npm or PyPI yet.
Download them with the CLI, all at version `0.1.0-beta.2` (`0.1.0b2` for
Python). The CLI checks each file's checksum:

```sh
gregale sandbox sdk list
gregale sandbox sdk download --kind npm      # or --kind python, or file names
```

The framework packages need the E2B client at the same version, so
install them together in one command:

```sh
npm install ./gregale-sandbox-e2b-0.1.0-beta.2.tgz ./gregale-mastra-sandbox-0.1.0-beta.2.tgz
```

```sh
pip install ./gregale_sandbox_e2b-0.1.0b2-py3-none-any.whl ./openai_agents_gregale-0.1.0b2-py3-none-any.whl
```

`@gregale/agents-sandbox` stands alone and needs no E2B client file.
npm and pip fetch the framework itself (Mastra, Deep Agents, the Agents
SDK) from their public registries.

## Plain HTTP

Every client above calls the same API, and you can call it yourself. Create
and delete a session with your API key. Calls into the session (commands,
files) use the session's own `token`, which the create and the read return.

```sh
API=https://api.gregale.dev

# Create a session. The answer holds its id, its state and its token.
curl -s -X POST "$API/v1/sandboxes" \
  -H "Authorization: Bearer $GREGALE_API_KEY" -H 'Content-Type: application/json' \
  -d '{"preset":"codex","kind":"ephemeral"}'

# Read it until "state" is "ready" (a few seconds).
curl -s "$API/v1/sandboxes/$ID" -H "Authorization: Bearer $GREGALE_API_KEY"

# Run a command with the session token. It answers stdout, stderr and exit_code.
curl -s -X POST "$API/v1/sandboxes/$ID/exec" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"cmd":["uname","-a"]}'

# End the session.
curl -s -X DELETE "$API/v1/sandboxes/$ID" -H "Authorization: Bearer $GREGALE_API_KEY"
```

Errors are JSON problems with a stable `code`. A body with a field the API
does not know is refused, so check a field's spelling against
[Move to Gregale sandboxes](sandbox-migration.md), which names the other
calls (ports, pause and resume, forks, batch create).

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
  Paid plans can limit a port, or every port, to IP addresses you list
  ([how](sandbox-migration.md#limit-who-reaches-a-port-by-ip-address)).
- **Browser** (Hobby and up, `web` network, at least 1024 MB):
  - Chromium over CDP, and browser actions.
  - A live view you can watch or take over.
  - Saved profiles and recordings.
  - Network and console capture, PDFs.
- **Docker** (`docker: true`, at least 1024 MB): Docker Engine with compose and
  buildx.
- **Templates.** Build one from a Dockerfile with
  `gregale sandbox template publish`, [write the image in
  code](sandbox-images-in-code.md), or start from your own OCI image.
- **Jobs.** Run commands in a fresh sandbox that closes itself, and keep the
  logs, files and outputs. See [Run a sandbox job](#run-a-sandbox-job).
- **Usage and stats.** `gregale sandbox session usage|stats <id>` shows
  measured running time, its cost, and live CPU, memory, network
  and disk.
- **Names.** Name a session and get it back by name, or create it if it is
  gone. See [Name a session](sandbox-migration.md#name-a-session).
- **Events.** Sessions publish `sandbox.ready`, `paused`, `resumed`,
  `expiring` and `ended` to account webhooks and the event bus.

## Run a sandbox job

A job starts a sandbox, runs your commands on your source and closes the
sandbox. You do not need to stay connected: read the state, logs and saved
files later by job ID.

```sh
gregale sandbox job run --source . -- sh -c 'npm ci && npm test'
gregale sandbox job run --repo acme/api --ref main --detach -- sh -c 'npm ci && npm test'
gregale sandbox job list
gregale sandbox job logs <id>
gregale sandbox job cancel <id>
```

The sandbox starts with your source only, so install dependencies first. In a
Git repository `--source` leaves out ignored files such as `node_modules`.
`--repo` needs a repository connected through the Gregale GitHub App.

For more than one command, write a job file and run it with
`gregale sandbox job run --file sandbox-job.json`. Add `--check` to validate it
without starting anything:

```json
{
  "version": 1,
  "repository": "acme/api",
  "ref": "main",
  "timeout_seconds": 300,
  "steps": [
    {"name": "install", "command": ["npm", "ci", "--cache", ".npm"]},
    {"name": "test", "command": ["sh", "-c", "mkdir -p coverage && npm test && echo '{\"passed\":true}' > outputs.json"]}
  ],
  "cache": [{"key": "npm-v1-${hashFiles(package-lock.json)}", "paths": [".npm"]}],
  "artifacts": ["coverage"],
  "output_file": "outputs.json",
  "concurrency": {"group": "api-tests", "policy": "queue", "queue_timeout_seconds": 1800}
}
```

To run on a local directory, replace `repository` and `ref` with
`"source": "."`. With `--file`, only `--check`, `--detach`, `--out` and `--key`
work as flags; everything else goes in the file.

- **Steps.** Up to 16, in order, in one sandbox. Files carry over between
  steps; the working directory and exported variables do not.
- **Cache.** A later job starts with the saved files when its key, repository
  and ref (or template and Docker setting, if you use them) are the same. With
  a local `source`, any changed file makes a new cache.
- **Artifacts.** Save up to 4 directories. Each one must exist when the commands
  end, or the job fails. `gregale sandbox job artifact get <id> --out DIR`
  downloads the first; `gregale sandbox job get <id> --json` lists the others
  under `artifacts`, each with its snapshot ID.
- **Outputs.** `output_file` is a flat JSON object: up to 16 KiB and 64 string,
  number or boolean fields. The job returns them as `outputs`. A nested report
  is not accepted; save it in an artifact.
- **Queue.** Jobs in one `queue` group run one at a time, in order. A job that
  waits longer than `queue_timeout_seconds` (300 by default, 3600 at most) fails
  without running. You can cancel a waiting job.
- **Secrets.** Store a credential only sandbox jobs can use with `gregale sandbox
  job secret set PROJECT/ENVIRONMENT/KEY --from-stdin`. The project environment
  must exist, and the key you use must be account-wide with `secrets:write`.
  Pass the secret with `--secret ENV=PROJECT/ENVIRONMENT/KEY`, or in a job file
  with `"secrets": [{"env": "ENV", "reference": "PROJECT/ENVIRONMENT/KEY"}]`.
  Starting the job needs `secrets:read`. A job with secrets cannot use `cache`
  or `output_file`. Commands can print the value, so take care with logs.
- **Templates.** Run the job in one of your sandbox templates with
  `--template NAME`, or `"template": "NAME"` in a job file.
- **Pipelines.** A stored workflow can run saved job definitions as stages and
  hand files and outputs from one to the next.
- **GitHub.** On Hobby, Pro and Scale, a saved job can run on pull requests, pushes
  and a schedule, and report a GitHub Check. See [Run sandbox jobs on pull
  requests](sandbox-job-pull-requests.md).

A job counts as one of your running sessions, and the limits and prices below
apply to it.

## Limits by plan

| | Free | Hobby | Pro | Scale |
|---|---:|---:|---:|---:|
| Sessions running at once (shared with agent runs) | 1 | 5 | 20 | 50 |
| RAM of the running sessions together | 1 GB | 5 GB | 20 GB | 80 GB |
| Sessions waiting to start | 2 | 20 | 100 | 1000 |
| Session RAM | 1 GB | 1 GB | 2 GB | 4 GB |
| Longest session lifetime | 30 min | 1 h | 4 h | 24 h |
| Longest command | 5 min | 5 min | 30 min | 60 min |
| Command output kept | 1 MiB | 1 MiB | 4 MiB | 16 MiB |
| Ephemeral `/workspace` disk | 1 GB | 2 GB | 4 GB | 10 GB |
| Persistent sessions | — | 2 | 10 | 50 |
| Persistent session RAM | — | 2 GB | 8 GB | 16 GB |
| A persistent session pauses after it is idle | — | 5 min | 10 min | 30 min |
| Forks per request | — | 1 | 10 | 100 |
| Exposed ports per session | — | 2 | 5 | 10 |
| Browser actions per session | — | 200 | 500 | 500 |
| Saved browser profiles | — | 5 | 50 | 200 |
| Free sandbox storage (paused sessions) | — | 10 GiB | 50 GiB | 250 GiB |

A session past either running limit waits to start; with nothing running,
one session always starts, whatever its size.

`gregale sandbox session exec` waits for a command for 30 seconds unless you
pass `--timeout`, and for at most 60 seconds. Start anything longer with
`--background` and read its output with `gregale sandbox session logs`; the
"longest command" row is the limit for those. On a paused session `exec`
resumes it first and says so; `--no-resume` makes it fail instead.

A preview URL answers 503 with the code `sandbox_preview_timeout` when the
program behind the port takes longer than 60 seconds to start its response. Streams (server-sent events, WebSocket) are
not cut once they have started.

A session's lifetime counts from when it starts. One that waits to start is
given up after waiting that long, and ends with the outcome `lifetime`.

A Free session is a plain one: an ephemeral session from a Gregale preset,
with the package registries as its network. The browser, the desktop, `web`
network mode, Docker, brokered credentials, templates, your own images,
saved workspaces, checkpoints, volumes, persistent sessions and
[sandbox jobs](#run-a-sandbox-job) start on Hobby.
Starting a session needs a verified email address.

A Free session's running time counts against the plan's included
GB-hours, together with your apps. When the month's included GB-hours are
used up, the account is suspended until the next month or an upgrade: its
apps are parked and its sessions close with `allowance_exhausted`.

On any plan, a suspended account, an account on hold for review and an
account being deleted run no sandboxes. Ephemeral sessions close with
`account_suspended`, `account_abuse_hold` or `account_deleted`. Persistent
ones pause, which ends any call still running in them, and keep their disk,
so you can resume them once the account is
active again.

When a paid account reaches its [spend cap](billing.md#spend-cap), its
sandboxes stop within about a minute: ephemeral sessions close with
`spend_cap_reached`, and persistent ones pause after the call running in
them ends. New sessions, resumes and agent runs fail with
`402 admission_refused` until you raise the cap
(`gregale billing spend-cap <cents>`) or the next month starts.

A request past a limit fails with an error that names the limit, the value
it saw and a docs link.

## Billing during the beta

`gregale sandbox session usage <id>` shows what a session used and cost.

- Running time is compute: the session's memory (256 MB floor, plus 8 MB),
  billed per running second against your plan's included GB-hours, then at
  $0.05 per GB-hour. It counts toward your spend cap, and sessions stop
  when the cap is reached.
- Paused and frozen time is free.
- A hosted agent run's own VM is billed the same way, as sandbox running
  time. A session the run opens is billed as a session.
- Data a session sends to the internet counts toward your plan's monthly
  [egress](plans.md), together with your apps.
- Paused-session storage is measured but not billed yet. Once it is, storage
  beyond the free amount above costs $0.03 per GiB-month.

See [plans](plans.md#sandbox-running-time).

## Not in the beta yet

These are built but switched off. Write to us if you need one.

- The `code-interpreter` preset (Jupyter kernels behind `runCode` /
  `run_code`). Until it is on, run Python with commands and files.
- The `desktop` preset (Xfce, computer-use actions, noVNC live view) and the
  `ubuntu` preset.
- Public TCP ports (a raw TCP address on the edge, for Postgres or SSH).
  `gregale sandbox session port-forward` works.
- Checkpoints and named volumes.
- Named network policies. Save egress rules once with
  `gregale sandbox network policy set ci --allow github.com` and start web
  sessions on them with `--policy ci` (`network.policy` in the API). An edit
  reaches the running sessions within seconds, and a session's own rules can
  only narrow its policy. A policy cannot be deleted while a running session or
  a saved checkpoint uses it. Free has 1, Hobby 5, Pro 20 and Scale 100.
- Upload limits. `gregale sandbox session create --upload-limit 500MB`
  (`network.upload_limit_mb` in the API) is the most a web session may send to
  the internet. At the limit its internet access is cut at once; the session
  and its files stay, and `sandbox.upload_limit_reached` is sent. Raise the
  limit with `gregale sandbox session network update <id> --upload-limit 2GB`
  to open it again, or lift it with `none`. A named policy can hold a limit for
  every session on it, and the lower of the two counts. What a session has sent
  is `network.upload.sent_bytes`, up to a minute old. Downloads, private calls
  and replies on your session's own public ports do not count.
- Refused connection events. `sandbox.connections_refused` is sent when a web
  session is refused 20 connections in 10 minutes, at most once an hour for
  each session. `gregale sandbox network alerts set --refusals 50` changes the
  number and `off` stops it. An [alert rule](alerts.md#sandbox-refusal-alerts)
  on `sandbox_refused_connections` counts all sessions together.
- Static egress addresses. A session created with
  `network.static_egress: "shared"` (Hobby and up) leaves from a short,
  published list of addresses you can allowlist. `GET
  /v1/sandbox-egress-addresses` returns the list. It needs `web` or
  `registries` and does not combine with an egress proxy. In the CLI:
  `gregale sandbox egress address list` and
  `gregale sandbox session create --static-egress shared`. Allow the
  `shared` (IPv4) and `shared6` (IPv6) addresses.
- [Private calls](sandbox-private-calls.md) from a session to your internal
  apps, and between the sessions of a group.
- [OpenTelemetry export](sandbox-telemetry.md) of sandbox metrics and events to
  your own endpoint (Hobby and up).
- Browser request rules (block, change or mock requests), form actions by
  selector, and structured extraction.

## Known rough edges

- The E2B clients refuse calls Gregale does not have yet, with
  `UnsupportedException` naming the call and what to use instead. Two
  examples: `beta_pause` on an ephemeral session, and MCP.
- A command without a terminal takes no input in the Agents SDK clients.
  Start it with `tty: true` to type into it.
- GPU workloads, Windows and custom kernels are out of scope.

## Tell us

Write to support@gregale.dev with what you ran, what broke and what was
missing. Include the session id, which `gregale sandbox session list` shows.
`gregale sandbox session doctor <id>` checks a session's state, egress and
reachability, and its output helps us most.
