# ADR: Combined budgets

Date: 2027-01-01
Status: Accepted (owner decisions 2027-01-01); slices 1 and 2 built, off
Related: [ADR-566](566-financial-visibility-and-scoped-budgets.md), [ADR-20261020160000](20261020160000-object-storage-in-budgets.md), [ADR-20261111114059](20261111114059-agent-budgets.md), [ADR-20261209153953](20261209153953-sandbox-key-attribution-budget.md), [ADR-20261218143724](20261218143724-agent-missions.md)

## Context

Spending limits are separate. Monthly budgets (ADR-566) count compute, egress
and object storage. AI model spend has limits per AI gateway integration. An
agent key has a monthly budget for the always-on capacity and sandboxes it
adds. A mission has its own budget. Managed PostgreSQL has only the account's
spend cap. Nobody can say "this project may cost $50 a month" and have it
cover the work's whole cost.

## Owner decisions

1. At the limit, the default is **pause and ask**: block new work and paid
   model calls, pause sandboxes, stop runs that cannot pause, and ask a person
   to raise the budget. Production apps keep serving unless the customer chose
   to stop them.
2. A **shared database counts in full** in every budget whose scope uses it.
   The same dollar can count in several budgets.
3. A **small overshoot** is accepted and documented. Worst-case cost is not
   reserved before work starts.
4. For models called with the **customer's own provider key**, each budget
   chooses whether the spend counts.

## Decision

Monthly budgets are the one budget. New costs join as meters, so thresholds,
projected overruns, channels, organizations and history work unchanged.

### Slice 1: count everything (this change)

Three meters, for monitored budgets only:

| Meter | Counts | Scopes |
|---|---|---|
| `managed_postgres` | Compute, storage, restore history, snapshots and egress of managed databases | account, project, environment, app |
| `models` | AI gateway calls to models Gregale supplies | account, project, app |
| `provider_models` | AI gateway calls made with the customer's provider key, at the gateway's price list | account, project, app |

- **Two model meters** are decision 4: selecting `provider_models` or not is
  the per-budget choice, and the evaluation splits known spend by meter.
- **Sandboxes and hosted agent runs are already in `compute`.** Once sandbox
  billing is live their time is written to `usage_minutes`, whose trigger
  records the ledger evidence. They carry no app, so an account budget counts
  them and an app or project budget does not.
- **Databases.** An allocation can be `shared`, with the workloads that use
  it. A scope that matches any of them counts the whole allocation, once. The
  users are the apps the database was bound to at any time in the month, so
  unbinding does not hide spending. A connection string pasted into a
  variable is not a binding and is not seen.
- **Database price.** Gross is the usage at the public overage rates, before
  any allowance. Net is the overage the subject was charged this month, split
  between its databases by gross cost. An account within its allowance, or
  with overage off, has a net cost of zero.
- **Model owner.** A call counts for whoever pays for the app that made it. A
  call with no app (a hosted run, an evaluation) counts for the integration's
  owner, in account budgets only. An app or project budget then reports
  `missing_scope_attribution`, because some spend cannot be placed.
- **Not in cost reports.** The meters are read only for budgets
  (`ReadFinancialBudgetCosts`). Cost reports, forecasts and the spend cap do
  not change: a provider's bill and prepaid credit are not Gregale usage
  charges.
- **Freshness.** Providers report whole database hours late, so database
  usage is stale only when a ready database's reports are more than 6 hours
  behind (`FinancialManagedPostgresUsageFreshness`). Model spend is settled as
  each call ends.

### Slice 2: pause and ask

A monitored account, project or app budget may use the action
`pause_and_ask`. When known spend reaches the limit, meterd records one stop
decision for the budget's revision, as it does for `stop_previews`, and the
limit alert goes to the account's email and the budget's channels. While the
decision holds:

| Work | Account budget | Project or app budget |
|---|---|---|
| New or resumed sandbox, new agent run | refused, `402 financial_budget_held` | not affected |
| Running sandbox | persistent ones pause; others close | not affected |
| Queued, starting or running agent run | cancelled | not affected |
| Paid model call | refused, `402 financial_budget_held` | refused for the apps it covers |
| Deployed apps, crons, jobs, databases | keep running | keep running |

- **Sandboxes and runs have no app**, so only an account budget can hold them.
- **A run that is checking or delivering its result finishes.** Its paid work
  is done.
- **Model calls.** A call to a model Gregale supplies is always covered. A
  call on the customer's own provider key is covered only when the budget
  counts `provider_models`. A call paid with a platform customer's own key
  never is. A model route does not fall back to another model.
- **Asking.** The alert and every refusal name what to do. Any edit of the
  budget (a higher limit, another action, disabling it) is a new revision and
  ends the hold at once. With `resume_rule: next_period` the hold also ends
  with the month. Paused sandboxes resume when they are next used.
- **Overshoot.** meterd evaluates each minute and apid stops running work
  every 30 seconds, so work already running can pass the limit by about the
  cost of two minutes, and by more when usage evidence arrives late. Database
  usage can be hours late.
- **Keeping apps running is the default.** Stopping them stays a separate,
  explicit choice: the existing strict budgets.

### Rollout

Every daemon that admits work reads all of an account's budgets. A release
without this change refuses to read a budget with an unknown meter, and so
refuses **every app of that account**. Therefore:

- `combined-budgets` is off. apid refuses the meters and `pause_and_ask`, drafts included, until
  it is on. Turn it on only when every node runs a release with this change,
  and do not roll back past that release while such budgets exist.
- From this release on, a stored monitored budget with an unknown meter or action still
  reads. Only its evaluation is refused, so a later meter cannot do this again.

The policy check is widened in three expand migrations, as in
ADR-20261020160000.

### Next slices

3. **Task budget.** A `task` budget on any hosted run. It opens a mission
   around the run, and the run's sandboxes, child runs, model calls and
   databases join it. Run compute is counted while it runs.
4. **Always-on capacity.** Capacity a task adds is charged to the task until
   it ends, then to its key's monthly budget.

## Consequences

- One budget can cover a project's compute, databases and models.
- Budgets that share a database add up to more than the account's spend.
- The net projection for databases scales the charge so far, so it is zero
  until the allowance is used. Use `gross_usage` to hear earlier.

## Alternatives

- **A new budget object.** It would repeat thresholds, alerts, channels,
  history and organization rules, and leave two places to look.
- **A `count_provider_models` field on the budget.** Another spec field in
  every client, for what the meter list already says.
- **Splitting a shared database by query time.** An estimate that could stop
  work wrongly; the owner chose the full cost.
