# ADR-20261226180000 · More hosted runs and sandboxes per plan, within a memory cap

- **Status:** accepted (owner, 2026-12-26)
- **Date:** 2026-12-26
- **Amends:** ADR-20261027090010, ADR-20261027090013 and ADR-20261027090014
  (concurrent runs and sessions per plan)

## Context

An account's agent runs and sandbox sessions share one count of how many may
be live. It was 1 / 2 / 5 / 20 on Free / Hobby / Pro / Scale, copied from the
plans' app instances. That is low for agents, which fan out and mostly wait
for a model.

The count also says little about what an account can hold. A persistent
session may have 8 GB on Pro and 16 GB on Scale, so 20 of them would be
320 GB, more than the memory both production compute nodes admit together
(about 200 GB).

## Decision

| Limit (`pkg/api/limits.go`) | Free | Hobby | Pro | Scale |
|---|---:|---:|---:|---:|
| `AgentRunConcurrentPerAccount` | 1 | 5 | 20 | 50 |
| `AgentRunMemoryMBPerAccount` (new) | 1,024 | 5,120 | 20,480 | 81,920 |
| `SandboxBatchCreateMax` | 1 | 5 | 20 | 50 |
| `AgentConnectionSandboxesMax` | 3 | 25 | 120 | 1,050 |

The last two follow the first: a batch is at most what may run at once, and an
agent connection's ceiling is running plus queued. The queue, daily and
per-run limits, prices and the default caps per connection do not change.

**What counts as memory.** The plan RAM of live runs and of sessions that hold
a VM: starting, ready, frozen, pausing and resuming. A paused session holds
none. A run without its own `ram_mb` counts its preset's default, the size it
boots with.

**Where it is checked.** agentd checks both limits when it claims work, under
the account's lock. Work past a limit stays queued; nothing is refused that
was accepted before.

**Order.** The account's oldest queued item waits for room, and its later ones
of the same kind wait behind it. Otherwise a stream of small sessions could
keep a large one waiting forever. Other accounts are not held up.

**One always starts.** An account with nothing live may start one item of any
size. An operator can allow sessions larger than a plan's memory cap
(`sandbox_ephemeral_shape`), and such a session would otherwise never start.

**Wait estimates** look through the account's 200 most recent sessions, up
from 20: with the higher counts, 20 queued sessions alone filled that window
and the estimate disappeared.

**Pipelines** report `memory_mb`, `memory_limit_mb` and the pressure
`memory_limit`, and park a stage on it as they do on `concurrency_limit`.

## Consequences

- An account with several large persistent sessions can now hold less: Pro
  went from five at 8 GB to two, Scale from twenty at 16 GB to five. Sessions
  that are running are not stopped.
- Two Scale accounts at their cap would take about 80% of the memory the two
  production nodes admit. Node admission still decides what fits, and
  production drives at most 150 runs at once (`faas_agentd_concurrency`).
- While control-plane releases overlap, an older agentd applies the old, lower
  counts and no memory cap.

## Amendment 1 (2026-12-31): a pace on new sessions

| Limit (`pkg/api/limits.go`) | Free | Hobby | Pro | Scale |
|---|---:|---:|---:|---:|
| `SandboxCreatesPerMinute` (new) | 10 | 60 | 300 | 1,200 |

**Why.** The limits above bound what an account holds open, not how fast it
opens and closes. On 2026-12-26 a Free account opened and closed 25 sessions
in 23 s. Each create is a VM start on a compute node, and a session that ends
within seconds bills almost nothing.

**What counts.** The sessions an account starts by create, batch create (its
`count`), fork (its `count`) and a start from a checkpoint. A `get_or_create`
that finds its session, and a request refused for another reason (a cap on
open sessions, a taken name), count nothing.

A job a caller asks for over the API counts as one session (2027-01-01): a
submit, a saved definition's run, a rerun and a debug session. A replay of
its idempotency key does not.

**What does not.** Job runs a trigger or a pipeline admits, browser and
desktop runs, hosted agent runs, context suites and resuming a
paused session. Runs have their own caps, and a trigger's run that a pace
dropped would be a missed CI run.

**Shape.** A whole minute's sessions may start at once, then the pace refills
evenly (Free: one every 6 s). Each plan's number is at least its largest batch
and fork, so no single allowed request is refused outright.

**Answer.** `429 agent_limit` "Sandbox limit reached" with `Retry-After`, the
limit's name and the plan's number. Open sessions are not affected.

**Where it is checked.** In apid, in memory, per apid process: a restart
forgets it, and a second apid would give an account the pace once per process.
That is enough for a guard against churn; it is not a billing boundary.

**Not chosen.** A minimum session lifetime: SDK clients written for other
sandbox services set short timeouts as a matter of course, and they would be
refused. Narrowing the GitHub hosts of the `registries` egress mode
(ADR-20261027090013 §6): the filter sees host names only, so `git push`,
`npm publish` and `docker push` to the hosts that must stay open carry data
out as well as any host removed would, while `gh` and release downloads
would break.
