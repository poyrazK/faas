# Scenario tests: operator notes

Installation, rollout and engineering notes behind the customer
[scenario tests guide](../scenario-tests.md). They moved here so that page can
be published at beta (ADR-20261028200304, ADR-20261208170000).

## Rollout of the beta

The `scenario_tests` platform flag gates `/v1/dev/test-runs`. Production stores
a definition for it, which wins over the catalog tier default, so moving the
catalog entry to beta does not open the capability by itself. Before the beta
change merges (its published page says no opt-in is needed), set the flag
default to on and add `free` to its self-serve plans with `gregalectl flags`
(owner step-up). Roll back by setting the default
to off or adding an account `deny` rule.

## Private service TCP routing

TCP scenarios require private service TCP routing on the test compute nodes:
vmmd `service_tcp_enabled`, nftables `faas_service_tcp_enabled`, and the
internal gateway's `service_tcp_listen` and `service_tcp_dns`. The runner does
not enable these fleet settings.

## Contained rehearsal switches

Every contained rehearsal feature is default-off and must pass native
qualification on the dedicated x86_64 Linux KVM host before it is enabled.
Portable checks and metal compilation do not qualify a production fleet. Turning
a feature's admission off keeps honoring existing durable enrollments,
preparations and cleanup receipts.

| Feature | Switches | Native acceptance |
|---|---|---|
| Network containment | `FAAS_REHEARSAL_NETWORK_CONTAINMENT=1` on every serving vmmd (turns on durable policy reads), then on apid (enrollment) | `scripts/ci/rehearsal-network-acceptance.sh` |
| Action simulation | `FAAS_REHEARSAL_ACTION_SIMULATION=1` on apid | — |
| Contained commands and release commands | `FAAS_REHEARSAL_COMMAND_EXECUTION=1` on imaged and apid, plus the containment, simulation and app-task gates | — |
| PostgreSQL fixtures | `FAAS_REHEARSAL_POSTGRES_ADMIN_URL` (apid), `FAAS_REHEARSAL_POSTGRES_PROXY_TARGET` (private gateway), `FAAS_REHEARSAL_POSTGRES_FIXTURES=1` (apid and gateway) | portable: `FAAS_REHEARSAL_PG_TEST_ADMIN_URL=… go test -race ./pkg/rehearsalpg/...` |
| Object fixtures | `FAAS_REHEARSAL_OBJECT_FIXTURES=1` on apid and the private gateway | portable: `go test -race ./pkg/rehearsalobj/...` |
| Managed workers | `FAAS_REHEARSAL_WORKERS=1` on apid | portable: `go test -race ./pkg/rehearsalwork/...` |
| Worker termination | `FAAS_REHEARSAL_WORKER_FAULTS=1` on apid | `scripts/ci/rehearsal-worker-fault-acceptance.sh` |
| PostgreSQL faults | `FAAS_REHEARSAL_POSTGRES_FAULTS=1` on apid | [native coordinator](../rehearsal-native-acceptance.md) `--journey postgres-recovery` |
| Contained cold starts | `FAAS_REHEARSAL_COLD_START=1` on apid | `scripts/ci/rehearsal-cold-start-acceptance.sh` |
| Suspend/resume | `FAAS_REHEARSAL_SUSPEND_RESUME=1` on apid | `scripts/ci/rehearsal-suspend-resume-acceptance.sh` (staged V6 guest images) |
| Running-job pause | `FAAS_REHEARSAL_RUNNING_JOB_SUSPEND=1` on apid | [native running-job journey](../rehearsal-native-acceptance.md) |

### Network containment

The complete serving fleet must run the new scheduler, vmmd and internal
gateway code, with database-backed runtime policy reads. A vmmd without the
flag makes no rehearsal reads on ordinary wakes and resumes and refuses
contained boots. Without command execution, a contained candidate's release
command fails with `release_phase_unavailable`.

### PostgreSQL fixtures

Use a separate disposable cluster with a `gregale_rehearsal_admin` database,
authenticated local TCP access, `max_prepared_transactions=0`, and no
production or platform databases. `FAAS_REHEARSAL_POSTGRES_ADMIN_URL` is set
only on apid; it must select that database on a loopback address with
`sslmode=disable`. `FAAS_REHEARSAL_POSTGRES_PROXY_TARGET=127.0.0.1:PORT` goes on
the same node's private gateway. Other placements are unsupported. Keep the
admin URL configured while draining so expired journals can be cleaned.

Native qualification must exercise the contained import command, both
revisions, cross-run/database/login rejection, lock waits, cancellation,
collector failure, cleanup failure and leakcheck.

### Object fixtures

The private gateway needs the existing fleet/host secret opener. The apid
expiry reaper starts independently of the admission flag. Portable PostgreSQL
cases need the repository's disposable test database and must run without
skips. Native acceptance must also cover guest SDK/secret delivery, both
firewall hooks with real packets, cross-run and ordinary-caller denial, an
upload racing sealing, cancellation, collector restart, expired-resource
cleanup, both revision reports and leakcheck.

### Managed workers and faults

The private gateway keeps honoring durable enrollment when new admission is
disabled; expiry cleanup stays available. In worker termination, schedd asks
vmmd to fence effects, join collectors and destroy the VM. The PostgreSQL fault
recipe is
`tests/scenario-acceptance/rehearsal-running-job/gregale-postgres-fault-test.yaml`.

### Restart and TCP acceptance

The sealed native fixture requirements of the restart reference manifest are
in the [native acceptance guide](../scenario-restart-native-acceptance.md).
Local TCP tests do not replace native acceptance on the designated KVM host.

## Decision records

- Action capture and comparison: ADR-20261017201004 (sealed comparison),
  ADR-20261019180000 (side effects stay inside the run), ADR-20261020090000
  (event capture), ADR-20261021210000 (event fan-out exclusion),
  ADR-20261021120000 (public API event capture), ADR-20261020200000 (crons fire
  from the recipe), ADR-20261021090000 (queue capture), ADR-20261022082721
  (captured reads, inbox, async invoke), ADR-20261021150000 (workflow capture),
  ADR-20261021180000 (realtime capture).
- Containment and simulation: ADR-20261017201005 (network containment),
  ADR-20261019120000 (runtime hot-path isolation), ADR-20261017201006
  (outbound simulation), ADR-20261017201007 (recorder sessions).
- Commands and fixtures: ADR-20261017201008 (contained commands),
  ADR-20261020150000 (contained release commands), ADR-20261017201009
  (PostgreSQL fixtures), ADR-20261020180000 (schema inventory),
  ADR-20261017201010 (object fixtures).
- Workers and lifecycle: ADR-20261017201011 (managed workers),
  ADR-20261017201012 (worker termination), ADR-20261018000200 (PostgreSQL fault
  recovery), ADR-20261017201013 (cold-start parity), ADR-20261017201014
  (suspend/resume), ADR-20261017201015 (running-job suspend).
