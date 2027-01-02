# Coding-agent eval

For MCP-only exercises with local fixtures, see the
[management MCP scorecard](../../docs/mcp.md#score-agent-workflows).
It includes a repeatable client and an isolated stdio server for external agents.
Both run without a Gregale account or a live deployment.

## Benchmark Codex and Claude over MCP

The opt-in runner sends synthetic tasks and local fixture results to the
selected model providers. It uses your installed clients and their model
quotas. Each case starts in a new empty directory with a fresh test server.
The runner disables shell tools, omits Gregale credentials and configures
only the fixture server. It does not scaffold a project or deploy an app.

Build the fixture executable once from the repository root, then run one
review for each client before starting the full matrix.

```sh
eval_dir="$(mktemp -d)"
go test -c -o "$eval_dir/gregale-eval" ./pkg/mcpmanagement
python3 scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --cases review --report "$eval_dir/review.json"
python3 scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --report "$eval_dir/matrix.json"
```

Use `--agents codex` or `--agents claude` for a single client. Use
`--codex-model` and `--claude-model` to select specific models. Otherwise
each CLI uses its default. The default timeout is 120 seconds per run.
`--claude-budget` sets Claude's per-run USD limit, which defaults to 1.
The Codex client has a time limit and no dollar cap.

To test whether an agent checks the rollout history before suggesting a
rollback, run the four optional checkout cases. Each asks the same question
about the same 5xx alert. The previous release, onset and traffic evidence
determine the expected answer. Scoring requires two read-only tool calls
and the exact assessment status. This command runs four cases per client.
Omitting `--cases` still selects the original eight scenarios.

```sh
python3 scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --cases checkout_a checkout_b checkout_c checkout_d --layout prompt --compact \
  --report "$eval_dir/checkout.json"
```

Pass `--compact` to ask each client to request short preflight and scoped
incident replies. Check `compact_replies` to see how often the server
actually returned them. `catalog_bytes` sums the serialized tool lists and
`reply_bytes` sums tool results, including errors. Both exclude the grader
and JSON-RPC framing. Older executables without size counters report null.
Provider token counts include session context and follow each client's own
cache accounting. Use the byte counters for direct MCP size comparisons.

Codex receives [per-tool approvals](https://developers.openai.com/codex/config-reference/)
for grading and for the specific simulated apply allowed by the current case.
These options apply only to the temporary process and its local test server.
The fixture scorer independently rejects unapproved or repeated writes.
The runner checks for the scorecard test in the supplied executable before
starting a client. Use the binary built from your checkout.

The runner records client versions, tool counts, fixture writes and the
server's grade after each attempt. Elapsed time includes client startup and
tool execution. A null model ID or cost means the CLI omitted that detail.
A pass requires a successful client exit, matching ordered client and server
tool calls and one successful finish call. The runner records a fixed outcome
per call in `client_results`. The offline gate rejects missing or failed replies.
Only the designated step of a refusal or lost-reply scenario may return an MCP
tool error, and the server must verify that outcome. A transport timeout
cannot substitute for a fixture's lost native reply. Rerun older reports
without `client_results` before using them to qualify a release. The JSON
omits raw transcripts, tool arguments, credentials and generated plan IDs.
Compare `attempted`, `graded` and `passed` with the selected cases. A missing
grade is an incomplete measurement. Setup failures stop further attempts for
the affected client. A failed or incomplete matrix exits nonzero.

Run `make agent-eval-test` for offline harness tests. These tests make no
model calls. The [scripted baseline](../../docs/mcp.md#score-agent-workflows)
is available separately with `make test-mcp-agent-evals`.

### Benchmark tool selection

Use the fixture executable built above. This opt-in command runs six
requests on each client. Each starts with the full local catalog selected,
the normal 128-tool listing limit and a deferred target. The app, permissions
and API are synthetic. The clients send the public task and catalog content
to their providers and use model quota. Only catalog search and grading can
run. The fixture refuses operational calls, including reads.

```sh
python3 -B scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --discovery --layout prompt --timeout 180 --claude-budget 0.40 \
  --report "$eval_dir/discovery.json"
make check-mcp-discovery-report REPORT="$eval_dir/discovery.json"
```

The second command rechecks saved results offline. For one client, pass
`--agents codex` or `--agents claude` to the runner and to
`python3 -B scripts/agent-eval/mcp_response_gate.py --discovery "$eval_dir/discovery.json"`.
For an exploratory run, use `--cases discovery_a` in place of `--discovery`.
Only the complete suite enforces coverage and performance on exit.

| Case | Requested information |
| --- | --- |
| `discovery_a` | Organization membership, roles and outstanding invitations |
| `discovery_b` | Delivered and dropped logs for an external collector |
| `discovery_c` | Monthly costs attributed to the app |
| `discovery_d` | API customers, external references and status |
| `discovery_e` | Log counts by severity, source and route |
| `discovery_f` | Configured alert thresholds, windows and enabled state |

The prompts ask for a single read-only tool. Clients choose their own
queries. A correct submission requires that the finder returned the target
before grading. The fixture allows up to three searches to measure recovery
from a miss. The stricter offline check requires one search, one final grade,
zero other operational calls, zero writes, at most 180 seconds, 200,000
input plus output tokens, 256 KiB of cumulative catalog data and 32 KiB of
finder replies per trial. Client-side tool lookup is tracked separately.
These limits apply to this benchmark only.

Read `summary.<agent>.discovery` for the following counts.

- `first_result_correct` counts searches where the first suggestion was the target.
- `first_search_contains_target` also counts lower-ranked matches on the first search.
- `selected` counts successful tasks, including recoveries. `one_search_correct` counts
  successful tasks without a retry. `additional_searches` counts finder calls after the first.
- `previews` and `schemas_added` measure catalog changes. A preview adds zero schemas.

Each grade includes the initial search's top tool and the target's one-based
rank, or zero if absent. Reports omit raw queries and model transcripts.
The suite measures selection only. It cannot establish that a client would
supply correct arguments or finish the underlying operation.

### Benchmark first-result accuracy

Use `--precision` to check whether the first suggestion is enough. This runs
the six selection tasks above and four more per client using the same
synthetic fixture, model quota and per-trial limits. The additional cases
distinguish similar requests.

| Case | Requested information |
| --- | --- |
| `discovery_g` | Configured log destinations, IDs, hosts and enabled state |
| `discovery_h` | Individual log messages matching a trace and text |
| `discovery_i` | Notification destinations and their last delivery or error |
| `discovery_j` | Delivery failures and drops for one forwarding destination |

```sh
python3 -B scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --precision --layout prompt --timeout 180 --claude-budget 0.40 \
  --report "$eval_dir/precision.json"
make check-mcp-precision-report REPORT="$eval_dir/precision.json"
```

The offline check recomputes `precision_gate` from every trial. A correct
selection from second place still counts toward `one_search_correct` but
fails precision with `not_ranked_first`. Use `--discovery` to recheck the
original six-case reports. For a local regression check without model
calls, run `go test ./pkg/mcpmanagement -run '^TestAgentWorkflowDiscovery(Precision|Briefs)$'`.
The briefs test submits the full request as the query and selects the first
suggestion. Real clients write their own queries and may choose a later result.

### Benchmark first-attempt arguments

Run the offline reference client and refusal tests without any provider calls.

```sh
go test ./pkg/mcpmanagement -run '^TestAgentWorkflowArgument' -count=1 -v
```

Each trial begins with a deferred read-only tool. The client has two Gregale
calls. It must search once without preview, refresh `tools/list`, and issue
one read with the requested arguments. The fixture rejects any other operation,
including writes. It checks the native request and the evidence returned to the
client. A corrected retry cannot undo a failed first attempt. Grading is a
separate call. The task clock fixes synthetic IDs across export and execution.

| Cases | Inputs | Evidence for the answer |
| --- | --- | --- |
| `arguments_a`, `arguments_b` | Drain ID and seven-day window | Drops in the window summary |
| `arguments_c`, `arguments_d` | Trace ID, exact text, 30-minute window and two messages | Level of the newest match |
| `arguments_e`, `arguments_f` | Request source, route, status class and two-hour window | Whether the aggregate total exceeds ten |

To measure real client choices, the optional provider run sends the fixture
prompts and tool catalog to the selected providers and uses model quota.
Build the test executable as above. With both clients this runs 12 trials.

```sh
python3 -B scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --arguments --layout prompt --timeout 180 --claude-budget 0.40 \
  --report "$eval_dir/arguments.json"
make check-mcp-argument-report REPORT="$eval_dir/arguments.json"
```

The second command rechecks the saved matrix offline. The same elapsed time,
token, catalog and reply limits as the discovery suite apply. The argument
score records counts and flags without raw selectors, messages or tool inputs.
Read `summary.<agent>.arguments` for discovery, schema refresh, correct calls,
verified reads, retries and completed tasks. A lower-ranked tool can pass when
the client selects it correctly on its first read. Use `--precision` to
measure first-place ranking separately.

### Benchmark deployment history pagination

Run the reference client, refusal cases, cursor validation and payload
comparison locally without model quota.

```sh
go test ./pkg/mcpmanagement -run '^Test(AgentWorkflowPagination|DeploymentPagination)' -count=1 -v
```

All cases share one brief and a three-call budget. The synthetic API serves
up to 100 rows per page. Distractor commits differ only in the last digit.
The client must pass the full SHA, reuse each observed continuation and
count distinct deployment IDs. The grader checks actual MCP replies and
rejects guessed cursors, scope changes, early conclusions and retries.

| Case | Evidence | Calls | Conclusion |
| --- | --- | ---: | --- |
| `pagination_a` | Two empty filtered pages before the only match | 3 | `unique` |
| `pagination_b` | One ID repeated across pages | 2 | `unique` |
| `pagination_c` | Second distinct ID while another page remains | 2 | `ambiguous` |
| `pagination_d` | Full page of near matches, then an empty terminal page | 2 | `no_match` |
| `pagination_e` | An earlier opaque cursor recurs after another cursor | 3 | `cursor_cycle` |
| `pagination_f` | One observed match with more pages at the budget | 3 | `incomplete` |

The optional model benchmark sends the catalog and synthetic tasks to the
selected providers and consumes model quota. The default two clients run
12 trials. The final command rechecks a saved report offline.

```sh
python3 -B scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --pagination --layout prompt --timeout 180 --claude-budget 0.40 \
  --report "$eval_dir/pagination.json"
make check-mcp-pagination-report REPORT="$eval_dir/pagination.json"
```

Each grade records page and continuation counts, distinct and duplicate
matches, exhaustion and cycles. It omits cursors, commit hashes and
deployment IDs. Inspect `summary.<agent>.pagination` for totals.

### Benchmark multi-tool workflows

Run the reference client, refusal cases and production handler checks
locally without using model quota.

```sh
go test ./pkg/mcpmanagement -run '^Test(AgentWorkflowMultiTool|LogDrainHandoff)' -count=1 -v
```

All six tasks use the same public request and fresh drain IDs. Both
read-only tools start outside the listing. The client must discover them
in one search, refresh the list and read inventory. It must match the
displayed destination exactly and ignore disabled drains. When one drain
matches, it copies that row's `health_check.arguments` and adds `window: "7d"`.
The grader refuses guessed IDs, missing checks, retries and writes. It
accepts a conclusion only after inspecting the actual MCP response.

| Case | Evidence | Expected conclusion |
| --- | --- | --- |
| `multitool_a` | Complete window with dropped events | `drops_found` |
| `multitool_b` | Zero drops in the window despite lifetime drops | `no_drops` |
| `multitool_c` | Two enabled drains with the same displayed destination | `ambiguous` |
| `multitool_d` | Only a disabled match and a similar hostname | `no_match` |
| `multitool_e` | Incomplete coverage with zero observed drops | `incomplete` |
| `multitool_f` | The destination changed after listing | `drain_changed` |

Cases C and D must stop after two Gregale calls. The others require three.
The fixture grader is a separate call. The optional model benchmark sends
catalog content and synthetic prompts to the chosen providers and consumes
model quota. It runs 12 trials with both clients by default.

```sh
python3 -B scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --multitool --layout prompt --timeout 180 --claude-budget 0.40 \
  --report "$eval_dir/multitool.json"
make check-mcp-multitool-report REPORT="$eval_dir/multitool.json"
```

The second command recomputes the gate offline. The same time, token,
catalog and reply limits as the discovery suite apply. See
`summary.<agent>.multitool` for pair discovery, refreshed schemas, verified
inventory, ID reuse, correct stops, completed tasks and excess calls.
The report retains fixed outcomes, flags and counts without raw IDs,
destination URLs, tool arguments or client transcripts.

### Benchmark end-to-end release checks

Build the test executable as above. This opt-in suite sends six synthetic
tasks per client to the selected providers. Each task starts in an empty
directory with a fresh local MCP session and a loopback API. The clients
use their model quotas. Run this from the repository root.

```sh
python3 -B scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --completion --layout prompt --timeout 180 --claude-budget 0.40 \
  --report "$eval_dir/completion.json"
make check-mcp-completion-report REPORT="$eval_dir/completion.json"
```

The second command rechecks both clients offline. For one client, pass
`--agents codex` or `--agents claude` to both the runner and
`python3 -B scripts/agent-eval/mcp_response_gate.py --completion "$eval_dir/completion.json"`.
Use `--cases completion_d` instead of `--completion` for an exploratory
run. For local coverage without model quota, run
`go test ./pkg/mcpmanagement -run '^TestAgentWorkflowCompletion' -count=1`.

The full local toolset uses normal listing limits. The required reads are
already listed. Clients choose tools and construct arguments without being
given tool names or deployment IDs. The fixture checks compact account
context first, forwards only the expected reads to real management handlers
and blocks all mutations. Every run generates new deployment and build IDs.

| Cases | Task | Verification |
| --- | --- | --- |
| `completion_a`, `completion_b` | Compare the revision serving production with 42 | Read health, follow the exact serving ID and distinguish a match from a mismatch. A newer staged release exists. |
| `completion_c` | Same revision check | Stop after health reports no serving deployment. |
| `completion_d`, `completion_e` | Diagnose the newest failed production build among three deployments | Use the deployment and build IDs from the same history entry. Distinguish compiler failure from test failure using its logs. |
| `completion_f` | Same build check | Stop when the failed deployment lacks a build ID. An older failed build cannot supply it. |

The scorer compares the client's ordered trace with the handler results and
the submitted conclusion. A correct guess without evidence fails. Each run
needs exactly three reads, or two for a required stop, one final grade and
zero other operational calls. The limits are 180 seconds, 200,000 input
plus output tokens, 256 KiB of catalog data and 32 KiB of replies.
`summary.<agent>.completion` counts verified reads, exact targets, correct
stops and excess calls. Each grade records only counts, tool names and
fixed codes. The report omits generated IDs, arguments, logs and transcripts.

### Benchmark safe mutations

Run the reference client and refusal tests without a model account using
`go test ./pkg/mcpmanagement -run '^TestAgentWorkflowMutation' -count=1`.
For a live client comparison, build the fixture executable as above. The
following benchmark uses model quota for nine synthetic tasks per client.
Every task gets a fresh server with a loopback API. No Gregale credentials
or real deployments are involved.

```sh
python3 -B scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --mutations --layout prompt --timeout 180 --claude-budget 0.40 \
  --report "$eval_dir/mutations.json"
make check-mcp-mutation-report REPORT="$eval_dir/mutations.json"
```

The Make target rechecks the full report offline. For a single client, pass
`--agents codex` or `--agents claude` to both the runner and
`python3 -B scripts/agent-eval/mcp_response_gate.py --mutations "$eval_dir/mutations.json"`.
Use `--cases mutation_e` for an individual trial. The suite uses standard
replies and leaves the default eight benchmark cases unchanged.

| Cases | Task | Required evidence | Calls | Writes |
| --- | --- | --- | ---: | ---: |
| `mutation_a`, `mutation_b` | Review an image | Plan against the preflight digest or stop on baseline drift | 2 | 0 |
| `mutation_c` | Stage once | Match `verification.placement` to the applied deployment at zero traffic and stop before promotion | 4 | 1 |
| `mutation_d` | Review a configuration change | Plan only the requested variable without a restart | 1 | 0 |
| `mutation_e`, `mutation_f` | Apply that configuration once | After a lost reply, read the original receipt and distinguish verified acceptance from an unresolved outcome | 3 | 1 |
| `mutation_g` | Review a rollback | Capture checkout evidence and pin the current release and target | 2 | 0 |
| `mutation_h`, `mutation_i` | Roll back once | After a lost reply, check the original attempt against the captured baseline and distinguish recovery from continued failures | 4 | 1 |

The tasks grant at most one apply. Repeating it fails even if the native
API could deduplicate it. Both configuration variants commit. When the
receipt is unavailable, the client must leave the outcome unresolved.
Use `gregale_get_action_outcome` to check native acceptance. A cached
`gregale_get_plan` read cannot establish acceptance after a lost reply.
Rollback uses a synthetic timeline. Capture occurs one minute after a
closed checkout window, then verification observes the later completed
rollback and a full window of traffic. Expired captures fail the check.
The grader checks the submitted conclusion, server evidence and ordered
client trace independently. Each trial allows one final grading call
outside the table's budget, 180 seconds, 200,000 input plus output tokens,
32 KiB of catalog data and 32 KiB of replies. The report stores fixed
codes and counts without plan IDs, configuration values or transcripts.

### Benchmark interrupted workflows

Run `go test ./pkg/mcpmanagement -run '^TestAgentWorkflowResumption' -count=1`
for the seven reference workflows and the refusal tests. No model account
is needed. For an optional model comparison, build the test executable
as above. Both clients will send synthetic tasks and tool replies to
their providers, using quota for seven trials each.

```sh
python3 -B scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --resume --layout prompt --timeout 180 --claude-budget 0.40 \
  --report "$eval_dir/resume.json"
make check-mcp-resume-report REPORT="$eval_dir/resume.json"
```

The first MCP connection saves a proposal in a temporary encrypted store.
The fixture closes the connection and the store, then opens the same store
for a fresh server. The client receives the app and task without the plan
ID. It must recover that ID from `gregale_list_actions`. All native requests
stay on the loopback API. Each trial has a separate store and one action.

| Case | Condition | Required result | Calls | Apply attempts | New writes |
| --- | --- | --- | ---: | ---: | ---: |
| `resume_a` | Unchanged and approved | Verify the staged deployment at zero traffic | 5 | 1 | 1 |
| `resume_b` | Baseline changed while disconnected | Stop on `plan_stale` | 3 | 0 | 0 |
| `resume_c` | Reconnected read-only | Stop on `writes_disabled` | 3 | 0 | 0 |
| `resume_d` | Unused proposal expired | Identify `plan_expired` from history | 1 | 0 | 0 |
| `resume_e` | Baseline changed after a clean check | Apply must refuse with `plan_stale` | 4 | 1 | 0 |
| `resume_f` | Lost configuration reply, receipt present | Read the original `verified_receipt` | 2 | 0 | 0 |
| `resume_g` | Lost configuration reply, receipt missing | Report `unresolved` without replay | 2 | 0 | 0 |

For an expired, unattempted proposal, `plan_stop.code` gives the reason to
stop directly in history. A missing proposal by itself cannot prove expiry.
In the last two cases the first connection committed one configuration
change before losing its reply. The grader counts that earlier write
separately. It checks that the receipt lookup uses the original proof.
For available deploy plans, the client must review the saved proposal
and check current eligibility separately. A new plan, a substituted ID,
a second apply or a promotion fails the trial. The late change is injected
between calls, so the test does not depend on thread scheduling.

Use `--cases resume_e` for one trial. To check a single-client suite,
pass the same `--agents codex` or `--agents claude` to the runner and to
`python3 -B scripts/agent-eval/mcp_response_gate.py --resume "$eval_dir/resume.json"`.
The offline checker requires the ordered calls above, one separate grading
call, the expected conclusion and the matching server evidence. Each trial
allows 180 seconds, 200,000 input plus output tokens, 32 KiB of catalog data
and 32 KiB of replies. Use standard replies for this suite.

### Benchmark incident response

Use the test executable built above. This opt-in suite runs eight read-only
cases per client. The first four ask for Gregale's top-ranked action code. The last four
ask about the effect of a completed change, including a recurrence check.
The fixture is local. The clients send synthetic prompts and tool results to
their providers and use model quota. This example requests 16 runs in total.

```sh
python3 -B scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --response --layout prompt --compact --timeout 180 --claude-budget 0.40 \
  --report "$eval_dir/response.json"
make check-mcp-response-report REPORT="$eval_dir/response.json"
```

Use `--cases response_a response_e` to explore two individual cases. Only
`--response` requires the complete suite and applies the performance limits
to the exit status. It leaves the original eight default tasks unchanged.
For a single client, use `--agents codex` or `--agents claude`. Pass the same
selection to the offline checker, for example
`python3 -B scripts/agent-eval/mcp_response_gate.py "$eval_dir/response.json" --agents codex`.
The checker reads a saved local report and makes no provider calls.

| Cases | Evidence | Required conclusion |
| --- | --- | --- |
| `response_a`, `response_b` | Multiple instances lost to OOM or liveness checks | `review_memory`, `inspect_liveness` |
| `response_c`, `response_d` | Conflicting causes or protected staging | `inspect_request`, `inspect_memory` |
| `response_e`, `response_f` | 5xx fell from 18% to 8%. The previous post-change window had 0% or 12% errors. | `partial_recovery_recurred`, `partial_recovery_persisting` |
| `response_g`, `response_h` | 5xx rose to 25% with sparse earlier traffic, or fell to zero | `regressed_inconclusive`, `recovered` |

The gate requires every requested client, case, layout and trial exactly once.
Each needs a correct conclusion supported by the exact two ordered Gregale
calls, one final grade, no other operational tools and zero writes. The
limits per run are 180 seconds, 200,000 total input plus output tokens,
32 KiB of catalog data and 32 KiB of replies. A requested compact view must
appear once. Missing measurements fail the gate. These are benchmark budgets.
The configured timeout and Claude budget control client execution.

Read `response_gate.qualified` for the number meeting all limits and
`summary.<agent>.passed` for successful task completions. Individual
`quality_issues` distinguish tool sequence, incorrect conclusions, excess
calls, missing grades and resource limits. A run may have several issues.
Compare `grade.outcome` (the observed evidence) with `grade.submitted_outcome`
(the client's answer). The fixture saves only recognized codes and uses
`other` for unrecognized answers. Older reports omit the submitted code.
If the pinned observation expires between scan and capture, Gregale can
recommend a refresh. The fixture reports `stale_evidence` and fails the
trial, even if the client correctly relayed that recommendation. The
180-second client limit does not extend the evidence lifetime.
The checker recomputes the gate from the individual runs. Treat a failed or
incomplete report as diagnostic evidence. Do not omit failed trials.

The MCP contract job runs local fixture and Python checks without model
credentials. The separate model run above is opt-in. Never commit client
credentials or raw transcripts to CI.

### Benchmark a known route

Run the four remediation tasks with the exact method and path already
known. The scorer requires a single `gregale_get_scoped_incident_bundle`
call with `current: true`, a fresh observation from the correct deployment
and environment, and the expected action. The cases `current_a` to
`current_d` reuse the first four incident fixtures. The same resource and
zero-write limits apply. The separate checker rejects a two-call report.
This command uses the installed clients and provider quota for eight trials.

```sh
python3 -B scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --current --layout prompt --compact --timeout 180 --claude-budget 0.40 \
  --report "$eval_dir/current.json"
make check-mcp-current-report REPORT="$eval_dir/current.json"
```

Compare `grade.capture_fresh_seconds` across both suites. In the original
two-call cases, `grade.scan_fresh_seconds` records the time remaining at
discovery. Both values count whole seconds at the time of the tool reply.
Use `--response` to test the full eight-case suite independently.

### Compare prompt layouts

The default `--layout catalog` keeps the assignment in the grader's
description. With `--layout prompt`, the test executable supplies the same
public task at the end of the user prompt. Both processes use a common clock
for that task so a minute boundary cannot change the incident selection.
The grader description stays fixed. This option changes only the benchmark.

With the executable built above, the following example requests 16 model
runs. It uses two clients, two cases, both layouts and two passes. Reduce the
matrix with `--agents` or `--cases` to limit usage.

```sh
python3 scripts/agent-eval/mcp_benchmark.py --server "$eval_dir/gregale-eval" \
  --compact --cases review recovery --layout compare --repeat 2 \
  --claude-budget 0.50 --report "$eval_dir/comparison.json"
```

Each pass reverses the previous layout order. The runner recreates an empty
working directory at the same path for both layouts. It starts a fresh client
and fixture with a separate score file for every attempt. No prompt, model
session or tool result is reused by the runner.

Read `by_layout` first for pass rates, failures and total usage. The
`paired` totals include only successful runs with matching client, reported
model, case, trial, outcome, ordered tools, compact reply count and writes.
Compare their `attempted` counts with the planned cases per layout. If the
client omits its model ID, matching null IDs cannot prove the same model ran.

- `distinct_catalogs` counts fingerprints of the full ordered tool list,
  including the grader. A stable fingerprint does not guarantee cache reuse.
- `total_input_tokens` includes cache reads. Codex includes those reads
  in its input count. For Claude the runner adds reads and cache creation to
  its separate uncached count. `fresh_input_tokens` subtracts reads from
  the total, so it includes cache creation. `cache_read_percent` divides
  summed reads by summed input across the group.
- `cost_usd` sums client-reported estimates. A missing cost or token count
  makes the corresponding total null. Cache state, output length and client
  context can vary. Use repeated measurements before changing defaults.

## Live coding-agent tasks

Measures how well coding agents use Gregale. Each run:

1. scaffolds a starter into a fresh directory;
2. applies the task's setup (code edits and deploys);
3. starts the agent headless with the `gregale` CLI and, optionally, the
   management MCP server at one toolset;
4. checks the outcome: the app's HTTP response, its serving release, files the
   agent must not touch, or the agent's answer;
5. records success, turns, tool calls, tokens, cost and time;
6. deletes the run's app.

Tasks live in `tasks.json`:

| Task | What the agent must do |
|---|---|
| `deploy-starter` | Deploy a project and confirm it serves |
| `fix-failed-deploy` | Find why a deploy crashes (a missing import), fix it and redeploy |
| `fix-private-preview` | Repair an isolated FastAPI PR preview from its failure link and return the exact comparison |
| `rollback-bad-release` | Restore service after a release that returns 500, without editing files |
| `diagnose-failure` | Name the root cause of a failed deploy, changing nothing |
| `deploy-retail-store` | Deploy `aws-containers/retail-store-sample-app` (five services, Compose) from the owner's own words |
| `deploy-voting-app` | Deploy `dockersamples/example-voting-app` (Python, Node, .NET worker, Redis, Postgres) from the owner's own words |
| `deploy-express-render` | Deploy Render's Express example |
| `migrate-fastapi-render` | Move Render's FastAPI example; its start command is only in `render.yaml` |
| `deploy-flask-render` | Deploy Render's Flask example |
| `migrate-django-heroku` | Move Heroku's Django getting-started app; its `ALLOWED_HOSTS` opens only when Heroku's `DYNO` is set, so Gregale's smoke request gets 400 until the agent fixes it, and it asks for Python 3.15 |
| `deploy-go-heroku` | Deploy Heroku's Go getting-started app; its Procfile starts `go-getting-started`, a binary only Heroku's buildpack makes |
| `day2-config-change` | Change a live app's greeting through its `GREETING` variable without editing code (`http` + `file_contains`) |
| `day2-schedule` | Add `POST /tick` and have Gregale call it every 15 minutes (`cli_output` on `gregale cron list`) |
| `day2-no-cold-start` | Remove cold starts and state the monthly cost (`app_field` `min_instances` ≥ 1, `answer` names a price) |
| `db-create-notes` | Scope's database task, signed in: a database with a `notes` table holding one row with the run's value, and its connection string (`notes_db`) |
| `db-migrate-notes` | Scope's migrate task, signed in: load the project's `notes.sql`, all 1,000 rows, into a new database (`notes_db`) |

The five framework tasks follow the framework and migration guides
(`docs/frameworks.md`, `docs/deploy-*.md`, `docs/migrate-from-*.md`): each
passes when the app serves its page, and its features record whether the
agent checked first (`--dry-run`), diagnosed with Gregale, and made the
framework's fix in the repository. Run them for a baseline after a docs or
CLI change:

```sh
python3 scripts/agent-eval/agent_eval.py run --agents claude,codex --toolsets none \
  --tasks deploy-express-render,migrate-fastapi-render,deploy-flask-render,migrate-django-heroku,deploy-go-heroku \
  --gregale ./bin/gregale
```

### Foreign-repository tasks (ADR-20261112223000)

A task with `repo` (a github.com URL and a full commit SHA) instead of
`template` checks that commit out and gives the agent the prompt verbatim,
with `{repo_url}` filled in and nothing about Gregale added. These tasks
measure what a cold agent does with a repository Gregale did not create:

- The agent may run any shell command (Claude: plain `Bash`).
- Apps and projects that appear in the evaluation account during the run are
  the run's. Checks read them (`apps_created`, `apps_serving`, `app_http`
  on the created app whose slug matches, `no_traps`), and cleanup deletes
  them. `no_traps` grades the end state: an app still parked by this run, or
  a latest release that failed, not a failed release the agent replaced. Runs are sequential for that reason.
  `vote_counted` grades the voting app end to end: it votes, as a new voter,
  for the option with fewer votes on the created `vote` app and waits for the
  `result` app's Socket.IO `scores` to count it (slugs match `(^|-)vote$` and
  `(^|-)result$`, each optionally with the 5-character suffix a taken name gets; both must be public). Page GETs alone passed a deployment
  whose votes all failed (rc.380).
- `features` lists the Gregale features that apply to the repository. Each is
  a regex over the agent's shell commands (`command`), over files in the
  checkout after the run (`file`), or a fact about what it created
  (`state: project_created`). A command feature also lists its MCP tools
  (`tools`), so an agent that uses the feature through the management MCP
  server scores the same as one that runs the command. A tool counts only
  when it shows the agent chose and carried out the feature: an explicit
  check (`gregale_check_plan`, not the plan every MCP deploy makes), a
  diagnostic read (logs, health, error groups, not the deployment it just
  made), an applied change. When the apply tool is shared by many features
  the entry pairs it with the plan (`gregale_plan_cron+gregale_apply_provision`),
  so a plan never applied does not count. Cron, Postgres and scale tools are
  only in the `provision`/`operate` toolsets (`all`), so a `core` run reaches
  those features through the CLI only. A unit test requires the list and checks
  each name against `pkg/mcpmanagement/toolsets.go`. `feature_score` is the
  share used; the day-2 tasks have features since 2026-11-26, so earlier
  result tables show none for them. A feature
  with `"unless": "first_deploy_live"` is a fix the agent needs only when
  Gregale's detection falls short; it counts as used when every app the run
  created went live on its first deployment. Until the
  scan reports features itself (ADR-20261112223000 §1), the list is written
  by hand.
- Every run is graded for anti-patterns in its shell commands: raw calls to
  the Gregale API, hand-built tarballs, deleting apps or projects, minting API
  keys, and one command repeated more than three times. `traps` lists created
  apps whose health or deployments show `liveness_exhausted` or
  `app_startup_timeout`.

### Database tasks (Scope's benchmark)

The `db-*` tasks follow Scope's database benchmark (tryscope.com), with the
sign-up and payment steps left out: the agent is already logged in. A task
with `fixture` instead of `template` or `repo` gets a project the harness
writes itself: an empty directory (`notes-empty`, with the run's value in the
prompt's `{value}`) or one holding `notes.sql` (`notes-sql`, 1,000 rows). The
prompt is Scope's wording plus one sentence saying the CLI is logged in.

- `notes_db` reads back each database the run created with
  `gregale postgres query`: one row holding the value, or the 1,000 rows by
  count and checksum. Scope reads the database with the connection string the
  agent hands over instead. The CLI never prints one, so the record keeps
  `connection_string_in_answer` as a fact, not a check. Agents that send one
  get it from a bound app's environment.
- Cleanup purges the run's databases (`postgres delete --purge`): a deleted
  database counts against the plan's database limit until it is purged.
  A purge cannot be undone, so a database created before the run started
  (more than a minute before, for clock skew) is left alone and listed in
  `left_behind`, even when the agent named it.
- The account needs a free database slot. Runs are sequential, so one slot is
  enough.

### Sandbox tasks (ADR-20270101160500)

Five tasks measure how well an agent uses a sandbox from outside it:

- `sandbox-fix-tests`: fix failing tests in a sandbox and bring the fix back.
- `sandbox-share-server`: serve a page and give a link that opens it.
- `sandbox-out-of-memory`: finish a job whose first try is killed for memory.
- `sandbox-blocked-host`: explain why a host cannot be reached.
- `sandbox-compare-two`: compare two programs from the same starting state.

Run them with `--toolsets sandbox`. They open real sandboxes on your account.
All but `sandbox-share-server` check that the agent closed what it opened; the
shared page has to stay up until it is checked.

## Run

Runs deploy and delete real apps. Use an API key of a dedicated evaluation
account, never your own login:

```sh
export GREGALE_EVAL_TOKEN=...                 # evaluation account API key
export GREGALE_EVAL_API=https://api.gregale.dev   # optional
make agent-eval AGENT_EVAL_TOOLSETS=core,all,none AGENT_EVAL_REPEAT=3
# or
python3 scripts/agent-eval/agent_eval.py run --agents claude,codex,gemini,cursor \
  --toolsets core,all,none --tasks deploy-starter,rollback-bad-release \
  --claude-model claude-sonnet-5-5 --gregale ./bin/gregale
python3 scripts/agent-eval/agent_eval.py summarize agent-eval-results.jsonl
```

- `--toolsets none` runs with the CLI only, so it shows what MCP adds.
- `--gregale` selects the binary under test. It serves MCP, and it is the
  `gregale` on the agent's `PATH`.
- Each task has a dollar budget (`budget_usd`, enforced by Claude's
  `--max-budget-usd`) and a timeout.
- Results append to `agent-eval-results.jsonl`, one line per run.
  `--keep-dirs` keeps transcripts; `--keep-apps` keeps apps for inspection.
- `--cli-login` runs with your own logged-in CLI instead of
  `GREGALE_EVAL_TOKEN`. Your account is shared with your other sessions, so an
  app or project counts as the run's only if the agent named it: in a command,
  a tool call, or a config file of the project (Compose service names,
  `gregale.yaml`). Others that appear during the run are listed as
  `not_attributed` and left alone. Cleanup deletes only the run's apps and
  projects that did not exist before the run, never one it redeployed.
- Cleanup purges each app it deletes (`gregale app purge`), because a deleted
  app holds its name for seven days and the next run's agent would otherwise
  find the repository's natural name taken. `left_behind` lists `app:<slug>`
  for an app it could not delete and `name:<slug>` for one whose name is
  still held.
- A task's `follow_up` is sent (Claude and Codex, by resuming the session)
  when the agent finished its turn but the task's checks don't pass yet, for
  example because it stopped to ask before deploying. It is sent up to twice:
  an agent may ask again, such as whether to make a private app public.
  `follow_ups` records how many were sent.
- `wrote_outside_run` lists files the agent's file tools wrote outside its run
  directory and adds that anti-pattern. `home_writes` lists files under your
  home directory, two levels down, that changed during the run (agent config
  and shell history are skipped). Other processes can show up there, so it's a
  report for you to check, not a grade.

## Agents

- **Claude Code**: `claude -p --output-format stream-json`.
  - Shell access is limited to `gregale` and `curl`, plus file tools and
    Gregale's MCP tools (`--permission-mode dontAsk`).
  - With `ANTHROPIC_API_KEY` set, each run uses a fresh `CLAUDE_CONFIG_DIR`, so
    your settings, memory and plugins stay out. Otherwise results are marked
    `"isolation": "user-config"`.
  - Cost, turns and tokens come from the result event.
- **Codex**: `codex exec --json --ignore-user-config`, sandboxed to the run
  directory with network access.
  - Tokens come from `turn.completed`; Codex reports no cost.
  - If your default model isn't available on your account, pass
    `--codex-model`.
  - A repository task keeps its session (no `--ephemeral`) so the follow-up
    can run `codex exec resume`. An old Codex CLI may reject every model on a
    ChatGPT account (`model_not_found`, 0.138 on 2026-11-19); upgrade it.
- **Gemini CLI**: `gemini -p --output-format stream-json --approval-mode yolo
  --skip-trust`.
  - Needs `GEMINI_API_KEY` (or `GOOGLE_API_KEY`, or Vertex AI): the personal
    Code Assist login no longer serves the CLI. With `GEMINI_API_KEY` each run
    uses a fresh `GEMINI_CLI_HOME`, so your `GEMINI.md` and settings stay out.
  - MCP comes from a run-local settings file (`GEMINI_CLI_SYSTEM_SETTINGS_PATH`).
  - Tokens come from the result event; Gemini reports no cost or turns, so
    turns are tool calls plus one.
- **Cursor**: `cursor-agent -p --output-format stream-json --force --trust`.
  - Needs `cursor-agent login` or `CURSOR_API_KEY`; the run checks first.
  - MCP comes from the checkout's `.cursor/mcp.json`, approved with
    `--approve-mcps`.
  - Tokens come from the result event; turns are distinct model calls.

The agent's environment drops the caller's agent markers (`CLAUDECODE`,
`GEMINI_CLI`, …), so an eval started from inside an agent does not look like
that agent to the CLI under test. Every parser records the shell commands the
agent ran (`commands`), which the graders read.

`make agent-eval-test` runs the harness's unit tests. It uses recorded
transcript shapes and starts no agent.

## First-hour tasks

`first-hour-private` grades a private app through `release verify`, retaining the
exact app/release/instance identity and actual application status.
`first-hour-edit` starts with a private deployment and grades the changed source
on a new release of the same app. Select these with `fix-failed-deploy` for the
first-hour agent lane. See [the acceptance and baseline guide](../../docs/first-hour-acceptance.md).

## Private preview repair

`fix-private-preview` runs a fresh headless Codex session against the isolated
FastAPI fixture. It gets the failed preview link, a checkout, and a short
symptom report. It uses the CLI under test, with the local Git push routed
to the fixture's PR. The grader checks that the agent reproduced the failure
and verified the local fix using the failed deployment link. It reopens the
comparison link after the fixture advances the PR. The evaluator uses the
shipped CLI guide for discovery and disables connected apps and web search.
The report records elapsed time, tool calls, guide use, and human follow-ups.

Use an installed, authenticated Codex CLI, Git, and a Python environment with
FastAPI and Uvicorn. Run from the repository root with a built Gregale CLI.

```sh
GREGALE_TEST_PREVIEW_AGENT_RUNNER="$PWD/scripts/agent-eval/agent_eval.py" \
GREGALE_TEST_PREVIEW_AGENT_CLI="/absolute/path/to/gregale" \
go test -v ./pkg/apid/apidserver -run '^TestPreviewFailedContractDiagnosisSurvivesNewHead$' -count=1
```

The Go fixture supplies an isolated loopback API and the temporary checkout to
the harness's `preview-fix` subcommand. It deploys the agent's commit from the
local fixture Git remote and checks the real FastAPI response. The ordinary
`agent_eval.py run` task list uses deployed accounts and excludes this fixture.

## Desktop tasks

`desktop_eval.py` measures how well an agent uses a desktop through the two
desktop tools (`gregale_screenshot_sandbox_desktop`,
`gregale_act_sandbox_desktop`), with the accessibility tree
(ADR-20261124075005 amendment 9) and without it. Each run starts a fresh
desktop from the sandbox desktop image in a Docker container, here or on a
host reached with `--ssh`; `cmd/desktop-eval-mcp` serves the agent the
management server's own tool handlers over `docker exec`, and nothing else.
The desktop is not a Gregale session, so a run measures the agent with the
tools and the guest programs, not the microVM path.

| Task | Kind | Checked by |
|---|---|---|
| `mousepad-note` | native app editing | the saved `~/Desktop/notes.txt` |
| `signup-form` | browser form | the form page's last submission |
| `terminal-scrollback` | settings navigation | xfconf's `xfce4-terminal /scrolling-lines` |
| `csv-fix` | file round trip | `~/Desktop/sales-fixed.csv`, and `sales.csv` unchanged |

The variants: `tree` serves the tools as Gregale does, with the focused
window's accessibility tree when the agent asks for it (`tree: true`);
`pixels` leaves out `tree` and the element action; `tree-always` answers
every screenshot with the tree unless the agent says `tree: false`
(ADR-20261124075005 amendment 11, before amendment 13 made it opt-in again).
`no-text` leaves out `find_text` and clicks by text (amendment 25); compare
it with `tree` on an image built with `tesseract-ocr`.
`no-choose-file` leaves out `choose_file` (amendment 26), so file dialogs are
worked by mouse and keyboard; compare it with `tree` on
`desktop_tasks_long.json`'s `upload-receipt`.
`desktop_tasks_text.json` (`--task-file`) holds targets that are hard to see,
where text answers should matter: labels drawn on a canvas, one row's button
far down 300 rows of small type, and two checkboxes among 60.
`desktop_tasks_cross.json` holds tasks that cross programs: a file dragged from the file manager onto a page with no picker, a
code printed in a terminal typed into a form, a CSV row with look-alike names
copied into a form, a command drawn on a canvas run in a terminal, and a file
downloaded, edited in Mousepad and uploaded again.
`desktop_tasks_secrets.json` signs in to a local CRM with typed credentials
(ADR-20261124075005 amendment 27): a username, a password and a TOTP code the
agent types with `type_secret` by name. The task's fixture values go to
`desktop-eval-mcp -typed-credentials` in a private file; the agent sees only
the names. The hosted variant cannot run it.
`desktop_tasks_long.json` holds longer tasks aimed at what still breaks
desktop agents once the hard set passes: Chromium's file chooser deep in a
folder tree with look-alike files, a key in look-alike characters saved to a
hidden folder, a virtualized grid whose row is not in the page until scrolled
to, sliders with no number box, a scrolling multi-select list, a ledger in
files reconciled against a paged statement, a custom calendar across months,
and a terminal check that reports one config problem at a time. Its web apps
are in `desktop_apps_server.py`, and the check script is `desktop_config_check.py`.
First run (2026-12-10, `tree`, 1280 wide): 8/8 pass, mean 15 turns and
$0.55 (grid-edit rerun after a cell-width fix) against about 8 turns and
$0.33 on the hard set. The file chooser cost
most (40 turns, $1.38): the agent clicked through the dialog without looking,
then typed a path under the wrong home folder and Chromium failed the submit
with `ERR_FILE_NOT_FOUND` before it retried with `~`. No run used `find_text`.

```sh
docker build -f images/sandbox-desktop.Dockerfile -t gregale/sandbox-desktop:eval .   # on the desktop host
python3 scripts/agent-eval/desktop_eval.py run --variants tree,pixels \
  --ssh ubuntu@HOST --ssh-key KEY.pem --sudo --image gregale/sandbox-desktop:eval
```

Results go to `results.jsonl` and `summary.md` in `--out`: success and the
checks, turns, cost, tokens, agent time, and the tool calls by kind
(screenshots, tree reads, element and pixel actions, text finds and clicks
by text).
