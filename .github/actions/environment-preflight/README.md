# Gregale environment preflight Action

Run a source-environment qualification and ask Gregale whether promotion to a
target environment is currently allowed. A failed qualification or blocked
promotion preview fails the Action step, so downstream promotion jobs can use
`needs` as the promotion gate. This Action records a qualification and reads a
promotion preview; it never promotes or deploys.

```yaml
name: Promote staging to production

on:
  push:
    branches: [staging]

jobs:
  qualify:
    runs-on: ubuntu-22.04
    permissions:
      contents: read
      id-token: write
    steps:
      - uses: actions/checkout@v4
      - id: preflight
        uses: poyrazK/faas/.github/actions/environment-preflight@v0
        with:
          project: shop
          from: staging
          to: production
          profile: gregale-qualification.yaml

  promote:
    needs: qualify
    runs-on: ubuntu-22.04
    environment: production
    steps:
      - uses: actions/checkout@v4
      - name: Install Gregale CLI
        run: curl -fsSL https://get.gregale.dev | sh
      - name: Promote the qualified release set
        env:
          FAAS_TOKEN: ${{ secrets.GREGALE_PROMOTION_TOKEN }}
        run: gregale projects environments promote shop --from staging --to production --yes --wait
```

The qualification profile is checked into the repository and defines health
and smoke GET probes for each workload in the active source release set:

```yaml
version: 1
timeout_seconds: 5
workloads:
  api:
    health_path: /healthz
    smoke_path: /ready
```

For OIDC, the `qualify` job needs `id-token: write`. The Action requests the
closed `environment-preflight` capability, whose short-lived bearer has only
`project_environments:read` and `project_environments:qualify`; it cannot
deploy, promote, read secret values, or change configuration. The existing
trust policy must accept the job's GitHub issuer, subject, and audience. An
optional `api-key` input may be used instead, but it must be scoped to exactly
those read/qualify operations.

## Inputs

| Input | Required | Default | Description |
|---|---:|---|---|
| `project` | yes | — | Gregale project slug. |
| `from` | yes | — | Source environment to qualify. |
| `to` | yes | — | Target environment checked for promotion. |
| `profile` | yes | — | Path to the qualification YAML file. |
| `sync-config` | no | `false` | Include non-secret source configuration in the promotion preview. |
| `postgres-schema-baselines` | no | — | Path to a reviewed destination PostgreSQL digest manifest. With a review report, use the repository-relative path at the selected release commit. |
| `postgres-schema-review-report` | no | — | Successful PostgreSQL baseline PR `report-file` supplied by trusted CI. Requires a release commit and `postgres-schema-baselines`. |
| `postgres-schema-release-commit` | no | — | Full SHA of the exact local Git release commit whose schema manifest should match the report. |
| `postgres-writer-evidence` | no | — | Path to a reviewed staged PostgreSQL writer manifest from `gregale environment writer evidence`. |
| `api-key` | no | — | Narrowly scoped bearer; OIDC is preferred. |
| `oidc-audience` | no | `gregale` | Audience requested from GitHub and Gregale. |
| `api-base` | no | `https://api.gregale.dev` | Gregale API base URL; HTTPS is required except for localhost. |

## Outputs

`status` is `ready`, `blocked`, or `failed`; `qualification-id` identifies the
recorded source release-set qualification; `can-promote` and
`approval-required` mirror the server preview; `blocking-reasons` is a JSON
array; and `cli-version` identifies the bundled CLI. A ready preflight does
not imply human approval. Put the downstream job in a protected GitHub
environment if reviewers must approve it. That job uses its normal promotion
credential and the `gregale projects environments promote` command; the server
recomputes policy and validates the current qualification during promotion.
Do not replace this with a fresh `gregale deploy` if the intent is to promote
the artifact already running in staging.

When `postgres-schema-baselines` is set, the Action uses the preview's
database IDs and schema verdicts with its existing OIDC scopes. A requested
schema gate passes only when the verdict matches the exact reviewed manifest
fingerprint. The job summary shows that fingerprint and a next step when the
gate blocks.

- `postgres-schema-status` reports `match`, `drift`, `unknown`, or
  `not_requested`.
- `postgres-schema-code` identifies the verdict, including
  `postgres_schema_manifest_mismatch` if the fingerprint differs.
- `postgres-schema-databases` lists the verified database verdicts as JSON.
- `postgres-schema-next-action` gives workflows a stable value to use when
  routing a result.

| Next action | What to do |
|---|---|
| `none` | Continue if the overall preflight is ready. |
| `compare_baseline` | Run `gregale postgres schema compare --manifest` with the reviewed manifest and its approved private snapshots. |
| `review_bindings` | Review the destination and confirm the bindings and approved baselines before rerunning preflight. |
| `retry_preflight` | Check catalog or binding availability and rerun preflight with the same manifest. |
| `check_evidence` | Verify the manifest configured for the job and the CLI/server support for schema verdicts. |

With the input omitted, the schema status is `not_requested`, the code is
empty, the database list is `[]`, and the next action is `none`.
[Prepare a reviewed schema manifest](../../../docs/environment-promotion-postgres-checks.md#check-destination-postgresql-schema-during-preflight).

### Verify a merged schema manifest against its PR report

Transfer the successful baseline check's `report-file` through trusted CI
and fetch the exact release commit into the release checkout. In a workflow
triggered by that release commit, pass the report and the manifest path:

```yaml
- uses: poyrazK/faas/.github/actions/environment-preflight@PINNED_RELEASE_COMMIT_SHA
  with:
    project: shop
    from: staging
    to: production
    profile: gregale-qualification.yaml
    postgres-schema-baselines: postgres-schema.json
    postgres-schema-review-report: ${{ runner.temp }}/schema-review.json
    postgres-schema-release-commit: ${{ github.sha }}
```

The Action verifies the committed manifest before requesting credentials.
A squash merge can produce a new commit SHA while preserving the reviewed
manifest fingerprint. The verified file feeds the live database check.

`postgres-schema-review-status` and `postgres-schema-review-code` describe
the offline check. A missing report yields
`postgres_schema_review_report_unavailable`. `postgres_schema_release_manifest_mismatch`
blocks the release and shows the reviewed and release fingerprints in the
job summary and the `postgres-schema-reviewed-sha256` and
`postgres-schema-release-sha256` outputs. Live schema drift appears under
`postgres-schema-status` and `postgres-schema-code`.

### PostgreSQL staged writer evidence

Set `postgres-writer-evidence: postgres-writer.json` in the Action's
`with` block. The Action requests a writer verdict for the selected
environment pair and the source qualification recorded in this step using
its existing OIDC scopes. This check is available for hosted PostgreSQL PR
rehearsals in personal workspaces.

- `postgres-writer-status` reports `passed`, `blocked`, `stale`, `failed`,
  `pending`, `expired`, `insufficient_evidence`, or `not_requested`.
- `postgres-writer-code` identifies the specific result. It is empty when
  the input is omitted.
- `postgres-writer-retryable` reports whether the writer check can be
  retried without reviewing a new plan.

Only `passed` satisfies a requested writer check. If production moves past
the reviewed rehearsal base, the Action fails with `can-promote=false` and
`postgres_writer_destination_commit_mismatch`. The job summary shows both
commits and the next step. Pass the same manifest as
`--postgres-writer-evidence postgres-writer.json` to the downstream promotion
command so Gregale checks both releases again when promoting.
[Generate a manifest from the current releases](../../../docs/environment-promotion-postgres-checks.md#check-staged-postgresql-writer-evidence-before-promotion).
