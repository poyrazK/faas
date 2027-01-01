# ADR-20261224150000: A canary can start with chosen customers

- **Status:** accepted (owner decisions 2026-12-24); ships as preview, off
  except for allowed accounts
- **Date:** 2026-12-24
- **Amends:** [ADR-122](122-safe-releases.md) (canary ladder),
  [ADR-1321](1321-evidence-paced-default-rollouts.md) (when a stage may end)
- **Related:** ADR-570 (public routing snapshot), ADR-20261124212701 (edge
  flags), ADR-20261217171317 (customers by reference, tenant plans),
  ADR-20261119102741 (cohorts), ADR-20261020085706 (approvals)

## Context

A canary picks requests at random. A team often wants the opposite: ship to
its own account, to a design partner or to its beta customers first, and to
everyone else only once those customers are fine. Feature flags can do that
inside one release, but not for a change that has no flag, such as a
dependency upgrade.

`Gregale-Version-Key` keeps a customer on one revision; it does not choose
which revision. The gateway already verifies customers (consumer keys, tenant
hostnames, tenant JWTs) and already caches their plan and cohorts for flags.

## Decision

1. **The audience.** A canary may name verified platform customers (tenant ID
   or `ref:EXTERNAL_REF`), tenant plans and analytics cohorts. A customer who
   matches any of them is in the audience. apid resolves references to tenant
   IDs when the deployment is created.
2. **A customer stage comes first, then the usual ladder.** During the
   customer stage the release has 0% of general traffic and all traffic of its
   audience. Then the chosen preset runs for everyone (default `adaptive`).
   The audience stays on the new release until the rollout ends.
3. **Everyone else, and every request without a verified customer, stays on
   the serving release** during the customer stage. Afterwards they follow the
   percentages.
4. **When the customer stage ends.** The set time has passed (default 1 hour,
   5 minutes to 24 hours) **and** the audience has sent at least 20 real
   requests. Synthetic probes never count. Without enough requests the release
   waits 24 hours past the set time and is then aborted. A regression, a
   failed release gate, an OOM kill or a crash loop aborts at any time.
5. **Every plan.** The capability starts as preview.

## How it works

- **Storage.** apid rewrites the request into a `custom` ladder whose first
  stage is `{percent: 0, duration, audience}`, in the existing
  `deployments.canary_stages`. There is no migration, and retries and
  scheduled releases carry the audience as they carry any ladder. Custom
  stages gain `min_duration`, so the `adaptive` stages keep their pacing. Both
  fields are written by apid only; a request that sets them is refused.
- **Routing.** The public routing view reads the audience of an in-flight
  canary with the live deployments it already reads, so no request adds a
  database read. Selection runs after every identity gate and in this order:
  host, project release, revision pin, **audience**, session, version key,
  weights. Plan and cohort lookups use the flag caches and happen only while
  an audience names a plan or cohort. A lookup that fails reads as "not in the
  audience", so that customer gets the serving release.
- **Judging.** meterd holds the stage until it has the time and the requests.
  The circuit breaker compares with the serving release as usual. When the
  serving release has too few requests to compare with, clean audience traffic
  (below the breaker's 5% error floor, no OOM kill, no restart) is enough.
  apid checks both conditions again before it moves the stage, so an older
  meterd cannot skip them.
- **Deadline.** The stuck-rollout guard aborts any stage after 30 minutes. For
  a customer stage it waits for the set time plus 24 hours.
- **Evidence on Free.** Free keeps no request telemetry. While an app's canary
  is in its customer stage, apid keeps the app's rows (at most 300 a minute)
  to judge it, and retention leaves them until the stage ends. They feed no
  analytics.
- **At 0% but serving.** `Deployment.CanaryServes` is the test for a canary
  with users on it. Sidecar ingress, security quarantine, release-gate and
  route probes, profile checks, route health, config restarts, the
  `min_instances` floor and pressure parking use it instead of a traffic
  share above 0%. As in any canary, two live releases with different primary
  ingress sidecars fail closed.
- **Approvals** count the customer stage as stage 1. Waiting there counts the policy's
  timeout from the first recorded wait, because the stage ends on requests and
  not at a time known in advance.
- **Emergency recovery.** Automatic aborts for an expired worker lease or a
  crash loop looked for a candidate above 0% traffic; they now also cover a
  release in its customer stage.

## Limits

100 customers, 10 plans and 10 cohorts per release (`pkg/api/limits.go`).

Refused with an explanation: a first release (nobody else could be served), an
app that is not in request mode, a preview or non-production environment, and
an app served through a project release, whose apps must switch together.
Async routes and calls between apps do not use the audience.

## Rejected alternatives

- **A header the client sends.** Anyone could opt in, and most callers cannot
  change their client.
- **Hashing customers into the percentage.** It keeps a customer on one
  revision but still chooses at random; `Gregale-Version-Key` does this today.
- **A separate audience table.** It would need its own lifecycle for aborts,
  retries and scheduled releases, which the ladder already has.
- **Advancing on probes.** A quiet app would leave the customer stage after a
  minute, before any chosen customer had used the release.

## Consequences

- A release with an audience takes at least the set time plus the ladder.
- Traffic before the customer signs in (a login page, for example) is not
  verified, so those requests are served by the old release. Both releases
  must work with the same browser assets and session format.
- A tenant's plan or cohort can change during a rollout, and the customer then
  moves between releases within about a minute.
