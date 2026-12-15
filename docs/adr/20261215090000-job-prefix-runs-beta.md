# ADR-20261215090000: Jobs over a bucket prefix join beta

- **Status:** proposed (owner decisions 2026-12-15: beta for Hobby, Pro and
  Scale; the gate is the production journey plus a production load run, with
  no soak window; listing and task-request metrics and one alert land before
  the flip; the plan caps stay as they are. The catalog and docs flip in a
  separate change after a release passes the gate.)
- **Date:** 2026-12-15
- **Amends:** ADR-20261211103408 (jobs over a bucket prefix, preview), and the
  tier of the `job-object-prefix-runs` capability
- **Related:** ADR-20261210085843 (keyless bucket bindings beta), the pattern
  this follows; ADR-20261023115741 (capability flags)

## Context

Jobs over a bucket prefix are a preview (`job-object-prefix-runs`, Hobby, Pro
and Scale, off unless the flag allows the account). A run lists the objects
under a prefix, makes tasks of them, and gives each task a run-scoped storage
credential and its object list. What is built, all merged and none released
yet:

- **The feature** (#8736): `--prefix`, `--match`, size and time filters,
  `--per-task`, `--skip-if-exists`, `--output-prefix`, `--presign`, a job's
  stored prefix with `--incremental`, version pinning, the OpenAPI, SDKs,
  docs and the production journey `TestJobOverBucketPrefix`.
- **GitOps schedules** (#8755, amendment 1): `schedule.input_prefix` in an
  environment definition.
- **Replaying failed inputs** (#8782, amendment 2): `gregale job replay`
  reruns a prefix run's failed tasks over the same objects.

What is missing for beta:

- No production evidence. The journey has never run on production.
- No measure of the two things apid does for a prefix run: list the bucket,
  and answer each task's credential and object-list requests. Nothing counts
  either, so neither a load run nor operators can tell whether they work.

## Decision

1. **Beta for Hobby, Pro and Scale.** The capability turns on for every
   account on those plans through the tier default. Free stays without it:
   its objects-per-run cap is 0.
2. **The plan caps stay.** Objects per run 1,000 / 25,000 / 100,000 (Hobby,
   Pro, Scale), 1,000,000 objects scanned per listing, 64 live credentials
   per task attempt (`pkg/api/limits.go`). They are revisited with the load
   run's numbers, not before.
3. **Measure first** (this change). apid counts:
   - `apid_job_prefix_listings_total{result}`, one per listing attempt.
     `result` is `listed`, `empty`, `cancelled`, `lease_lost`, `refused`,
     `retrying` or `failed`. `refused` is an attempt the customer's job,
     bucket or plan stopped (the bucket was deleted, the selection is over
     the plan's caps, the object-storage budget is reached; a reached budget
     is still retried, since it may clear); `failed` is one the platform
     caused (object storage unavailable, an unreadable run request) or a
     listing that kept failing until its attempts ran out; `retrying` is a
     transient error the lister retries later. Which result an attempt
     counts as never changes whether it is retried.
   - `apid_job_prefix_listing_duration_seconds`, from claim to a `listed` or
     `empty` result.
   - `apid_job_prefix_task_requests_total{route, result}`, one per runtime
     request. `route` is `credentials` or `objects`; `result` is `served`,
     `refused`, `not_enabled`, `bucket_unavailable`, `limit`, `canceled` or
     `unavailable`. Only `unavailable` is apid's fault.

   Every series exists from startup.

   `FaasJobPrefixRunsFailing` (warn, `job_dispatch`, runbook
   `FaasWorkflowsAndJobs.md`) fires when, for 10 minutes, `failed` and
   `retrying` make up more than 5% of listing attempts that reached a result,
   or `unavailable` makes up more than 5% of task requests apid should have
   served. Customer refusals, cancellations and lost leases are in neither
   side of either ratio.
4. **The gate.** The flip waits for a release containing #8736, #8755, #8782
   and this change. That release must pass on production:
   - **the production journey**, `TestJobOverBucketPrefix`, on an account
     with the capability allowed. Besides the preview's steps it now replays a
     failed input after the input is fixed, and checks that a job storing its
     prefix with `--incremental` lists only the objects written since its last
     successful run;
   - **a production load run**, `tests/load/job-prefix-runs/run.sh`: 5,000
     objects, three prefix runs over them at once, 50 objects per task (300
     tasks). To pass:
     - every run succeeds and writes one output per object;
     - apid's readout shows three `listed` listings, no `failed` or
       `retrying` listing, and no `unavailable` task request;
     - listing p95 under 60 s.

   The GitOps schedule (amendment 1) is not in the gate because production
   cannot reach it: the GitOps worker that applies environment definitions
   and creates managed scheduled Jobs runs only in isolated development
   acceptance (`FAAS_DEV`, `GREGALE_GITOPS_ACCEPTANCE` and
   `FAAS_ENVIRONMENT_GITOPS_ACCEPTANCE_ENFORCEMENT`), and production GitOps
   enforcement stays closed until its native acceptance passes
   (`docs/environment-gitops.md`). Every prefix run a production customer
   can start goes through the CLI and API paths the journey and load run
   check. A GitOps-scheduled listing uses the same lister, credentials and
   dispatch; its own apid and schedd tests cover the schedule. When GitOps
   enforcement opens on production, its acceptance adds a prefix schedule.
5. **The flip** is a separate change after the gate passes: the catalog's
   maturity becomes `beta`, `docs/jobs.md` drops its preview note, and the
   CLI stops marking the flags as preview.

## Consequences

- Operators see listing and task-credential health before customers depend
  on it, and the alert pages nobody: it is a warning, like the keyless one.
- The journey grows two steps and about two more task runs. It still needs
  the capability allowed for the journey account until the flip.
- A failed load run blocks the flip, not the release. The caps change only in
  a later amendment that cites the load run's numbers.
