# ADR-20261219120000: Deployments that go live without a snapshot get the hosting smoke

- Status: Accepted (owner 2026-12-19)
- Date: 2026-12-19
- Related: ADR-005 (cold boot always works), deploy-path review P13
  (failed prime capture activates without a snapshot),
  `FAAS_API_HOSTING_SMOKE_REQUIRED`

## Context

imaged activates a request or service deployment one of two ways. Normally
schedd primes it, captures a snapshot, and imaged verifies the candidate
through the gateway's deployment-pinned public smoke before it moves the
live pointer, then writes the hosting receipt.

Two cases go live with no snapshot, on schedd's `deployment_ready` with a
STOPPED-instance proof: an app with ephemeral secrets (never snapshotted),
and a prime whose capture failed (P13; its first request cold boots). Both
skipped the public smoke and the receipt: the verification gate only ran
when the activation came from a snapshot. On production, where
`FAAS_API_HOSTING_SMOKE_REQUIRED=1`, a release on either path went live
without the check every other release must pass, and its deploy receipt
read `smoke: null`. The journey suite found it on 2026-12-19: a capture on
bhs-3 hit its 46.8 s budget, and `TestSandboxBrowserAccess` rejected the
unverified receipt of its test app.

## Decision

A request or service deployment activated by `deployment_ready` with no
snapshot (`ephemeral_secret` or `snapshot_failed`) is verified exactly like
a snapshot candidate: the same deployment-pinned public smoke, required when
the node requires it, the same retry and failure handling, and the same
hosting receipt. The gateway already admits one deployment-scoped instance
for a cold candidate, so the probe cold boots it.

Retries on this path come by redelivery of `deployment_ready`, with the
deployment still snapshotting, so:

- schedd's prime recovery and prime replay leave a deployment alone while
  its hosting verification is pending (a new prime would make the
  activation being verified stale);
- a redelivery that finds the STOPPED-instance proof gone after the smoke
  began fails the deployment (`deployment_verification_unavailable`)
  instead of leaving it snapshotting;
- a redelivery for a deployment its smoke already failed is acknowledged.

Worker and job deployments, which have no public HTTP route, and the
special readiness reasons (developer prime, environment branches, rehearsal
cold start) are unchanged.

## Consequences

- No release reaches production traffic on these paths without the public
  smoke; a broken one fails the deploy instead of going live.
- Activation on these paths takes one cold boot longer, the cold start its
  first request would have paid anyway.
- The deploy receipt always carries the smoke for request and service apps.
