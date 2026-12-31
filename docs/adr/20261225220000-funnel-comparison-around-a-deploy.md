# ADR-20261225220000 · Compare a saved funnel around an ordinary deploy

- **Status:** accepted (owner 2026-12-25), on for every account since 2026-12-31 (switch `funnel_deployment_comparison`)
- **Date:** 2026-12-25
- **Extends:** ADR-20261122190000 (saved insights), ADR-20261210122852 (analytics beta)

## Context

A saved funnel can be compared before and after a release, but only a release
set activation counts as one. Almost no project has a release set: production
held 3 activations in total when this was written. Starting one (ADR-20261223170000)
cannot be undone and refuses apps that use several common features, so it is
not a fair price for "did my last deploy hurt checkout?".

The comparison itself only needs a moment. `deployment_full_traffic_intervals`
already records it for every deploy: when one deployment had all of an app's
traffic in an environment.

## Decision

1. **A deploy is a change of version at full traffic.** It is a recorded interval
   whose predecessor on the same app and environment was another deployment. This
   leaves out an app's first deploy, a canary that was given up, and the interval
   recording began with, whose start is not when that version went live.
2. **A canary's shared period counts on neither side.** The after period begins at
   full traffic. The before period ends, conversions included, where the canary
   began, because entrants in between saw either version.
3. **Each app's deploy is its own comparison.** Apps in a project share its events, so
   the result names up to 10 other deploys in the observed periods, and the latest
   project release. It does not try to say which one caused a change.
4. **Separate routes and types** under `insights/deployment-changes` and
   `insights/saved/{key}/deployment-comparison/{change}`. Release comparisons keep
   their responses, in which an activation is required.
5. **Saved comparisons join Release reviews** as kind `funnel_deployment_comparison`,
   and their drop-off paths work the same way. `funnel_release_comparison_reviews`
   gets a nullable `change_id`; each row has either it or `release_id`. Reading one
   needs MFA like a release comparison does.
6. **Release recovery stays with release sets.** It checks a fix by activation.

An app that is in an active release set has no intervals; use its release
comparison instead.

## Limits

- `DeploymentTrafficChangesMax` = 50 deploys per list, narrowed by app or deployment.
- `FunnelDeploymentOverlapsMax` = 10.
- The entry periods are limited by event retention as for releases.

## Rollout

The switch is off by default and must stay off until every apid runs a release with
this change: an older apid cannot list a review that has no `release_id`. For the
same reason, do not roll apid back past it after a deploy comparison was saved.

## Amendment 1 (2026-12-31): the release monitor checks ordinary deploys

The production funnel release monitor only checked project releases, so it was
silent for almost every project. It now takes the oldest unchecked release or
deploy, by when it took all traffic, and saves the same comparison a person
would. There is no new setting, route or table.

1. **The same switch.** With `funnel_deployment_comparison` off for the account,
   the monitor checks only releases. Deploys wait unchecked, so turning it back on
   checks those since the monitor started.
2. **Every deploy gets a review; one drop gets one alert.** All apps in a project
   share its events, so a drop shows around each deploy near it. A deploy does not
   alert when the same monitor settings already alerted about a release or deploy
   that took over within its observed periods. Its review is still saved. The
   first alert's after period includes the later deploys, and the message counts
   them. A release always alerts, as before.
3. **A deploy's check is stored under its change ID** in
   `funnel_release_monitor_checks.activation_id`. Both IDs are random UUIDs.

Before rolling meterd back past this change, turn the switch off and let queued
alerts go out: an older meterd cannot send an alert about a deploy.
