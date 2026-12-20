# One app's slow first reply does not degrade App execution

Date: 2026-12-19
Status: Accepted (owner 2026-12-19)
Amends: ADR-20261025131406 (two failing accounts, now also for wake p95);
ADR-20261123170000 (platform wake exclusions); spec §6.3 (platform wake
boundary), §12 (public SLOs)

## Context

The public status page marks App execution degraded when the 30-minute
platform wake p95 (`gateway_platform_wake_latency_seconds`) is above 350 ms
and the window holds at least 20 wakes (`statusWakeP95Query`,
`applyStatusIndicatorBreaches` in `pkg/apid/apidserver/status.go`). Spec §6.3
ends the platform interval at the first upstream byte. A restored app's own
work before it sends its response headers therefore counts as platform
latency.

On 2026-12-19 the page showed App execution degraded from about 11:12 to
11:32Z, during the rc.414 node rollout. Platform wake p95 was 650–1,100 ms
with 20–22 wakes per 30 minutes. Five wakes above the target set it:

- Four came from one free-plan app. Its restores are fast: schedd wake RPC p50
  is 15 ms and p95 197 ms. Its warm requests answer at p50 13 ms. But its
  first reply after a wake takes p50 855 ms and p95 13.9 s. 33 of its 49 wakes
  over the previous 48 hours were above 500 ms, with or without a release.
- One came from a second account's app, created that day, whose first upstream
  byte was never stamped. The gateway then records the full request duration
  ("wake-timing first-byte stamp missing" in `pkg/gateway/handler.go`). Spec
  §6.3 excludes that time ("the rest of the application response").

The phase breakdown agreed. `internal_proxy` p95 rose from 47 ms to about
860 ms, while queue and scheduling, the vmmd restore phases and the snapshot
tier stayed unchanged. The rollout's only part was raising the wake count
above 20, as restarted instances woke again. The same slowdown followed rc.412
on 2026-12-18 but stayed under the 20-wake floor.

ADR-20261025131406 answered the same question for deployment success: a
platform problem reaches more than one tenant, so one account's failures do
not degrade the page. That ADR left wake p95 unchanged.

## Decision

1. **Unstamped wakes leave the platform series.** If a wake's first upstream
   byte was never stamped, the wake is excluded from
   `gateway_platform_wake_latency_seconds` and its phase breakdown. It is
   counted in `gateway_platform_wake_excluded_total{reason="first_byte_unstamped"}`,
   pre-instantiated at 0. The app's own wake latency and
   `gateway_wake_request_latency_seconds` keep their current full-duration
   sample. A wake that also reported a startup OOM, came from a deployment
   smoke, or fell in the snapshot grace keeps that reason.

2. **A wake p95 breach needs over-target wakes from two accounts.** The gateway
   counts each wake it records in `gateway_platform_wake_latency_seconds`
   above `api.StatusTargetWakeP95MS` in
   `gateway_platform_wake_over_target_total{app}`. A wake p95 breach degrades
   App execution only when, in the same 30-minute window, that counter rose
   for apps of at least two distinct accounts.
   - apid maps apps to accounts through the store. An app whose row no longer
     exists counts as its own account, as in ADR-20261025131406.
   - Accounts in `status_excluded_account_ids` count like any other. The
     platform's own probe apps are the clearest evidence of platform latency.
   - If the counter query or an app lookup fails, the breach stands: the page
     over-reports rather than hides a fault. The same holds when the p95 is
     above target but the counter rose for no app, which is what gateways
     older than this ADR produce.
   - The published wake p95 value is unchanged. So are
     `FaasPlatformWakeLatencySLOBreach`, the release gate,
     `faas_slo_platform_wakes_within_350ms:ratio_30d`, and states driven by
     `public_status` alert labels.

## Consequences

- One app whose first reply after a restore is slow no longer degrades App
  execution. Typical causes are reconnecting a database, lazy imports, or a
  slow handler. Its wakes still raise the published p95 and the SLO series.
  They stay visible per app in `gateway_app_wake_latency_seconds{app}` and in
  the new counter.
- This indicator no longer shows a platform fault that, in a given window,
  slows wakes for only one account, for example when only one tenant's apps
  wake. Alert rules with a `public_status` label and operator incidents still
  publish such a fault. With wakes from two or more accounts, a platform-wide
  slowdown degrades the page as before.
- A gateway path that never stamps the first byte now drops out of the
  platform series instead of inflating it. The excluded counter shows it. A
  sustained rate is a gateway bug to fix, not noise.
- `gateway_platform_wake_over_target_total` has a series only for apps that had
  an over-target platform wake, so its size is bounded by the number of apps,
  like `gateway_app_wake_latency_seconds{app}`.
- The status cache runs one more Prometheus query per refresh. It looks up
  apps only while the p95 is above target.
- On 2026-12-19 the two decisions together would have kept the page
  operational. The unstamped wake leaves the series, and the remaining
  over-target wakes came from one account.
- While the fleet mixes gateway versions, only the newer gateways' slow wakes
  name their apps. A breach whose slow wakes all came from older gateways
  stands as before, so the rule only takes effect after the rollout.

## Rejected alternatives

- **End the platform interval when the request reaches the guest** (drop the
  app's time to first byte from `gateway_platform_wake_latency_seconds`). This
  changes the release gate's definition (spec §6.3, V2). It would also hide
  platform costs that only show on the first request after a restore, such as
  faulting snapshot memory in on first touch. The status page needs a rule
  about one tenant, not a different gate.
- **Raise the 20-wake floor or lengthen the window.** That delays showing a
  real fleet-wide slowdown in quiet hours. With more traffic, one busy slow app
  still sets the p95.
- **Take each app's median, then the p95 across apps.** That changes what the
  published number means, and it is harder to explain on a public page than
  "more than one tenant is affected".
- **Exclude known-slow apps by an operator list.** It goes stale and needs
  constant upkeep, and an excluded app's real platform-caused slowness would
  disappear with it.
