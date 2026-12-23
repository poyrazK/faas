# Managed PostgreSQL compute caps hold on running databases

Date: 2026-10-25
Status: Proposed
Amends: ADR-1430 (plan entitlements from the October 2026 COGS report), ADR-155 (provider-neutral managed PostgreSQL)
Related: ADR-492 (consumption contract), ADR-20261023115741 (every capability behind a platform flag)

## Context

ADR-1430 gives each plan a monthly managed PostgreSQL compute allowance, pooled
across the account's databases: Free 5, Hobby 25, Pro 75 and Scale 200
compute-unit hours (CU-h). It calls these ceilings, because managed PostgreSQL
has no invoicing. Today the ceiling only stops *new* work:

- The usage ledger is off unless the operator turns on the `usage` block
  (`UsagePolicy.Enabled`).
- Even when it is on, `AdmitWithCeilings` only refuses creates, restores and
  resizes. A database that is already running is never stopped.
- The Neon adapter sets only `settings.quota.logical_size_bytes` on a project.
  Neon has no compute limit, so a Free database can run all month.

A hard stop at the allowance is not a fix on its own. A database with steady
traffic never scales to zero, so it uses at least its smallest size around the
clock:

| Plan | Allowance | Smallest size | Days of steady traffic before it stops |
| --- | --- | --- | --- |
| Free | 5 CU-h | 0.25 CU | under 1 |
| Hobby | 25 CU-h | 0.25 CU | about 4 |
| Pro | 75 CU-h | 0.25 CU | about 12 |
| Scale (production class) | 200 CU-h | 1 CU | about 8 |

Since [ADR-20261124221402](20261124221402-neon-production-class-half-cu-floor.md)
a new production database's smallest size is 0.5 CU, so the Scale allowance
lasts about 16 days of steady traffic; one created at 1 CU before keeps the
8-day figure.

Neon can enforce a monthly compute limit itself. A project's
`settings.quota.compute_time_seconds` caps compute seconds per billing month.
When a project reaches it, Neon suspends every compute in the project and keeps
them suspended until the quota is raised above the project's usage, or until
the counters reset on the first day of the next month. That suspension is
persistent, unlike a scale-to-zero suspend, which a new connection wakes.

## Decision

The owner decided the policy on 2026-10-25.

1. **Free stops at its allowance.** A Free account's databases are suspended
   once the account has used its monthly allowance.

2. **Paid plans have an overage setting, off by default** (on by default on
   Scale since the 2026-11-11 amendment). It is a per-account
   setting that the customer controls:
   - **Off** (the default): the databases are suspended at the allowance, as on
     Free.
   - **On**: the databases keep running past the allowance until the account
     reaches **twice** its allowance, then they are suspended.
   - Free accounts cannot turn it on. The request is refused with a 403 that
     names the plan and the allowance.
   - Compute above the allowance is not billed until managed PostgreSQL has
     invoicing. When invoicing exists, a separate ADR prices it (the COGS
     report's figure is $0.20 per CU-h).

3. **A cap never deletes anything.** A suspended database keeps its data, its
   restore history, its bindings and its credentials. The suspension is lifted
   by the next UTC month, by an upgrade, or by turning overage on. Nothing in
   this ADR deletes or shrinks a database on any plan. Account deletion stays as
   ADR-20261024150500 describes it.

4. **The account's compute ceiling.** For each account and UTC month, the
   ceiling `C` is:
   - Free, or paid with overage off: the plan allowance `A`.
   - Paid with overage on: `2 × A`.
   - Either way, capped by the operator's `usage.max_monthly_compute_unit_seconds`
     when that is lower.

5. **apid applies the ceiling through Neon's quota.** apid already owns every
   `managed_postgres_*` row and every provider call, so the enforcer runs
   there. After each usage sweep it does this for every account that has a
   database:
   - It reads `u_i`, each live database's own compute counter for the current
     period, from the provider. These counters have no ledger lag.
   - It works out the account's use this month:
     `U = Σ u_i + D`, where `D` is the ledger's usage this month for the
     account's databases that no longer exist. Without `D`, deleting and
     recreating a database would reset its counter.
   - What remains is `R = max(0, C − U)`.
   - It sets each database's quota to `u_i + R`.
   - Neon then stops any one database the moment it alone uses up what remains.
     Between two sweeps, several busy databases can together overshoot by at
     most their combined maximum size times the sweep interval. The next sweep
     shrinks `R`, so the overshoot never compounds.
   - When `R = 0`, every quota becomes `u_i`, so Neon suspends every database.
     apid records the suspension (decision 8).
   - When `C` rises (an upgrade, overage turned on, a new month), the next sweep
     raises the quotas. An upgrade or an overage change also starts a sweep for
     that account right away, rather than waiting for the timer.
   - A database already above the new quota is suspended. One that falls under
     a raised quota wakes on its next connection, as after a normal
     scale-to-zero.

6. **Quotas outlive apid.** A quota stays on the Neon project until apid
   changes it. A create or restore starts a sweep for its account, so a new
   database has a quota within one sweep. If apid stops, each database keeps
   its last quota, `u_i + R`, which is never above `C`. Neon still resets the
   counters on the 1st, so that holds into the next month too. The worst case
   is an account with `n` databases while enforcement is down, bounded by
   `n × C`. The existing stale-ledger alert and a new
   `FaasManagedPostgresCapEnforcementStale` alert cover that case.

7. **The month boundary.** Neon resets project counters on the first day of the
   month, and the ledger already rolls over at the UTC month start. On the first
   sweep of a new month, `U = 0` and `R = C`, so suspended databases get room
   again. The first PR checks that Neon's reset falls on the UTC month start in
   staging. If it does not, the enforcer uses Neon's
   `consumption_period_start` for `u_i` and keeps `U` on the UTC month.

8. **The customer can see it.** The usage response
   (`GET /v1/account/managed-postgres-usage`, `gregale postgres usage`,
   `/dashboard/postgres`) gains these fields, all `omitempty`:
   - `compute_allowance_unit_seconds`
   - `compute_ceiling_unit_seconds`
   - `compute_cap_state`: one of these values:
     - `healthy`.
     - `warning`: at or above 80% of the allowance.
     - `overage`: past the allowance, with overage on.
     - `suspended`: at the ceiling. It is reported only while enforcement
       is `on`, so shadow mode never tells a customer that a running database
       is stopped.
   - `overage_enabled`, which arrives with the overage setting (decision 11).
   - `suspended_at`, when the cap suspended the account's databases. It
     arrives with the warning emails, which persist the per-account cap state.

   `guardrail_state` keeps its existing values. Released SDKs validate it
   against a closed set, so new values would break them. Old SDKs ignore an
   unknown field.

   The usage-warning mail sends one email per account, month and threshold:
   80% of the allowance, the allowance itself (which says whether the databases
   were suspended or are now in overage), and 80% of the ceiling when overage
   is on.

   *Amended in delivery:* the sweep records each threshold once per usage
   subject and UTC month in `managed_postgres_cap_events`, only while
   enforcement is `on`. Each sweep then mails the subject's most severe
   threshold of the month if it is unmailed and under a day old, so a sweep
   that jumps past several thresholds sends one email. The allowance without
   overage has no email of its own: the suspension email, sent in the same
   sweep, says it. Mail is behind
   `FAAS_INTERNAL_MAIL_MANAGED_POSTGRES_CAP_OUTBOX_ENABLED`, encrypted like
   the other producer-outbox notices, and linked to its event in one
   transaction, so a threshold is mailed at most once. An organization subject
   gets no email yet: its recipients (owners or billing contact) are a
   follow-up. A subject suspended twice in one month (overage turned on after
   a suspension, then the 2× ceiling reached) gets one suspension record and
   one suspension email; `suspended_at` reports the first.

9. **The storage pool blocks writes instead of suspending.** ADR-1430 pools
   storage per account, but today each database may grow to the whole pool, so
   an account with `n` databases can store `n ×` the pool. The enforcer uses
   the same rule for storage:
   - For each database `i` with current logical size `s_i`, and the account's
     total size `S`, it sets `logical_size_bytes = s_i + max(0, P − S)`, where
     `P` is the pool.
   - At the pool, writes that would grow a database fail with Neon's size-limit
     error. Reads, deletes and `VACUUM` keep working, and nothing is suspended.
   - The overage setting applies the same way: with overage on, `P` is twice the
     plan pool.
   - The monthly storage byte-seconds ceiling keeps gating creates, as
     ADR-1430 says.
   - This ships after compute. Today a database's observed spec carries Neon's
     `logical_size_bytes`, and the health collector, resizes and data resources
     all compare the observed spec with the stored one. A storage cap would
     read as `spec_mismatch` everywhere. First, the adapter must report the
     plan limit as the spec and the enforced limit separately.

   *Amended in delivery:* the adapter cannot report the spec's limit on its
   own, because Neon keeps only the one quota and `Inspect` gets only the
   resource ID. Instead, every place that reads a provider observation of a
   known database (the reconciler, the health collector, a resize and the
   pipeline SQL check) reads it through `SpecForObservation`. A storage limit
   above zero and below the spec's reads as the spec's: the pool only ever
   lowers it, and a resize never changes it. A limit above the spec's, zero
   (no limit to Neon), and every other difference still read as drift. A limit
   someone lowers by hand at Neon no longer reads as drift; once the pool is
   enforced, its next sweep rewrites that limit.
   - Neon applies `logical_size_bytes` to each branch, not to the project.
     A restore is a branch in its source's project, so the two share one
     quota value, and the enforcer has to size it for every branch in the
     project.

10. **Shadow before enforce.** `FAAS_MANAGED_POSTGRES_CAP_ENFORCEMENT` on apid:
    - `shadow` (the default for the first release): computes every quota, logs
      it and exports it as metrics, but sends nothing to the provider.
    - `on`: applies the quotas.
    - `off`: does neither.

    Enforcement requires the usage ledger. With `usage.enabled=false`, apid
    refuses to start with `on`. Before any environment runs `on`, staging
    qualification must show all of these on a disposable project:
    - The project's `compute_time_seconds` counter and quota count the same
      compute-unit seconds as the consumption API's `compute_unit_seconds`,
      which the ledger uses.
    - A quota at or below the counter suspends the project's computes at once.
    - Raising the quota lets the next connection wake the compute.
    - A `PATCH` of `settings.quota.compute_time_seconds` leaves
      `logical_size_bytes` as it was. The adapter always sends both, read first,
      so this holds either way.
    - The counters reset at the UTC month start (decision 7).

    *Amended in delivery:* the storage pool (decision 9) has its own switch,
    `FAAS_MANAGED_POSTGRES_STORAGE_CAP_ENFORCEMENT` (default `shadow`), and its
    own staging evidence: `managed-postgres-qualify --storage-cap` writes the
    artifact storage `on` requires. On a disposable project it must show that
    a branch at its limit refuses a growing write with Neon's size-limit
    error; that reads keep working and the compute is not suspended (Neon's
    guides disagree on this); that raising the limit lets writes through; and
    that the storage limit writes leave the compute quota as it was.

11. **The overage setting is a sub-feature capability.** It is
    `postgres-overage`, a child of `managed-postgres`, at maturity `internal`.
    Under ADR-20261023115741 it stays hidden until an operator releases it:
    - The routes are `GET` and `PUT /v1/postgres/overage`.
    - The CLI command is `gregale postgres overage [on|off]`.
    - The dashboard shows a toggle on `/dashboard/postgres`.

    An account without the capability reads as overage off. That matches the
    default, so the hidden state changes nothing.

## Delivery

Each step is its own PR, in this order:

1. This record.
2. Neon quota support, behind an optional `ComputeCapProvider` interface, plus
   the enforcer and its apid wiring in `shadow` mode.
3. The customer view, in three PRs:
   - the usage fields and `compute_cap_state`;
   - the warning emails and `suspended_at`;
   - the `FaasManagedPostgresCapEnforcementStale` alert.
4. The `postgres-overage` capability, at maturity `internal`, in two PRs:
   - the migration, the API, and the doubled ceiling in the cap sweep,
     admission and usage view;
   - the hidden CLI command and the dashboard toggle.

   The first also pools the cap sweep by `managed_postgres_usage_subject`, so an
   organization that owns resources is one pool. It is keyed by the subject
   the ledger uses, not by each namespace.
5. The staging qualification probe for decision 10:
   `managed-postgres-qualify --compute-cap` writes a separate artifact, and
   `on` refuses to start without one that names a configured backend and
   passes every check. Then an operator step: `on` in staging, then in
   production, after a shadow week whose logged quotas match the ledger. The
   warning emails (step 3) land before `on`.
6. The storage pool (decision 9), in three PRs:
   - observations read a pool-lowered storage limit as the spec's;
   - the Neon storage quota and the enforcer's storage pass, in shadow first;
   - the staging qualification of Neon's per-branch write blocking, which
     `on` requires for storage.

## Release compatibility

- The migration is expand-only: a new `managed_postgres_account_overage` table
  written only by apid, and a `suspended_at` column on the per-account usage
  state. It runs before the control plane, as usual.
- An old apid never sets a compute quota, so an old apid next to a new one
  enforces nothing. When the new apid sweeps, it rewrites every quota.
- The quotas live on the Neon project, not in our schema. A rollback, or
  switching enforcement to `off`, leaves the last applied quotas in place. They
  move again only when an enforcing apid sweeps. So neither can silently lift a
  suspension or suspend anyone new.

## Consequences

- No account can run managed PostgreSQL compute past twice its plan allowance,
  and Free and default paid accounts cannot pass their allowance. This closes
  the COGS gap the GA review found.
- A paid customer with a busy database and overage left off is suspended
  mid-month. The 80% email, the dashboard state and the upgrade path have to be
  clear enough that this is never a surprise.
- Turning overage on gives away up to one extra allowance of compute each
  month, unbilled, until invoicing exists. Releasing `postgres-overage` before
  invoicing is an operator decision with that cost.
- Every sweep makes one provider write per database whose quota changed. The
  enforcer writes only when the quota moves by more than one sweep's worth of
  the database's minimum size. This keeps it within Neon's API budget, which
  ADR-492's cooldown already respects.

## Not covered

- The price of overage and its invoicing: decided in
  [ADR 20261031110037](20261031110037-managed-postgres-overage-invoicing.md).
- A per-database cap, or per-database priority within an account's pool.
- Native (non-Neon) providers. A provider without a compute quota is skipped
  and counted as `unsupported`; its databases are capped only by admission.
  The storage pool and the restore history limit do reach the other databases
  of a subject that has a native one: see the amendment of 2026-12-24.

## Amendment 2026-11-03: an inactive subject's databases are suspended

Status: accepted (cost-control audit 2026-11-03).

The cap sweep gave every subject its plan's ceiling whatever its status. A
suspended (unpaid or Free hard stop), abuse-held or pending-deletion subject
had its apps parked and its buckets refused within seconds, but its
databases kept their compute: its own code elsewhere, or anyone holding a
connection string, ran them up to the ceiling at the provider's price, and
with overage on they kept accruing charges for a subject that was not
paying. `postgresaccess` refused only management changes.

Decision: the sweep suspends every compute of a subject that may not run
workloads (`state.Account.Active()` is false; a past-due subject in its grace
period stays active).

- `CapLimits.Inactive` holds the subject to one compute-unit second, so its
  quotas drop to what it used, through the same reversible quota write as a
  reached ceiling. An uncapped subject is suspended too.
- Data, branches and credentials are untouched; the first sweep after
  reactivation restores the plan's headroom.
- No cap threshold is recorded or mailed: the account's suspension notice is
  the customer's explanation.


Amendment 2026-11-05: storage observations address each catalog row's pinned
dataset, retaining the legacy selector only when no pin exists. A root's
lifecycle project still names its quota scope for writes; changing that
project's default branch must not replace the root's measured size with a
smaller copy and invent headroom elsewhere in the subject's pool.
## Amendment 2026-11-04: the quotas keep back Neon's counter lag

Status: accepted (owner, 2026-11-04: "Neon quota + margin").

Decision 5 assumed Neon stops a database "the moment it alone uses up what
remains", and that its counters "have no ledger lag". A production measurement
on 2026-11-04 found otherwise:

- A compute ran from about 13:38Z to 13:40Z. Neon's project counters did not
  move until 14:04Z, 24 to 26 minutes later, and then moved once.
- A 60 s quota was enforced at that refresh, after 372 s of use (6.2×).

Neon checks a quota only when its counters move. Between two refreshes a
database keeps running at up to its largest size, whatever its quota. For a
Free account (5 CU-h, one database of up to 1 CU) that is up to 0.5 CU-h past
the allowance each time the account reaches it. This is one sample.

Decision:

1. **The quotas keep back the lag.** A provider whose counters trail use
   reports, for each database, what it can use at its largest size before its
   counter shows it (`ComputeCapLagger`). Neon reports its largest compute
   size for the class times a 30-minute bound (`computeCounterLag`): 1,800
   CU-s for development, 3,600 for burstable and 7,200 for production. What
   remains becomes `R = max(0, C − L − U)`, where `L` is the sum over the
   account's live databases. The quotas, `u_i + R`, then trip a lag early, so
   the database stops near `C` rather than up to `L` past it.
2. **The suspension is recorded and mailed when it happens.** With `L` kept
   back, the databases can be suspended before use reaches `C`. The
   `suspended` threshold is now recorded when a sweep leaves nothing remaining,
   not only when use reaches the ceiling.
3. **The qualification probe waits for the lag.** It waits up to the lag plus
   5 minutes for the counters to show its held interval, and as long again for
   the suspension. `managed-postgres-qualify --compute-cap` defaults to a
   150-minute timeout unless `FAAS_MANAGED_POSTGRES_QUALIFY_TIMEOUT` overrides
   it.

Consequences:

- At its largest size, a database is suspended up to one lag's worth of use
  before its account's ceiling: up to 10% of Free's 5 CU-h, and less on paid
  plans. A database running below its largest size stops before the ceiling
  by the difference. When a suspension comes before the ceiling, the
  `suspended` email gives the use so far and says use is counted up to half
  an hour late, rather than claiming the limit was used.
- Several databases in one account keep back the sum of their lags.
- A provider without counter lag implements nothing and is unchanged.
- If more samples show a longer lag, raise `computeCounterLag`. If they show a
  shorter one, lower it and the early stop shrinks with it.

## Amendment 2026-11-05: Gregale stops the databases; Neon's quota is a backstop

Status: accepted (owner, 2026-11-05: "Gregale stops it"). It supersedes the
2026-11-04 amendment's decisions 1 and 3.

The 2026-11-04 amendment assumed Neon's project counters refresh about every
25 minutes. A second production measurement on 2026-11-05 found no bound:

- A disposable project's compute ran without pause from 09:46Z to 12:27Z.
  Its `compute_time_seconds` counter moved only at 10:01Z, 11:27Z and
  12:19Z: 15, 86 and 52 minutes apart.
- A quota set at 10:01Z at that counter (202 CU-s) was enforced only at the
  11:27Z refresh, after 1,492 CU-s, 7.4 times the quota. Raising the quota
  let a connection in again within 34 seconds.
- Over the same time, the consumption report the ledger reads
  (`/consumption_history/v2/projects`, hourly) was current to about a minute,
  including the hour still open.
- The 2026-11-05 compute cap qualification failed for the same reason: the
  counters did not move within its 35-minute wait.

Neon checks a quota only when that counter moves, so no margin bounds the
overshoot. Decision 5's premise, that the counters have no lag, is wrong.

Decision:

1. **Use comes from the consumption report.** For each subject the sweep
   works out `U = L + Σ g_i`. `L` is the ledger's use this month: complete
   windows for every database, including deleted ones. `g_i` is scope `i`'s
   compute in the consumption report from the end of its ledger coverage until
   now, open hour included. What remains is `R = max(0, C − U)`. There is no
   lag margin, so a Free account gets its whole allowance.
2. **Gregale holds the databases.** When `R = 0`, when the subject is
   inactive (amendment 2026-11-03), or when a database is past its plan
   (ADR-20261102125208), the sweep holds each affected database's compute.
   It uses the delete grace period's hold (ADR-20261029174950), which
   disables the Neon endpoint: Neon suspends the compute and refuses new
   connections. When room returns (a new month, an upgrade, overage on,
   reactivation), the next sweep releases the hold, and the next connection
   wakes the compute. A database in its delete grace period is not in the
   sweep, so a cap never releases a deletion hold. Between two sweeps, a
   subject can overshoot by its databases' largest sizes times the sweep
   interval (5 minutes) plus the report's delay of about a minute. For Free,
   that is about 2% of its allowance.
3. **Neon's quota stays as a backstop.** Each scope's quota is `c_i + R`.
   `c_i` is Neon's own counter, so the quota still trips if the hold fails,
   or if apid stops, whenever Neon's counter next moves.
4. **Qualification checks what enforcement relies on.** `managed-postgres-qualify
   --compute-cap` checks four things on a disposable resource. First, the
   consumption report shows a held interval in compute-unit seconds within
   minutes, open hour included. Second, the hold suspends the compute and
   refuses a connection, and releasing it lets a connection wake the
   compute. Third, a quota write keeps the storage limit. Fourth, the
   consumption period starts at the UTC month start. It no longer waits for
   Neon to enforce a quota. The artifact's version rises to 2, and `on`
   refuses version 1.
5. **The suspension email returns to the ceiling.** Use reaches the ceiling
   when the hold starts, so the `suspended` notice no longer says use was
   counted late.

Consequences:

- Each sweep makes more provider requests: one consumption read per scope,
  and one endpoint read and, on a change, one write per database.
- A database deleted during the open window is counted only through its
  ledger windows until the ledger records its last one.
- A provider whose counters are current implements no report and keeps
  decision 5's use, the larger of the ledger and its counters.
- A hold outlives apid. If apid stops at a month start, held databases stay
  held until it runs again; Neon's quota resets by itself, but the hold
  does not. Before this amendment, the same outage left databases running
  past their caps.
- Delivery: (a) live use and the planner without a margin, (b) the hold and
  release, (c) qualification version 2. Each step can merge on its own:
  `on` needs a version 2 artifact, which only (c) writes.

## Amendment 2026-11-11: a held database can still be resized

The hold disables the database's endpoint, but the database stays `ready`, so
`gregale postgres resize` accepts it. The Neon resize treated a disabled
endpoint as a conflict: the change retried forever in `updating`, the sweep
skips databases being changed, and the hold was never released, not at the
month's end and not after an upgrade. The plan excess email tells an owner to
resize to a class the plan includes, which always hit this.

A ready database's disabled endpoint is a cap hold (one in its delete grace
period is `deleting`, which a resize refuses). The resize now changes the
endpoint's compute settings while it stays disabled. Its PATCH never names the
flag, so a resize does not lift the hold, and the next sweep decides from the
new class. If Neon refuses the change on the disabled endpoint (409), the resize
ends on its source spec with code `compute_held` instead of retrying forever.
Neon's acceptance of the PATCH on a disabled endpoint is verified only against
a fake so far; a native check against Neon is still owed.

## Amendment 2026-11-11: compute overage is on by default on Scale

An always-busy database spends its plan's monthly compute in days: Hobby in
about 4, Pro about 12, Scale about 8. With overage off it is then suspended
until the 1st. The owner decided ("Only overage enabled default on the scale.
The other plans overage off default."):

- `api.ManagedPostgresPlanLimits.OverageOnByDefault` is true only for Scale.
- A subject's stored choice always wins. A subject with no stored choice gets
  its plan's default (`api.ManagedPostgresOverageEffective`), everywhere apid
  reads overage: the cap sweep's ceiling, admission, the overage biller's
  allowances, `GET /v1/postgres/overage` and the dashboard.
- The overage biller lists a subject with databases on a default-on plan that
  never chose (`ManagedPostgresOverageSubjects`, plans passed from
  `api.ManagedPostgresOverageDefaultPlans`), so its compute and storage past
  the allowance are billed like an explicit opt-in.
- Hobby and Pro keep overage off until the account turns it on.
- No migration: no stored row means never chose. An existing Scale account
  that turned overage off keeps it off; one that never chose now runs to twice
  its allowance and is billed for it. Billing stays behind the managed
  PostgreSQL charge policy, so nothing is charged while delivery is shadow.

## Amendment 2026-11-22: the owner may waive the cap notice email before customers

The owner decided on 2026-11-22 to turn compute caps `on` before the internal
mail pilot runs in production. Production sends all other mail through Resend,
and it has no customers yet.

Until now, apid refused `FAAS_MANAGED_POSTGRES_CAP_ENFORCEMENT=on` unless the
cap notice email could be queued (bug hunt H88). That email goes only through
the internal mail producer outbox.

- `FAAS_MANAGED_POSTGRES_CAP_NOTICE_WAIVED=1` (exact) lets enforcement start
  without that email. apid logs a warning at every start while it is waived.
- A waived database reaching its ceiling is held as before
  (`hold: compute_ceiling`), and the API and dashboard show it. No email
  announces it.
- The cap sweep still records its `allowance` and threshold events. Managed
  PostgreSQL overage charges need those events (ADR-20261031110037).
- A working notice path wins: with the cap outbox on, the waiver changes
  nothing.
- Plan-excess deletion keeps its own email requirement. The waiver does not
  cover it.

Remove the waiver once internal mail delivers the cap notice, or once cap
notices have another delivery path. Until then, customers past their allowance
are stopped without an email.

## Amendment 2026-12-15: cap, restore slot and plan excess emails through the platform mailer

Production sends Gregale's own mail through the platform mailer (Resend) and
runs no maild, so every notice queued in the internal mail outbox stayed
unsent. The awake notice and the secret rotation digest moved to the platform
mailer on 2026-12-10 (ADR-20261125231222 amendment 2, ADR-20261205144951
amendment 1). This amendment does the same for the compute cap and egress hold
email (this ADR), the restore slot email (ADR-20261031123259) and the plan
excess email and its reminder (ADR-20261102125208, ADR-20261110184700).

- When the outbox for a notice is off, apid sends it directly while the hot
  runtime flag `managed_postgres_notice_email_enabled` is on (default off).
  With the outbox on, the outbox path is unchanged.
- Send first, link after. Once the provider accepts the email, apid stores
  the send's id in the notice's `mail_intent_id` (or
  `reminder_mail_intent_id`), where the outbox stores its intent id, so the
  notice reads as mailed and the sweeps stop retrying it. The plan excess
  link also records the deletion date the sent email named, so the database
  is still deleted only on a date its owner was mailed. A notice is never
  marked mailed without an email. If apid fails between send and link, the
  next sweep re-sends under the same provider idempotency key and the
  provider drops the duplicate.
- Recipients follow the outbox's rule: an active, past-due or suspended
  account that is not being deleted. An organization subject still gets no
  cap email.
- apid's startup checks are unchanged: `FAAS_MANAGED_POSTGRES_CAP_ENFORCEMENT=on`
  still needs the cap outbox or `FAAS_MANAGED_POSTGRES_CAP_NOTICE_WAIVED=1`,
  and `FAAS_MANAGED_POSTGRES_PLAN_EXCESS_DELETE=on` still needs the plan excess
  outbox. A hot flag cannot back a startup check. Letting this path satisfy
  them, which would let the waiver above be removed, is a separate decision.

## Amendment 2026-12-24: a native database beside limited ones

The storage pass (decision 9) and the restore history pass
(ADR-20261123062111 D2) skipped a whole subject when one of its databases
ran on a provider that cannot hold the limit. One native database (ADR-1027)
would have lifted both limits from every Neon database of its subject. No
subject has a native database yet, so nothing was missed.

- Both passes now leave out only the native database. A subject counts as
  `unsupported` only when it has no database that can be limited.
- A native database's allocated volume counts against the storage pool. It is
  what the database is metered on and what auto-grow already reserves. Its
  own growth needs no limit from the sweep: the volume ends at its spec.
- So a native volume as large as the pool leaves the subject's Neon databases
  no room to grow. Reads, deletes and `VACUUM` keep working there, as at any
  full pool.
