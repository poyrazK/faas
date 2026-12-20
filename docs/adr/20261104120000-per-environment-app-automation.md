# ADR-20261104120000: Per-environment app automation

Date: 2026-11-04
Status: Accepted
Amends: ADR-590 (complete project-environment clones), ADR-20261103160000 (slice 3)

## Context

A project environment (production, a stage, a preview) gives each workload its
own deployments, variables, secrets, settings, route and edge policies,
databases and buckets. Several kinds of app automation do not have that
property. Their tables hold one row set per app, with no environment column:

| Table | Today |
|---|---|
| `crons` | The scheduler sweep, fire-now, the app task and the exclusive command-cron admission all pick the app's live deployment in the default scope, so every cron runs in production. |
| `triggers`, `event_subscriptions` | One set per app; deliveries reach the default scope. |
| `edge_rules`, `cors_presets` | One set per app. |
| `app_work_policies` | One set per app. |

This has two consequences:

- **No stage-local automation.** A stage cannot have crons, triggers or
  subscriptions of its own.
- **Clones are refused.** A full clone of a source holding any of these rows
  is refused (`clone_strategy_unavailable`), because there is nowhere in the
  target to put an isolated copy.

**Manifest crons can cross environments.** Crons declared in `gregale.yaml` are
staged by `gregale deploy` through `ApplyDeploymentCronStaging`. Neither the
request nor the CLI carries an environment, so a deploy to a stage can replace
the app's production HTTP crons with the stage manifest's.

## Decision

1. **App automation is per environment.** Each of the tables above gains an
   environment scope with the deployment-scope convention (`''` is the default,
   production scope).
   - **Existing rows:** keep `''`, so production behaviour does not change.
   - **New environments:** a new environment starts with none.
   - **Plan limits:** `cron_limit_per_app` and `cron_limit_per_account` count
     every environment's crons, so a stage cannot exceed a plan's limits.

2. **Crons first.**
   - **Storage:** `crons.environment` is added (expand migration, CHECK
     against the scope syntax).
   - **Firing:** the scheduler, fire-now, command-cron app tasks and exclusive
     command-cron admissions fire into the live deployment *of the cron's
     environment*, carrying it as `DeploymentScope`.
   - **Suspension:** "no live deployment" suspends only crons of the
     environment that lost its deployment.
   - **API and CLI:** cron endpoints take `environment`, and the CLI
     `--environment`. An omitted environment means production, as today.
   - **Manifest crons:** `gregale deploy --environment X` stages manifest
     crons into X only. The staging request names its environment, and the
     server replaces only that environment's HTTP crons.

3. **Then triggers and event subscriptions, edge rules and CORS presets, and
   work policies.** Each follows the same shape in its own PR: a column, owners
   reading their environment, API/CLI `environment`, and production as the
   default.

4. **Clones copy automation paused.** Once a table is per environment, its
   clone strategy copies the source environment's rows into the target. Crons,
   triggers, event subscriptions and outbound webhooks start paused or
   disabled in the target, and alert notifications do not fire. A clone never
   double-fires a schedule or pages anyone until the customer turns the copy
   on. Edge rules, CORS presets and work policies are copied active: they
   shape the stage's own traffic and have no outside effect.

## Consequences

- **Defaults:** production keeps its automation. Nothing moves without an
  explicit environment.
- **Manifest staging:** stages can deploy manifests with crons without
  touching production's.
- **Release compatibility (docs/release-compatibility.md):**
  - N-1 apid writes `''` (production) through the column default.
  - N-1 schedd keeps firing only default-scope crons, ignoring stage crons
    until it is upgraded. That is the old behaviour, and stage crons do not
    exist before N.
  - Each schema change is expand-only.
- **Admission until a table's PR lands:** clone admission keeps refusing that
  table, then accepts it through the strategy in decision 4.

## Amendment 2026-11-11: manifest crons and environment work

- **Manifest staging state per environment.** Production keeps its staging
  revision on `apps` and its pending activation in
  `deployment_cron_activations`, which N-1 writes with `ON CONFLICT(app_id)`.
  Every other environment has its own revision and activation in
  `environment_deployment_cron_states` and
  `environment_deployment_cron_activations`, keyed by app and scope, so a
  stage deploy and a production deploy never supersede each other's intent.
  Only the deferred protocol (prepare, cancel, track_upload) takes an
  environment; the legacy immediate journal stays production's.
- **Activation lane.** An environment's intent activates only from a
  deployment of that environment, under the production rules within the lane
  (live, all of the lane's traffic, no competing deployment, rollout done).
- **Environment HTTP crons are environment work.** Their invocations carry the
  environment and are owned by the cron row, whose environment never changes;
  claims, version resolution and environment deletion check that ownership.
- **Decided next (user, 2026-11-11):** an environment's event subscriptions
  receive only that environment's events (its buckets, deployments and
  databases, and custom events its code publishes); environment broker
  triggers get a platform-derived consumer group or durable name per
  environment, so a stage never competes with production for messages.

## Amendment 2026-11-12: full clones copy crons paused

Decision 4 for crons, with the owner's choices of 2026-11-12:

- **Scope.** Only a full clone (`gregale env create STAGE --from ENV --full`)
  copies crons. A plain clone and an environment branch still create none.
- **What is copied.** Every cron of a captured workload in the source
  environment, manual and manifest alike, with its configuration: schedule,
  path or command, timezone, overlap, retry, schedule policy, failure rules
  and labels. The scheduler's own columns (last fire, schedule anchor,
  revision, suspension) are not part of the capture, so a source that fires
  during the clone has not changed. The clone refuses a source with crons on
  an app that has no workload in it (`source.crons`).
- **Paused.** Each copy is disabled. `crons.clone_paused` marks the copies the
  source ran (a source cron that is itself clone-paused counts as running). A
  manifest deploy into the stage replaces its HTTP crons as usual.
- **Resume.** Per cron with the existing enable, or all at once with
  `POST /v1/projects/{slug}/environments/{environment}/automation/resume`
  (`gregale env resume-automation STAGE`), which enables exactly the
  clone-paused crons. Any explicit change of `enabled`, by any writer, clears
  the mark (trigger `clear_cron_clone_pause`), so the bulk resume never undoes
  a customer's decision or turns on a cron the source had off.
- **Limits.** Copies count against the plan's cron limits like any other cron,
  disabled or not. Admission refuses a clone whose copy would pass a per-app
  or per-account limit (`plan_cron_quota`); materialization checks again under
  the cron quota lock and ends a clone that crossed it with
  `cron_limit_exceeded`.
- **Proof.** Publication checks that the stage holds exactly the captured
  crons, each still disabled.

## Amendment 2026-11-12: event subscriptions per environment

Decision 3 for event subscriptions and custom events. Platform events
(buckets, deployments, databases) and clone copies follow in the next PR.

- **Subscriptions.** `event_subscriptions` gains `deployment_scope` (`''` is
  production) and `environment_id`, which a trigger resolves from the app's
  project and keeps immutable. The identity is per environment
  (`app_id, deployment_scope, source, type, filter`), so a stage may declare
  the same trigger as production. Deleting an environment deletes its
  subscriptions.
- **Deploys.** A manifest deploy installs `triggers.event` into its own
  environment. Before this, a stage deploy installed them as production
  subscriptions. Only production records the declared set that activation
  reconciles. A stage trigger that names `work_policy` or `ordered` is refused
  (422) until work policies are per environment.
- **Events carry their environment.** The envelope's server-stamped
  `environmentid` extension names it; none is production.
  - `POST /v1/events:publish` and the batch route take `environmentid`, an
    environment of the account.
  - `POST /v1/apps/{slug}/events:publish` takes `environment`, a slug of the
    app's project.
  - An in-guest publish always gets the publishing deployment's environment
    from vmmd (the platform's runtime default). A guest that names an
    environment must name its own.
  - Naming production stamps none.
- **Fan-out.** `enqueue_event_fanout` validates the environment against the
  account, gives the event only to subscriptions of the same environment, and
  records each recipient's environment. Workflows are production's: only
  production events start them. Replay previews and backfills offer a
  subscription only its environment's events.
- **Delivery.** A stage recipient's invocation is stage work. It carries the
  environment and is pinned to the stage's live release through the same
  ingress resolution as the stage's routes.
- **Release compatibility.** N-1 apid and vmmd stamp no environment, so their
  events stay production's, as before. N-1 schedd delivers a stage recipient
  as production work. Stage subscriptions exist only once N apid installs
  them, and the deploy order (data, control plane, edge/node, runtime)
  upgrades schedd with apid.

## Amendment 2026-11-14: platform events and clone copies of subscriptions

The follow-up the previous amendment named.

- **Storage events.** An object event from a bucket a stage owns (an
  environment branch's copy bucket, a clone's target bucket) carries that
  stage's environment, so only the stage's subscriptions receive it. When the
  owning stage no longer exists the event reaches no one rather than
  production. Production's buckets stamp none, as before.
- **Route discovery.** The gateway reports the deployment that served each
  discovered route (`ConsumerUsageEvent.discovered_deployment_id`); an N-1
  gateway omits it and apid falls back to the audit record's deployment.
  Routes first served by a stage go into `environment_api_routes`, keyed by
  environment, and are deleted with it. Their first-seen event carries the
  stage and has its own event ID, so it never collides with production's.
  Production's `app_api_routes`, its event and the dashboard's route list are
  unchanged.
- **Clones copy event subscriptions paused.** As with crons (amendment
  2026-11-12), a full clone copies every event subscription of a captured
  workload in the source environment (source, type, filter, retry policy,
  schema versions, acknowledgment lease) into the stage disabled.
  `event_subscriptions.clone_paused` marks the copies the source ran; any
  explicit change of `enabled` clears it (trigger
  `clear_event_subscription_clone_pause`), including a stage deploy that
  reinstalls its manifest's triggers. The clone refuses a source with
  subscriptions on an app that has no workload in it, and publication checks
  that the stage holds exactly the captured subscriptions, each disabled.
- **Resume and limits.** `automation/resume` (`gregale env resume-automation`)
  also enables the clone-paused subscriptions and reports them
  (`event_subscriptions_resumed`, `event_subscription_ids`). Only enabled
  subscriptions count against the plan's event subscription caps
  (ADR-20261031130000), so paused copies are free and the resume is where the
  caps apply: it resumes subscriptions first, counts after the write in one
  transaction, and refuses with `plan_event_subscription_quota` changing
  nothing (crons included) when the stage would pass a cap.
- **Not yet.** Bucket notification rules still block a full clone
  (`object_bucket_setting_unavailable`): their queue destinations resolve
  through environment-bound queue bindings, so a paused copy needs its own
  design. Deployment and database events stay production's.

## Amendment 2026-11-16: bucket notification copies

Status: accepted (owner's choices of 2026-11-16). Closes the "not yet" above
for bucket notification rules.

### Problem

A rule's destination is an ARN that names an app and, for a queue, a queue
name (`arn:gregale:sqs:REGION:ACCOUNT:APP/QUEUE`,
`arn:gregale:lambda:REGION:ACCOUNT:function:APP`). Neither names an
environment.

- **Queues.** Delivery resolves the ARN to the one enabled queue binding of
  that app and name, across every environment. Full clones copy queue
  bindings into the stage, so once a stage holds a queue of the same name the
  lookup finds two and resolves to none: production's own bucket
  notifications to that queue stop resolving. This is latent while full
  clones are dark and is fixed by the first decision below.
- **Functions.** A notification always invokes the app's production
  deployment, even when the event came from a stage bucket.

That is why `object_bucket_notifications` is `unavailable` in the clone
registry (`object_bucket_setting_unavailable`): a copied rule would deliver a
stage's object events to production.

### Decision

1. **Destinations resolve in the bucket's environment.** The bucket's
   environment is the one its events carry (amendment 2026-11-14): a branch's
   copy bucket or a clone's target bucket belongs to its stage, every other
   bucket to production. An ARN is resolved there:
   - a queue ARN to the enabled binding of that app and queue name **in that
     environment** (production: `deployment_scope = ''`), never another
     environment's;
   - a function ARN to that app's work in that environment: the recipient
     carries the environment and is delivered as stage work, pinned to the
     stage's live release, as event-subscription recipients are (amendment
     2026-11-12).
   The ARN format does not change, and a rule copied verbatim reaches the
   stage's own queue or deployment. Rule writes (`PutBucketNotification`,
   compute-trigger reconcile) validate destinations in the bucket's
   environment the same way. A stage bucket whose environment is gone
   resolves nothing.
2. **Full clones copy the configuration, paused as a whole.** The clone
   copies each captured bucket's `rules` and `managed_rules` (manifest compute
   triggers stay managed) into its target bucket with the source revision,
   and sets `object_bucket_notifications.clone_paused`. While it is set the
   rules are stored and readable but match no event, so nothing is delivered.
   It is cleared by `automation/resume` (`gregale env resume-automation`),
   which then reports `bucket_notifications_resumed` and the bucket IDs, and
   by any explicit write of the rules (PUT, delete, or a stage manifest deploy
   reconciling its compute triggers): the customer has decided. A source
   bucket that is itself clone-paused copies paused.
3. **Missing destinations refuse the clone.** Capture checks every rule's
   destination against the stage-to-be: a queue must be one of the captured
   workloads' queues and a function one of the captured workloads' apps.
   Anything else refuses admission with a named blocker
   (`object_notification_destination_unavailable`), as crons and subscriptions
   refuse apps outside the captured workloads. Destinations in another
   account or region are already invalid.
4. **Proof.** Publication checks that each target bucket holds exactly the
   captured rules and managed rule IDs and is still `clone_paused`.
5. **Registry.** `object_bucket_notifications` gains `clone_paused` and moves
   from `unavailable` to `capture` + `materialize`. CORS, lifecycle,
   encryption, Object Lock, upload routes and per-version protection keep
   blocking.

### Consequences

- Environment branches benefit without copying anything: a branch's copy
  bucket created with rules resolves them in the branch. (Branches do not copy
  notification rules today; that stays a separate choice.)
- Plan entitlement is unchanged: queue targets still need queue depth and
  function targets async invoke on the bucket's plan.
- No resume quota: notification rules have no plan cap of their own, and the
  queues and functions they reach are already counted.
- A production bucket no longer reaches a queue that exists only in a stage:
  before, the environment-blind lookup resolved it there. Stage queues are
  dark with full clones, so no production rule is expected to rely on it.
- Release compatibility. The environment-scoped lookup and the pause are read
  by every writer that captures notification work (apid and the object
  gateway). An N-1 writer resolves environment-blind and ignores
  `clone_paused`, so it would deliver a paused copy: full clones must stay off
  until every such writer runs N. The migration adds `clone_paused boolean
  NOT NULL DEFAULT false`, expand-only; the writers clear it on any explicit
  rules write, identical rules included.

### Slices

1. Environment-scoped destination resolution and validation (fixes the
   production ambiguity on its own; shippable first).
2. `clone_paused` column, capture, copy, proof, registry, admission blocker.
3. `automation/resume` and the CLI resume bucket notifications; docs and SDK
   models.

## Amendment 2026-11-21: what production projects need from a full clone

Status: accepted.

### Problem

A read-only run of the clone admission inventory over production (22
projects; 6 hold apps, 56 of 89 live apps belong to no project) found that no
project with apps could be cloned. The tables the sources hold rows in were,
by projects hit: `deployment_public_build_urls` 6; `edge_rules` and
`edge_rule_set_versions` 3; `app_service_wake_ahead` 3; `app_release_gates`,
`app_slos` and `synthetic_checks` 2; and once each `project_environment_secrets`,
`route_health_gates`, `alert_rules`, `api_consumers`, `consumer_keys`,
`app_openapi_docs` and `stored_workflow_revisions`.

### Decision

1. **App-wide settings stay with production.** `edge_rules`,
   `edge_rule_set_versions`, `app_service_wake_ahead`, `app_slos`,
   `synthetic_checks`, `app_release_gates` and `route_health_gates` have no
   environment column. A new registry strategy, `production_only`, declares
   that a clone neither copies nor refuses them: the stage starts without
   them. Stage hosts already take their edge rules from the environment edge
   policy, which a clone copies. The strategy is valid only for tables owned
   below the account (app, deployment, environment, project).
2. **A target deployment carries its source's build URLs.** The workload
   snapshot captures the source deployment's `deployment_public_build_urls`
   row; attaching the target deployment writes it. The table gains `capture`
   and `materialize`.
3. **Shared secrets are captured sealed.** The capture records the source
   environment's `project_environment_secrets` envelopes (ciphertext, key ID,
   value hash, version) and every project app's
   `app_environment_secret_refs` and `app_environment_secret_ref_suppressions`
   in the project-level part of the snapshot, beside the project
   configuration. The envelope is not bound to an environment, so the stage
   gets the same ciphertext under the same key ID, as a clone without a
   checkpoint already does; no value is opened. Materialization writes the
   secrets and the cloned apps' references and suppressions; publication
   proves the stage holds exactly them. The refusal
   `source.project_secrets` (`ErrProjectSecretCloneTransferUnsupported`) is
   removed.

### Consequences

- Five of the six production projects with apps pass admission; the sixth
  still needs `alert_rules`, `api_consumers`, `consumer_keys`,
  `app_openapi_docs` and `stored_workflow_revisions`.
- A secret rotated in production after the clone does not reach the stage:
  the stage holds its own copy from the clone's capture.
- Captures made before this release carry no shared secrets and still
  publish; N-1 capture refuses a source with shared secrets, so admission
  stays off until every apid runs N.

## Amendment 2026-11-22: per-environment API consumers, alert rules and stored workflows

Status: accepted (consumers designed here; alert rules and stored workflows
get their detail in their own slices).

### Problem

The last production project that a full clone refuses holds app-wide
`api_consumers`, `consumer_keys`, `alert_rules` and stored workflows. None has
an environment column, so a clone can neither copy them into the stage nor
leave them behind without changing what the stage serves. `app_openapi_docs`
is also app-wide; stage deployments already record their own OpenAPI snapshot.

### Decision

1. **`app_openapi_docs` is derived**: the stage's deployments rebuild it.
2. **The owner chose per-environment configuration for the other three, in
   minimal form first.** Each gets an environment scope (NULL is production,
   as for queue bindings and crons). A full clone copies the source
   environment's rows into the stage; side effects are copied paused. A stage
   row works only where its source is environment-aware today; elsewhere the
   stage refuses it with a clear message, and later slices widen that.
3. **API consumers.**
   - `api_consumers` and `consumer_keys` gain `environment_id` (NULL is
     production). A key belongs to its consumer's environment; a trigger
     fills and checks it.
   - The unique identities become per-environment: key prefix and key name
     per app and environment, consumer external reference per app and
     environment. A stage copy of a key keeps its prefix and keyed hash, so
     the same plaintext authenticates in both environments.
   - **Stage hosts:** a stage that has consumers of its own accepts only
     them; a stage with none keeps accepting production's (owner's choice),
     so existing stages keep working. Production hosts accept only production
     consumers.
   - Consumer plans stay app-wide and are shared; plan assignments follow
     their consumer.
   - Stage consumer usage is not billed or metered against consumer plans.
   - A full clone copies the source environment's active consumers, their
     active keys and plan assignments into the stage, and publication proves
     the copy.
   - API and CLI take `environment` on consumer and key routes; omitted is
     production.
4. **Alert rules** (later slice): copied paused; a stage rule may be resumed
   only on a metric whose source carries the environment (requests, errors,
   latency and invocations first).
5. **Stored workflows** (later slice): copied disabled; a stage workflow may
   be enabled only for HTTP and cron triggers first.

### Release

The per-environment identity indexes are added beside the app-wide ones, and
a later contract release drops the app-wide ones. They cannot go in the same
release: platform-tenant consumer creation writes `ON CONFLICT (app_id,
external_ref)`, which needs the app-wide index, and N-1 runs that path. Until
the contract release a stage consumer's external reference and key names must
differ from production's, so a full clone, which copies them, ships with the
contract release; full clone admission stays off until every apid and gateway
runs it.

An N-1 gateway reads keys by app and prefix with no environment, so it would
accept a stage's key on a production host. Creating a stage's consumers waits
for the apid runtime key `stage_api_consumers_enabled` (default off), which
operators turn on once every gatewayd-internal runs this release. A stage's
consumers are not billed: the gateway records their usage without a consumer
and skips their plan admission, and billing runs read production's consumers
only.

Release order: (1) the per-environment columns, indexes and stage
consumers; (2) platform-tenant consumer creation writes `ON CONFLICT (app_id,
COALESCE(environment_id, zero uuid), external_ref)`, the per-environment
index; (3) once every apid runs (2), the contract migration drops the
app-wide indexes and full clones copy consumers, keys and plan assignments.

### Alert rules (detail, 2026-11-26)

- `alert_rules.environment_id` (NULL is production) names one of the app's
  project environments; a trigger checks it and keeps it fixed, and the
  environment's deletion removes its rules. Account-wide rules are
  production's.
- **What a stage rule reads.** The gateway's per-environment request series
  from ADR-744 (amendment 2026-11-23):
  `gateway_environment_request_duration_seconds{app,scope,class}` and
  `gateway_environment_capacity_refusals_total{app,scope}`, labelled by
  environment slug and recorded for production (`production`, or `default`
  for a legacy app) as well as stages. This amendment adds
  `gateway_environment_cold_boot_total{app,scope}` beside them. A stage
  rule reads its stage's slug (looked up from `environment_id`). Failed
  invocations already carry their environment.
- **Production rules leave stages out.** A production rule's request
  metrics are the app-wide series minus every non-production scope's, and
  its failed-invocation counts take only invocations without an
  environment, so a stage's traffic fires only the stage's rules. Anomaly
  baselines (ADR-744) keep reading the whole app. Production's other
  readers of the account's rules (the app's dashboard alerts and preset
  cards, preset lookup, the platform outage notice's "owner already has an
  error-rate rule" check) skip stage rules. A stage rule's webhook payloads
  carry `app_id` and `environment_id`.
- **Not to be confused with `environment_scope`** (ADR-744): that is a
  production rule's anomaly baseline read over one environment's traffic.
  A rule has at most one of the two: `environment_scope` needs an anomaly
  comparison, and a stage rule a fixed one.
- **A stage rule can run** on `request_count`, `error_rate_pct`,
  `latency_p50_ms`, `latency_p95_ms`, `latency_p99_ms`, `cold_start_pct` or
  `failed_invocations`, with `gt`, `gte`, `lt` or `lte` and a webhook action
  (`alert_rules_environment_enabled_chk`). The API refuses creating any
  other stage rule, and refuses enabling one; a clone's paused copy of such
  a rule can be edited or deleted. Notification channels work as for
  production.
- API and CLI take `environment` on the app's alert list and create routes.
- **Release.** An N-1 meterd would evaluate a stage rule over the whole app,
  and an N-1 gateway does not count environment hosts, so creating or
  enabling a stage rule waits for the apid runtime key
  `stage_alert_rules_enabled` (default off), turned on once every meterd and
  gatewayd-internal runs this release.
- Rule names become unique per app and environment
  (`alert_rules_app_environment_name_uniq`); the app-wide
  `alert_rules_app_name_uniq` is dropped by the contract release that also
  lets a full clone copy rules paused, as for consumers. Until then a stage
  rule's name must differ from production's.

### Stored workflows (detail, 2026-11-27)

- **Storage first, then the runtime.** Before this, runs, schedule
  cursors, event and webhook starts all used production's live deployment
  (`scope = 'default'`). The owner chose to land storage first and the
  runtime (manual and schedule triggers on the stage's own deployment) as
  the next slice; both now ship together on the same runtime key.
- `stored_workflows.environment_id` (NULL is production) names one of the
  app's project environments; a trigger checks it and keeps it fixed, and
  the environment's deletion removes its workflows.
  `stored_workflow_revisions.environment_id` is copied from the workflow by a
  trigger, whichever release writes the revision.
- **A stage runs its manual and schedule workflows** on its own live
  deployment (`deployments.scope` = the stage's slug); the ADR's "HTTP and
  cron" triggers are manual API starts and schedules. Event and webhook
  workflows stay disabled in a stage
  (`stored_workflows_environment_enabled_chk`): publish leaves them off and
  enable refuses them. `app_workflow_definitions()` (production's runnable
  definitions, read by schedules, events, webhooks and manual starts on N
  and N-1) and `ListStoredWorkflows` take production's workflows only.
- A manual start takes `?environment=` on `POST
  /v1/apps/{slug}/workflows/{name}/runs` (`gregale workflow run
  --environment`): it pins the run to the stage's live deployment and
  overlays the stage's runnable stored workflows (never production's) on
  that deployment's code workflows. Steps already reach the run's
  deployment through the revision header. A stage's run start is a stage
  write, so it waits for the runtime key too, and its idempotency
  fingerprint includes the scope (production's stays as N-1 stored it), so
  a key never replays another environment's run.
- `WorkflowMaxPerApp` counts every environment's stored workflows of the
  app. Revision reads filter by environment, so a name freed in one
  environment never shows or restores the other's history.
- schedd runs a second schedule pass over stage candidates (an enabled
  stage schedule workflow and a live stage deployment). Its cursors live
  in `stage_workflow_schedule_cursors`, keyed by (environment, name), so
  production's cursor pruning on N and N-1 never removes them; publishing,
  disabling or deleting the workflow clears its cursor.
- A workflow is reached only through its own environment. The routes take
  `environment`; a stage supports list, get, save, publish, disable, delete
  and its revisions, and refuses the routes that test, verify, watch or
  restore a workflow (501). Stage writes wait for the apid runtime key
  `stage_stored_workflows_enabled` (default off), turned on once every apid
  and schedd runs this release, since N-1 apid lists every workflow of the
  app and N-1 schedd has no stage schedule pass.
- Names become unique per app and environment
  (`stored_workflows_app_environment_name_uniq`). `stored_workflows_pkey`
  stays `(app_id, name)` until the contract release, so a stage's workflow
  name must differ from production's; the workflow-keyed side tables
  (failure policies, live suites, publish receipts) move to the
  per-environment identity in that release, which also lets a full clone
  copy workflows disabled.


## Amendment 2026-11-28: the contract release for consumers and alert rules

Status: accepted.

### Problem

Release step 3 above drops the app-wide consumer, key and alert rule
indexes and lets a full clone copy them. Three questions were open: what a
copy carries, what keeps a copied credential from outliving production's,
and what a clone does with rules that point at production's own objects.

### Decision

- **Contract.** `20261129110136100_stage_identity_contract` drops
  `api_consumers_app_external_ref_uniq`, `consumer_keys_app_prefix_idx`,
  `consumer_keys_unique_name` and `alert_rules_app_name_uniq`
  concurrently. Every writer since rc.385 targets the per-environment
  indexes, and gateway key lookups filter by environment, so N-1 runs
  beside it. A stage may now reuse production's external reference, key
  names and rule names.
- **Consumers.** A full clone copies the source environment's active
  consumers that no platform tenant manages, with their active, unexpired
  keys (same name, prefix, scopes, expiry and secret) and their plan
  assignments (plans stay app-wide and shared). The capture holds no
  secret: the copy reads the hash from the source key in the clone's
  transaction, holding the source consumer and key `FOR SHARE`, and skips
  a consumer or key revoked since capture. Usage, statements,
  credits, trials and identity links stay with the source. Tenant-managed
  consumers stay in production, where the tenant's lifecycle governs
  them.
- **Revocation follows the copy.** Each copy records its source
  (`api_consumers.source_consumer_id`, `consumer_keys.source_key_id`).
  Revoking a consumer or key revokes its copies, and theirs in turn
  (`api_consumer_revocation_cascade`, `consumer_key_revocation_cascade`),
  whatever environment the source is in, so a stage-to-stage clone is
  covered. These are triggers, so every revoke path (API, self-service
  close, identity link, N-1 apid) cascades, and the link survives a rename
  of the source (an identity link or a Stripe attach rewrites
  `external_ref`). A stage consumer that only reuses a production
  reference or prefix is not a copy and is left alone; a copy's own
  revocation never reaches its source.
- **Alert rules.** A full clone copies the source's app rules paused
  (disabled, observation off, state `ok`, no history), with their
  notification channels. A rule that names an SLO, a synthetic check, an
  edge rule or an event subscription, or reads an environment's anomaly
  baseline, stays with the source, because the stage has none of those to
  point at; so does a rule a stage could never enable (a rollback action,
  a non-threshold comparison or a metric stages do not count), which would
  only take quota. The clone result counts the rules it left behind.
- **Quotas.** Copied keys and rules count against the plan's caps
  (`ConsumerKeysPerApp`/`PerAccount`, `AlertRuleLimitPerApp`/`PerAccount`)
  under the billing subject's quota lock, as a cron copy does. A copy that
  would pass one refuses the clone.
- **Admission and publication.** `api_consumers`, `consumer_keys`,
  `api_consumer_plan_assignments`, `alert_rules` and `alert_rule_channels`
  declare capture and materialize; `api_consumer_plans` is shared. A source
  with consumers or rules on a project app outside the captured workloads
  is refused. Publication proves that the stage holds exactly the captured
  consumers, plans and rules (every rule paused). A key may be missing, or a
  copy revoked, only when its source has been revoked since.
- **Stored workflows (expand).** This release keeps
  `stored_workflows_pkey (app_id, name)` but readies its writers for a
  stage that reuses a production workflow name. A save conflicts on
  `(app_id, name, environment)`, a delete matches the environment, and a
  revision is written with its environment;
  `20261129110136400_stored_workflow_revision_environment` keeps that
  value and fills it only for an N-1 writer that leaves it out, preferring
  production's workflow of the name. A stage's runs no longer count
  toward production's failure policy of the same name. Readers stay
  name-keyed, and side tables (failure policies, schedules, signals) stay
  production's, because the next release lets a stage reuse a name only
  after it drops the key, behind a runtime key that N-1 never sees.
- Consumer billing policies, rate cards and sign-up settings still have no
  clone strategy, so a monetized source stays refused until a later slice.

### Consequences

- A client's production key works on a full clone's stage host from the
  start, and stops working there when production revokes it.
- The next release drops `stored_workflows_pkey`, moves the side tables to
  the per-environment identity, and lets a clone copy workflows disabled.


## Amendment 2026-11-29: stored workflows contract, name reuse and clone copies

Status: accepted.

### Problem

The 2026-11-28 release readied stored-workflow writers for a stage that
reuses a production name but kept `stored_workflows_pkey (app_id, name)`,
the side tables' keys onto it, and name-keyed readers. A stage therefore
could not take production's names, and a full clone could not copy
workflows without renaming them.

### Decision

- **Identity.** A stored workflow is identified by (app, name,
  environment). `environment_key` (the environment id, or the zero UUID for
  production; trigger-maintained, so N-1 writers fill it too) joins
  `stored_workflows` and `stored_workflow_revisions`, and the four live
  tables (suites, verifications, baseline promotions and retirements) carry
  it at its production default. Migrations, each re-runnable:
  `…100` adds and backfills the column, `…200` builds
  `(app_id, name, environment_key[, version])` unique indexes concurrently,
  `…300` moves the live tables' keys onto them (add `NOT VALID`, validate,
  drop the old key), and `…400` (contract) makes them the primary keys.
  Every writer since the 2026-11-28 release targets the per-environment
  name index and names its revision's environment, so N-1 runs beside it.
- **Readers.** Production's readers (live verification and suites,
  publish checks, test reports, event recovery) filter
  `environment_id IS NULL`. A revision needs no filter: versions come from
  one global sequence, and apid checks the revision's environment.
  `StoredWorkflowEnvironments` lists every environment holding a name.
- **Side effects stay in their environment.** Publishing, disabling or
  deleting a production workflow clears production's schedule cursor,
  re-arms tenant schedules and clears live data; a stage's clears only the
  stage's cursor (`DeleteStageWorkflowScheduleCursor` is keyed by
  environment and name).
- **Name reuse waits for a runtime key.** N-1 readers that pick a workflow
  by name alone would see either row once two environments share a name,
  so creating a workflow under a name another environment holds waits for
  `stage_workflow_name_reuse_enabled` (apid, global, default off), turned
  on once every apid and schedd runs this release. A read through the
  wrong environment stays 404; a write is 409 while the key is off.
- **Runs stay in their environment.** `workflow_runs` has no environment
  column; a run's environment is its pinned deployment's scope (none,
  `default` or `production` is production). Schedule overlap,
  `max_concurrent_runs` at dispatch, queue health and run diagnostics
  count only runs of the same environment, and a workflow's health reads
  production's runs, so a stage running a reused name never holds or skips
  production's runs. Failure policies and their pauses stay production's.
- **Quota.** `WorkflowMaxPerApp` counts each environment's workflow on its
  own, so a reused name counts once per environment.
- **Clone copies.** While the key is on, a full clone captures the source
  environment's stored workflows and copies them into the stage disabled
  under the same names: draft and published definition, and for a
  published one a stage revision attributed to the clone's account. Test
  suites, reports, live verification, failure history and publish receipts
  stay with the source; a stage's workflow cannot be tested yet. The
  capture reads the key under a share lock and records the decision in the
  snapshot; the source-change and configuration-fence re-captures reuse
  that decision, so turning the key on or off never fails a clone in
  flight. Copies count against `WorkflowMaxPerApp` under each app's
  workflow admission lock, at admission (the plan-limit problem `plan_workflows_quota`
  with limit and observed values) and again when the clone is built. A
  source with workflows on a project app outside the captured workloads is
  refused (`source.stored_workflows`, `workload_not_deployed`), and
  publication
  proves that the stage holds exactly the captured workflows, each
  disabled.

### Consequences

- Rolling back past `…400` fails while a stage holds a reused name; delete
  or rename the stage's workflow first.
- A cloned stage has production's workflows ready to enable; owners turn
  on the manual and schedule ones they want to run there.

## Amendment 2026-12-09: clone inventory for stored workflows and GitHub deploy settings

Status: accepted.

A read-only run of the clone inventory over production found the 2026-11-29
copies unreachable: the clone schema registry still declared no capabilities
for `stored_workflows` and `stored_workflow_revisions`, so admission refused
every source holding a workflow (`clone_strategy_unavailable`). One other
project was refused for `github_deploy_policies`, which had no strategy.

- `stored_workflows` and `stored_workflow_revisions` declare capture and
  materialize: the clone copies the workflows as the 2026-11-29 amendment
  describes. Revisions are not carried over: the stage gets one new revision
  for each published definition, attributed to the clone's account, and the
  source's revision history and check evidence stay with the source. While
  `stage_workflow_name_reuse_enabled` is off the capture records none, so the
  stage starts without workflows.
- `stored_workflow_failure_policies` and `stored_workflow_publish_policies`
  are `production_only`: the clone writes no rows for them. They are keyed
  by app (and name), not environment, so they are the app's one policy and
  govern production's workflow. Failure pauses already read production's
  runs only. Publish checks run only against production's draft, so a stage
  could never earn the receipt a `scenarios` or `coverage` policy demands; a
  stage's publish is therefore exempt from the publish policy, consistent
  with a stage's workflow not being testable yet.
- The project's GitHub deploy settings (`github_deploy_policies`,
  `github_deploy_branches`) are `production_only`: they decide which pushes
  deploy where, which a stage copy must not duplicate.
- Workflow webhook bindings and recovery policies keep no strategy; a source
  using them is still refused.

## Amendment 2026-12-17: webhooks and recovery policies stay with production

Status: accepted.

A full clone refused any source with an inbound webhook endpoint, a workflow
webhook binding or a workflow recovery policy (`clone_strategy_unavailable`):
none had a copy strategy. They are now `production_only`, as the GitHub deploy
settings are, and the stage starts without them.

- Inbound webhook endpoints (`inbound_webhook_endpoints`) are keyed by app, not
  environment, and delivery always runs production's live deployment and
  production's stored workflows. A stage copy would share production's URL
  and signing secret or need a new per-environment endpoint model; the clone
  copies neither. Their workflow bindings (`workflow_webhook_bindings`) and
  per-run callback bindings (`workflow_callback_webhook_bindings`) follow the
  endpoint.
- The workflow recovery policy (`workflow_recovery_policies`) is the app's one
  policy, keyed by app; the clone writes no row for the stage.
- A stage that needs its own webhooks waits for per-environment endpoints, a
  separate change: endpoint ownership by environment, delivery to that
  environment's live deployment and workflows, and an API to manage them.

Verification: `TestPGDatalessFullCloneCopiesStoredWorkflowsDisabled`
(pkg/apid/apidserver) now holds an endpoint, a binding and a recovery policy,
publishes, and leaves each with production.
