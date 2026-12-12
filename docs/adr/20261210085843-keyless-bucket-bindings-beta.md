# ADR-20261210085843: Keyless bucket bindings join beta

- **Status:** proposed (owner decisions 2026-12-10: beta for Hobby, Pro and
  Scale; the gate is the production journey plus a production load run, with
  no soak window; bindings stay keyed unless asked; credential metrics and an
  alert land before the flip. The catalog and docs flip in a separate change
  after a release passes the gate.)
- **Date:** 2026-12-10
- **Amends:** ADR-20261208152756 (keyless bucket bindings, preview), and the
  tier of the `object-storage-keyless-bindings` capability
- **Related:** ADR-20261207194149 (Issues beta) and ADR-20261123074615 (core
  realtime beta), the pattern this follows; ADR-20261023115741 (capability
  flags); ADR-20261122191423 (workload object-storage credentials)

## Context

Keyless bindings are a preview (`object-storage-keyless-bindings`, Hobby, Pro
and Scale, off unless the flag allows the account). With one, an app gets
30-minute workload credentials from the platform instead of a stored S3 key.
What is built, all merged and none released yet (the newest release, rc.401,
predates them):

- **The binding** (#8616): `gregale add bucket --keyless`, `keyless: true` in
  gregale.yaml, in-place conversion of a keyed binding, issuing scoped to the
  binding's environment, AWS SDK defaults (`AWS_CONTAINER_CREDENTIALS_FULL_URI`,
  `AWS_ENDPOINT_URL_S3`, `AWS_REGION`), the probe, the OpenAPI and SDKs.
- **The production journey** (#8635, `tests/journeys/object_storage_keyless_test.go`):
  a stock AWS SDK app round-trips an object with no stored key, conversion
  stops the old key, and a deleted binding stops issuing.
- **Environment clones** (#8649, ADR-20261208152756 amendment 1): full and
  checkpoint clones copy a keyless binding as keyless.
- **Migration help** (#8664, amendment 2): `gregale app binding object-storage
  audit` lists stored-key bindings, and `convert <app> --all` switches an app's
  bindings at once.

What is missing for beta:

- No production evidence. The journey has never run on production.
- No measure of credential issuing. Nothing counts the issuing endpoint's
  answers, so neither a load run nor operators can tell whether apps are
  getting credentials.

## Decision

1. **Beta for Hobby, Pro and Scale.** The capability turns on for every
   account on those plans through the tier default. Free stays without it:
   Free cannot bind buckets to compute.
2. **Bindings stay keyed unless asked for keyless** until GA, as
   ADR-20261208152756 says. `gregale add bucket` and gregale.yaml create a
   keyed binding unless `--keyless` or `keyless: true` is given. Code running
   outside Gregale cannot use a keyless binding, so making keyless the default
   would break it.
3. **Measure issuing first** (this change). apid counts
   `apid_workload_object_credentials_total{grant, result}`:
   - `grant` is `keyless` or `uses`;
   - `result` is `issued`, `not_granted`, `bucket_required`,
     `bucket_not_found`, `limit` or `unavailable`.

   All twelve series exist from startup.

   `FaasWorkloadObjectCredentialsFailing` (warn, `object_storage`, runbook
   `FaasObjectStorage.md`) fires when `unavailable` and `bucket_not_found`
   make up more than 5% of requests for 10 minutes. Refusals that come from
   customer configuration (`not_granted`, `bucket_required`, `limit`) stay out
   of the ratio.
4. **The gate.** The flip waits for a release containing #8616, #8635, #8649,
   #8664 and this change. That release must pass on production:
   - **the production journey**, `TestKeylessBucketBinding`, on an account
     with the capability allowed. It must also show `audit` listing the keyed
     binding and `convert --all` switching it, and an environment clone of the
     app coming out keyless;
   - **a production load run**, `tests/load/keyless-bindings/run.sh`, against
     the journey's app on a keyless binding. It runs at 20 round trips/s for
     5 minutes, each round trip a fresh SDK client, a credential fetch through
     the loopback endpoint, and a signed PUT and GET. To pass:
     - no failed round trip;
     - every credential a workload credential (`GRGW…`);
     - round-trip p95 under 1.5 s;
     - apid's readout shows keyless credentials issued, and no `unavailable`
       or `bucket_not_found`.

     It needs the owner's explicit OK at the time of the run, as every
     production load does. The evidence goes to
     `docs/ops/evidence/<date>-keyless-beta-load/`.

   No soak window. The alert above covers regressions after the flip.
5. **The flip** comes in a separate change after the gate passes:
   - catalog maturity `preview` → `beta`, and the tier default on for Hobby,
     Pro and Scale;
   - the preview banner comes off the keyless section of
     `docs/object-storage.md`;
   - the capability's row in `docs/ga-capability-inventory.md` moves to beta.

   Any stored flag rows for the capability that would override
   the tier default get their default set to true when the flip lands, as with
   Issues.

## Consequences

- Operators can see credential issuing for keyless bindings and for `uses:`
  grants, which had no signal before.
- Beta customers see the keyless commands in help and completion. Their
  existing bindings do not change until they convert them.
- GA still needs these, recorded here so beta does not drift into them:
  - deciding whether keyless becomes the default;
  - the Node and Python SDK helpers on npm and PyPI;
  - a published customer page that leads with keyless.

## Alternatives considered

- **A 7-day soak instead of a load run.** Rejected by the owner. The load run
  gives a direct answer under traffic, and the alert covers the time after.
- **Keyless by default at beta.** Rejected. It breaks code outside Gregale
  that reads a stored key, and the migration commands make opting in cheap.
- **Pro and Scale only.** Rejected. Hobby already has compute bucket
  bindings, and keyless is the safer kind.

## Amendment 1 (2026-12-10): what the metric and alert count

A review of the first version found that the alert and the load run did not
measure what this ADR says they gate. This amendment replaces the parts of
Decision 3 and 4 below; the rest stands.

- **Missing buckets are not a platform failure.** A bucket that was deleted
  or is not ready yet is the customer's state, so `bucket_not_found` leaves
  the alert. The alert counts `unavailable` only.
- **The ratio is over answers apid could give.** The denominator is `issued`
  plus `unavailable`, so a burst of refusals no longer hides a failure, and
  the alert also needs more than 0.01 `unavailable` per second so one failed
  request on a quiet node does not page.
- **Every request is counted.** Requests apid refused before it knew the
  grant (a bad workload token, an instance in the wrong stage, a missing
  route, a malformed body, an exhausted API request budget) were not counted
  at all. They now count with grant `none`:
  - `caller_refused` when the caller is not a live instance of the app or
    the request is malformed;
  - `limit` when the account's API request budget is spent;
  - `unavailable` when apid could not read the store to check the caller.
    The caller check used to answer 403 when Postgres failed, so an outage
    looked like refusals and the alert stayed silent. It now answers 503
    `workload_caller_unavailable` for every workload binding route.
- **guest-init holds a 5xx for 5 seconds.** A 403 was cached for 30 seconds;
  an uncached 503 would have sent apid one request per SDK client while its
  store struggled. Older guest-init builds keep refetching until the runtime
  release that carries this reaches them.
- **Early client cancels are not failures.** A request whose client went
  away within 5 seconds counts as `canceled`. guest-init gives apid 10
  seconds, so a cancel after 5 seconds or more is a hung store and counts as
  `unavailable`.

The metric is now `grant` in `keyless`, `uses`, `none` and `result` in
`issued`, `not_granted`, `bucket_required`, `bucket_not_found`, `limit`,
`caller_refused`, `canceled`, `unavailable`: 24 series, all present from
startup.

**The load run.** guest-init caches a workload credential until 5 minutes
before it expires, so an instance asks apid about once every 25 minutes, not
once per round trip. The run's traffic tests the loopback endpoint and the S3
gateway's credential check; apid sees one fetch per instance. `run.sh` takes
`APP` and restarts it with `--fresh --wait` before the run, so the run's
instances must fetch, and only then requires keyless credentials issued.
Every run requires no keyless `unavailable`. The metric is platform-wide and
carries no app; while the capability is in preview only test accounts hold
keyless bindings, so the keyless series is the run's own. Failures on other
grants are printed, not failed on.

## Amendment 2 (2026-12-10): the gate's journeys, and clones before the flip

The production journey named in Decision 4 now has two tests:

- `TestKeylessBucketBinding` binds keyless, round-trips, and revokes. It then
  binds the bucket again with a stored key, checks that `audit` lists it,
  switches it with `convert --all --yes --wait`, and round-trips again with a
  workload credential and no key in the app's environment.
- `TestKeylessBucketClone` makes a full environment clone of a project whose
  production workload holds a keyless binding. It checks that the clone's
  workload has no stored key and reads and writes its own bucket with a
  workload credential.

Full environment clone admission (ADR-590) is off on production. The owner
decided to keep the clone step in the gate: the flip waits until admission is
back on and `TestKeylessBucketClone` passes on production. It is not deferred
to GA, and evidence from a test box does not replace it.

## Amendment 3 (2026-12-10): the clone step moves to GA

Amendment 2 kept a full environment clone in the beta gate. A full clone
copies a bucket only when the bucket's versioning is on and has propagated:
any other bucket blocks admission with `object_versioning_required`. The
production storage region does not support versioning, so no app with a
bucket can be fully cloned on production today, keyed or keyless, even with
clone admission on. Keeping the step would hold the beta with no date.

The owner moved the step to GA:

- The beta gate is `TestKeylessBucketBinding` (bind, round trip, revoke,
  `audit`, `convert --all`) and the load run, on production.
  `TestKeylessBucketClone` stays in the suite. It skips while full clones
  are refused. It becomes a GA check once production storage supports
  versioning and full clones can publish a workload that declares buckets.
  Publication still waits on the independent bucket copy proof
  (`ErrProjectEnvironmentCloneResourcePublicationProof`, ADR-590), for keyed
  and keyless bindings alike.
- Until then, `TestPGFullCloneCopiesKeylessBindingKeyless` covers the copy. It
  runs a full clone against Postgres, with a versioned bucket, through
  admission, capture, object copy and credential preparation, up to that
  publication gate. It checks that the stage's copy is keyless with no stored
  key. Writing it found two places that assumed a binding's six keyed
  variables, the clone preparation proof and the environment qualification
  receipt. Both now accept the keyless set. The per-stage tests from
  amendment 1 of ADR-20261208152756 stay.
- The journey account needs the `object-storage-keyless-bindings` preview to
  run the gate. An operator allows it for that account when the gate runs.
