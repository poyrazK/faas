# ADR-20261208170000: Scenario tests join beta on every plan; contained rehearsals stay off

- **Status:** accepted (owner decision 2026-12-08: "update to beta so everyone
  can use it"). The catalog, docs and inventory parts land with this ADR.
  Setting the `scenario_tests` platform flag's default to on is a separate
  operator step that comes first: the published page says no opt-in is needed.
- **Date:** 2026-12-08
- **Amends:** row 59 of `docs/ga-capability-inventory.md` (was internal) and
  the `scenario-tests` catalog entry (was preview, Hobby/Pro/Scale)
- **Related:** ADR-20261208115402 (AI gateway beta, the pattern this follows),
  ADR-20261023115741 (capability gate), ADR-20261028200304 (published pages
  carry no operator material), ADR-984 (scenario resilience campaigns)

## Context

`gregale test` and `gregale chaos` have been a self-serve preview since
2026-12-05. The `scenario_tests` flag is self-serve for Hobby, Pro and Scale
with default off, so an account runs real-VM tests only after
`gregale feature join scenario_tests`. Since then:

- **Hunt fixes.** Three hunt rounds on 2026-12-05 were fixed (#8465): a one
  hour server lease for orphaned runs (was 24 h), a preflight check for the
  capability and developer slots, reports kept out of the uploaded source,
  replay hints, reserved secret names.
- **Production evidence on rc.398 and rc.400** (2026-12-06 to 2026-12-08,
  owner account):
  - delivery-smoke passed on the warm, cold and restored profiles;
  - customer-export passed on all three profiles (#8418);
  - one deploy line per workload (#8502);
  - services on port 10081 and an HTTP-status chaos fault with recovery passed
    warm (#8517);
  - a `postgres: true` run waited for its database binding, and its release
    migration ran (#8517);
  - two case-data rows shared one deployment and database with fresh run IDs
    (#8556).
- **Journey.** `tests/journeys` `TestScenarioTests` passed 5/5 on production.
- **Cleanup.** A partial teardown that left one dev database binding stranded
  a session in `tearing_down`; #8595 fixed it. The same change keeps the
  failed release command's output in the run error.

Still open:

- **Contained rehearsal features** (network containment, contained commands,
  action simulation, isolated PostgreSQL and object fixtures, managed workers,
  worker and PostgreSQL faults, contained cold starts, suspend/resume) are
  behind `FAAS_REHEARSAL_*` operator switches and off on production. None has
  native qualification on the production fleet.
- **Real-VM coverage not run on production:** cold and restored profiles with
  services, buckets, suites and Postman imports with variables.

## Decision

1. **Beta** for `scenario-tests` on every plan, Free included. A Free account
   has one developer app slot, so it runs single-workload scenarios; preflight
   refuses a scenario with more workloads than free slots before deploying.
2. **Contained rehearsal features stay off** and are not part of the beta.
   A run that declares one is refused at registration, as today.
3. **Docs.** `docs/scenario-tests.md` becomes a published route in
   `docs/customer-pages.json`. Its operator flags, daemon names, acceptance
   scripts and decision-record links move to
   `docs/ops/scenario-tests-operator-notes.md`; the page says which features
   are not available on the hosted platform and gains "Beta notes".
4. **CLI.** The refusal and preflight hints say scenario tests are turned off
   for the account. They no longer suggest `gregale feature join`: with the
   default on, a refusal comes from a `deny` rule or a rollback, which joining
   cannot override. The journey's preflight fails, instead of skipping, when
   the e2e account is refused.
5. **Rollout.** Before this change merges, an operator sets the
   `scenario_tests` flag's default to on and adds `free` to its self-serve
   plans (`gregalectl flags`, owner step-up). The catalog maturity alone does
   not open the capability: production stores a flag definition, which wins
   over the tier default. Flipping first means the page never goes live while
   the feature is still closed.

## Consequences

- **Every account can run scenario tests.** Each real-VM workload holds one
  developer app slot and the plan's ordinary quotas while the run is live, and
  is billed like any developer environment.
- **Rollback.** Setting the flag default back to off (or an account `deny`
  rule) refuses new registrations with the missing-route answer; the CLI says
  scenario tests are turned off for the account. Running sessions finish or expire with their lease.
- **Next.** Production runs for the open coverage items, then a GA decision.
  Each contained rehearsal feature reaches beta only through its own ADR after
  native qualification.
