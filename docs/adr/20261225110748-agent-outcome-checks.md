# ADR-20261225110748 · An agent run succeeds only when its outcome holds

- **Status:** accepted (owner, 2026-12-25); steps 1 to 3 of the rollout are
  built, and checks are off by default
- **Date:** 2026-12-25
- **Builds on:** ADR-20261224190100 (checked results, faas#9367),
  ADR-20261122220000 (verification contracts), ADR-20261223120000 (agents as code)
- **Amends:** ADR-20261027090010 §4 (a new run state), ADR-20261222164500 §3
  (two new outcome codes), ADR-045 (two alert metrics)
- **Related:** ADR-20261117215858 (read-only queries), ADR-20261224162000
  (fan-out, faas#9371)

## Context

A run succeeds when its harness exits 0. ADR-20261224190100 adds that
`result.json` must match a schema. Both ask what the agent said. Neither asks
whether the work was done, so an agent that writes "done" and did nothing is a
success: its comment is posted, its workflow goes on, and a customer pays for it.

People report this as one of their main problems with agents (read 2026-12-25):

- In 152 of 695 public agent incidents (22%), nobody noticed the failure before it
  affected something else. Of the ways a failure was handled badly, this was the
  most frequent ([arXiv 2611.00291](https://arxiv.org/abs/2611.00291)).
- In one production agent runtime, a person and not a test found about 70% of the
  silent failures. The longest lasted 60 days ([arXiv 2606.14589](https://arxiv.org/abs/2606.14589)).
- Scheduled agents ran and wrote nothing, because each tool call needed an
  approval and nobody was there ([claude-code#61015](https://github.com/anthropics/claude-code/issues/61015), closed).

What Gregale has today:

- **Deliveries have receipts.** A comment, review, check, pull request or bucket
  file is written by Gregale and recorded with its result. A run whose delivery
  fails is a failed run.
- **Verification contracts** check a deployment with HTTP, MCP and read-only SQL.
  They run once per deployment and know nothing about a run.
- **`workflow_failures`** counts failed runs that a `gregale.yaml` trigger
  started, because each trigger is a workflow. It counts every workflow of the
  app and cannot name an agent. Runs started through the API or a broker trigger
  are in no alert; only an `agent_run.finished` webhook reports them.
- **A schedule that stops is silent.** `cron_missed_runs` reads crons, not agent
  schedules.

## Decision

### 1. An agent version states its outcome

```yaml
agents:
  - name: nightly-invoices
    prompt: agents/nightly-invoices.md
    outcome_checks:
      - name: invoices-written
        sql:
          database: main
          query: SELECT 1 FROM invoices WHERE created_at >= $1 LIMIT 1
          params: ["{{run.started_at}}"]
          expect: { rows: 1 }
        within: 2m
      - name: report-uploaded
        object: { bucket: reports, key: "daily/{{inputs.date}}.csv", min_bytes: 1 }
      - name: report-published
        advisory: true
        http:
          path: "/api/reports/{{inputs.date}}"
          expect: { status: 200, json: { /state: published } }
```

- `sql` and `http` are the types, validation and assertions of
  `pkg/verifycontract`. `object` is new: the object exists, holds at least
  `min_bytes`, and was written after the run started (`any_age: true` turns that
  off).
- **Checks only read.** SQL runs as the agent query login in a READ ONLY
  transaction. HTTP is GET or HEAD, without a body, request headers or secrets,
  and it follows no redirect. There is no latency limit, because the request may
  wake the app first. There is no MCP check in the first version.
- **Everything belongs to the agent's app:** a database bound to it, one of its
  buckets, a path on it. Only agents declared in `gregale.yaml` can have checks,
  so nobody reaches another app's data through one. The API refuses them on
  other agents and points to `gregale agent adopt`. An `agents_only` app has no
  URL and no database, so it can use only `object`.
- **Values from the run:** `{{run.id}}`, `{{run.started_at}}`, `{{inputs.KEY}}`
  and `{{result.KEY}}`. In SQL they are allowed only in `params`, which are bound
  as parameters; a placeholder inside `query` is refused. In a path each value is
  percent-encoded. In an object key, and in a path before its `?`, a value cannot
  be empty, contain `/` or `\`, or make a `.` or `..` segment. What a check
  expects is fixed text.
- **A check should prove that this run did the work.** `gregale agent validate`
  warns when a check uses no `run.` value: yesterday's row would pass it. It also
  warns when only `result.` values tie it to the run, because the agent chooses
  those and could name old data. An `object` check needs none unless it sets
  `any_age`. Providers report whole seconds, so an object written in the second
  in which the run started counts as new.
- A run gets its own ID as `GREGALE_RUN_ID`, so an app can store it with what the
  run writes. Connections already send it (`Gregale-Run`).
- The agent is not told about the checks. A prompt author can do that.
- The checks are part of the version, so a release or rollback moves them too.

### 2. Checks run between the agent and its deliveries

`queued → starting → running → verifying → delivering → succeeded`

- agentd moves a run to `verifying` in the transaction that stores its outputs,
  when the harness succeeded and the result matches its schema. The VM is gone,
  so the wait uses no agent memory.
- Each check runs at once and then again until it holds or `within` ends: after
  2, 4, 8 and 16 seconds, then every 30 seconds, and once more when `within`
  ends. A write that arrives late is therefore not a failure.
- **Nothing is delivered before the required checks hold.** Otherwise the comment
  that says "fixed" is posted first. A check can therefore not look at a file
  that the run's own bucket delivery writes; that delivery has a receipt. A
  manifest with such a check is refused.
- `verifying` counts toward the account's concurrent runs, as `delivering` does.
  This also limits how many checks one account has open.
- Cancelling a `verifying` run ends its checks and delivers nothing.
- A workflow's agent step waits for the run's end.
  `WorkflowAgentStepDefaultTimeout` (90 minutes; 12 hours since ADR-20261227160000) covers the longest run, its
  deliveries and a queue wait, so it grows by the 30 minutes that checks can take.
- **A run only waits for its required checks.** An advisory check starts with
  them and may end after the run. Its verdict changes nothing.
- **Some runs skip their checks.** The run then shows `skipped` with the reason,
  never `passed`. This is decided when the run is admitted:

  | Reason | Run | Why |
  |---|---|---|
  | `dev_run`, `release_test` | `agent dev`, a release test | Its effects are withheld. |
  | `not_released` | a version, or a deployment, that is not the app's production release | It works on other data. |
  | `conversation` | a turn of a conversation | Many turns only answer a question. |
  | `comment_request` | a request in a pull request comment | The person asked for one thing, not for the agent's usual work. |
  | `checks_off` | any, while the agentd switch is off | Decided when the run ends. |

  A continued run does what the run it continues does. A version that a seller
  offers to customers counts as released.

### 3. apid checks, agentd decides

- `agent_run_outcome_checks` holds one row per check: name, state, attempts,
  code, failures and times, with a CHECK on the state. agentd inserts the rows
  with the move to `verifying`.
- **apid claims due rows under a lease and runs them.** It alone holds the
  Postgres credentials, it already sends requests pinned to one deployment, and
  it already reads object metadata. It writes only the verdict. An apid that
  stops leaves its row to the next one when the lease (60 s) ends.
- Claims are fair over all apids: at most two checks of an account and one of a
  database run at a time. An apid claims only the kinds it can run. The values a
  check binds are kept only while it is open.
- **agentd alone moves the run.** It looks every second for verifying runs whose
  required checks have ended, and locks a run before it moves it, so a run leaves
  `verifying` once. It does so also when the switch is off, so turning it off
  strands no run. This adds no call between daemons.
- SQL uses `managedpostgres.Service.QueryReadOnlyArguments`, which binds the
  params. Its audit entry records the hash of the statement.
- An `object` check sends one HEAD request to the bucket's provider. It counts as
  a request of the bucket, like any other read.
- HTTP goes to the app's live deployment with the platform challenge, so a cache
  or another deployment cannot answer, and the app's logins, tenant and address
  rules let it pass. It wakes a sleeping app, also for `HEAD /`, and costs what a
  request costs. A check also wakes a sleeping database.
- Some rules and settings of the app still answer in its place: JWT, redirect,
  throttle and WAF rules, maintenance, undeclared routes, `/favicon.ico` and
  `/robots.txt`. The gateway marks such an answer with a proof of the challenge.
  The check does not hold and has the code `answered_by_rule`: the owner chose the
  rule, so it is not a fault of Gregale. A rule that could not be decided is not
  marked. JWT rules are not lifted, because an app may rely on them.
- An app that is asked and does not answer in 35 s does not hold yet. It was asked
  when an instance of the deployment was running and had the request for
  `AgentOutcomeCheckHTTPSlowSec`. Without one, no answer says nothing about the
  agent, so the check could not run: the gateway holds a request while the app
  wakes. An app that crashes on start looks like that too.
- Failure messages quote numbers, booleans and status codes, never row values or
  response text.

### 4. How the run ends

| Required checks | Run | Deliveries | Offer with a price per run | Offer priced by usage |
|---|---|---|---|---|
| All hold | continues | sent | charged | charged |
| One does not hold when `within` ends | `failed`, `outcome_check_failed` | none | 0 | charged |
| One could not run | `failed`, `outcome_check_unavailable` | none | 0 | 0 |

- **A run that Gregale could not check is not a success.** It is a platform
  fault, so nobody pays, and it has its own code. Gregale keeps trying for
  `AgentOutcomeCheckUnavailableSec` first.
- When one check does not hold and another could not run, the run ends
  `outcome_check_failed`: the agent's failure is certain.
- A query that PostgreSQL refuses, a database or bucket that does not exist, an
  internal app, which has no URL, or a value that is missing is a failed check and
  is not tried again. A query
  that runs out of time or waits for a lock does not hold yet. A connection,
  rollback, resource or system error of PostgreSQL says nothing about the
  statement, so the check could not run.
- `advisory: true` reports a check without changing the run.
- The result and files are kept as partial outputs, so a person can see what the
  agent claimed.
- **A failed check never starts the agent again.** Its first attempt may have
  done half of the work. With `keep_workspace`, a person can continue the run.
- A failed check fails the workflow step. It counts against a new version in a
  gradual rollout (faas#9337), so a version that stopped doing the work goes back
  by itself.
- In a fan-out only the parent is checked, once, with the winner's `run.id` and
  start time: that is the run whose agent did the work. While it is checked it
  has no VM, so it holds none of the account's memory.

### 5. The owner is told

- **`agent_run_failures`** counts runs that ended `failed`, `timed_out` or
  `out_of_memory`, whatever started them, with an optional `--agent`. Dev and
  test runs do not count.
- **`agent_missed_runs`** counts an agent's scheduled times since its last
  *successful* run, as `cron_missed_runs` does for crons. It covers every cause:
  a schedule that never fired, a run skipped for overlap or quota, a run that
  failed, and a check that did not hold. A time counts as missed after the cron
  grace, the version's timeout and its longest `within`.
- It reads the schedule cursors, which outlive a lost release. An app that has a
  live release without the schedule is not watched: the last cursor of a removed
  schedule stays in the table today, and would alert for ever.
- **Without any rule, the account gets one email** when an agent with checks or a
  schedule first fails or misses a time, and one when it works again. Failures
  in between send nothing. An alert that must be set up first does not reach the
  person who does not know that the agent stopped.
- `agent_run.finished` and `GET /v1/agent-runs/{id}` gain the checks. A run list
  shows which successes were checked (`outcome_check_status`), and the timeline
  shows the `verifying` state. A platform tenant sees the outcome code only.

## Limits (`pkg/api/limits.go`)

| Limit | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| `AgentOutcomeChecksMax` per version | 0 | 3 | 10 | 20 |

| Limit | Value |
|---|---|
| `AgentOutcomeCheckWithinDefaultSec` / `…MaxSec` | 60 / 900 |
| `AgentOutcomeCheckUnavailableSec` | 900, as `AgentDeliveryWindowSec` |
| `AgentOutcomeCheckParamsMax`, and bytes of one value | 8, 1,024 |
| `AgentOutcomeCheckWorkers` per apid, and per account | 16, 2 |
| `AgentOutcomeCheckHTTPTimeoutSec` | 35 |
| `AgentOutcomeCheckHTTPSlowSec` | 10 |

Query size, the 5 s statement timeout, path size and the 1 MiB response limit are
those of verification contracts. Checks have no price: they are a software feature, and
the limits bound their cost.

## Rollout

Checks are behind the internal capability `agent-outcome-checks`, under
`agents-as-code`, and the agentd switch `FAAS_AGENTD_OUTCOME_CHECKS`. Both are
off by default. Without the capability the `outcome_checks` key is refused.

1. The two alert metrics and the email, under the existing `agents` capability.
   They need no new run state and help every agent at once. Built (faas#9403).
2. Migration, the `verifying` state and SQL checks. Order: migration, apid,
   agentd, then the switch. Built (faas#9460).
3. `object` and `http` checks. Order: migration, apid, agentd. Built.
4. `gregale agent check RUN_ID`, which tries the local checks against a finished
   run without starting the agent.
5. A production test of each kind, then the capability for customers.

To go back to a release without `verifying`, turn the switch off and wait until no
run is verifying, at most 30 minutes.

## Tests that must exist

- An agent that exits 0 and writes nothing ends `outcome_check_failed`, delivers
  nothing and is not charged (metal).
- No delivery row exists for a run with a required check that did not pass.
- A run leaves `verifying` exactly once, also when apid or agentd stops midway.
- Any input or result text stays a value: it cannot change a statement, leave its
  path segment or leave its key prefix.
- No verdict holds a row value or response text.
- `agent_missed_runs` fires for an app without a live release and for a schedule
  that is always skipped, and stays quiet after the schedule is removed.
- Both outcome codes are classified (`TestAgentRunOutcomesAreClassified`).

## Consequences

- A success becomes a statement about the world, for agents that declare one.
  Agents without checks behave as today and show as not checked.
- A run with checks ends later: by one query at best, by 30 minutes at worst
  (`within`, then a check that cannot run).
- A wrong check fails good runs. `advisory: true` and step 4 are the way to try
  one first.
- **One database answers one check at a time,** because `QueryReadOnly` allows
  one query per database. A Scale account that starts its 100,000 daily runs and
  checks all of them in one database has 0.86 s for each. This has not been
  measured; the production test measures it before customers get checks.
- **A check on app data is only as useful as the agent's access to it.** A run has
  no network of its own. Today it can change an app only through a browser or
  sandbox session. Connections, the direct way, are switched off
  (`FAAS_OUTBOUND_AGENT_CONNECTIONS`), so the checks gain most when they open.
- **Not covered:** what a receiver of `agent_run.finished` does, since the event
  is sent after the checks; anything outside Gregale, such as a CRM; and whether
  the work is good, since a check sees that a row exists, not that it is right.

## Rejected alternatives

- **A model that judges the result.** It reads the text that made the claim, costs
  a call per run and can be wrong in the same way.
- **A check inside the run's VM.** The agent controls that VM.
- **Checks after the deliveries.** The false claim would already be out.
- **`gregale.verify.yaml` for runs.** It has no run values and no time window,
  and it follows the app, not the agent's version.
- **A check step in the customer's own workflow.** It works today, but the
  run has delivered by then, and API runs have no workflow.
- **Comparing the data before and after a run.** It delays every start and wakes
  the database once more. `run.started_at` answers the same question.
- **A check for GitHub pull requests.** Gregale opens them itself and has the
  receipt. Whether one passes CI or is merged takes hours, which needs runs that
  can wait for days.
- **Refusing a deploy without checks.** Many agents only answer a question.

## Owner decisions (2026-12-25)

- **D1.** A failed check holds back the deliveries.
- **D2.** A run that could not be checked fails, with its own code and no charge.
- **D3.** The account gets the email without setting up an alert, one per change.
- **D4.** The alerts (step 1) ship before the checks and do not wait for
  faas#9367.
- **D5 (2026-12-26).** Conversation turns and pull request comment requests skip
  the checks and show `skipped`.
