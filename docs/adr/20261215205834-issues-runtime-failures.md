# ADR-20261215205834: Runtime failures open Gregale Issues

- **Status:** accepted; on for every account since 2026-12-22 (owner decisions 2026-12-15: OOM kills, failed boots,
  liveness failures and restart-loop parks open issues; platform faults are
  filtered with the ADR-605 amendment 2 node rule; an occurrence carries the
  instance's last 20 log lines, redacted; issues group per app and failure
  kind)
- **Date:** 2026-12-15
- **Amends:** ADR-380 (Gregale Issues), ADR-20261207194149 (removes the r135
  known limitation)
- **Related:** ADR-121 (runtime OOM detection on the workload cgroup),
  ADR-605 amendment 2 (deployment boot evidence), ADR-20261018083536 (the
  apid projector this worker copies), ADR-20261022172052 (why log lines stay
  out of notifications), ADR-20261028110000 (log archive part objects)

## Context

Issues has accepted `source_kind: runtime` since ADR-380, but nothing emits
it. When a customer's app runs out of memory, fails to boot or stops
answering, the inbox stays empty. The beta ADR recorded this as r135.

The platform already records every one of these failures as a row in the
`events` table:

| Failure | Event kind | Written by | Payload |
|---|---|---|---|
| OOM kill | `instances.workload_oom_failed` | schedd (ADR-121) | instance, app, deployment, `peak_mb`, `plan_mb` |
| Failed boot | `wake.boot_failed` with `reason = vmm_boot_failed`, not mirror-mode | schedd | app, deployment, node, method |
| Liveness failure | `instances.liveness_failed` | schedd | instance, app, deployment, reason |
| Restart loop | `instances.parked_liveness_exhausted` (3 restarts in 300 s parked the deployment) | schedd | app, deployment, parked reason |

A server process that crashes surfaces as a liveness failure (the listener is
gone, so the probe is refused); there is no separate exit event.

The `boot_failures` alert metric and the post-deploy rollback already read the
boot events, and ADR-605 amendment 2 already tells an app's failed boot from a
bad node.

App logs reach the per-instance log archive in object storage on the
shipper's flush (`pkg/logarchive`, every 5 minutes). The searchable ledger
holds only HTTP rows on production; runtime-line forwarding into it is off.

## Decision

1. **Four runtime failure kinds open issues.** Each event above becomes an
   Issues occurrence with `source_kind: runtime`, `grouping_strategy:
   runtime-v1` and one of four exception types:

   | Kind | `exception_type` | Title |
   |---|---|---|
   | OOM kill | `RuntimeOutOfMemory` | Out of memory: the app used {peak} MB of its {plan} MB plan |
   | Failed boot | `RuntimeBootFailed` | The release failed to boot |
   | Liveness failure | `RuntimeLivenessFailed` | The app stopped answering and was restarted |
   | Restart loop | `RuntimeRestartLoop` | The app restarted 3 times in 5 minutes and was stopped |

   The occurrence is filed under the event's deployment and instance, so the
   issue shows the release that introduced it, like any other issue.

2. **Platform faults are filtered.** OOM kills always count: memory use is
   the app's own. A failed boot or a liveness failure counts only when the
   same node completed a boot of another deployment within the 10 minutes
   around it (the ADR-605 amendment 2 rule). A restart-loop park counts when
   at least one of the liveness failures in its window counted. Filtered
   events are counted in a metric and never open or touch an issue. Liveness
   reasons that are the platform's own (`liveness_conn_err`, a wire or
   syscall error) never count.

3. **Grouping.** One issue per app and kind, across deployments. Its
   fingerprint is `runtime-v1:{kind}`. A resolved runtime issue regresses on
   a later failure exactly as an exception issue does, so "fixed in this
   release, back in the next one" works. Split and merge rules apply
   unchanged.

4. **Log evidence.** An occurrence can carry the instance's last 20 log lines
   before the failure (stdout and stderr, at most 5 minutes back).
   - The occurrence is recorded at once without lines. A second pass reads
     the instance's archived log lines once the archive has them and attaches
     them, retrying until 15 minutes after the failure. After that, the
     occurrence records that no lines were archived.
   - Lines pass through the Issues redaction and size caps (the same ones an
     SDK message gets) before they are stored.
   - Lines appear only in the occurrence detail (API, CLI, dashboard).
     Webhooks, Slack and email carry the kind, title and links, never log
     text, for the reason ADR-20261022172052 gives.
   - Lines expire with the occurrence under the plan's Issues retention.

5. **The worker.** A projector in apid (the only writer to Issues tables)
   tails the four event kinds the way the ADR-20261018083536 projector tails
   audit rows: a `(at, id)` cursor, rows committed before now minus 10 s, up
   to 2000 rows a tick, 15 minutes of look-back after a restart. The issue
   `event_id` is derived from the `events.id`, so replicas, restarts and
   retries never duplicate an occurrence.

6. **Plans, caps and flags.**
   - Runtime issues follow `issue-ingest`: Hobby, Pro and Scale, nothing on
     Free.
   - Runtime occurrences count toward the app's per-minute Issues ingest cap
     and the existing issue and event caps.
   - A sub-feature platform flag `issue_runtime_failures` under `issues`
     gates the projector per account. It ships off, is turned on for the
     owner account to collect production evidence, then defaults on.

7. **Alerts.** New-issue, regression and frequency alerts fire for runtime
   issues like any other. An automatic restart does not resolve an issue.

## Rollout

1. The projector, the four mappings, the node rule and the flag, off.
2. Log evidence from the archive.
3. Docs (`docs/issues.md`, the reference and the r135 note in the beta ADR),
   and a journey step: deploy an app that allocates past its plan, see a
   `RuntimeOutOfMemory` issue with log lines (`TestIssuesRuntimeFailures`).
   Boot and liveness failures are covered by unit and store tests only: the
   node rule counts them only when the same node booted another deployment in
   the window, which a journey cannot arrange.
4. On production, owner account first, then the flag's default on after the
   journey passes.

## Consequences

- Every paid account gets crash, OOM and boot-failure issues with no SDK.
- An app in a crash loop produces at most one occurrence per restart, and the
  restart-loop park stops the loop after three; the ingest cap bounds the
  rest.
- The node rule can miss a real app failure on a node that served nothing else
  in the window. That keeps a node fault out of many customers' inboxes at
  once.
- Log lines depend on the archive. Where it is off or late, the occurrence
  says no lines were archived.

## Rejected alternatives

- **vmmd attaches the ring's last lines to the failure event.** That would put
  unredacted customer log text in the internal events table, and it changes
  the vmmd → schedd failure path for evidence the archive already holds.
- **One issue per kind and deployment.** Every release that fails the same
  way would open a new issue, and regressions would never be detected.
- **Counting every event.** A node or fleet incident would open issues for
  many customers at once.
- **Log lines in notifications.** Rejected for the reason ADR-20261022172052
  gives: lines can carry customer data into Slack and email.
