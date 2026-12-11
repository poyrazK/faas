# ADR-20261017102231 · Leaving the Customer Operations preview

- **Status:** proposed; amendment 1 (2026-12-10, owner decisions) replaces
  Stages 1–3 with Stages A–C; amendment 2 (2026-12-11) makes the beta gate the
  hot setting `operations_general_admission` on the existing `operations` flag
- **Date:** 2026-10-17
- **Owner:** Operations maintainers
- **Related:** [ADR-521](521-customer-operations.md),
  [ADR-666](666-operation-execution-preview-admission.md),
  [ADR-20261016123221](20261016123221-customer-operations-telemetry.md)

## Context

Customer Operations admission is closed. ADR-666's preview policy admits
named cohorts for a bounded window (30 days since the ADR-521 pilot amendment),
and each execution kind (`http`, `workflow`,
`job`) needs native KVM qualification receipts before a cohort may include it.
No production cohort has ever run, and nothing says what evidence ends the
preview or how admission opens beyond named cohorts: the policy deliberately
has no wildcard.

The v1 feature set is now complete: webhook submission, waits and approvals,
signals from accounts, customers and providers, deadlines and budgets, one
timeline, and fleet telemetry with alerts (ADR-20261016123221).

## Decision

Admission opens in three stages, one execution kind at a time. Each stage has a
gate of recorded evidence for the exact release being promoted. A gate that is
not met keeps the earlier stage; nothing advances by default.

**Stage 1 — first cohort (HTTP).** Gate:

- Native qualification on a dedicated x86_64 KVM host for that release:
  `test-metal`, `leakcheck` clean, and the native Operations acceptance covering
  one Operation end to end. The scenario is webhook admission, the attempt on a
  Firecracker worker, a lost response with a reconciliation decision, a deadline
  cut, cancellation, the completion callback, and a scheduler restart mid-attempt.
- The ADR-20261016123221 alerts are routed to on-call, and the dashboard reads live
  series from the production fleet.
- An admission rollback drill: close the policy, verify closure on every serving
  node, and confirm accepted work continues.

The cohort is one app and at most ten named customers, in a policy window of
at most 30 days that the operator renews. The native scenarios are the
`customer-http-operations-only` lane, which selects every
`customer_http_operations*_metal_test.go` scenario.

**Stage 2 — native kinds.** `workflow` and `job` join a cohort only with their
own Stage 1 receipts. A workflow receipt adds an approval wait, a signal by
subject, an event-wait timeout and a budget cut. A job receipt adds a job run
and its cleanup.

**Stage 3 — general admission per kind.** A new operator setting,
`operations_general_kinds` in apid and gatewayd-internal, lists the kinds
admitted for every account whose plan allows Operations. Plan limits,
authentication and definition rules apply unchanged. Kinds not listed stay
behind the preview policy. An empty or absent setting means none, as today.
Gate for a kind, over at least 14 consecutive days of cohort traffic on it:

- at least 1,000 accepted Operations of that kind across at least three
  accounts;
- `FaasCustomerOperationDeadlinesOverdue` never fired;
- every `FaasCustomerOperationOutcomesUnknown` firing has a written cause, and
  none was a platform defect left unfixed;
- zero leaks reported by `leakcheck` on the fleet's compute nodes;
- no Operation needed a database repair or break-glass SQL.

Rollback is removing the kind from `operations_general_kinds`. It closes new
admission for non-cohort customers within one policy read, and never cancels
accepted work.

## Consequences

- Each launch decision points at recorded evidence for one release and one
  kind, not at a feature checklist.
- General admission needs one new config key read where the preview policy is
  read today; it ships with Stage 3, not before.
- The 14-day window and the volume floor delay general admission for kinds with
  little cohort traffic. That is intended: the telemetry has to have seen real
  work.

## Rejected alternatives

- **A wildcard cohort.** ADR-666 rejected it so that a policy could never open
  admission to everyone by mistake; general admission is a separate, explicit
  setting per kind.
- **Opening every kind together.** Workflow and job executions have their own
  lifecycles and cleanup; one kind's evidence says nothing about another's.
- **Time-boxed preview without evidence gates.** A calendar date does not show
  that deadlines are enforced or that attempts are not lost.

## Amendment 1 (2026-12-10) · A shorter path to beta

Owner decisions on 2026-12-10. Operations is the first step towards a Product
Control beta, which builds every product feature on an Operation.

### Context

Nothing in this ADR has run in the two months since it was proposed. The
production database has no Operation definitions, executions or events, and no
production apid or gatewayd-internal sets `operations_preview_policy_path`.
The `e2e-native` workflow still starts a GCP instance that no longer exists, and
every run since September has failed. Production is now an OVH fleet with no
spare KVM host. The Stage 3 floor (1,000 Operations across three accounts over
14 days) assumes customer traffic, which a preview with no customers cannot
produce.

### Decision

Stages A–C replace Stages 1–3. ADR-666 still governs the preview policy file,
and every limit in `OperationPlanLimits` is unchanged.

**Stage A: native qualification of all three kinds.** `http`, `workflow` and
`job` qualify for the same release:

- The `customer-http-operations-only`, `customer-workflow-operations-only` and
  `customer-job-operations-only` lanes pass on the AWS EC2 nested-KVM test host
  (x86_64, Firecracker, the `deploy/lima/run-metal.sh` harness), with
  `leakcheck` clean after each lane. A nested-KVM host proves correctness, not
  latency, so this stage records no latency figures.
- Stage 1's scenario list applies to every kind. Workflow adds Stage 2's
  approval wait, signal by subject, event-wait timeout and budget cut; job adds
  a job run and its cleanup.
- Evidence is committed under
  `docs/ops/evidence/<date>-operations-native-qualification/`: the release SHA,
  the commands, the test output and the `leakcheck` output.
- `e2e-native.yml` moves to the EC2 host. Until it does, hand runs with
  committed evidence count as the receipt.

**Stage B: internal cohort on production, 7 days.** The preview policy admits
the owner's account on all three kinds, with one app per kind, plus the Product
Control pilot app once it exists. Before the window opens:

- the four `FaasCustomerOperation*` alerts route to on-call;
- an admission rollback drill on production closes the policy, confirms the
  closure on every serving apid and gatewayd-internal, and confirms that
  accepted work finishes;
- a `tests/journeys` journey runs one Operation of each kind end to end on
  production: submission, progress, result, a completion webhook, a signal, a
  cancellation and a recovery decision.

Gate, over 7 consecutive days:

- the journey passes every day;
- every kind has at least 50 accepted Operations, including lost-response
  reconciliations and deadline cuts;
- `FaasCustomerOperationDeadlinesOverdue` never fired;
- every `FaasCustomerOperationOutcomesUnknown` firing has a written cause, and
  none was a platform defect left unfixed;
- `leakcheck` is clean on every compute node;
- no Operation needed a database repair or break-glass SQL.

**Stage C: beta.** (Amendment 2 replaces the new flag below with the existing
`operations` capability flag plus the hot setting `operations_general_admission`.)
A new platform flag `operations` (capability `operations`;
consumers apid and gatewayd-internal; plan and organization attributes) opens
admission for every kind to accounts whose plan sets `Operations.Allowed`.
That is Hobby, Pro and Scale today; Free has no Operations. Admission reads the
flag where it reads the preview policy today, and the policy keeps admitting
its cohorts when the flag is off. Turning the flag off closes new admission for
everyone outside the policy within one flag refresh and never cancels accepted
work. The flag replaces `operations_general_kinds`, which is never built. The
flip is a separate change after Stage B passes: it sets the tier default and
moves the catalog, the docs and inventory row 104.

**Beta scope.** These capabilities go to beta:

- `operations`: submit, progress, results, completion webhooks, waits and
  approvals without forms, deadlines and budgets, the timeline;
- `operation-milestones`, `operation-recovery`, `operation-artifacts`,
  `operation-effects` and `operation-signals`.

These stay preview behind their existing gates, until a later amendment:
`operation-approvals` (approval forms,
`FAAS_OPERATION_APPROVAL_INPUTS_ACCOUNTS`), `operation-schedules` and
`operation-children` (platform flags), and `operation-concurrency`
(`FAAS_OPERATION_CONCURRENCY_ACCOUNTS`).

**Documentation before the flip.** `docs/operations.md` loses its "internal
and not launched" status line. It splits into a task guide and a reference
that pass the published-page checks, with operator material moved under
`docs/ops/`. `/docs/operations` becomes a published route in
`docs/customer-pages.json`, and each preview capability's section carries a
preview note.

### Consequences

- Beta needs one release qualified on a nested-KVM host and 7 days of internal
  production traffic, not 14 days of customer traffic. That traffic is
  synthetic (the journey and the cohort apps), so the first real customer load
  arrives in beta, where the flag is the kill switch.
- This reverses the rejection of opening every kind together. Each kind still
  brings its own lane evidence in Stage A and its own floor in Stage B, so no
  kind's evidence stands in for another's. A defect in one kind holds all
  three, unless the owner drops that kind from the flip.
- Product Control can run its internal pilot during Stage B, because its pilot
  app joins the cohort.

### Rejected alternatives

- **Stages 1–3 as written.** They need customer traffic before customers can
  be admitted, and a dedicated KVM host that the fleet does not have.
- **Straight to beta.** No Operation has run on production, so the first
  production run would also be the first customer's.
- **A new OVH bare-metal test host.** It matches production hardware, but
  qualification would wait for procurement. Bare-metal latency is measured
  after beta, on production.

## Amendment 2 (2026-12-11) · The beta gate is a hot switch on the existing flag

### Context

Amendment 1's Stage C names a new platform flag `operations`. That flag
already exists: every catalog capability gets a generated flag
(ADR-20261023115741), and `operations` is in the catalog as preview for Hobby,
Pro and Scale. Moving the capability to beta turns its flag on by default. What
the fleet lacks is a way to admit new Operations without the preview cohort
file (`operations_preview_policy_path`, ADR-666). apid and gatewayd-internal
refuse every new Operation outside that file, whatever the flag says.

### Decision

- A hot runtime setting `operations_general_admission` (boolean, default off,
  `gregalectl config set`) opens admission without a cohort. While it is on,
  any app whose owning account has the `operations` flag on admits every
  tenant and every execution kind (HTTP, workflow, job). While it is off, the
  cohort file decides, as before.
- apid decides at definition registration and at tenant submission.
  gatewayd-internal decides at public route admission. Both load the app's
  owning account and decide the flag with its plan and organization, so a plan
  or organization rule on the flag applies on both daemons. The capability's
  flag consumers stay apid only, so such rules remain valid.
- On apid, general admission needs the node's workload trust, as the cohort
  does: an apid node without it stays closed. gatewayd-internal holds no
  workload trust. It only enqueues route admissions into the ledger, and the
  work they start reports to apid.
- A second hot setting, `operations_general_admission_kinds` (default
  `http,workflow,job`), lists the execution families general admission
  opens. Removing one stops new Operations of that kind without closing the
  others. While the switch is on, the cohort file cannot reopen a kind the
  list closed, so the file's per-kind rollback does not apply in beta.
- The decision rests on the app's owner, not on the caller's account. Callers
  have already authorized the app, so an organization member who did not
  create it is admitted like its creator. An owner that is suspended,
  abuse-held or deleted, or a deleted app, stays closed.
- Each daemon reuses an app's owner read for 10 seconds; the switch, the kinds
  and the flag are read on every decision. A failed read closes admission for
  that app and logs a throttled warning.
- Plan eligibility is unchanged: Free has no `Operations.Allowed`, so the
  plan limits refuse it before admission. The beta flag needs no plan rule.
- The `operation doctor` preview check reports `general_admission` when the
  switch admits the tenant. When the switch is on but refuses, it reports why:
  `general_admission_flag_off`, `general_admission_owner_inactive` or
  `general_admission_unavailable`.

**Stage C becomes:** move `operations` and the five sub-capabilities in the
beta scope to `beta` in the catalog, then turn `operations_general_admission`
on after every apid and gatewayd-internal runs the release that reads it.
Rollback is the switch off: new admission closes within one runtime-config
refresh, and accepted work keeps running. Turning the flag off for one
account closes that account alone.

**Stage B uses the same gate.** The daily journey (`TestCustomerOperations`)
creates new apps on every run, so a cohort file cannot name them. Stage B
turns `operations_general_admission` on while the catalog still says preview,
so the `operations` flag stays off by default, and adds account rules on the
flag for the internal accounts: the owner's, the journey account and the
Product Control pilot. No host needs a cohort file. Turning the switch off ends
the cohort at once. The cohort file stays as the fallback while the switch is
off.

### Rejected alternatives

- **A `general` mode in the cohort file.** It stays a per-host file edited by
  hand or Ansible, and hosts can disagree.
- **Skip the cohort when the catalog says beta.** Rollback would need a code
  release.
