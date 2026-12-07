# ADR-20261018101500 · Worker pools scale out off the scheduler loop, with brief characterization for proven workers

- **Status:** accepted
- **Date:** 2026-10-18
- **Context:** `TestWorkerScaleFromZeroMetal` on n2 sent one message per
  slot to an idle Pro worker pool (three workers). The workers became ready
  at 11.9, 23.7 and 35.5 s and took their first message at 2.0, 13.9 and
  25.6 s. Each worker cold boot spends about 11 s in readiness, nearly all of
  it guest-init's characterization window (`api.CharacterizationDeadline`,
  10 s): a process that never listens is called a worker only once the
  window has passed. The pool admits one worker at a time and an admission
  returns only at readiness, so N workers took N windows. The targets
  trigger ran that reconcile inside `Tick`, one arm of schedd's single loop
  `select`, which also runs the reaper, the watchdog, the node heartbeat,
  cron, job dispatch and the notification handler; each admitted worker held
  all of them for about 12 s.
- **Decision:**
  1. *Off the loop.* The targets trigger collects the tick's worker apps by
     account and reconciles each account's apps in one background run, in
     tick order. An account has at most one run at a time; a tick that finds
     the account's run still going skips it and a later tick picks it up, so
     each reconcile computes the account's worker cap while no other run
     changes the account's workers. A failed reconcile records the app's
     admission backoff as before. Runs use the loop's context. Other callers
     of the reconcile (an explicit wake, the singleton reconcile, scope
     overrides) are unchanged.
  2. *Brief characterization for proven workers.* vmmd remembers each
     deployment whose declared worker (`execution_mode: worker`) passed a
     cold boot's full characterization as a worker on that node. A later
     cold boot of that deployment adds `faas.worker=proven`
     (`api.ProvenWorkerBootArg`) to the kernel command line, and guest-init
     then watches for `api.ProvenWorkerCharacterizationWindow` (1 s) instead
     of 10 s: the image has already shown it starts and stays up without a
     listener, so the boot only has to show that its process started. A
     failed cold boot forgets the deployment, so the next one runs the full
     window and a regression is reported as a startup failure. The set lives
     in memory; a vmmd restart costs one full window per deployment. vmmd
     reads the deployment from the boot RPC's correlation metadata, which
     the deploy prime did not carry, so schedd's cold-boot call now names
     the app, deployment and instance when its caller has no wake
     correlation; the prime's boot then proves its deployment.
     Requests, services, jobs and every deployment's first boot on a node
     keep the full window.
  3. *A queue message wakes an idle pool.* schedd already listens on
     `invocation_due`, which fires when a message is inserted or returns to
     pending. For a queue message it starts that app's pool run at once
     instead of at the next tick, when the last tick saw the app as a
     queue-driven worker pool, the app is outside admission backoff and the
     node ledger counts no serving instance of it (a frozen worker holds
     none). It is the tick's per-account run. A wake that finds the
     account's run going is queued for that run, which checks it again
     when it finishes and reconciles the app if it still qualifies: on n2
     a message sent while that run was freezing the pool's only worker
     (the row is FROZEN before the ledger releases the worker) otherwise
     waited for the next tick. The tick still covers a dropped
     notification. A pool with a serving worker leaves the message to that
     worker's lease and the tick, so a busy queue adds no reconciles.
- **Consequences:** A pool's later workers are ready about 1 s after their
  process starts instead of 10 s, and the pool admits the next worker that
  much sooner; with ADR-1141's 2026-10-17 amendment each still takes its
  first message about 2 s after it is admitted. Worker boots no longer hold
  the scheduler loop. A proven worker that crashes after its first second is
  handled like any crash after readiness, by the restart policy and the
  liveness path, not as a startup failure; the deployment's first boot still
  catches startup crashes in the full window. A worker that starts listening
  more than a second after start passes as a worker, where the full window
  would have rejected it as `http`; workers never join the gateway target
  set either way.
  An idle pool's first worker, a thaw (ADR-20261019103000) or a cold boot,
  starts up to one tick (1 s) sooner. The ledger count is per app, so an
  app with a serving worker in one environment and an idle pool in another
  still waits for the tick there.
- **Rejected alternatives:** *Admitting a pool's missing workers in
  parallel.* Tried on n2 (branch `worker-parallel-admission-wip`): three
  workers were admitted within 0.4 s, but three concurrent cold boots on two
  vCPUs started each process about 3.5 times later (11 s), past the host's
  15 s characterization deadline (`api.CharacterizationHostDeadline`,
  counted from VM start). All three boots failed and the pool could not
  reach three workers in three minutes. *Dropping the window for every
  declared worker* would let a deployment whose worker crashes after a
  second go live and crash-loop instead of failing its deploy. *Telling the
  guest through schedd and the wake RPC* needs a proto field for a fact
  vmmd already observes. *Lengthening the host deadline* would let parallel
  boots finish but leaves the ten-second wait in every boot.
- **Validation:** `pkg/sched/targets` tests cover a tick that does not wait
  for a blocked reconcile, one run per account at a time in tick order, and
  another account's run going ahead meanwhile; a queue wake that reconciles
  only an idle queue-driven pool the last tick saw, honors admission
  backoff, and during the account's run waits for it and is checked again
  when it ends; and, in `cmd/schedd`, which
  notifications are queue messages. `pkg/fcvm` tests cover the
  boot argument (declared workers only) and which boots prove or forget a
  deployment; `guest/init` tests cover the short window and the kernel
  argument parsing; a `pkg/sched` test covers the cold-boot RPC's identity
  without wake correlation. The metal test requires every pool boot after
  the deployment's prime to spend less than the full window in vmmd's
  `wait_ready` phase. It passed on n2 (2026-10-18): every pool boot, the
  first one after the deploy included, waited 2.1–3.0 s in `wait_ready`
  (about 11 s before); one message was RUNNING at a median 4.9 s (11.9 s
  before) and leased at 4.0 s; a burst of three was RUNNING at 5.0, 8.5 and
  11.9 s (11.9, 23.7 and 35.5 s before) and leased at 4.1, 7.6 and 11.0 s.
  The node's disk was under heavy shared load in that run, which lengthened
  disk staging (`provision`, 0.6–2.4 s) and the token times. For decision
  3, `TestWorkerFrozenThawMetal` on n2 (2026-10-21) took a frozen worker
  from the send to RUNNING in 685–815 ms before it and 159–350 ms after
  (ADR-20261019103000).

## Amendment 2026-10-27 — one scaling declaration, honored everywhere

An end-to-end review of the worker path found three ways a worker's scaling
declaration was lost before the pool reconcile read it:

- **`worker.scale` on a repository deploy.** The CLI turned the block's
  metric into the app's scaling policy, apid's source deploys (repository and
  GitHub) did not. Such a worker ran at `worker.scale.min` forever: with
  `min: 0` it never started. The CLI's policy also carried zero cooldowns,
  which the API refuses, so the CLI path failed at its scaling step.
  `gregalemanifest.(*Manifest).ScalingPolicyRequest` is now the one rule: the
  scaling block, with a worker block that names a metric taking its bounds and
  target, cooldowns defaulted as the scaling block's are. The CLI deploy, the
  diff preview and apid's source deploys all apply it. A queue target on an
  app the same request (or manifest) makes a worker is judged on that mode:
  the class check read only the stored mode, so a first deploy of a worker
  was refused.
- **`gregale workers scale` defaulted to `queue_lag`.** Only external broker
  pollers report lag, so for Gregale queues the reconcile had no signal and
  failed every tick. The default is now the queue metric the app's policy
  already uses, else `queue_depth`.
- **`lifecycle` plus `scaling`.** The documented form leaves the worker
  replica bounds unset, and the pool's floor came only from them (default 1),
  so `min_instances: 0` never scaled to zero. With no worker replica bounds,
  the floor is now the policy's `min_instances` when the policy scales on a
  worker signal (`queue_depth`, `queue_lag` or a custom metric); otherwise it
  stays 1, since a zero floor with no signal would never start a worker.

The same review found the backlog unobservable and expensive to observe:

- **Queue gauges read the whole backlog every second.** The targets trigger
  read each binding's full `QueueStateForBinding` on every 1 s tick, for
  gauges the pool reconcile does not use. Gauges now refresh every 30 s per
  app through `QueueBindingTelemetry`, whose counts stop at 100,000. A
  queue-scaled app outside the pool reconcile still reads every tick, bounded
  to target × (instance cap + 1) + 1, which every scaling formula saturates.
- **No customer alert on a growing backlog.** `queue_depth` alerts read the
  gateway's wake-hold queue. `queue_backlog` and `queue_oldest_age_seconds`
  read the schedd queue gauges, which now cover every worker app, not only
  queue-scaled ones. Both are app-scoped and webhook-only.

## Amendment 2026-10-31 — GA review round 3

A third review of the worker path, toward general availability, found more
gaps. The owner decided the three marked *decision* on 2026-10-31.

- **Repository deploys dropped `queue_bindings`.** `gregale deploy` applied the
  block; apid's repository and GitHub deploys did not, so a worker deployed
  from GitHub had no binding: its leases answered 404. Repository deploys now
  reconcile the block by name with the CLI's defaults (pull, worker). A
  binding the block no longer names is disabled, not deleted, so a deploy that
  is not accepted restores it; `gregale queue bindings delete` removes it. An
  omitted block leaves the bindings alone.
- **Producer throughput** (*decision*: batch send and batched acks). Every
  send was one API request against the account's budget (Hobby 1,200, Pro
  3,000, Scale 6,000 a minute). `POST /v1/apps/{slug}/queues/send-batch` takes
  up to 100 messages in at most 8 MiB as one request; each passes the single
  send's admission, the first refusal ends the batch and the rest are not
  attempted. The SDK consumers settle acks and lease extensions that come due
  within 20 ms in one call. The budget itself is unchanged.
- **Completed payloads in the primary database** (*decision*: drop 24 hours
  after the ack). A completed queue message kept its payload for the plan's
  result retention (up to 90 days) with no byte limit. The retention sweep now
  sets it to JSON `null` 24 hours after completion, reading
  `invocations_queue_completed_payload_idx`; the history row stays. Failures
  and dead letters keep their payloads for replay, and a completed message
  cannot be replayed.
- **Plan limits at deploy** (*decision*: refuse). A worker on Free deployed
  and never started; on Hobby a `max` above the plan's one running worker was
  capped silently. A request that makes an app a worker, or sets its worker
  bounds, past `WorkerReplicasMax` is now refused with `plan_worker_replicas`
  (limit and observed). An atomic project release with a worker stays blocked
  on Hobby by `worker_replica_overlap`.
- **Status reads counted whole backlogs.** `GET /queues/state`, binding status
  and the dashboard's jobs page counted every pending message and dead letter
  on each call. They now read `QueueAppTelemetry` and
  `QueueBindingTelemetry`, each count stopping at
  `api.QueueStatusCountLimit` (100,000).
- **`gregale worker status` read the wrong trigger.** It took the app's first
  trigger as the queue; a pull binding has none, and a cron's numbers showed
  as the backlog. It now sums the production bindings' status and takes only
  an external broker trigger as the source.
- **Stale gauges.** Queue gauges outlived a move to another schedd, and
  `max(schedd_queue_depth)` kept a backlog alert firing after the queue
  drained. A schedd now deletes the queue series of an app it no longer
  keeps.
- **API URL.** The SDK consumers default to `https://api.gregale.dev`; on any
  other installation they presented local workload tokens to it. schedd hands
  workloads `GREGALE_API_URL` from `FAAS_PUBLIC_API_URL`, unless the app sets
  its own.
- **Docs.** The guide named `worker.source` for external brokers; nothing
  applies that field. Brokers are declared under `triggers:`.

## Amendment 2026-12-04 — GREGALE_API_URL from the domain layout

Prod configured no `FAAS_PUBLIC_API_URL`, so apps there had no
`GREGALE_API_URL`, while the SDK docs read it
(`createClient(process.env.GREGALE_API_URL!, …)`) and the Flags SDK has no
default. Without `FAAS_PUBLIC_API_URL`, schedd now derives
`https://api.<platform domain>` from the domain layout (ADR-20261026100000:
`FAAS_PLATFORM_DOMAIN`, else `FAAS_APPS_DOMAIN`), which the API host already
follows; prod's `platform_domain: gregale.dev` gives `https://api.gregale.dev`.
An installation with no layout (a dev box, the e2e harness) hands none: a
hard-coded production default would send its workload tokens to another
installation's API.

An app's own value wins whether it is a variable or in its manifest (api_env
outranks manifest env in the guest, so schedd checks both). schedd sees only
the app's current manifest, as for the S3 keys, so a rollback to a deployment
whose manifest set the key gets the installation's URL instead.

Guest-init reads its environment at boot, and snapshot freshness compares the
app's own configuration only, so a parked app gets the variable at its next
cold boot, deploy or configuration change, not from its existing snapshot.
An environment-qualification capture taken before the change and restored
after it fails its env attestation once.

A Compose `environment:` value of `GREGALE_API_URL` now imports like any
plain value (ADR-20261023085230); the deploy plan used to drop every
`GREGALE_*` value without a word. Other `GREGALE_*` and `FAAS_*` keys stay
Gregale's, and the plan names any a workload sets.
