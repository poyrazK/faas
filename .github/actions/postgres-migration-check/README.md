# Gregale PostgreSQL migration check

Require a hosted migration rehearsal for a GitHub pull request's exact
base and head commits. The Action runs local preflight and waits for the
hosted smoke verdict. Set `require-traffic-pass` to require a passing
synthetic traffic budget as well.

Enroll the app and merge its rehearsal configuration into the linked
production branch first. Give the workflow a Gregale API key with
`postgres:read` and access to the app. The Action passes the key only to the
hosted lookup after local preflight succeeds.
[Set up a hosted rehearsal](../../../docs/preview-databases.md#rehearse-migrations-on-github-pull-requests).

```yaml
name: PostgreSQL migration

on:
  pull_request:
    branches: [main]
    types: [opened, synchronize, reopened, ready_for_review, edited]

permissions:
  contents: read

jobs:
  rehearsal:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7
        with:
          ref: ${{ github.event.pull_request.head.sha }}
          fetch-depth: 0
          persist-credentials: false
      - id: migration
        uses: poyrazK/faas/.github/actions/postgres-migration-check@PINNED_RELEASE_COMMIT_SHA
        with:
          app: checkout
          root: apps/checkout
          api-key: ${{ secrets.GREGALE_POSTGRES_READ_TOKEN }}
          require-traffic-pass: 'true'
```

Replace `PINNED_RELEASE_COMMIT_SHA` with the full SHA of a Gregale release
bundle containing this Action. Use a Linux x64 runner and make both PR
commits available in the local checkout. The Action reads the commit SHAs
from the event and verifies its bundled CLI against the release checksum.
Use `pull_request` for an open, ready PR from the app's linked repository.
Drafts, forks, and other event types produce a blocked result.

Set `root` to the app's configured repository-relative directory. The
default is `.`. Omit `require-traffic-pass` for the smoke-only gate.
The hosted wait defaults to `5m`. Set `timeout` to a Go duration to override
it. For a required check, require the PR branch to be up to date before
merging. A running check stops if the pair changes, and a base update
requires a fresh workflow run for the new pair.
[Configure the synthetic traffic budget](../../../docs/preview-databases.md#require-a-passing-traffic-budget).

## Results

| Output | Meaning |
| --- | --- |
| `status` | `passed` or `skipped` on success. A failing step reports the available verdict, such as `blocked`, `failed`, `stale`, `insufficient_evidence`, `timed_out`, or `error`. |
| `code` | Stable reason, such as `no_new_migrations`, `repository_not_opted_in`, `commit_pair_changed`, or `traffic_lock_timeout`. |
| `next_action` | Guidance for the reported decision. |
| `run_id` | Hosted rehearsal receipt for the event's pair, when available. |
| `replay_args` | JSON array of arguments for `gregale` when the verified run can be replayed locally. |
| `fix_suggestions` | JSON array of fix hints with the file, finding code, prerequisites, and pinned preview and verification arguments. |

Preflight confirms `no_new_migrations` before returning a successful skip.
A new migration requires a verified hosted pass. The job summary records the
decision, commit pair, and any available file, traffic violation, or run ID.
Use `steps.migration.outputs.status` to distinguish a verified pass from a
no-migration skip. If the base workload enables `all_flagged` coverage,
the summary also lists the preflight probe schedule and the hosted outcome
of each required file. When using `require-traffic-pass`, incomplete
coverage yields `insufficient_evidence` and a measured violation fails the
gate. For a named policy, the summary shows each configured workload and
its verdict. Every required case must pass. A confirmed named failure
includes `--workload` and its name in `replay_args`.

For SQL or smoke failures and confirmed traffic budget violations, the
summary offers a local replay command when the run includes the verified
app directory and tested PostgreSQL major. Use a checkout containing the
event's exact commits and a local Docker engine. Agents can pass
`replay_args` directly as an argument array to the CLI without parsing the
summary. Traffic budget replays include `--require-traffic-pass`.
[Replay migration failures locally](../../../docs/preview-databases.md#replay-migration-and-smoke-failures-locally).

A verified write lock timeout that matches an index advisory can include a
local concurrent-index fix preview. Confirm the deployment runner's
transaction mode before requesting the diff. Use `verify_args` with the
confirmed runner mode to measure the same candidate file before and after
the draft. [Preview and verify a fix](../../../docs/preview-databases.md#preview-and-verify-a-concurrent-index-fix).

A matching column-rewrite advisory can show staged rollout guidance and
exact-pair arguments for a local preview or verification. The Action summary
includes the stage titles. The local preview checks the committed schema and
can rehearse expansion and backfill with the base workload.
[Preview a staged column change](../../../docs/preview-databases.md#preview-a-staged-column-change).

### Require staged writer compatibility

Set `require-writer-pass: 'true'` and `writer-migration` to the
repository-relative SQL file covered by the hosted writer rehearsal.

```yaml
with:
  app: checkout
  root: apps/checkout
  api-key: ${{ secrets.GREGALE_API_KEY }}
  require-writer-pass: 'true'
  writer-migration: apps/checkout/migrations/042.sql
  timeout: 10m
```

The writer attempt runs after the ordinary rehearsal on a separate
disposable database. The Action waits for its verdict for the event's
commits. The summary names failed cases and shows a local rerun command
when available. The `replay_args` output contains its CLI argument array.
Use `require-traffic-pass: 'true'` alongside the writer gate to require
both results. Writer compatibility remains advisory in workflows that
omit the writer gate.
[Writer rehearsal](../../../docs/preview-databases.md#rehearse-application-writers-after-backfill).
