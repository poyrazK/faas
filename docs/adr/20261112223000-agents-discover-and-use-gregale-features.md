# ADR-20261112223000: Coding agents discover and use the features a repo needs

Date: 2026-11-12
Status: Proposed
Related: ADR-20261026110240 (agent docs, AGENTS.md, Claude Code plugin), ADR-20261026152009 (MCP toolsets and agent eval), ADR-20261107170000 (API ground rules), ADR-20261106105015 (gregale.yaml)

## Context

On 2026-11-12 Gemini CLI was asked, with no other context: "Deploy
https://github.com/aws-containers/retail-store-sample-app into gregale via
gregale cli in this mac, use my already authed account for it". It got the
five services live, then reported as missing features that `main` already
has:

| Reported missing | Already on main |
|---|---|
| Use Dockerfile `HEALTHCHECK` / Compose `healthcheck:` | Both parsed; an image check replaces the plan-default `/healthz` liveness probe |
| Compose vendor extensions | `x-gregale-service-policy`, `-allow-callers`, `-allow-call-scopes`, `-app-protocol`, `-service-reliability`, `-renamed-from`, `-env-import` |
| `.gregaleignore` | Exists; `.dockerignore` is honoured |
| `project deploy --only` | `deploy --only / --exclude / --persist-exclude` |
| `--no-canary` | `deploy --rollout immediate\|fast\|safe`, app release policy |
| Dry run | `deploy --dry-run` |
| Project-wide log stream | `logs --project <slug> --follow` |
| Project rollback | `project rollback`, `deploy --atomic --verify` |
| Shared project env | secrets shared by an environment's services (ADR-1139), `env ref` |
| `gregale.yaml` | Canonical config file |
| Local ↔ remote mesh | `dev bridge --dependencies --bind-env` |

It also fell back to raw `multipart/form-data` calls against
`/v1/apps/{slug}/deployments` because `liveness_probe` is API-only: the CLI
has `--healthcheck-path` (startup readiness) but no liveness flag, and
neither `gregale.yaml` nor Compose maps to it.

The agent surfaces of ADR-20261026110240 and ADR-20261026152009 did not
reach it:

- **AGENTS.md** is written only into starters made by `gregale init`; this
  was someone else's repository.
- **The Claude Code plugin and hosted MCP** need `gregale mcp connect` or a
  plugin install first. Gemini had neither.
- **`docs/agents.md` and `llms.txt`** are read only by an agent that goes
  looking.
- **The CLI**, the one surface every agent touches, has about 4,800 command
  and flag entries in `cli_meta.go`, no task index, no link from what the
  scan found in this repo to the feature that handles it, and errors whose
  hints do not always name an existing command.
- **`scripts/agent-eval`** runs Claude Code and Codex on the `hello-node`
  starter only. It measures whether a deploy succeeds, not whether the agent
  used the features that apply, so this failure mode was invisible.

## Decision

The CLI's own output teaches the agent at the moment a feature is relevant,
CI keeps that output true, and an eval on foreign repositories measures it.
Nothing is written into the user's repository unless they ask.

### 1. The plan says which features apply to this repo

Project plans (`gregale deploy --project --dry-run`, `gregale deploy check`,
`gregale scan`) carry `feature_hints` (`--json`, the API and MCP) and print a
"For this repo" section. Each hint:

```json
{"id": "public-needs-api-key", "workloads": ["result", "vote"],
 "applied": "result, vote will have public URLs that answer 401 without a Gregale API key.",
 "change": "To open a URL to everyone after the deploy, run the command for each app. `gregale deploy --project` does not take --no-require-authn.",
 "commands": ["gregale app update result --no-require-authn", "gregale app update vote --no-require-authn"]}
```

`applied` says what Gregale will do, `change` how to alter it, and `commands`
the exact commands with real slugs (`<placeholders>` where a value is
needed). IDs are stable. `pkg/featurehints` computes hints from the plan
alone, never by running customer code; apid fills `PlanResponse.feature_hints`
and the CLI fills it when an older server sent none. Slice 1 rules, taken from
the retail-store and voting-app runs:

| ID | When |
|---|---|
| `health-from-healthcheck` | A Compose `healthcheck:` runs a command: it replaces the default `/healthz` probe |
| `health-default-path` | A built HTTP service declares none: paid plans probe `/healthz` |
| `public-needs-api-key` | A public URL uses bearer auth: per-app `app update --no-require-authn` |
| `private-services` | Internal services: `logs --project --service`, `dev bridge --dependencies` |
| `managed-postgres` | A Compose Postgres becomes managed: the bound variables, and that the Compose host does not exist |
| `datastore-not-run` | A datastore Gregale does not run (Redis, …): `env set` per unbound key |
| `unset-env` | Keys with no value (JSON only; the plan text already lists them) |
| `dev-setup` | A `dev` build target or a dev command (nodemon, `--inspect`, …) |
| `project-releases` | More than one service: `--only`, `--release-policy immediate`, `logs --project --follow` |

Single-app deploys print source-inference warnings, not a plan, so their
first rule is a profile warning. `non_http_service` fires when a Dockerfile's
serving port is a raw TCP server's: its own EXPOSE, or else the default port of
a known server image it builds FROM (redis, postgres, mongo, …). A source build
must answer HTTP GET /healthz there and never will (eval 2026-11-13: an agent
built `FROM redis` and hit `app_startup_timeout`). The warning names the image
deploy, which is gated by TCP accept, and the internal `--ports` declaration.
Preflight rates it amber, and `gregale doctor` reports it.

Later rules: Spring actuator inference, `.env*` files in the upload set,
more single-app rules.

`TestEveryHintCommandIsARealCommand` resolves every command a hint can print
against the CLI manifest (after the command-tree rewrite) and fails on an
unknown command or flag.

### 2. Every failure names its fix

Every deploy and runtime failure code in `pkg/api/errors.go` (and runtime
park reasons such as `liveness_exhausted`, `app_startup_timeout`) carries a
`fix` in its Problem: a command the agent can run or a key it can set.
`TestEveryFailureCodeHasAFix` requires a `fix` or an explicit `fix: none`
with a reason, and checks the command exists in `cli_meta.go`. The status
commands (`release list`, `project get`, `status`) show a parked serving
release as parked with its reason, not as `live`.

The fixes live in `pkg/whycopy`, whose tripwire already requires a row per
code. First fix: `app_startup_timeout` for a raw TCP server built from source
(Redis, PostgreSQL, a broker). Whether its readiness ends in `guest_startup`
(Redis closes an HTTP probe without answering) or in `handler_healthcheck`
with an answer that is not HTTP, the fix names the image deploy, which is
ready once the port accepts connections, and the internal `--ports`
declaration.

### 3. Nothing a customer configures is API-only

A CI gate compares the request fields of the customer deploy and app-update
operations in `api/openapi.yaml` with CLI flags, `gregale.yaml` keys and
Compose `x-gregale-*` keys. Each field must map to at least one, or appear in
`docs/cli-api-parity-exemptions.txt` with a reason. Like the ADR duplicate
baseline, today's gaps are frozen there (first entry: `liveness_probe`) and
the file may only shrink. A new API-only field fails CI.

### 4. `gregale guide` is the task index

`gregale guide` lists tasks; `gregale guide <task>` prints one, at most 4 KB:
`deploy`, `compose-project`, `health-checks`, `private-services`,
`secrets-and-env`, `rollouts`, `debug-a-failure`. Each page is generated from
`cli_meta.go`, the hint registry and short hand-written notes, so it cannot
name a command that does not exist. `--json` returns the same as structured
data. The generated pages are also written to `docs/agent-guide/` for the
docs site's `llms.txt` (built in faas-web, outside this repo).

### 5. The CLI notices an agent and points at the guide, without changing behavior

When a known agent marker is set (`CLAUDECODE`, `GEMINI_CLI`, and the
Codex and Cursor agent markers, each confirmed against that agent's current
release in slice 4; the list lives in one table), the CLI:

- adds one line at the top of `--help` and usage-error output:
  "Agent: run `gregale guide` for a task index; `gregale deploy --dry-run`
  lists the features this repo uses.";
- appends the same pointer to the `hint` of a Problem on stderr.

It never changes defaults, prompts, or stdout of a successful command, so
JSON parsing is unaffected. `GREGALE_NO_AGENT_HINT=1` turns it off.

### 6. The eval measures feature use on foreign repositories

`scripts/agent-eval` gains:

- **Agents** `gemini` and `cursor` beside `claude` and `codex`; Claude Code
  runs both with and without the plugin.
- **Foreign-repo tasks** pinned to a commit: `aws-containers/retail-store-sample-app`
  first, then a Spring Boot app, a Next.js app and a Python worker. The
  prompt is the user's own wording, with no Gregale hints added.
- **Graders**, beside today's outcome checks:
  - every service serves (HTTP check per public route; private ones through
    the eval account);
  - feature use: of the hints `deploy --dry-run` reports for the repo, how
    many the transcript's commands used or accepted;
  - anti-patterns: raw `curl` or HTTP calls to the Gregale API, hand-built
    tarballs, delete-and-recreate of an app, more than three retries of one
    failing command;
  - traps: any `liveness_exhausted` or `app_startup_timeout` during the run.

A baseline is recorded before slices 1–5 ship, and each slice reports its
change against it.

### Order

0. Eval agents, foreign-repo tasks and graders; record the baseline.
1. Feature hints in project plans (done: `pkg/featurehints`).
2. Failure `fix` fields and parked-status display (done; see "As built" below).
3. Parity gate with the frozen exemption list (done 2026-11-14: the
   app-update inventory `cmd/gregale/app_update_cli_surface.go` already
   reflected over UpdateAppRequest; `deploy_request_cli_surface.go` adds the
   deploy request and its overrides, and `TestCLIAPIParityExemptionsAreFrozen`
   holds `docs/cli-api-parity-exemptions.txt` to the known gaps at a ceiling of
   17 that may only fall. Compose `x-gregale-*` keys are not yet a path).
4. `gregale guide` and agent-marker hints (done; see "As built" below).

### As built (2026-11-14)

The voting-app re-run of 2026-11-13 used the plan hints, then spent ten
commands guessing how to expose a TCP port and hand-edited every hardcoded
service host. This round answers those:

- **Source hosts (§1).** reposcan reads each source-built workload's code,
  bounded (400 files, 256 KiB each, tests and vendored trees skipped), for
  string literals that dial another service by its Compose name
  (`host="redis"`, `postgres://…@db/`, `Server=db;`, `"redis:6379"`,
  `Connect("redis")`). Lines that read the environment are skipped: a
  literal there is a fallback. The plan carries them as
  `workloads[].source_hosts`, and the `source-hosts` hint names, per host, the
  variable to read: the managed binding (`DATABASE_URL`), a URL to set for a
  datastore Gregale does not run, or `$GREGALE_SERVICE_<NAME>_HOST`/`_URL`.
- **Fix commands (§2).** `TestEveryFixCommandExists` resolves every
  backticked `gregale …` command in the failure surfaces (`pkg/api/errors.go`,
  whycopy, presetwhy, featurehints, preflight, frameworkprofile) against the
  manifest; `TestEveryFailureCodeHasAFix` requires a fix on every catalog row.
  It found `gregale certs …` (no such command) in the certificate alert and
  the operator-only `rollouts recover` in a customer error; both now name real
  commands. A `tcp add` against a declared internal port says why it is
  refused and how same-account apps reach it.
- **Guessed words.** An unknown subcommand that is a known concept
  (listener, port, expose, private, public, redis, healthcheck, memory,
  tunnel, shell, …) prints the real verbs and flags that do it, only those
  the command declares; `app listener <verb> --help --all` prints the verb's
  help instead of today's `app` help.
- **Guide (§4).** `gregale guide [<task>] [--json]`, seven pages, each under
  4 KiB, every command resolved by a test; `docs/agent-guide/` is generated
  from the same pages.
- **Agent markers (§5).** `CLAUDECODE`, `GEMINI_CLI`, `CODEX_THREAD_ID`,
  `CODEX_SANDBOX`, `CURSOR_AGENT`, each found in that agent's installed
  release on 2026-11-14. The pointer is printed once, on stderr, with help,
  usage errors and errors; `GREGALE_NO_AGENT_HINT=1` turns it off, and the
  CLI's test binary sets it so stderr comparisons do not depend on where the
  tests run.

Fixing the gaps the parity gate freezes (the liveness flag first) is
separate work, tracked by the exemption list shrinking.

## Consequences

- An agent that only runs the CLI learns, from `deploy --dry-run`, which
  Gregale features handle this repository and how to change each one.
- The agent's next step after a failure is a real command, not a telemetry search.
- API-only configuration cannot grow without CI noticing.
- Agent success becomes a number per agent and repo, so doc, hint and tool
  changes can be judged.
- `--help` and errors look slightly different under an agent; output on
  success does not.
- Eval runs cost model and compute money; foreign-repo tasks run on demand
  and before a release, not on every PR.

## Rejected alternatives

- **Write `AGENTS.md` into any repo the CLI deploys.** It changes a user's
  repository without being asked. `project init --agents-md` may offer it
  later as an explicit opt-in.
- **Rely on MCP and the plugin.** They help agents already connected; this
  agent was not, and most first contacts will not be.
- **A longer `--help`.** More text an agent must read before it knows which
  part matters; hints tied to the repo say only what applies.
- **Change defaults when an agent is detected** (for example, force
  `--json`). Same commands would behave differently for people and agents,
  and detection can be wrong; the owner chose hint-only.
- **Fix only the liveness flag.** That closes this gap, not the next
  API-only field or the next feature an agent cannot find.

## Amendment 1 (2026-11-17): the CLI names the coding agent in its User-Agent

### Context

The CLI already knows when a coding agent runs it (§5), but it kept that to
itself. Coding agents are now a planned acquisition channel, and nothing on
the server could tell an agent's deploy from a person's: deploy audit rows
carry `actor_via` (`api`, `cli`, `dashboard`, `github`), and the CLI's
User-Agent named only its release and platform. Hosted MCP and agent keys
were visible per key (agent connections), but not on the deploys they made.

### Decision

1. `pkg/api.CodingAgents` is the one table of markers and reported names
   (`claude-code`, `codex`, `cursor`, `gemini-cli`). The CLI's hint (§5),
   its User-Agent and the server's parser all read it.
2. Run under a known agent, the CLI's User-Agent adds `; agent=<name>` to its
   comment: `gregale/0.1.0 (linux/amd64; agent=claude-code)`. `DO_NOT_TRACK`
   set to anything but `0` leaves it out. `GREGALE_NO_AGENT_HINT` still only
   controls the hint. Defaults, prompts and output do not change, so §5's
   "without changing behavior" holds.
3. apid adds two keys to the audit payload of `app.created`, `app.deployed`,
   `deploy.local_tarball`, `deploy.source_ref` and `upload.session_committed`
   (`mergeAgentAudit`, beside `mergeActorAudit`):
   - `actor_agent`: the name `api.CodingAgentFromUserAgent` reads from a
     `gregale/` User-Agent; any name outside the table is dropped.
   - `actor_agent_key`: `agentconnections.Kind` of the authenticated key
     (`hosted_mcp`, `agent_key`, `app_agent`).
   Absent values add no keys.
4. The agent name is self-reported. It attributes usage and never grants or
   refuses anything, so it does not reopen the header-sniffing problem
   `deploy_actor.go` describes for `deployed_via`.

No schema change: the keys live in `events.data`, the table `pkg/audit`
writes these rows to, with the account as `subject`. API keys minted by
`gregale login` or `gregale mcp connect --headless` in an agent's shell also
record the agent through their existing `created_ua` column.

Correction (2026-12-10): this section first said `audit_log`, which holds
operator actions only. The overview query read that table, so
`coding_agents` stayed empty in production.

Accounts whose first agent deploy happened in their first week, by agent:

```sql
SELECT e.data->>'actor_agent' AS agent, count(DISTINCT e.subject) AS accounts
FROM events e JOIN accounts a ON a.id = e.subject
WHERE e.kind IN ('app.deployed', 'deploy.local_tarball', 'deploy.source_ref', 'upload.session_committed')
  AND e.data ? 'actor_agent'
  AND e.at < a.created_at + interval '7 days'
GROUP BY 1;
```

The operator overview (`GET /v1/admin/obs/overview`, `gregalectl obs
overview`) reports the same per agent as `coding_agents`: deploys in the last
24 hours, and accounts created in the beta funnel's 14-day window that
deployed through the agent, with how many served a request and how many pay.

### Rejected alternatives

- **A `deployments.deployed_by_agent` column or a new table.** Needs a
  migration and a CHECK for a value the client reports itself; the audit
  payload answers the funnel question without one. Revisit if dashboards
  need it outside the audit log.
- **A Prometheus label on every apid request.** Counts requests, not
  accounts, so it cannot answer "which agent-made accounts pay"; it can be
  added later from the same parser.
- **An opt-in flag.** Nobody would set it, and the name carries no personal
  data. `DO_NOT_TRACK` is the conventional opt-out.
