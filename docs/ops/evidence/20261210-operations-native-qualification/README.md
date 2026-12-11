# Operations native qualification — 2026-12-10 (Stage A)

ADR-20261017102231 amendment 1, Stage A: native qualification of all three
Operation kinds before the internal production cohort.

**Host:** AWS EC2 nested-KVM test box (m7i-flex.xlarge, 4 vCPU / 16 GB), Firecracker 1.10.0,
kernel `vmlinux-6.1.155`. Lanes run via `scripts/ci/run-native-e2e.sh` with
`FAAS_E2E_PHASE=<lane>`, a throwaway Postgres, and the runner's leakcheck.

> Nested virtualization is not a supported *acceptance* environment for snapshot
> latency (CLAUDE.md). These lanes test functional behaviour and recovery, not
> restore latency, so the amendment accepts this host for Stage A.

## Result: PASS — all three kinds

| Lane | Source | Tests | Leakcheck |
|---|---|---|---|
| `customer-http-operations-only` | `a2005594ad` | 9/9 PASS | OK |
| `customer-workflow-operations-only` | `a2005594ad` | 10/10 PASS | OK |
| `customer-job-operations-only` | `a2005594ad` (runs 1–2) | 6/7, Restart FAIL ×2 | OK |
| `customer-job-operations-only` | `9ce741db5e` (fix, PR #8723) | **7/7 PASS** | OK |

### HTTP (9/9)

Cancellation 105 s · Children 104 s · ConcurrencyQueuesPerCustomer 135 s ·
DeadlineCut 119 s · OwnerRevocation 125 s · Recovery 166 s · Result 157 s ·
ScheduleFires 233 s · WebhookAdmission 120 s.

### Workflow (10/10)

ApprovalInput 198 s · BudgetCut 108 s · Cancellation 101 s · ChildrenFanIn 106 s ·
Deadline 121 s · EventTimeout 116 s · OwnerRevocation 107 s · Recovery 166 s ·
Result 154 s · WaitsAndSignals 109 s.

### Job (7/7 after fix)

Cancellation 77 s · Children 103 s · ConcurrencyQueues 85 s · DirectUpload 80 s ·
Recovery 78 s · Restart 83 s · Result 119 s.

## Defect found and fixed: job exit lost across a schedd restart

`TestCustomerJobOperationRestartMetal` failed 4 times out of 4 before the fix:
it timed out waiting for `succeeded`.

1. schedd's exit watch for a running job lives only in the dispatching
   process. A schedd restart dropped it. vmmd kept the lease fresh, so
   `ReapStuckJobTasks` never reclaimed the task, and the Operation stayed
   `running` until its deadline.
2. The first fix re-armed the watch from the reaper tick, but routed the wait
   by `last_lease_node` (the lease owner). The wait failed at once, the
   task settled as `infra`/1, and the Operation went to
   `requires_reconciliation`/`execution_outcome_unknown`. The diagnostics added
   to the e2e wait showed this.
3. The final fix routes the wait to the node that runs the task's VM, as
   dispatch does. The lane passes 7/7.

Fix: PR #8723 (`fix/job-exit-rearm`), separate from this ADR PR.

## Raw logs

The full runner logs (1–1.7 MB each) are kept off the repo. They are on the
test box under `/var/tmp/faas-native-e2e-opsqual-*` and in the operator's local
evidence folder:
`customer-http-operations.log`, `customer-workflow-operations.log`,
`customer-job-operations-run1.log`, `customer-job-operations-run2.log`,
`customer-job-operations-run5.log`.
