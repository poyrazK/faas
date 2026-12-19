# Check PostgreSQL before an environment promotion

Before you promote into an environment with managed PostgreSQL, Gregale can
show whether its databases have recent restore drills and verified backups,
check that a staged writer rehearsal passed for the exact pair of releases,
and check that the destination schema has not drifted from a reviewed
baseline. Pass the writer
evidence or schema baseline to `environment promote` to enforce those checks
again when the promotion is admitted.

## Review PostgreSQL recovery before promotion

```sh
gregale environment preview shop --from staging --to production
gregale environment preview shop --from staging --to production --json
```

If your credential has `postgres:read` or `admin` and your organization role
permits database reads, the preview includes the `postgres_recovery` advisory
where managed PostgreSQL restore drills are available. It groups the destination release's runtime bindings by database and uses
recorded restore drills for each database's current data lineage. The default freshness window is seven days.

`ready` means all applicable bound databases have current passing evidence. `attention`
identifies databases that need review, `unknown` indicates an incomplete lookup,
and `not_applicable` means the destination has no bindings eligible for restore drills.
For each database, the preview shows the affected workload and variable name,
the latest recorded run and last passing check when available, and a read-only
follow-up command if review is needed.

Where portable backups are available, add `--backup-max-age` to review the
latest delivery for each bound destination database. The age is measured from
the archive's original capture. A newly delivered archive stays unverified until
its own check passes and cleanup completes. Any older passing receipt remains
visible. Shared databases get one check and list every destination binding.

```sh
gregale environment preview shop --from staging --to production --backup-max-age 24h
```

Add `--json` to read each verdict at `postgres_recovery.databases[].backup_check`.
The advisory can also be requested with `backup_max_age=24h` on the HTTP preview.
The enclosing recovery status continues to describe restore drills.

This report is advisory. New restore-drill and backup results update the advisory
independently of the promotion hash and approval. Source qualification and
destination health checks still apply.

## Check staged PostgreSQL writer evidence before promotion

Generate a version 1 JSON manifest from the current releases for one
workload, tracked PR, and migration.

```sh
gregale environment writer evidence shop --from staging --to production \
  --app checkout --pr 42 --migration apps/checkout/migrations/add_order_state.sql \
  --out postgres-writer.json
```

The command resolves the destination commit as the base SHA and the source
commit as the head SHA. It saves the manifest to a new file after the exact
retained rehearsal passes. If the pair has changed, the output shows the
current release commits and the retained rehearsal's commits when available.
Add `--json` for the verdict and, after a successful save, the manifest and file
path. Blocked checks exit with code 1 and leave the destination path untouched.
Use `--check` in place of `--out` to check the current releases without
creating a file. A passing `--check --json` includes the verified manifest.

```sh
gregale environment preview shop --from staging --to production \
  --postgres-writer-evidence postgres-writer.json --json

gregale environment check shop --from staging --to production \
  --profile gregale-qualification.yaml --postgres-writer-evidence postgres-writer.json --json
```

Use a personal workspace credential with project environment access and
PostgreSQL read access. Both releases must be GitHub deployments from the
workload's linked repository and source directory. For a release copied by
a previous promotion, Gregale uses its retained promotion history to find
the original build's source directory. An active release set pins the
deployment. A legacy traffic route must have a single deployment
serving all traffic. Gregale looks up the retained rehearsal for the
selected PR and verifies the commits and migration. If squash merging
changes the source commit, the check needs evidence for the new pair.

The `postgres_writer` result shows both deployment identities, the writer
run ID when available, case verdicts, and commit-pinned rerun arguments.
Closing a PR can preserve evidence for its last tracked pair while the
receipt is retained. A moved pair, unavailable evidence, or a failed
writer case blocks the preview or check.

Pass the same manifest to enforce the check during promotion.

```sh
gregale environment promote shop --from staging --to production \
  --postgres-writer-evidence postgres-writer.json --yes --wait
```

The preview binds the reviewed migration, commit pair, and rehearsal run to
the promotion token. Gregale checks that evidence at admission and again
before a queued operation can prepare a candidate or run a migration.
With PostgreSQL read access, `gregale environment status --json` reports
`writer_receipt.admission` and, when checked, `writer_receipt.dispatch`.

Both `environment status --json` and `environment promote --wait --json`
include a `postgres_writer` summary when writer evidence is available. Its
`phase`, `status`, and `code` describe the latest recorded check.

- `poll_promotion` provides the exact status command for the existing
  promotion while its queue deadline is open, including during a temporary
  evidence outage.
- `review_new_plan` directs you to check the current releases with
  `environment writer evidence --check` after the queue deadline elapses or
  the reviewed release or rehearsal changes. Review new evidence before
  approving another promotion.

Use `postgres_writer.follow_up.command_args` as an argument array, with
`gregale` as the first element. A local `promote --wait` timeout exits
with code 3. The wait receipt includes a `resume_command` when following the
same promotion is still the next step.

## Check staged writer evidence in GitHub Actions

Set `postgres-writer-evidence: postgres-writer.json` on the
[Gregale environment preflight Action](../.github/actions/environment-preflight/README.md)
and check the reviewed manifest into the repository. The Action qualifies
staging first and asks for a staged writer verdict on the two live releases
using its existing environment read and qualify scopes. It reports the
writer status, code, and retryability. If production has moved, the job
summary shows the running production commit, the reviewed rehearsal base,
and the next step. Only a passing writer verdict allows the preflight to
succeed.

Pass the same manifest to the promotion job so Gregale enforces the writer
check if either release changes after CI completes.

## Check destination PostgreSQL schema during preflight

Save one approved public-schema snapshot for each managed PostgreSQL database
bound to the named destination environment. Shared databases need one snapshot.
Version 1 accepts up to 36 databases per manifest.
Build a manifest of the reviewed schema digests and commit it with the
promotion workflow for review. The manifest contains database and environment
IDs and SHA-256 digests. Keep the full schema snapshots in private storage.

```sh
gregale postgres schema capture orders --app checkout --env production \
  --out orders-approved.json
gregale postgres schema generate orders-approved.json \
  --out postgres-schema.json
gregale environment preview shop --from staging --to production \
  --postgres-schema-baselines postgres-schema.json --json
```

Pass the same `--postgres-schema-baselines` file to `gregale environment check`
with the source qualification profile, or set the
[`postgres-schema-baselines` Action input](../.github/actions/environment-preflight/README.md).
The preview verifies that the manifest covers exactly the destination's
managed PostgreSQL bindings. It exposes the `postgres_schema` verdict and a
code for each database. Drift, a missing baseline, or an incomplete catalog
blocks preflight. Catalog reads may wake suspended databases. A catalog that
exceeds the snapshot size limit needs review before another promotion is planned.

The CI preflight also verifies that the returned verdict covers the exact
reviewed manifest fingerprint. The Action summary shows the fingerprint and
the recommended next step. Workflows can use `postgres-schema-code` and
`postgres-schema-next-action` to tell a retryable catalog check from drift,
a binding change, or unverified evidence.

To investigate `compare_baseline`, supply the same reviewed manifest and one
approved private snapshot for each database listed in it:

```sh
gregale postgres schema compare --manifest postgres-schema.json \
  approved-schemas/*.json --json
```

The command verifies every snapshot's destination and digest before making
API requests. It then reads the public catalog for each original binding and
reports added, removed, and changed objects by database. Use the same
`--org` selection as the snapshot capture for a company project. The
command requires app and binding read access plus `data:read` for catalog
inspection.

The JSON report includes a code and next action for each database. Exit
status is 0 when all databases match, 1 when checks finish with confirmed
drift, and 2 when any check cannot be verified. An incomplete report keeps
any drift already confirmed. The report contains object names and change
actions. Use the single-database `gregale postgres schema check --baseline`
command to see the before and after definitions.

When drift is expected, ask the same comparison to prepare a review bundle:

```sh
gregale postgres schema compare --manifest postgres-schema.json \
  approved-schemas/*.json --candidate-dir ./schema-candidate --json
```

Choose a new directory under an existing writable parent.
After verifying every database in the manifest and finding drift, Gregale
writes the same catalog observations to `snapshots/`, the change summary to
`review.json`, and the proposed digest manifest to `postgres-schema.json`.
The JSON result reports `candidate.status: review_required`, the approved
and proposed fingerprints, and the affected database IDs. Keep the bundle
private because the snapshots contain catalog definitions.

If every database matches, the candidate status is `unchanged`. An
incomplete check or failed write reports `not_published` and keeps the
available comparison findings. A published candidate exits 1 because the
comparison found drift. An incomplete check or failed write exits 2.

Verify a candidate against the current approved manifest and its snapshots
before adopting it:

```sh
gregale postgres schema review ./schema-candidate --manifest postgres-schema.json \
  approved-schemas/*.json --json
```

The review command works offline. It verifies both sets of snapshots and
recomputes the object changes for each database. When passing a bundle to
another reviewer, pass `candidate.candidate_manifest_sha256` from the
comparison's JSON result to `--expected-candidate-sha256`. A verified bundle
exits 0 with `ready_for_review`. Verification failures exit 2 and include a
code such as `approved_baseline_changed`, `candidate_snapshot_mismatch`, or
`candidate_review_mismatch`.

After reviewing the changes, save a new approved baseline and its private
snapshots together. Use the candidate fingerprint you confirmed during review:

```sh
gregale postgres schema adopt ./schema-candidate --manifest postgres-schema.json \
  approved-schemas/*.json --expected-candidate-sha256 "$REVIEWED_SHA256" \
  --out ./approved-v2 --json
```

Adoption works offline. It rechecks the candidate and the current approved
baseline before publishing `postgres-schema.json`, `snapshots/`, and
`adoption.json` in the new directory. Keep the snapshots private. If the
approved manifest changed, adoption exits 2 with `approved_baseline_changed`
so you can review a fresh candidate. An existing output directory blocks
adoption and preserves its contents.

On success the receipt includes the previous and adopted fingerprints, the
affected database IDs, and `preflight_args`. Replace `PROJECT` and `SOURCE`
with the project and source environment slugs, then run live preflight with
the adopted manifest and create a fresh promotion plan.

Pass the reviewed manifest to promotion to enforce the same check when the
operation is admitted and again before a queued operation starts.

```sh
gregale environment promote shop --from staging --to production \
  --postgres-schema-baselines postgres-schema.json --yes --wait
```

The manifest is opt-in per promotion and its fingerprint is part of the
approval identity. Promotion status includes a `schema_receipt` with the
manifest fingerprint, check time, and verdict for admission and, if queued,
dispatch. Managed PostgreSQL read access adds per-database verdicts. If the
catalog is temporarily unavailable at admission, the API marks the refusal
as retryable and leaves the approval and idempotency key available.

`environment status --json` and `environment promote --wait --json` also
return `postgres_schema` with the latest verdict, the approved manifest
fingerprint, and the next action. `poll_promotion` supplies the exact status
command while a queued promotion can still retry the catalog check. Schema
drift, a changed database inventory, or an elapsed queue deadline returns
`review_new_plan`. Use the approved baseline identified by the fingerprint
to review the destination before approving another promotion.

When both schema and writer evidence are present, `postgres_next_gate`
names the summary to follow first. A schema verdict that requires review
takes priority over a temporary writer outage. The individual summaries
retain their latest observed verdicts.

## Verify a PostgreSQL baseline change in a pull request

For a private CI handoff, export the evidence after reviewing the candidate:

```sh
gregale postgres schema review ./schema-candidate --manifest postgres-schema.json \
  approved-schemas/*.json --expected-candidate-sha256 "$REVIEWED_SHA256" \
  --handoff-out ./schema-handoff --json
```

Keep the new directory in private artifact storage. It contains approved and
candidate snapshots, the candidate manifest, and `handoff.json`. The receipt
records both manifest fingerprints and each evidence file's checksum. Pass
the `.handoff.sha256` from the trusted review output separately from the files.

Commit the adopted digest manifest and use the
[PostgreSQL baseline check Action](../.github/actions/postgres-schema-baseline-check/README.md)
to verify it against the base commit's approved manifest and the privately
reviewed candidate. The Action reads both Git commits and reports the affected
database IDs and a stable reason code. A passing check provides the exact
digest manifest to use as `postgres-schema-baselines` in live preflight.

When the private handoff lives in GitHub Actions artifact storage, prepare
an artifact receipt in the trusted review job after uploading the handoff.
Pass the receipt independently to the check job and retrieve the exact artifact:

```sh
gregale postgres schema handoff fetch --receipt schema-artifact.json \
  --out ./schema-handoff --json
```

The JSON `action_inputs` provide `handoff-dir` and
`expected-handoff-sha256` for the baseline check. The
[artifact workflow example](../.github/actions/postgres-schema-baseline-check/README.md#fetch-a-review-jobs-artifact)
shows how to prepare and transfer the receipt.

For local CI, extract the digest manifests from the two commits and run:

```sh
gregale postgres schema review --handoff ./schema-handoff \
  --expected-handoff-sha256 "$HANDOFF_SHA256" --manifest base-schema.json \
  --proposed-manifest head-schema.json --json
```

A matching proposal exits 0 with `proposal_verified`. A different proposed
manifest exits 2 with `proposed_manifest_mismatch`. Missing evidence returns
`handoff_unavailable`, changed bytes return `handoff_fingerprint_mismatch`
or `handoff_file_mismatch`, and a changed base returns
`approved_baseline_changed`. The manifest comparison uses the
canonical manifest fingerprint, so equivalent JSON formatting and array
ordering produce the same result.

After merge, a separate release job can pass the baseline check's trusted
`report-file` and exact release commit to the
[environment preflight Action](../.github/actions/environment-preflight/README.md#verify-a-merged-schema-manifest-against-its-pr-report).
It reads the committed manifest and compares the reviewed fingerprint before
contacting Gregale. The live PostgreSQL verdict still determines whether the
database's current schema permits promotion.

## Related

- [Require verified backups for environment promotions](environment-promotion-backups.md)
- [Plan PostgreSQL backup schedules for protected environments](environment-promotion-backup-schedules.md)
- [Promote a release with a database migration](environment-promotion-migrations.md)
- [Environment promotion](environment-promotion.md)
- [Managed PostgreSQL](postgres.md)
