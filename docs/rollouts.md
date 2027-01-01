# Progressive rollouts

A new revision reaches traffic in stages. Deploy it dark first, optionally mirror live traffic to it, let Gregale move it through canary stages on evidence, and keep a user on one revision while it does.

## Guides

- [Deploy a new version without traffic, then promote](rollouts-dark-deploy.md)
- [Choose how a release reaches traffic](rollouts-canary-ladders.md)
- [How the default canary decides](rollouts-automatic-canary.md)
- [Start with chosen customers](#start-with-chosen-customers)
- [Keep one user on one revision during a rollout](rollouts-sticky-revisions.md)
- [Roll back to an earlier revision](rollback-to-revision.md)

## Dark deployments

`gregale deploy --no-traffic` (the same as `--traffic-percent 0`) stages a
revision, waits until it is ready, and keeps production traffic on the current
release. It prints the revision's preview URL and a promotion command such as
`gregale release traffic promote --app my-api --release v44 --if-serving v43`;
`--if-serving` makes the promotion fail with `traffic_serving_changed` (409)
if another release took over first. With `--json`, the receipt adds
`preview_url` and `promotion_command`. See
[Deploy a new version without traffic, then promote](rollouts-dark-deploy.md).

## Traffic mirroring

Mirroring copies a share of live production traffic to a new version of the
app (a second revision) and compares its answers with the serving one, without
affecting callers: they always get the serving revision's response, and the
copy's response is discarded after the comparison. It is in preview, on the
Pro and Scale plans.

Stage the candidate dark, then mirror to it:

```bash
gregale deploy --no-traffic                                   # stages v44 beside v43
gregale release mirror create --app my-api --source v43 --mirror v44 --percent 10
gregale release mirror summary --app my-api --id RULE_ID --window 24h
```

The summary counts the requests mirrored and how many answered differently:
status code, response shape (JSON schema) and, with `--include-body`, response
value, plus the mean and p99 latency difference and crashes. Bodies are
compared by hash; raw response bodies are never stored.

- **What is copied:** a 5% sample unless `--percent` (0 to 100) says
  otherwise. Only methods other than POST, PUT, PATCH and DELETE, unless
  `--allow-unsafe-methods`; with it, the copy really runs those requests
  against the candidate, which can write to your database or call other
  services. Requests with bodies over 64 KiB are not copied, and a copy gets
  at most 5 seconds.
- **Headers:** `Authorization`, `Cookie`, `Set-Cookie`, `X-API-Key`,
  `Proxy-Authorization` and `WWW-Authenticate` are always removed from the
  copy. `--redact-header NAME` removes more.
- **Limits:** one mirror rule per app on Pro, three on Scale
  (`422 mirror_rule_quota_exceeded`). Both revisions must be live and
  different revisions of the same app. Other plans get
  `403 plan_mirror_not_allowed`.
- **Cost:** the candidate wakes for the copies and its running time is billed
  like any other instance.

Change or stop a rule:

```bash
gregale release mirror update --app my-api --id RULE_ID --percent 25
gregale release mirror update --app my-api --id RULE_ID --disable
gregale release mirror delete --app my-api --id RULE_ID
```

`gregale release mirror replay --app my-api --id RULE_ID --file corpus.json`
replays up to 100 saved requests (8 MiB in all) against the rule's candidate
revision. POST, PUT, PATCH and DELETE requests need `--allow-unsafe-methods`
on the command line; the flag in the file alone is ignored.

## How a rollout proceeds

An exact application response check can pass as soon as the new deployment
is live, while older revisions still serve part of the traffic. Use the
accepted deployment UUID from the deploy receipt for each milestone.

```bash
gregale release wait DEPLOYMENT_UUID --app my-api
gregale release verify DEPLOYMENT_UUID --app my-api --path /
gregale release wait DEPLOYMENT_UUID --app my-api --rollout --timeout 10m
```

The final wait follows the canary to 100% traffic. Direct traffic promotion
is blocked while the canary is active. Use `gregale release traffic status my-api`
to see the current step or repeat the wait with the same UUID after an
interruption.


Instead of moving all traffic at once, shift it in stages and let the platform
promote only while the app stays healthy. `--rollout` picks how a release
reaches traffic:

```bash
gregale deploy --rollout safe        # adaptive 1% -> 10% -> 50% -> 100%, rollback, wait for 100%
gregale deploy --rollout fast        # 5% -> 50% -> 100%, a minute each
gregale deploy --rollout immediate   # all traffic at once
```

Without `--rollout`, the app's release policy decides: `safe` by default,
or whatever `gregale app my-api --release-policy safe|fast|immediate` set.
`safe` is the `adaptive` ladder, which moves on as soon as the evidence is
clean (see [Safe by default](#safe-by-default)). Custom ladders still use
`--canary-preset custom --canary-stages "5@1m,25@5m,100@0s"`; `--canary-preset`,
`--canary-stages` and `--safe` remain for existing scripts but are
deprecated. Preview how a ladder would behave against your app's recent
traffic before deploying:

```bash
gregale release canary simulate my-api --canary-preset balanced
```

### Canary ladders

Each ladder (canary preset) is a list of traffic shares and how long the new
revision holds each one before moving on:

| Preset | Stages | Used by |
|---|---|---|
| `adaptive` | 1% → 10% → 50% → 100%; each stage moves on after 1 minute once the evidence is clean, else after 2 minutes | `--rollout safe`, and every production release by default |
| `aggressive` | 5% → 50% → 100%, 1 minute each | `--rollout fast` |
| `balanced` (also `1-10-50-100`) | 1% → 10% → 50% → 100%, 2 minutes each | |
| `slow` | 1% → 10% → 100%, 5 minutes each | |
| `custom` | the stages you give in `--canary-stages`, as `percent@duration` | |
| `none` | all traffic at once, like `--rollout immediate` | |

An unknown name fails with `invalid_canary_preset`. See
[Choose how a release reaches traffic](rollouts-canary-ladders.md).

Promotion is health-gated. If an alert rule with a `rollback` or `demote`
action is firing, the ladder holds at its current stage rather than advancing.
The `safe` and `fast` rollouts add automatic rollback when the new revision
returns 5xx responses in its first window; `--rollback-on-5xx` adds the same
rollback to any deploy, and `--rollback-on-5xx=false` skips it.

The first window opens when Gregale first sees traffic for the completed
release and lasts 5 minutes. If at least 5 of the release's responses are 5xx,
and those are at least half its requests, Gregale rolls back to the release it
replaced. A 5xx the replaced release also returned in the 24 hours before, for
the same method, route and status, does not count: a route that already failed
cannot roll a release back. The check runs every 15 seconds, and the release
keeps serving until the previous one is ready again. The rolled-back release
records the decision, and `gregale release summary <id>` shows it with or
without a canary, for example `abort_post_release_5xx: first-wake 5xx: 5 of 5
responses failed; rolled back automatically to <previous>`. While a rollout
runs, a plain
`gregale rollback my-api` is refused because traffic is split; to stop the
rollout and return its traffic to the release it replaced, run
`gregale release traffic rollback my-api` (the same as
`gregale rollouts recover my-api --action abort`). For a split you set by
hand with `release traffic set`, the same command gives the release with the
largest share all traffic; `--to v6` names another, and a tie needs it. It
acts on one environment (`--env`, or the only one the app is live in), and
refuses if traffic changes while it runs. If a rollout wedges,
`gregale rollouts recover my-api --action advance|promote|abort` is the manual
escape hatch.

A new release that goes live while an earlier canary is still rolling out
replaces it.
The earlier canary's traffic returns to the serving release, its rollout ends
`aborted` with the reason `superseded by deployment <id>` (and a
`rollout.aborted` webhook), and only the newest release rolls out. A release
deployed with `--rollout immediate` takes all traffic and ends the earlier
canary's rollout the same way.
If the app cannot run the new release beside both the serving release and the
earlier canary (with the default max_concurrency of 1 it cannot), the earlier
canary is replaced just before the new release's health check instead of when
it goes live, so the check can wake it. If that check then fails, the app stays
on the serving release.

### Start with chosen customers

A canary normally picks requests at random. `--canary-audience` releases to
customers you choose first, and continues to everyone else only after they
have used the release. It is in preview.

```bash
gregale deploy --canary-audience customer:ref:acme,plan:design-partner --canary-audience-for 2h
```

| Entry | Who it covers |
|---|---|
| `customer:ID` or `customer:ref:REF` | one customer, by ID or by your own reference |
| `plan:NAME` | every customer on that [customer plan](platform-tenants.md) |
| `cohort:KEY` | every customer in that analytics cohort of the project's production environment |

A customer who matches any entry is included. One release takes up to 100
customers, 10 plans and 10 cohorts.

1. **Customer stage.** The chosen customers get the new release. Everyone
   else, and every request without a verified customer, stays on the current
   one. The deployment reports 0% traffic.
2. **Usual ladder.** The release then moves through `--rollout` (`safe` when
   you leave it out) for everyone. The chosen customers stay on the new release.

The customer stage ends when `--canary-audience-for` has passed (default 1
hour, from 5 minutes to 24 hours) and the chosen customers have sent at least
20 requests. Gregale's own probes do not count. If the requests do not come
within 24 hours after the set time, the release is aborted. A failed health
check, a rising error rate or a crash aborts it at any time, as in every other
stage. With an audience, `--rollout safe` does not wait for 100% traffic; follow
the release with `gregale release wait ID --rollout`.

Gregale must know who the customer is. A request counts as verified when it
carries a consumer key, a tenant hostname or a signed customer token; see
[customers for flags](flags.md). A page that loads before the customer signs in
is served by the current release, so both releases must work with the same
sessions and assets.

A deploy with an audience is refused for an app's first production release, a
preview or another environment, a service, worker or job, and an app served
through an atomic project release. Async routes and calls between your apps
ignore the audience. If a customer joins or leaves a plan or cohort during the
rollout, they change releases within about a minute.

In the API, put `audience` beside `preset`:

```json
{"canary": {"preset": "adaptive", "audience": {"customers": ["ref:acme"], "plans": ["design-partner"], "duration": "2h"}}}
```

`canary_audience` on `GET /v1/deployments/{id}` shows it.

### Safe by default

A production release of an app that already serves traffic rolls out on the
`adaptive` ladder with first-wake 5xx rollback even when the deploy names no
rollout policy. This covers `gregale deploy`, GitHub App pushes,
`gregale project apply`, the API, and Terraform, into the default scope or a
project's `production` environment. It does not apply to an app's first deploy
into that scope, PR previews, other project environments, atomic project
releases, or service, worker, and job apps. A promotion into `production` gets
the first-wake 5xx rollback and the post-release watch but no canary: its
protected approval already stands in for the app's approval policy.

Each stage lasts at least a minute and advances once both revisions have
answered 20 requests with no regression, OOM kill or liveness restart; a
typical release reaches 100% in 3 to 5 minutes. For quiet apps Gregale probes
both revisions with `GET /` twenty times a minute (billed like other running
time); `release_probe_paths` (`gregale app my-api --release-probe-paths`)
names up to three other paths, and a function is probed only when it sets
them. A revision that its liveness probe restarts twice, and more than twice
as often as the release it replaces, is aborted. For 30 minutes after 100%,
the post-release watch rolls back a clear 5xx or p95 latency regression.

Opt out with `gregale deploy --rollout immediate`,
`--rollback-on-5xx=false`, or `gregale app my-api --release-policy immediate`.
An explicit `--rollout`, `--traffic-percent`, or `--rollback-on-5xx` (or the
deprecated `--canary-preset`) always wins over the default. See
[How the default canary decides](rollouts-automatic-canary.md) for the full
rules.

### Why a rollout advanced, waits, or stopped

Gregale records the evidence behind every rollout decision: the request, 5xx, probe,
latency, OOM, and restart counts for both revisions, and which rule decided.
`gregale release wait --rollout` prints why a stage is waiting and why each
stage advanced:

```text
Rollout held at 1% traffic (step 1/4): waiting for enough traffic to compare: this release 3 requests, the current one 41 (20 each needed); probes 4 and 3 so far
Rollout: 10% traffic · step 2/4 · rolling_out · advanced on synthetic probes: this release 0/30 probe 5xx, the current one 0/30
```

`gregale release summary <id>` shows the latest decision and the current
hold. The API returns them as `rollout_decision` and `rollout_hold` on
`GET /v1/deployments/{id}`; every decision is also in the deployment's audit
timeline (`GET /v1/deployments/{id}/audit`). The `rollout.completed` and
`rollout.aborted` webhooks carry the decision that completed or aborted the
rollout as `decision`. An abort by a route monitor, an alert rule, or a profile
gate keeps only its `reason`.

### Keep one user on one revision

Send a stable, opaque user or tenant identifier in `Gregale-Version-Key` (at
most 256 bytes) and every request with that key lands on the same revision
for the whole rollout, on every gateway; as a canary grows, callers already on
the new revision stay there. The key is forwarded to the app, honored by
managed service-to-service calls, and partitions response-cache entries by
revision. Missing or invalid keys get normal weighted routing. It is cohort
affinity, not a revision override or an authorization boundary.

For browser traffic, `version_affinity_cookie` (`PATCH /v1/apps/{slug}`, or
`gregale app my-api --version-affinity-cookie visitor_id`) names a visitor
cookie to use when the header is absent, and
`version_affinity_managed_cookie` makes Gregale set a host-only, Secure,
HttpOnly `__Host-gregale_version` cookie that lasts seven days. The two are
mutually exclusive, an explicit header always wins, and both are distinct from
`session_affinity`, which targets a running VM. See
[Keep one user on one revision during a rollout](rollouts-sticky-revisions.md).

Traffic splitting and canary rollouts are available on every plan. During a
rollout an app runs one instance above its plan's concurrency limit so both
revisions can serve at once; that extra instance lasts only as long as the
rollout and is still subject to available capacity. A release staged with
`--no-traffic` gets the same allowance while its instance runs, so production
still wakes beside it. If a node has no headroom, the rollout holds at its
current stage instead of promoting.

Automated canary progression also waits for the current stage's configured
dwell time. APID rechecks the persisted stage timestamp against the database
clock in the same transaction that changes traffic, so a worker clock skew or
premature request cannot skip the observation window. Customer-requested
manual stage advances remain immediate.

While a canary is pending or rolling out, the generic traffic-split endpoint
returns `409 traffic_change_during_canary`. Advance or recover the rollout
before applying a separate traffic split; `gregale rollouts recover <app>
--action abort` stops it and returns its traffic to the release it replaced.

A saved `gregale deploy` attempt can recover a lost acceptance reply with
`gregale release resume SESSION_ID`. Image, multipart and source-ref submissions
use a durable server receipt; resumable uploads use their committed upload
receipt. Recovery reconnects to the original deployment without source files or
another submission. Missing receipts leave acceptance uncertain; see
[deploy recovery](cli/deploy.md).

Project deploys also defer HTTP cron replacements until each workload is ready
in production with all traffic. A cron-only change queues that workload even
when its source is unchanged. Reapplying identical pending changes reuses the
accepted deployment; failed workloads keep their active schedules while healthy
workloads activate independently. Apply receipts include each workload's
`configuration` outcome, and CLI text shows pending or blocked cron activation.
`--no-triggers`, excluded workloads and preview deployments preserve production
schedules. Command crons remain unchanged by HTTP schedule replacement. Removing
an app still removes its schedules. When reallocating account cron quota across
workloads, retry after the workloads freeing capacity have activated.

Waited project deploys finish only after workload readiness, full traffic and
rollout completion, and activation of server-managed HTTP cron changes. A blocked
or discarded configuration fails the command (exit 1) and reports its reason and
recovery hint. A timeout (exit 3) names the unfinished phase; live workloads retain
their live status and configuration diagnostic. The server continues processing,
and checking deployment status never submits another build. `--no-wait` still
returns immediately with pending configuration in its receipt. Older servers
without configuration diagnostics retain their readiness-based wait behavior.

Accepted project deploys now save a private recovery session before waiting,
including when using `--no-wait`. The CLI prints a copyable
`gregale release resume SESSION_ID` command. Project JSON receipts include
`session_id`, `resume_command` and `recovery_saved`. Resume checks the original
workload deployment IDs through readiness, rollout and cron activation without
source files, manifests or secrets, and never creates another build. Successful
workloads remain successful; workloads that were not accepted stay visible and
require an explicit new deployment attempt. Use the session ID for projects;
`--app` continues to select individual app deploy sessions.

If saving fails, the command returns nonzero and retains accepted workload IDs
in its receipt with `recovery_saved:false`. Inspect those IDs before retrying.
Lost-response recovery requires the updated receipt endpoint described below. Use the original endpoint, profile and
credential when resuming; sessions are isolated by that connection.

Project deploy recovery also covers a lost apply response. The CLI saves an
attempt before submission and prints its session/resume command on uncertain
outcomes. `gregale release resume SESSION_ID` discovers accepted workloads through
`GET /v1/project-submissions/{attempt_id}` and checks their original deployment
IDs. It never repeats apply or uploads source. Interrupted submissions expose
partial acceptance; unconfirmed workloads require inspection before an explicit
new attempt. A missing receipt remains uncertain. Default deploy invocations use
fresh attempts; reuse an explicit idempotency key only for the same request.
Changing request bytes requires a new key. Existing sessions with a received
acceptance receipt remain compatible. Deploy the receipt migration and updated
APID before relying on lost-response recovery with the updated CLI.
