# Flags reference

Every command, configuration field, SDK behavior, API route, error code and
limit of Gregale Flags, experiments and product analytics. Start with the
[Flags guide](flags.md) for the tasks.

## Commands

Flag commands run in a linked checkout take the project from it; elsewhere add
`--project`. `--env` selects a named environment (default `production`).

| Command | What it does |
|---|---|
| `gregale flag init [KEY]` | Create a first flag, off, and print the code that checks it (Node, Python or Go) |
| `gregale flag list` | List flags with their state, default and rule count |
| `gregale flag create KEY` | Create an enabled boolean flag, or a variant flag with `--variants a,b` |
| `gregale flag set KEY` | Change a flag's default, description, owner or expiry |
| `gregale flag enable KEY` / `disable KEY` | Enable or disable a flag; disabling a boolean flag sets its default to `false` |
| `gregale flag delete KEY` | Remove a flag |
| `gregale flag rollout set KEY PERCENT` | Roll a flag out to a share of customers, at once or in `--stages` |
| `gregale flag rule create KEY --id ID` / `rule delete KEY --id ID` | Add a targeting rule before the percentage rollout, or remove one |
| `gregale flag kill set KEY` / `kill unset KEY` | Serve the code's fallback from the next request, or stop doing so |
| `gregale flag edge set KEY` / `edge delete KEY` / `edge list` | Route a variant flag's paths at the gateway |
| `gregale flag stale list` | List flags that are expired, stale, unused or without an owner |
| `gregale flag notify get` / `set` / `clear` | Send experiment decisions and stale-flag digests to notification channels |
| `gregale flag get` | Read the current configuration |
| `gregale flag apply --file FILE` | Publish a whole versioned configuration |
| `gregale flag history` | List configuration versions |
| `gregale flag rollback --version N` | Publish an earlier configuration |
| `gregale flag inspect --key KEY` | Explain a customer's or subject's decision |
| `gregale flag requests --key KEY` | Inspect request evidence by flag value |
| `gregale flag outcomes --key KEY` | Compare request count, errors and latency per value |
| `gregale flag promote --key KEY --rule-id ID` | Promote a rule's rollout to its next stage |
| `gregale flag experiment list` / `get` / `create` / `start` / `stop` / `delete` | Manage experiments |
| `gregale flag experiment result get KEY` | Results, guardrails and the recommendation |
| `gregale flag experiment promote KEY VARIANT` | Serve one variant to every customer the rule matches and stop the experiment |
| `gregale flag experiment layer list` / `create` / `delete` | Manage exclusive experiment layers |
| `gregale flag experiment holdout get` / `set` / `report` | Manage the environment holdout |
| `gregale insight event list EVENT` | Count an event per day or hour |
| `gregale insight funnel get STEP...` | Count units that complete steps in order within a window |
| `gregale insight retention get START RETURN` | Show how many units come back after their first start event |
| `gregale insight request list --flag KEY` | Requests, server errors and p95 latency per value of a flag |
| `gregale insight cohort list` / `get` / `create` / `delete` / `refresh` | Manage cohorts that flag rules can target |
| `gregale insight saved list` / `get` / `create` / `run` / `delete` | Manage saved insights, their digests and alerts |
| `gregale insight setup` | Set up visitor analytics on a website and print the page script |
| `gregale insight suggest` | Suggest a first funnel and retention report from your events |
| `gregale insight key list` / `create` / `delete` | Manage ingest keys |
| `gregale insight setting get` / `set` | Turn automatic request events on or off |
| `gregale insight export` | Download raw events as NDJSON |
| `gregale insight import create` / `list` / `delete` | Import past events from PostHog, Mixpanel or a file, and undo it |
| `gregale insight destination list` / `create` / `delete` | Send events daily to a bucket or continuously to a webhook |

Earlier spellings keep working: `flags on`, `off`, `percent`, `rule-add`,
`rule-rm`, `kill`, `unkill` and `stale`, and the plural groups
`flag experiments`, `flag notifications`, `insight cohorts`, `insight keys`,
`insight settings` and `insight destinations`.

## Configuration

A flag configuration belongs to a project and a named environment. A project
app's `default` deployment scope reads `production`; other scopes must match
the environment registry. Standalone apps and PR preview apps do not read
runtime flags. Customers are existing platform tenant UUIDs, not external
customer references.

`PUT .../flags` (`gregale flag apply`) replaces the whole configuration
atomically with the `expected_version` you read; omitted flags are removed. An
outdated version answers `409 flags_version_conflict`. The server supplies the
immutable allocation seeds. The short commands (`flag create`, `rollout set`,
`rule create` and the rest) read the current configuration, change one thing
and publish with the version they read, retrying on a conflict at most three
times. A protected environment other than production takes flag changes,
rollbacks and rollout promotions only from an approved project plan or
promotion (a direct change answers `409`); production keeps direct edits.

### Flags

| Field | Meaning |
|---|---|
| `key` | The flag's name |
| `type` | Omitted for a boolean flag; `variant` for a variant flag |
| `description` | Up to 512 bytes |
| `enabled` | A disabled flag serves its `default` |
| `default` | `true`/`false`, or a variant key |
| `variants` | Variant flags: `[{key, weight}]`, weights in basis points totalling 10000 |
| `rules` | Targeting rules, first match wins |
| `killed` | Serve the code's fallback, with reason `killed` |
| `owner`, `expires` | Lifecycle only; they never change evaluation |
| `edge` | Gateway routes of a variant flag (see [Edge routes](#edge-routes)) |

`groups` at the top level maps a group name to a list of customer IDs.

### Rules

| Field | Meaning |
|---|---|
| `id` | The rule's name |
| `customers` | Up to 1000 customer IDs |
| `group` | A group of customers |
| `subjects` | Up to 1000 application user IDs; needs `customers` or `group` |
| `attributes` | Conditions that must all hold (below) |
| `rollout` | Eligible share in basis points: `1000` is 10%, `10000` everyone |
| `rollout_unit` | `customer` (default) or `subject` |
| `value` | The value served; without it a variant rule assigns a weighted variant |
| `progression` | A staged rollout plan (below) |

Rules run in order and the first match wins. Customer lists, group membership
and percentage eligibility combine with AND. Allocation hashes the environment
flag seed, the flag key and the verified customer ID, so raising the
percentage keeps the original cohort. Variant assignment uses a separate stable
hash, so rollout eligibility does not skew variant weights. Everyone in a
customer gets the same allocation unless the rule's `rollout_unit` is
`subject`; then the buckets include the subject ID, and the same user ID under
another customer gets an independent cohort. Anonymous requests never match
customer rules. A flag with no matching rule serves `default`.

Subject IDs are opaque and stable, supplied after the application
authenticates the user; the raw ID is not stored in evidence or propagation.

### Attribute conditions

`{"attribute": NAME, "op": OP, "values": [...]}`, at most 8 per rule and 100
values each.

- `gregale.country` (ISO 3166-1 alpha-2), `gregale.ua_family` and
  `gregale.cohort` come from the gateway; clients cannot set them, and an
  unknown value is absent.
- `app.<name>` comes from the application after authentication: lowercase
  identifiers, at most 16 per request, printable ASCII values up to 128 bytes.
  An invalid value is dropped.
- `in` and `not_in` apply to every attribute; `ends_with` to `app.*` only. A
  condition on a missing attribute never matches, including `not_in`.
- A verified customer is still required; anonymous requests use the default.
- Attribute values are not stored in evidence or propagated.

CLI: `--attr country=DE,FR` is `in`, `--attr 'plan!=free'` is `not_in` and
`--attr 'email$=@example.com'` is `ends_with`. `country`, `ua_family` and
`cohort` are the gateway's attributes; any other bare name is `app.<name>`.

### Progression plans

A rule's `progression` stages its rollout:

| Field | Meaning |
|---|---|
| `stages` | Rollout values in basis points, strictly increasing, ending at 10000 |
| `current_stage` | Index of the stage the rule's `rollout` equals |
| `minimum_used_requests` | Used requests needed in the window (CLI default 100) |
| `maximum_http_5xx_rate_basis_points` | Highest 5xx rate (CLI default 1%) |
| `maximum_p95_latency_ms` | Highest p95 latency (CLI default 2 s) |
| `window_seconds` | Evidence window (CLI default 1 h) |
| `auto_advance` | `true` lets Gregale promote one stage per healthy window |
| `metric` | `{event, max_decrease, min_units}`: roll back when the stage's conversion rate is clearly lower |

Promotion reads evidence for that exact rule, configuration version and
window, and needs request telemetry with retention at least as long as the
window. A `held` result leaves the configuration unchanged; `complete` means
the last stage is active. A metric breach sets the rule's rollout to 0, removes
the plan and records `flags.rollout_auto_rolled_back`.

### Edge routes

A variant flag's `edge.routes` lists paths (`/pricing` exactly, `/docs/*` for
the prefix) and, per variant, a `rewrite` path. Routing applies to GET and HEAD
requests. A verified customer gets its SDK decision and counts in experiments;
an anonymous visitor gets the `__Host-gregale_vid` cookie for one year and is
served but not counted. A kill serves the unrouted path. A rewrite is served
only when the target passes the same gates as the requested path. Variants are
cached separately and kept out of shared caches.

## Runtime SDKs

| SDK | Import |
|---|---|
| Node | `@gregale/sdk-node/flags` |
| Python | `gregale.flags` |
| Go | `github.com/gregale-dev/gregale-go/flags` |

The preview paths (`@gregale/sdk-node/preview`, `gregale.preview`, Go
package `preview`) keep the same names as deprecated aliases for one release
cycle after flags reach beta.

- **Configuration.** The SDK refreshes every 15 seconds by default.
  Configuration is fresh for at most 60 seconds (`maxStaleMs` lowers it). Each
  request pins one version. After a longer pause the SDK refreshes, with a
  2-second default timeout, before the handler runs; if that fails, checks
  serve the code's fallback with reason `configuration_stale`. Missing flags
  also serve the fallback. During an API outage the SDK uses the last
  configuration within the freshness window, then the fallbacks.
- **Kills.** The gateway lists each environment's killed flags on every
  request (`X-Faas-Flag-Kills`) and the SDK honors the list before its cached
  configuration. Work that does not arrive through the gateway picks a kill up
  on the next refresh.
- **Evidence.** The SDK records checks and, separately, `used` exposure: at
  most 32 flag keys and 16 KiB per request, in `X-Faas-Flag-Evidence`. Evidence
  may be missing after a crash, a cached or edge response, an overflow or with
  the debugger off; missing is not `false`.
- **Trust.** Customer, attribute and flag-context headers are trusted only
  when Gregale's gateway replaced them. Do not put the middleware on public
  ingress that bypasses the gateway. Evidence is application-reported
  behavior, not authorization or proof of a side effect.
- **Identity.** The SDK reads the workload identity endpoint in
  `FAAS_WORKLOAD_IDENTITY_ENDPOINT` with the `gregale:flags` audience. A
  runtime client cannot select another project or environment.
- **Caching.** The SDK does not add flags to cache keys. Keep
  customer-dependent responses out of shared caches unless their keys include
  the customer and behavior and are invalidated on configuration changes.
- **Events.** `track()` batches events every 5 seconds; `flush()` sends the
  rest, and Python's `close()` and Go's `Close()` flush first. An event without a verified customer, with
  an invalid name (`^[a-z][a-z0-9_.-]{0,63}$`) or a non-integer value is dropped
  and counted in `droppedEvents()`.

### SDK capabilities

The runtime endpoint answers `426 flags_sdk_capability_required` to an SDK
that lacks a capability the configuration needs, instead of evaluating it
wrongly.

| Capability | Needed for |
|---|---|
| `subject-targeting-v1` | `subjects` and `rollout_unit: subject` |
| `attribute-targeting-v1` | Rules with `attributes` |
| `kill-v1` | Killed flags; older SDKs do not receive them and serve the fallback (`flag_missing`) |
| `track-v2` | Event properties and subjects |
| `subject-exposures-v1` | Experiments with `--unit subject` |
| `experiment-layers-v1` | Experiment layers and the holdout |
| `cohort-targeting-v1` | Rules on `cohort` |
| `identify-v1` | `identify()`: linking an anonymous visitor to a user |
| `profile-v1` | `setProfile()`: user profiles |

### Decision propagation

Decisions marked `used` travel with managed service calls (Node
`createGregaleFetch`, Python `AsyncGregaleFlagsTransport`, Go
`GregaleFlagsTransport`) and with `queues/send` and app inbox messages
(`flag_context`). The receiving SDK reuses an inherited decision before its own
configuration and reports `source: "inherited"` with `inherited_from`. Cron,
delayed-task and external broker deliveries do not carry decisions; they
evaluate with their own environment and verified customer.

## Experiments

- Results use a sequential test (mSPRT) with a 95% confidence interval; a
  variant reports `insufficient_data` until each arm has 100 customers and 10
  conversions. `sample_ratio_mismatch` means the split does not match the
  weights. Customers who saw more than one variant are left out and counted.
- Metric kinds: `conversion` (default), `mean`, `funnel` (2 to 6 steps, window
  1h to 720h), `retention` (`day` or `week`, period 1 to 12), `ratio`,
  `percentile` (50 to 99, fixed horizon) and `ai_cost` (mean AI gateway cost
  per exposed customer in millicents, lower is better, no `metric_event`;
  customer units only; in preview, released per account).
- CUPED uses each customer's 14 days before the start (for `ai_cost`, its AI
  cost then); not applied to subject, ratio or percentile experiments.
- Guardrails: `server_error_rate` (default +0.5 points) and `p95_latency`
  (default +2 points), on a 99% always-valid interval once each arm has 100
  customers and 1,000 requests. `ai_cost` (preview, off unless set,
  `max_increase` 0.05 to 10, relative to control's mean AI cost per
  customer) needs 100 customers and 50 with AI use per arm. A breach serves
  control and stops the experiment with `stop_reason: guardrail_breach`.
- Recommendations: `ship_variant`, `keep_control`, `keep_running`,
  `fix_allocation`, `decide`, `rolled_back`.
- Bandits keep at least 10% on each variant and move weights at most hourly.
- Segments adjust p-values with Benjamini–Hochberg; binary metrics of customer
  experiments only.
- Spend: results of customer experiments list each variant's AI gateway use
  (`ai`: requests, tokens, `cost_millicents`, `mean_cost_millicents`) and issue
  events (`issues`: `events`, `issue_days`, `events_per_customer`) per exposed
  customer, from each customer's first exposure: AI calls from the project's
  apps, issue events from the environment's deployments.
  `change_vs_control` is the relative change of the mean. Descriptive, no
  test; AI use counted up to `spend_through`, about 5 minutes behind, and
  issue events up to 67 minutes before it, once their customer attribution
  has settled.

## API

Management routes are under
`/v1/projects/{slug}/environments/{environment}` and use account credentials
with the read or deploy-write scopes and the account's MFA policy.

| Route | Purpose |
|---|---|
| `GET`, `PUT /flags` | Read or replace the configuration |
| `GET /flags/versions` | Configuration history |
| `POST /flags/rollback` | Publish an earlier version |
| `GET /flags/lifecycle` | Stale-flag report |
| `POST /flags/{key}/inspect` | Explain a decision |
| `POST /flags/{key}/kill` | Kill a flag at once (revive it with a configuration change) |
| `POST /flags/{key}/rollout/promote` | Promote a rollout stage |
| `GET /flags/{key}/requests`, `GET /flags/{key}/outcomes` | Request evidence and outcomes |
| `GET`, `PUT /flags/notifications` | Notification channels |
| `GET`, `POST /experiments`; `GET`, `DELETE /experiments/{key}` | Experiments |
| `POST /experiments/{key}/start`, `/stop`, `/ship`; `GET /experiments/{key}/results` | Run and read an experiment |
| `GET`, `POST /experiment-layers`; `DELETE /experiment-layers/{key}` | Layers |
| `GET`, `PUT /experiment-holdout`; `GET /experiment-holdout/report` | Holdout |
| `GET /insights/events`, `POST /insights/funnel`, `POST /insights/retention`, `GET /insights/requests` | Queries (read-only) |
| `GET`, `POST /cohorts`; `GET`, `PATCH`, `DELETE /cohorts/{key}`; `POST /cohorts/{key}/refresh` | Cohorts (`PATCH` sets `events`) |
| `GET`, `POST /insights/saved`; `GET`, `PUT`, `DELETE /insights/saved/{key}`; `GET /insights/saved/{key}/run` | Saved insights (`?format=csv` exports) |
| `GET`, `POST /insights/keys`; `DELETE /insights/keys/{id}` | Ingest keys |
| `POST /insights/event-names` | Register event names and property keys before their first event |
| `GET`, `POST /insights/imports`; `POST /insights/imports/{id}/batches`; `DELETE /insights/imports/{id}` | Imports of past events, in numbered batches; repeat the `DELETE` until `done` |
| `GET`, `PATCH /insights/settings` | Automatic request events |
| `GET /insights/export` | Raw events (`from`, `until`, `event`, `cursor`; next page in `X-Gregale-Next-Cursor`) |
| `GET`, `POST /insights/export/destinations`; `DELETE /insights/export/destinations/{name}` | Export destinations |

Runtime and ingest routes:

| Route | Purpose |
|---|---|
| `GET /v1/runtime/flags` | The configuration an app's SDK evaluates (workload identity) |
| `POST /v1/runtime/flags/events` | `track()` batches from an app |
| `POST /v1/events` | Events from any backend or browser, with an ingest key |

## MCP tools

| Tool | Toolset |
|---|---|
| `gregale_list_flags`, `gregale_plan_flag_change`, `gregale_plan_flag_rollback`, `gregale_apply_flag_change`, `gregale_kill_flag` | `release` |
| `gregale_list_flag_experiments`, `gregale_get_flag_experiment_results`, `gregale_plan_experiment_change` | `release` |
| `gregale_get_insight_events`, `gregale_get_insight_funnel`, `gregale_get_insight_retention`, `gregale_get_insight_requests` | `diagnose` |
| `gregale_list_insight_cohorts`, `gregale_list_saved_insights`, `gregale_run_saved_insight` | `diagnose` |

See [MCP](mcp.md#change-feature-flags) for their arguments and approvals.

## Error codes

| Code | Status | When |
|---|---|---|
| `flags_version_conflict` | 409 | The configuration changed since you read it |
| `flags_sdk_capability_required` | 426 | The SDK lacks a capability the configuration needs |
| `plan_feature_gated` | 402 | Experiments, ingest keys, export or saved insights on Free |
| `flag_experiment_not_found` | 404 | No experiment with this key in a state that allows the request |
| `flag_experiment_conflict` | 409 | The key exists, or another experiment runs on the rule |
| `flag_experiment_limit` | 409 | The environment holds the most experiments, or running ones |
| `flag_experiment_rule_changed` | 409 | The rule is gone or no longer allocates by weight |
| `flag_experiment_running` | 409 | A running experiment holds the layer, or the holdout cannot change now |
| `flag_experiment_layer_full` | 409 | The layer has no free slice that large |
| `flag_experiment_layer_limit` | 409 | The environment has the most layers |
| `analytics_cohort_limit` | 409 | The environment has the most cohorts |
| `saved_insight_limit` | 409 | The environment has the most saved insights |
| `analytics_ingest_key_limit` | 409 | The environment has the most active ingest keys |
| `analytics_event_name_limit` | 409 | Registering the names would pass 100 event names |
| `analytics_property_key_limit` | 409 | Registering the keys would pass 50 property keys |
| `analytics_import_quota_exceeded` | 402 | The batch does not fit this month's import allowance; none of it was stored |
| `analytics_import_exists` | 409 | The same files were imported with other settings |
| `analytics_import_out_of_order` | 409 | The batch is not the import's `next_batch` |
| `analytics_import_closed` | 409 | The import is complete or being deleted |
| `analytics_import_limit` | 409 | The environment has the most imports |
| `analytics_export_destination_limit` | 409 | The environment has the most destinations |
| `analytics_range_archived` | 422 | A query other than a daily event series reaches past 90 days |
| `analytics_archive_unavailable` | 503 | Archived days could not be read |
| `insights_query_timeout` | 503 | A query ran longer than 15 seconds |

## Limits

| Limit | Value |
|---|---|
| Flags, groups per environment | 100 each |
| Rules, variants per flag | 32, 16 |
| Customer or subject IDs per list | 1000 (128 bytes each) |
| Configuration size | 256 KiB |
| Evidence per request | 32 entries, 16 KiB |
| Configuration freshness | 60 seconds at most |
| History and request pages | 100 rows; outcomes 100 groups |
| Edge routing | 16 routed flags per environment, 8 paths per flag, 256-byte paths |
| Experiments per environment | 20 running, 200 in all, one running per rule |
| Event names per environment | 100 |
| Layers per environment, holdout | 10, up to 20% |
| Notification channels | 5 per environment or experiment; 6 delivery attempts |
| Events per `track()` or ingest batch | 100 |
| Event properties | 10 per event, 50 keys per environment, values up to 256 bytes |
| Ingest keys | 10 active per environment, 1 to 10 origins for browser keys, 20 batches a second (bursts of 40) |
| Cohorts per environment | 20 |
| Saved insights per environment | 50, 5 channels each |
| Export destinations per environment | 5 |
| Event imports | 100 per environment, 1000 events and 4 MiB per batch, at most 90 days back; a month's imports hold as many events as the plan's monthly quota, on top of it. An import adds names up to 80 event names and 40 property keys; the rest is for live events |
| Query range | 90 days (daily event series on Scale: whole retention) |
| Funnel and retention units | 200,000 per query |
| Breakdown values | 20, then `(other)` |
| Export | 10,000 events a page; bucket files of 100,000 events; webhook batches of 500 |

| Plan | Events a month | Analytics retention | Cohort members |
|---|---|---|---|
| Free | 0 | none | none |
| Hobby | 100,000 | 30 days | 1,000 |
| Pro | 1,000,000 | 90 days | 10,000 |
| Scale | 5,000,000 | 365 days | 100,000 |

Events over the monthly quota are dropped and counted, never billed.
Experiments and analytics share the quota; an event counts once. Daily event
rows for experiments are kept as long as the plan keeps request telemetry
(Hobby 3 days, Pro 7, Scale 14); each running experiment keeps its own
per-customer record for its whole lifetime.
