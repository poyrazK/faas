# Flags: operator notes

Installation and release notes behind the customer [Flags guide](../flags.md)
and [Flags reference](../flags-reference.md). They moved here so those pages
can be published (ADR-20261210122852 §4). Not published.

## Workload trust

Configure the existing vmmd workload identity signer. Publish its public JWKS
(including retiring public keys during rotation) to a local apid file. Never
copy the private signing key into apid or the app image.

```toml
# apid.toml
flags_enabled = true
flags_workload_jwks_path = "/etc/faas/workload-identity-public.jwks.json"
flags_workload_issuer = "https://identity.gregale.dev"
```

Environment overrides are `FAAS_FLAGS_WORKLOAD_JWKS_PATH` and
`FAAS_FLAGS_WORKLOAD_ISSUER`. With neither set, Flags uses the cluster workload
trust Ansible installs (`workload_jwks_path`, ADR-1141; see
[workload identity](../workload-identity.md)). Missing trust leaves the runtime
endpoint unavailable; malformed configured trust fails startup. Restart apid
after replacing the public JWKS file. Tokens must use the `gregale:flags`
audience, last at most five minutes, and identify an active account and live
app instance. Keys issued for federation are rejected.

## Platform flags

Each piece is released by a platform flag ([platform flags](platform-flags.md),
ADR-1700): `gregalectl flags enable --key KEY`, then `allow` one account at a
time, or a rollout. Changes apply without a restart.

| Platform flag | Releases | Without it |
|---|---|---|
| `customer_flags` | Flags, experiments and `track()` events | Flag routes answer `403` |
| `product_analytics` | Stored raw events, insights, cohorts, ingest keys and export | Insight routes answer `403`; `track()` events still feed experiments but are not stored |
| `free_product_analytics` | The Free plan's 10,000 events a month, kept 7 days, on top of `product_analytics` (default off; turn it on only once apid and meterd both run a release that has it, `deploy --project --adopt` works in personal accounts there, and the plan table in the Flags guide is updated) | Free has no event quota: creating answers `402`, queries `422`, saved insights stop running; stored events age out |
| `analytics_anonymous_visitors` | Browser events that carry a subject and no customer, up to half the monthly event quota and only under event names other events already use (default off; turn it on only after every apid and meterd runs a release that reads them) | Such an event is counted `invalid`; stored ones stay readable |
| `analytics_import` | Imports of past events from PostHog, Mixpanel or a file, on top of `product_analytics` (default off; turn it on only after every apid and meterd runs a release that has it: an older one counts imported events in experiments and sends them to export destinations) | No import starts or goes on with `403`; imports can still be listed and undone, and imported events stay |
| `saved_insights` | Saved insights (on top of `product_analytics`) | Saved insight routes answer `403` |
| `funnel_deployment_comparison` | Comparing a saved funnel around an ordinary deploy, on top of `saved_insights` (default off). Turn it on only once every apid runs a release that has it, and do not roll apid back past that release afterwards: an older apid cannot list a saved deploy comparison. | Listing deploys, comparing and saving answer `403`; saved comparisons stay readable |
| `funnel_deployment_monitor` | The production funnel release monitor checking ordinary deploys, on top of `funnel_deployment_comparison` (default off). Turn it on only once the meterd release that added it has settled: an older meterd crashes on a queued deploy alert. Before rolling meterd back past that release, turn it off and let queued alerts go out | The monitor checks only project releases |
| `flag_notifications` | Experiment and stale-flag notifications | `flag notify` answers `403` |
| `flag_experiment_ai_cost` | The `ai_cost` experiment metric and the AI cost guardrail (default off) | Creating an experiment with either answers `422`; running ones keep them |
| `edge_flags` | Gateway routing of variant flags | Changing routes answers `403`; the gateway serves requests unchanged |

`flags_enabled` / `FAAS_FLAGS_ENABLED=1` (off by default) is only the boot
fallback of `customer_flags`, releasing Flags to every account until an
operator writes the platform flag.

### At the beta flip (ADR-20261210122852 amendment 1)

The five flags carry operator values from the owner-only trials (`default:
false` plus an owner account rule). A stored value wins over the catalog's
new tier default, and no command deletes one, so once the release carrying
the flip has converged, write the new defaults over them (operator step-up
first: `gregalectl auth step-up`):

```
export FAAS_APID_URL=https://api.gregale.dev
for key in customer_flags edge_flags flag_notifications product_analytics saved_insights; do
  echo '{"enabled":true,"default":true}' |
    gregalectl flags set --key "$key" --file - --reason "beta flip (ADR-20261210122852)" --yes
done
```

All five go on for every plan (amendment 4). Free stays out of product
analytics by its plan: creating an ingest key or saved insight answers `402
plan_feature_gated` and every query `422`. Do not add a plan rule to the
analytics flags: it turns Free's 402 into the route gate's 404 and hides the
routes from the published API reference.

Then `gregalectl flags show --key KEY` for each: the definition equals the
catalog default and every daemon's receipt reports the new version applied.
Do not write these before the flip release: they release the features.

## Recovery

Recover a bad release by publishing or rolling back a configuration with the
current expected version. During an API outage the SDK uses the last
configuration within the freshness window, then application fallbacks. Flags
share the existing app and debugger operations; automatic rollout advancement
runs as a bounded apid reconciliation loop and is opt-in per rule. No other
scheduler or privileged daemon is involved.

## Acceptance

```bash
DATABASE_URL=postgres://... make test-flags
```

This gate builds the Node SDK and runs evaluator, SDK, gateway, API and real
PostgreSQL coverage, including attribute targeting, the gateway kill list and
the lifecycle report. Against a deployed Gregale with Flags on, the
`TestFeatureFlagsJourney` journey (`scripts/e2e-journeys.sh`) checks the same
features end to end through the CLI and a real app. The integrated scenario
targets three of four customers, checks forged context replacement, filters
their errors, and observes disablement in the same Node process after simulated
inactivity. This is application and configuration acceptance; it does not
exercise a native VM restore.

The `e2e-native.yml` hardware gate also runs
`TestFeatureFlagsNativeParkRestoreMetal` as a required test. It deploys a real
Node app, changes its configuration while parked, waits past the SDK freshness
bound, then verifies that the restored VM refreshes configuration and persists
the new decision with verified customer attribution. A skip fails the native
gate. The full runner needs the dedicated KVM host and fixtures described in
[`e2e-native-ci.md`](e2e-native-ci.md); the focused target is
`make test-flags-metal` on a suitably provisioned host.

The checks before the beta flip are listed in ADR-20261210122852.
