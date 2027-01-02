# Gregale PostgreSQL baseline check

Verify that a pull request proposes the exact digest manifest from a reviewed
PostgreSQL candidate. The check reads both Git commits and uses local evidence
with the bundled Gregale CLI. [Prepare and adopt a candidate](../../../docs/environment-promotion-postgres-checks.md#check-destination-postgresql-schema-during-preflight).

Pin the Action to a release bundle commit that contains it. Run it on a
trusted Linux x64 runner with Git and jq. Before the step, fetch both commit
objects and their manifest blobs into the consumer repository. Retrieve the
private directory exported by `gregale postgres schema review --handoff-out`
and supply the `.handoff.sha256` from the trusted job that created it. Pass
that checksum through a trusted job output independently of the artifact.
Treat PR commits as data and run the check from trusted workflow code.

```yaml
- id: schema_baseline
  uses: poyrazK/faas/.github/actions/postgres-schema-baseline-check@PINNED_RELEASE_COMMIT_SHA
  with:
    base-sha: ${{ github.event.pull_request.base.sha }}
    head-sha: ${{ github.event.pull_request.head.sha }}
    manifest: postgres-schema.json
    handoff-dir: ${{ runner.temp }}/schema-handoff
    expected-handoff-sha256: ${{ steps.review_material.outputs.handoff_sha256 }}
```

In this example, `review_material` is the trusted evidence retrieval step.
Use the exact current target and proposed commit SHAs from the PR or your
merge check. Rerun the check if either commit changes. The `manifest` path
must identify a regular file in both commits.

You can also supply the evidence in separate inputs. For that workflow, set
`approved-snapshots-dir`, `candidate-dir`, and `expected-candidate-sha256`.
The approved directory needs one JSON snapshot per database in the base
manifest. Choose one evidence input format per check.

## Fetch a review job's artifact

Use GitHub Actions artifact storage when access to the repository's artifacts
matches the sensitivity of the snapshots. In the trusted review job, export
the private handoff to `${{ runner.temp }}/schema-handoff` and expose
`.handoff.sha256` from the review result as the `review` step's
`handoff_sha256` output. Then upload the directory contents and create its
receipt from the uploader's exact `artifact-id`. [Artifact upload outputs](https://github.com/actions/upload-artifact#outputs).

```yaml
- id: upload_handoff
  uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2
  with:
    name: gregale-schema-handoff-${{ github.run_id }}-${{ github.run_attempt }}
    path: ${{ runner.temp }}/schema-handoff/
    if-no-files-found: error
- id: handoff_receipt
  shell: bash
  env:
    ARTIFACT_ID: ${{ steps.upload_handoff.outputs.artifact-id }}
    HANDOFF_SHA256: ${{ steps.review.outputs.handoff_sha256 }}
  run: |
    gregale postgres schema handoff prepare --artifact-id "$ARTIFACT_ID" \
      --handoff-sha256 "$HANDOFF_SHA256" --out "$RUNNER_TEMP/schema-artifact.json"
    artifact_receipt="$(jq -ce . "$RUNNER_TEMP/schema-artifact.json")"
    printf 'artifact_receipt=%s\n' "$artifact_receipt" >> "$GITHUB_OUTPUT"
```

Expose `steps.handoff_receipt.outputs.artifact_receipt` as the trusted
`review` job's `artifact_receipt` output. The receipt must travel independently
of the evidence archive. In the check job, give the GitHub CLI a credential
with Actions read access to the artifact repository. For a same-repository
workflow, set `permissions: actions: read` for the fetch in addition to the
job's checkout permissions. [GitHub artifact API permissions](https://docs.github.com/en/rest/actions/artifacts#download-an-artifact).

```yaml
- id: review_material
  shell: bash
  env:
    ARTIFACT_RECEIPT: ${{ needs.review.outputs.artifact_receipt }}
    GH_TOKEN: ${{ github.token }}
  run: |
    set -euo pipefail
    umask 077
    printf '%s\n' "$ARTIFACT_RECEIPT" > "$RUNNER_TEMP/schema-artifact.json"
    gregale postgres schema handoff fetch --receipt "$RUNNER_TEMP/schema-artifact.json" \
      --out "$RUNNER_TEMP/schema-handoff" --json > "$RUNNER_TEMP/schema-fetch.json"
    handoff_sha256="$(jq -er '.action_inputs["expected-handoff-sha256"]' "$RUNNER_TEMP/schema-fetch.json")"
    printf 'handoff_sha256=%s\n' "$handoff_sha256" >> "$GITHUB_OUTPUT"
```

Fetch checks the run attempt's repository, workflow, and commit and verifies
the exact artifact ID. The receipt carries the association between the upload
and the run attempt. The command checks the archive and its private evidence
before publishing the handoff locally. An expired artifact returns
`handoff_artifact_expired` and calls for a fresh review upload. An unavailable
artifact returns `handoff_artifact_unavailable` with retry guidance. The
baseline check still evaluates the current base and proposal commits.

## Results

The step passes with `status=verified` and `code=schema_proposal_verified`.
The job summary lists the affected database IDs. For a same-job live
preflight, set `postgres-schema-baselines` on the environment preflight
Action to `${{ steps.schema_baseline.outputs.manifest-path }}`. The verified
manifest comes from the head commit and lives in runner temporary storage.
[Environment preflight Action](../environment-preflight/README.md).

For a separate release job after merge, pass the trusted `report-file` and
the exact release commit to environment preflight. The release job reads
the manifest from Git and checks its fingerprint before live preflight.
[Verify a merged schema manifest](../environment-preflight/README.md#verify-a-merged-schema-manifest-against-its-pr-report).

The step fails when evidence cannot be verified. `status=blocked` reports
a proposal or baseline problem. `status=failed` reports missing evidence,
unavailable commits, or a runner or CLI failure.

| Code | What to do |
|---|---|
| `approved_baseline_changed` | Generate and review a fresh candidate against the current base manifest. |
| `proposed_manifest_invalid`, `proposed_manifest_mismatch` | Commit the digest manifest produced by adoption. |
| `candidate_fingerprint_mismatch`, `candidate_snapshot_mismatch` | Retrieve the exact reviewed bundle and verify its private evidence. |
| `evidence_unavailable` | Retrieve the approved snapshots and candidate on the trusted runner. |
| `handoff_unavailable` | Retrieve the complete private handoff directory. |
| `handoff_invalid`, `handoff_fingerprint_mismatch`, `handoff_file_mismatch` | Retrieve the exact export and compare it with the checksum from the trusted job. |
| `commits_unavailable` | Fetch the exact base and head commits before the offline step. |
| `review_unavailable` | Use a release with support for verifying proposed manifests. |

Use `affected-database-ids` as a JSON array and `candidate-sha256` as the
verified manifest fingerprint. `handoff-sha256` identifies the verified
handoff when supplied. `report-file` points to a versioned JSON
report with the commit pair, status, reason code, and next step. It contains
digest and database identities and can be retained as the check result.
