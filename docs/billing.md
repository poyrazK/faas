# Billing

Gregale bills the account that owns an app. Plan prices and included capacity are generated from the platform limits table in [Plans and pricing](plans.md).

For a step-by-step guide to the spend cap, budgets, alerts and cost reports, see [Cost controls](cost-controls.md).

```bash
gregale billing usage --month 2026-09
gregale billing status
gregale billing portal open
```

Usage is measured in GB-RAM-hours for running app instances. A one-off command (an app task, a release command or a command cron) runs in its own VM at the app's RAM and is billed the same way, from the moment the command starts until it ends, under the app it belongs to. The plan also sets deployed-app, developer-app, concurrency, storage-layer, and idle-timeout limits. Apps parked by scale-to-zero, and instances held frozen between requests, do not accrue running-instance usage; storage and other explicitly metered services remain separate line items. Instances paused between requests are not billed either: a request-serving app or function pauses about a second after its last request, so it is billed for little more than the time it spends serving, plus about a second per quiet period ([paused between requests](cold-wake.md#paused-between-requests)). An app doing background work keeps running, and is billed, while it works.

Free accounts have a zero monthly charge and are subject to the published limits. Paid plans are billed monthly through the account billing portal. Treat the portal as the source of truth for invoices, tax, payment methods, credits, and failed-payment recovery.

## Guides

- [Upgrade or downgrade your plan](billing-change-plan.md)
- [Cancel or keep your subscription](billing-cancel.md)
- [What happens when a payment fails](billing-failed-payment.md)
- [Change the email that gets your invoices](billing-email.md)
- [Download invoices and update your payment card](billing-invoices.md)
- [How credit is applied to your bill](billing-credits.md)
- [Fix apps stopped at the spend cap (402 admission_refused)](spend-cap-reached.md)
- [Fix apps parked at the egress allowance](egress-allowance-reached.md)
- [See which app, project or team member drives your bill](billing-costs-by-team.md)
- [Export invoices in FOCUS format for FinOps tools](billing-focus-export.md)

## Changing plan

`gregale billing plan PLAN` (or `PATCH /v1/account/plan`, or Change plan on the dashboard billing page) changes plan. Your first paid plan starts with a hosted checkout. Prices are before tax: the billing provider adds any sales tax or VAT that applies where you live. The billing portal shows invoices and payment methods but does not switch plans.

If a plan ends without a downgrade, for example when a subscription lapses, its limits still bind: see [after a plan ends or shrinks](plans.md#what-each-limit-means).

### Upgrades

On an existing subscription an upgrade happens in place: the billing provider charges the prorated difference for the rest of the billing period, plus tax, to the card on the subscription, and the new plan applies once that charge succeeds. If the charge is declined nothing changes; update the card in the billing portal and try again. If your bank asks to confirm the charge (3-D Secure), the upgrade answers `402 payment_authentication_required` and nothing is charged: add the card again in the billing portal, where your bank can confirm it, then retry the upgrade.

### Downgrades

A downgrade applies at the end of the billing period, and is refused until your apps, databases and stored objects fit the lower plan. Downgrading to Free cancels the subscription at the end of the period.

If your plan ends up lower without that check (a subscription that ends or lapses, or a plan change at the provider), apps that do not fit it are parked and do not wake: apps past the plan's deployed-app count (your oldest apps are kept) and apps whose RAM is above the plan's. You get an email naming them. Each wakes again within a minute once it fits: delete apps, lower their RAM, or upgrade.

### Cancel and resume

A cancelled subscription (`gregale billing cancel`, a downgrade to Free, or a deletion request) keeps its plan until the end of the billing period and then ends. A scheduled downgrade likewise applies at the end of the period. `GET /v1/billing/status` shows what is scheduled (`subscription_ends_at`, `scheduled_plan`, `scheduled_plan_at`), and so does the dashboard billing page.

To keep the subscription instead, ask for the plan you already have: `gregale billing plan pro` on a Pro account, `PATCH /v1/account/plan` with `{"plan": "pro"}`, or Keep subscription on the dashboard. The scheduled cancellation or downgrade is undone and the subscription renews as before. Organizations use `PATCH /v1/orgs/{slug}/plan` the same way.

A subscription that is ending cannot change plans: an upgrade or downgrade answers `409 billing_subscription_ending` until you keep it. Once the period has ended the account is on Free, and a new paid plan starts with a new checkout.

### Allowances after a plan change

Object storage and managed PostgreSQL allowances follow plan changes. The
included object storage is shared across the month like the included
GB-RAM-hours: half a month on Hobby then half on Pro includes the average of
the two. Managed PostgreSQL usage is billed against the allowance of the plan
held while it ran, like compute: after a downgrade, usage the larger
allowance covered is not billed again; after an upgrade, overage already
billed stays billed. The month's managed PostgreSQL charge is still at most
the current plan's ceiling, and managed PostgreSQL stops at the current
plan's limits. A `min_instances` floor is billed like the instances it keeps
warm, sidecars included, and stops when the spend cap is reached.

Opening the billing portal (`GET /v1/billing/portal`) and changing the spend cap need an admin credential and MFA, and a dashboard session also needs a recent step-up: the portal link is a signed-in session that can cancel the subscription and replace the card.

## Billing email

The billing provider keeps one customer per email address. It sends that address the invoices, and the address signs in to the billing portal with a one-time code. An account bills to its sign-in email. An organization's first checkout bills to the email of the owner who starts it; until then the organization's quota and billing mail goes to its owner. Give the organization its own address:

```bash
curl -X PUT https://api.gregale.dev/v1/orgs/acme/billing/email \
  -H "Authorization: Bearer $GREGALE_TOKEN" -H "Idempotency-Key: $(uuidgen)" \
  -d '{"billing_email":"billing@acme.example"}'
```

Only the owner can change it, with MFA and a recent step-up. When the organization already has a subscription, its billing customer moves to the new address first. An address that already pays for another Gregale account or organization is refused with `409 billing_email_in_use`, and so is an upgrade from an organization whose billing email is in use that way. While a member's email is the organization's billing email, that member cannot be removed or delete their account (`409 billing_contact_member`); move the billing email first.

When you change your sign-in email, your own billing customer moves to the new address, and so does the billing email of each organization that billed to your previous address. If the billing provider refuses a move (for example, the new address already pays for another account), that billing email stays as it was and the new address gets an email naming what to update.

## Failed payments

When a payment fails, the account goes past due and you get an email. Your apps, databases and storage keep running, but new deploys are blocked until the payment goes through. Pay from the billing portal (`/dashboard/billing`) to end it.

If the payment is still unpaid seven days later, the account moves to the Free plan and you get an email saying so. It stays active: nothing is suspended or deleted because of the failed payment. From then on the Free plan's limits apply, as they do to any Free account, including the monthly Free quota stop. The unpaid balance stays on the account. Paying it, or starting a new paid subscription, clears it and returns you to a paid plan.

## Spend cap

A spend cap is a hard ceiling on the overage an account is billed in a UTC
calendar month. The included GB-RAM-hours are not counted against it.

A paid plan starts with a cap of one more allowance of overage: Hobby $10,
Pro $50, Scale $150. The cap is set when the account moves from Free to a paid
plan, and a cap still at its plan's default follows plan changes; on Free it
is removed. A cap you set yourself is kept across plan changes, lowered to the
new plan's ceiling when it is above it.

A paid plan always has a cap. You can set it anywhere from $0 up to the plan's
ceiling: Hobby $75, Pro $200, Scale $1,000. Ask support for a higher cap.

```bash
gregale billing spend-cap 500      # cap overage at $5.00 this month
gregale billing spend-cap          # show the current cap
```

`POST /v1/account/overage-cap` with `{"overage_cap_cents": 500}` does the
same. On a paid plan, a cap above the ceiling is refused with
`422 overage_cap_above_max` and clearing it (`null`) with
`422 overage_cap_required`. It needs the `admin` scope, like plan and billing
changes: a deploy-scoped key, such as a CI key or an MCP connection allowed to
write, cannot raise the cap. A cap of 0 is a pause switch: it counts as reached
immediately, so the account's workloads stop even within the included
allowance.

When the month's overage reaches the cap:

- usage is billed exactly up to the cap and no further. Raising the cap later
  does not bill the usage the cap excluded;
- running instances, minimum-instance floors, service replicas, workers and
  warm pools are parked within one scheduler tick;
- new wakes are refused with HTTP 402 `admission_refused`; the problem body
  carries the observed overage and the cap;
- app tasks, release commands and command crons that have not started yet
  wait; they start once the cap lifts. A command already running finishes
  within its timeout;
- queued job tasks wait in the queue; they are not failed. A task already
  running finishes within the plan's task timeout;
- new forks are refused;
- sandbox sessions stop within about a minute: ephemeral ones close with
  `spend_cap_reached`, persistent ones pause after their running call ends and
  keep their disk. New sessions, resumes and agent runs are refused with the
  same 402. An agent run already started finishes within its timeout;
- pending invocations (crons, delayed tasks, webhooks, async invokes and event
  deliveries) wait too, without spending their retry attempts;
- crons and recurring jobs stay due instead of queueing a run for every
  scheduled time: each runs once after the cap lifts, and its `missed_runs`
  policy records the occurrences it missed;
- object storage, which is billed once the month closes, is billed only up
  to what the cap still allows after the month's compute and egress overage.
  Object storage keeps serving within its plan limits;
- managed PostgreSQL overage (compute, storage and database egress) counts
  toward the cap too and is billed only up to it. At the cap your databases
  stop (`hold: compute_ceiling`) like your apps; with a cap of 0 they stop at
  once. Their data is kept.

When the cap first stops your workloads in a month, Gregale emails the
account with the cap and the month's overage.

Raising the cap, or the start of the next month, lets workloads
wake again on the next request or scheduler tick. If you change plans during
a month, each plan's included GB-RAM-hours count for the share of the month
you held it: a whole month on Pro includes 1,000 GB-h, and half a month on
Hobby then half on Pro includes 600 GB-h. The daily overage warning starts
above that allowance too. A move to Free is the exception: Free stops
workloads at its own allowance. If a paid plan ends during a month, that
allowance counts usage from the day you return to Free; usage on the paid
plan was billed on its terms.

Overage is billed hour by hour against the allowance in force at the time,
and the spend cap counts exactly that. After a downgrade, usage your larger
allowance already covered is never billed and does not count toward the cap;
after an upgrade, overage already billed stays billed and keeps counting.
Hours you spent on the Free plan are never billed, also when you subscribe
again later. When an organization is deleted, the usage it ran before the
deletion is still billed on its subscription.

An organization that owns its resources is billed apart from its members and
has its own cap, with the same defaults. Its owner sets it with
`POST /v1/orgs/{slug}/overage-cap`; any member reads it with
`GET /v1/orgs/{slug}/overage-cap`. The organization's apps stop at the
organization's cap, not at the cap of the member who created them.

## Egress overage

Each plan includes a monthly allowance of application egress: Free 10 GiB,
Hobby 100 GiB, Pro 500 GiB, Scale 2,000 GiB. Application egress is the
responses your apps send to their callers (including streamed and WebSocket
responses and responses served from the edge cache) plus the connections your
apps open to the internet themselves. By default every plan stops at
it: once the month's egress reaches the allowance, the account's apps are
parked (`quota_exceeded_egress`) until the month ends, the plan grows or, on a
paid plan, egress overage is turned on. New deploys wait until then too. Your
managed PostgreSQL databases and buckets keep running: databases have their
own egress allowance. Gregale emails the account once a day from 80% of the
allowance, and again when the apps are parked. The Free plan's compute
allowance works the same way.

A paid account can instead elect to pay for egress above the allowance:

```bash
gregale billing egress-overage          # show the election
gregale billing egress-overage on       # bill egress above the allowance
gregale billing egress-overage off      # stop at the allowance again
```

`PUT /v1/account/egress-overage` with `{"enabled": true}` does the same, and
`GET` reads it. Changing it needs the `admin` scope, like the spend cap; a
dashboard session also needs a recent step-up. Free cannot elect it (HTTP 402
`plan_egress_overage_not_allowed`).

While the election is on and egress billing is live, egress above the
allowance is billed at $0.03 per GiB (the response's
`price_millicents_per_gib`) and counts toward the spend cap like compute
overage. Each hour's egress counts against the allowance of the plan held in
that hour, so a later plan change does not re-price it, and hours on Free are
never billed, also after an upgrade. While egress billing is not
live (`billing: off`), the allowance still holds and the saved election takes
effect when billing starts. Only egress you are billed for counts toward the spend
cap: egress in hours the election does not cover, or on Free, never does.

Only egress sent while the election is on is billed: egress above the
allowance before you turned it on is never billed, and turning it off keeps
the hours it covered billable, so turning it off cannot undo egress already
sent. Turning it back on starts a new window, so the hours it was off are
never billed. The hour in which you turn it on is not billed.

An organization that owns its resources elects for itself:
`PUT /v1/orgs/{slug}/egress-overage` (owner) or
`gregale billing egress-overage on --org SLUG`.

## Credits

Gregale may add credit to an account or organization, for example after an
incident. Credit has no cash value. It is applied as a discount on your next
subscription renewal. It reduces the whole order before tax: the plan fee and
usage, object storage and managed PostgreSQL. The discount shows on the order
as "Gregale credit".

- The discount is the credit still valid when the subscription renews; credit
  that expires before then is not included.
- Only what the order used is taken from your credit; the rest stays for the
  next renewal.
- Credit is taken when the order is created, whether or not it is paid.
- Credit waits for a later renewal while your subscription is set to cancel or
  change plan at the period end, or while another discount is on it.
- A first subscription is charged in full; credit applies from its first
  renewal. Credit is never refunded to your card.

## Retained usage costs and forecasts

This financial visibility preview reports supported usage costs and budget
policies. Enabled monitored notification policies send spending alerts; disabled
drafts do not. Monitored budgets, including preview stopping, are generally
available; strict budgets are in beta; see their
sections below.
Coverage and unavailable bill components are reported explicitly.

```bash
gregale billing costs --month 2026-10 --json
gregale billing forecast --json
```

`GET /v1/billing/costs` and `GET /v1/billing/forecast` provide read-only,
account-scoped access with `usage:read` and the invoice-history session MFA gate.
The optional `month=YYYY-MM` selects a UTC calendar usage month and defaults to
the current month. Unknown and repeated parameters are rejected.

Compute and interface egress evidence retain application/job, project,
environment, and deployment identity at first observation. Names remain those
of the observed workload after rename or deletion. Usage replay preserves source
identity; compute and cumulative network observations cannot duplicate charges.
Historical prices are recorded before sampling and linked by version. Evidence
from before price capture is marked unpriced rather than priced with today's rate.
Recorded price activations define the retained plan for each sampled interval;
closing the previous minute after a plan change keeps that minute's earlier
contract. Completed and deleted jobs retain their final resident seconds.

Retained corrections append a negative quantity linked to the original source.
They preserve its price, period and workload identity, record an actor and reason,
and cannot subtract more than the original usage, including concurrent corrections.
Replay cannot add a second correction. Original evidence and price terms cannot
be rewritten; account deletion can remove its financial history. A correction
changes what the provider is billed once billing reads the retained evidence
(below).

All amounts use integer millicents (1,000 millicents per cent). One shared
account allowance applies to each usage meter for the month. When plans change,
the compute allowance is what the provider pusher applies hour by hour: each
hour above the grant in force for it, so the ledger's net compute equals the
billed overage; other meters keep the largest recorded
grant. Its quantities are shared proportionally across price versions. Within each version, net cost and
allowance value are allocated by workload quantity using stable largest-remainder
rounding. Allocated amounts sum exactly to the meter totals. Shadow and disabled
egress contracts are reported as nonbillable quantities.

The provider is billed from the same usage. Each sampled minute is written
once as retained evidence and once as a per-minute usage record, in one
transaction. Gregale bills from the per-minute records today and compares
every billed hour with the retained evidence; it moves billing to the
retained evidence once a closed month and a sandbox month show both agree,
and each billed hour records which of the two it was billed from. Hours on Free are never billed and never count toward
a [spend cap](#spend-cap).

Coverage reports the retention start, complete sampling minutes, freshness, and
unpriced quantities. A missing sample does not establish zero usage. Quantity
run-rate forecasts need one full day of fresh evidence and unchanged price
terms; unavailable projections omit amounts and explain why. A few unsampled
minutes do not stop a forecast: when at least 99% of the month's elapsed
minutes were sampled and the last hour is complete, coverage reports
`projectable: true` and the forecast extrapolates over the sampled minutes
only (method `covered_time_run_rate_v1`), so budget projections and
projected-overrun alerts keep working. Interface
egress observations currently have delayed source coverage, so they do not claim
complete transfer forecasts. Forecasts do not control admission.

The current cost surface covers retained compute and interface egress. It reports
subscription/add-ons, credits/adjustments, tax, and external/managed resource
meters as missing bill components. `known_usage_millicents` is the priced usage
subtotal, not an invoice total. Provider invoices retain their own periods and
are returned separately; `invoice_reconciliation` is `not_reconciled` until the
full reconciliation gate passes. The total-bill estimate remains unavailable.
Reports exceeding 10,000 allocation groups fail with 422 instead of returning
truncated totals. Financial history is retained independently of minute-level
usage cleanup and is erased with the owning account's final deletion.

For a single application, `gregale app <slug> costs [--month YYYY-MM]` shows
retained compute and egress allocations whose stable app ID matches that app.
The app detail dashboard lets customers select a UTC month, and shows source
coverage and the largest workload allocations. Closed months compare as full
months; the current month compares with the same elapsed part of the previous
month, capped at its end. Comparisons appear only when both periods have
complete, fresh, priced data for every meter. Costs include the app's allocated
share of the account's included usage allowance. The on-demand six month trend
shows per-meter bars only for complete, fresh, priced periods; incomplete
periods include coverage details. The **App costs** dashboard page ranks apps
for a selected month by retained compute and egress costs. CSV downloads include
selected-period meter totals, workload allocations, and source coverage; a
separate six month trend export includes those rows for each month and marks unavailable months.
Separately attributed jobs,
unallocated usage, account-wide charges, and missing bill components are not
included in the app subtotal. This app-scoped view does not provide a forecast
or invoice total.

## Budget previews

```bash
gregale billing budget-preview --file budget.json --json
```

`POST /v1/billing/budgets/preview` accepts a proposed budget spec and performs
no writes. It uses the current UTC usage month, validates account-owned scope,
and reports known attributed spending, coverage, affected workloads, and
workloads that can continue spending. The API uses the same `usage:read` and
session MFA gates as cost reports. The CLI file contains the spec directly;
the REST request wraps it in `{"spec": ...}`.

For example, this spec would select previews while production continues:

```json
{
  "name": "Preview spending",
  "scope": {"kind": "account"},
  "currency": "USD",
  "meters": ["compute"],
  "basis": "net_usage",
  "limit_millicents": 1000000,
  "notify_millicents": [800000],
  "mode": "monitored",
  "action": "stop_previews",
  "drain_seconds": 30,
  "resume_rule": "manual",
  "enabled": true
}
```

The limit above is $10.00. Available scopes are account, project,
environment, application, and job; resource scopes use their stable UUID.
Preview identity comes from Gregale's persisted preview metadata. Environment
membership uses the deployment’s retained runtime environment identity. Historical costs retain
older identities even when the current target list changes.

Responses explain the difference between notifying, rejecting new traffic,
stopping previews, suspending background work, and suspending every workload in
a scope. Rejecting traffic leaves running compute able to spend. Broad selective
responses leave other workloads able to spend. Net usage applies the shared
account allowance once; gross usage measures cost before that allowance.
Strict resource scopes require gross compute, and a broad strict policy must
stop every covered workload.

Notification-only policies report `enforcement_ready: false`. Monitored
compute-only preview stopping reports integration readiness separately from
actual per-target stopping acknowledgements. The strict app compute candidate
reports conservative commitments and funding separately. Commitments fund
warm, quiet-paused and frozen instances like running ones, while the invoice
bills only running seconds, so a strict budget can hold before the invoice
reaches its limit (`commitments_include_paused_time`). Other stopping actions
and strict scopes remain unavailable. A successful preview does
not activate a spending limit. Monitored responses can exceed a threshold while
usage arrives or workloads drain. Full-invoice hard limits are not implied by
compute controls.

## Budget policy drafts and audit

The console's Usage page creates account or app compute notification policies,
shows monitoring health and threshold delivery state, and enables or disables
notification policies at their current revision. Other scopes and existing
policy specifications remain accessible through the API and CLI. USD text is
parsed to exact millicents. Disabled drafts do not stop usage or send alerts.

```bash
# Use enabled=false for unsupported policy drafts; see supported modes below.
gregale billing budgets create --file budget-draft.json --key previews-october --json
gregale billing budgets list --json
gregale billing budgets get --json POLICY_ID
gregale billing budgets update --file budget-draft.json --expected-revision 1 --key previews-update --json POLICY_ID
gregale billing budgets history --after-revision 0 --limit 100 --json POLICY_ID
gregale billing budgets delete --expected-revision 2 --key previews-delete --json POLICY_ID
```

Read operations require `usage:read`; mutations require `admin`. Session MFA
applies to both. REST mutations require an `Idempotency-Key` (1..255 bytes).
The Go client supplies one automatically, and CLI `--key` supplies a stable
key for retries across processes. Reusing a creation key retains one identity
even after HTTP replay-cache retention; it cannot overwrite a changed or deleted
policy. HTTP policy bodies are bounded to 16 KiB.

`GET`/`POST /v1/billing/budgets` list and create policies. `GET`/`PUT`/`DELETE
`/v1/billing/budgets/{id}` read, replace and tombstone a policy. Replacement and
deletion require its `expected_revision`, returning 409 for a stale edit.
Every mutation and its immutable actor/revision audit commit together. Policy
deletion retains that history, accessible through
`GET /v1/billing/budgets/{id}/revisions?after_revision=0&limit=100`; use
`next_revision` as the next cursor. A final full page can be followed by an empty
page. At most 128 nondeleted policies are allowed per account.

`mode=monitored` with `action=notify`, or compute-only `action=stop_previews`,
accepts `enabled=true`. The strict app compute contract below also supports
activation when its readiness checks pass. Other enabled
responses return 422 `financial_budget_activation_unavailable` without changing
policy intent. Save `enabled=false` to retain those drafts. A notification policy
reports `status=active`, `notification_ready=true` and `enforcement_ready=false`.
It never claims that workloads stopped or that spending is capped. Unsupported
legacy enabled intent reports `unavailable`. Cost reads, policy reads, updates and
deletion remain reachable while an account is suspended for billing recovery;
they do not change payment/security/deletion status or resume its workloads.

The Node and Python generated Billing clients expose the same operations,
revision conditions, retry headers and readiness fields. Revision history is
intent history; `runtime.stops` separately retains threshold decisions and
current scheduler acknowledgements.

A stored draft written before billing moved to USD keeps its EUR currency and
reports `legacy_currency_draft`. Update it with `"currency": "USD"` to enable
it, or delete it.

### Organization budgets

A budget covers what its owner pays for. An
organization that owns its resources pays for its apps, projects and
environments, so it holds their costs and budgets, not the members who created
them. A member's budget cannot name an app the organization pays for, and its
account scope does not include that usage.

```bash
gregale billing costs --org acme
gregale billing budgets list --org acme
gregale billing budgets create --org acme --file budget.json --key acme-previews
gregale billing budget-preview --org acme --file budget.json
```

`/v1/orgs/{slug}/billing/costs`, `/v1/orgs/{slug}/billing/budgets[/{id}]`,
`.../{id}/revisions` and `.../budgets/preview` take the same bodies as the
account routes. Every member can read them; the owner or billing role writes,
with an `admin`-scoped credential, MFA and an `Idempotency-Key`. Organization
budgets can notify and stop previews. Alerts go to the organization's billing
contact; notification channels stay with account budgets. Strict budgets are
not available to organizations, and an organization that does not own its
resources cannot have budgets: its usage is billed to its members.

#### Usage by project and by member

`--by` groups the month's attributed usage instead of listing it per app:

```bash
gregale billing costs --org acme --by project    # every member
gregale billing costs --org acme --by creator    # owner, admin, billing
gregale billing costs --org acme --by deployer   # owner, admin, billing
```

`project` puts each app's usage under its project, or "No project". `creator`
puts it under the member who created the app. `deployer` puts it under the
member who deployed the release that ran; a deploy with no member (GitHub,
API key automation) is grouped by how it was deployed, and usage with no
deployment (caches, previews, sandboxes) is "No deployment". Jobs billed on
their own and the account's object storage are separate lines. The groups add up to the known usage; plan fees and
seats are not included. The API takes the same `by` query parameter on
`GET /v1/billing/costs` and `GET /v1/orgs/{slug}/billing/costs` and returns a
`breakdown` with one group per row. The dashboard shows the same report at
`/dashboard/orgs/{slug}/usage`.

### Budget alerts on Slack, PagerDuty and email channels

A budget's threshold alerts always go to the account email. They can also go to
up to five of the account's notification channels (the same Slack, PagerDuty
and email channels alert rules use):

```bash
gregale alert channel list                                         # find channel IDs
gregale billing budgets channels --set CHANNEL_ID,CHANNEL_ID POLICY_ID
gregale billing budgets channels POLICY_ID                    # last delivery per channel
gregale billing budgets channels --clear POLICY_ID
```

The REST form is `GET`/`PUT /v1/billing/budgets/{id}/channels` with
`{"channel_ids": [...]}`; `PUT` needs `admin`, session MFA and an
`Idempotency-Key`. Changing channels does not change the policy revision.

Each threshold is sent once to each channel. A failed send is retried with
backoff (1 minute, doubling to 1 hour) and given up after 12 attempts; the
channel shows the last error. A channel added mid-month receives a threshold
already crossed this month at the next evaluation. Removing a channel pauses
its pending alerts, and deleting it discards them. On PagerDuty, every threshold
of one budget in one month updates a single incident: `warning` below the
limit, `error` at it. Amounts are the selected usage meters, not the invoice.

### Projected overruns

Each evaluation also projects the budget to the end of the UTC month at this
month's usage rate (`runtime.evaluation.projected_millicents`; `gregale billing
budgets get` prints "Projected month end"). When the projection reaches the
limit while known usage is still below it, the account email and the bound
channels get one "projected to exceed its limit" alert for the month. It
shows the projected amount, the limit and the usage so far. It is an estimate,
not an invoice, and it never stops a workload.

A projection needs complete, fresh evidence for every selected meter and at
least a day of usage this month. Otherwise `projection_reason` says why it is
unavailable (for example `compute:insufficient_history`). Editing the budget
starts a new revision, so a still-projected overrun can alert again.

### Object storage in budgets

A monitored account budget can include object storage by adding
`object_storage` to `meters`, for example `["compute", "object_storage"]`.
Object storage cannot be selected on app, job, project or environment budgets
(buckets carry no such attribution), or on strict budgets.

The amount is the live object-storage estimate: this month's stored
GiB-months, requests and egress, priced with the same rates and plan
allowance as `gregale bucket usage` and month close. Gross is before the
allowance and net is after. Gregale refreshes it every five minutes, and an
estimate more than 15 minutes old counts as stale. `GET /v1/billing/costs`
shows it as the `object_storage` meter. Threshold and projected-overrun alerts
count it like compute and egress. The invoice line still comes from month
close, which also applies the overage cap; the budget counts the uncapped
estimate.

## Active spending notifications

For example, save this specification to `budget.json` and run
`gregale billing budgets create --file budget.json --key monthly-compute --json`:

```json
{
  "name": "Monthly compute",
  "scope": {"kind": "account"},
  "currency": "USD",
  "meters": ["compute"],
  "basis": "net_usage",
  "limit_millicents": 1000000,
  "notify_millicents": [800000],
  "mode": "monitored",
  "action": "notify",
  "drain_seconds": 0,
  "resume_rule": "next_period",
  "enabled": true
}
```

This sends spending alerts to the account email at USD 8 and USD 10 of known
recorded compute usage. The limit is always a notification threshold too, with
identical amounts deduplicated. All existing account/project/environment/app/job
scopes and the supported compute/interface-egress meters are accepted by the
API and CLI. This does not include subscription, tax, managed-resource or other
missing bill components.

Gregale evaluates budgets once per sampling interval, independently of
provider billing and email delivery. An evaluation and its threshold events
are recorded together for the policy revision. Events are unique per policy revision, threshold
amount and UTC usage month. Usage replay and downward corrections followed by a
recrossing do not resend an event. Editing or re-enabling creates a new revision
and evaluates the existing month's spending again; it does not reset spending.
Deleted or superseded policy revisions cannot acquire new delivery claims. An
alert already claimed for delivery when the policy changes may still arrive.

A fresh **known subtotal** can cross a threshold even with partial coverage;
the email and runtime explicitly label it partial. Stale evidence cannot create
new events. Failed evaluations omit `known_millicents`; they never substitute
zero. Missing scope attribution remains a coverage gap. An amount below the
threshold with partial or unavailable evidence does not establish that total
spending is below the budget.

Policy reads include `runtime.evaluation` and the current revision/month's
`runtime.alerts`. They expose evidence and evaluation timestamps, coverage,
known usage, threshold events, attempts, retry time and delivery state. No
evaluation means the revision has not yet been evaluated in the current month.
API reads mark old monitor observations stale even if the worker has stopped.
`gregale billing budgets get ID` prints this health; `--json` returns the details.

Alert emails are retried with capped exponential backoff. Delivery is **at
least once**: a retry can repeat an email an earlier attempt already sent.
`delivered` means the mail provider accepted the message, not that it reached
the inbox.

## FOCUS invoice export

Gregale provides a **partial FOCUS 1.4 Invoice Detail projection** for financial
reconciliation. Signed billing webhooks retain provider line items and invoice
terms/dates where available; an authenticated refresh can enrich existing
invoices. The export remains partial; its metadata and
`X-Gregale-FOCUS-Conformance: partial` header describe source coverage and gaps.

```bash
gregale billing export --month 2026-09 --out invoices.zip
gregale billing export --month 2026-09 --format csv --out invoices.csv
gregale billing export --month 2026-09 --format metadata --out metadata.json
```

The default ZIP contains `gregale-invoice-detail-2026-09.csv` and `metadata.json`
from the same invoice snapshot. Metadata contains the FOCUS data generator,
dataset instance and exact column schema, plus `x_GregaleProjection` with the
CSV SHA-256, row count, totals by currency, excluded invoice counts, and known
gaps. `SourceCoverage` counts detailed invoices, missing invoice facts, and
aggregate fallback reasons (`unavailable`, `incomplete`, `empty`, `unclassified`,
`totals_mismatch`, or `tax_in_non_tax_lines`). `UntrackedLifecycleRecords` counts
rows with no persisted export history; `LegacyLifecycleRecords` counts tracked
rows whose original creation time is uncertain. Use ZIP when CSV and metadata must
match: independent downloads can see newer billing webhooks. Files are created
with owner-only permissions; existing
files are preserved. CSV and metadata can go to stdout; ZIP requires an explicit
`--out PATH` or `--out -`.

`GET /v1/billing/focus?month=2026-09&format=zip` exposes the same export. It
requires `usage:read`, uses the invoice-history session MFA gate, and remains
available to suspended accounts for billing recovery. The optional `format`
is `zip`, `csv`, or `metadata`. Unknown or repeated query parameters are rejected.
Downloads are private and not cached.

The required month selects invoices by **period end in the UTC month**, matching
`GET /v1/invoices`; it does not select by issue date or prorate usage. An invoice
ending at `2026-10-01T00:00:00Z` belongs to the October export. At most 1,000
stored invoices are accepted per month, including drafts and voids, and each
artifact is at most 3 MiB. Each invoice can retain at most 1,000 items; exports
contain at most 10,000 rows. Descriptive fields are bounded to 4,096 bytes and
identifiers to 256 bytes. Each invoice retains at most 10,000 historical line IDs
to preserve creation dates after removal. Export lifecycle history retains at
most 20,002 records per invoice (two components per historical line plus two
aggregate rows); a delivery exceeding this bound fails atomically. Exceeding
invoice, row, or artifact bounds returns 422
with the limit and observed count, without producing a truncated export.

### Mapping

The CSV contains the 18 mandatory Invoice Detail columns in alphabetical order.
Conditional payment-currency and purchase-order columns are omitted because
their source data is unavailable. Empty CSV fields represent nulls. Dates use
UTC RFC 3339 with a `Z` suffix; amounts are exact decimal strings, never floats.

| FOCUS field | Gregale mapping |
|---|---|
| `BilledCost`, `ChargeCategory` | Complete, classified line snapshots produce separate charge and nonzero tax rows. Net line costs and taxes must exactly reconcile to stored invoice totals. Otherwise one `Usage` aggregate of `total_cents - tax_cents` and a separate nonzero `Tax` row are used. Subtotal, paid amounts, refunds, and credits are not subtracted again. |
| `BillingAccountId`, `BillingCurrency` | Authenticated Gregale account ID and uppercase ISO 4217 billing currency. Only two-decimal currencies are supported by this cents-based projection. |
| `BillingPeriodStart`, `BillingPeriodEnd` | Stored invoice period boundaries. |
| `InvoiceId`, `ReferenceInvoiceId` | Provider invoice/order document ID. Original invoices reference themselves; payment/charge handles are not used. |
| `InvoiceDetailId`, `InvoiceDetailGrain` | Detailed rows use stable UUIDs from the local invoice ID, provider line ID, and charge/tax component; grain contains `x_GregaleProviderLineId` and `x_GregaleComponent`. Fallback IDs/grain retain the aggregate mapping (`:charges`/`:tax`, `x_GregaleAggregation`). |
| `InvoiceDetailDescription` | Provider item description, or the aggregate description on fallback. |
| `InvoiceIssuerName` | Provider invoice business name when supplied (Stripe `account_name`); otherwise `Polar`, `Paddle`, or `Gregale` merchant brands. Exact legal identity is not guaranteed. |
| `InvoiceIssueStatus` | Stored `open`, `paid`, and `uncollectible` invoices are `Issued`. Payment state does not imply a draft invoice. Draft and void invoices are excluded and counted in metadata. |
| `InvoiceDetailCreated`, `InvoiceDetailLastUpdated` | Each exported charge/tax or aggregate record has its own persisted local creation and last-update timestamps. Changes to any exported column advance the affected record; replay, sparse deliveries, and identical reappearance preserve dates. These never substitute for issue dates. |
| `InvoiceIssueDate`, `PaymentDueDate`, `PaymentTerms` | Supplied invoice facts, with nullable dates empty when unavailable. `PaymentTerms` is required and is listed in metadata `MissingRequiredFields` when any delivered invoice lacks it. |

Zero-cost issued invoices retain a non-tax row; zero tax rows are omitted.
Negative lines retain their sign and category. Detail lists must be complete,
nonempty, classified, and reconcile exactly; no provider pagination is fetched
at export time. Fallback non-tax aggregates retain `Usage` and a declared
classification gap. A sparse webhook preserves prior scalar facts/omitted
lines; a supplied line list replaces the snapshot, including its completeness.

| Provider | Captured facts and classification |
|---|---|
| Stripe | Public invoice business name, effective/finalized issue date, due date, and terms expressed as `Due by <actual due date>`. Expanded recurring prices identify licensed purchases or metered usage; refresh resolves opaque price/plan IDs and retrieves every line page. Both tax shapes, inclusive tax, and discounts are supported. `has_more` must explicitly be false. |
| Paddle | Actual structured payment terms and `billed_at`; calculated line total minus tax gives net cost after discounts. Gregale's provisioned monthly/overage descriptions identify Purchase/Usage. Exact issuer and due date are not supplied by this transaction payload. Duplicate price IDs mark the list incomplete; original lines may not reconcile to adjusted totals. |
| Polar | Order items and their amounts/taxes. Legacy expanded price types distinguish fixed purchases from metered usage; current payloads without price facts remain unclassified. Invoice terms, actual issue/due dates, and issuer identity remain unavailable. Buyer billing names and order creation dates are never substituted. Unallocated order discounts can require aggregate fallback. |

Historical invoices can be enriched by provider deliveries or the refresh
operation below. The export remains partial even when every invoice in a
particular month has payment terms.

Malformed currencies, unsupported currency precision (for example JPY or KWD),
inconsistent amounts, missing identifiers, and unrepresentable dates fail the
entire download with HTTP 409. No amounts or timestamps are guessed.

### Refresh invoice facts

Use an ID from `gregale billing invoices` to refresh a locally stored invoice:

```bash
gregale billing refresh-invoice INVOICE_ID
```

`POST /v1/invoices/{id}/refresh` exposes the same operation with no request body
or query parameters. It requires `usage:read` and the invoice-history session MFA
gate, and is available during billing suspension. The invoice must belong to the
caller and the deployment's configured billing provider. The response reports
`invoice_id`, `provider`, `line_items`, `detailed`, `source_gap` when present, and
`updated_at`. `detailed` describes line reconciliation/classification; it does
not certify that all required invoice facts or historical documents are present.
Export metadata reports those remaining gaps.

Refresh performs authenticated reads of the existing Stripe invoice, Paddle
transaction, or Polar order. Stripe fetches its dedicated line endpoint in pages
of up to 100 and resolves opaque price/plan IDs once per operation. Every refresh
is limited to 32 provider reads, 1,000 lines, 4 MiB per response, 20 seconds per
read, and two minutes overall. Exceeding read, line, or response bounds returns
422 with the limit, observed count, and documentation link; no partial snapshot
is stored. Provider failures return 503. Unsupported providers return 501.

Remote customer/document IDs, currency, total, and tax must match the captured
local invoice. Refresh updates facts and record lifecycle atomically and leaves
amounts, payment state, refunds, credits, plan, and entitlements unchanged. A
concurrent webhook or refund produces 409; retrieve the current invoice and retry
once the provider deliveries have reconciled. Exact replay preserves record
lifecycle dates. Unknown classifications and unavailable issuer/terms/dates
remain source gaps; refresh never substitutes buyer identity or order creation
for invoice issuer or issue date.

Refresh enriches known invoices. Provider history is discovered separately by
the backfill operation below; exports remain a projection of stored facts.

### Discover missing invoice history

Run one bounded provider page at a time:

```bash
gregale billing backfill-invoices
gregale billing backfill-invoices --cursor NEXT_CURSOR
```

`POST /v1/invoices/backfill` uses the same `usage:read` and session MFA gate as
invoice history. `--limit` accepts 1–25 provider records per page. The response
reports `scanned`, `imported`, and `skipped`; pass `next_cursor` to resume. The
cursor is bound to the active provider customer. Stripe, Paddle, and Polar
history is read with that provider-qualified customer identity, and every
returned document must name the same customer before import.

Import inserts missing documents only. An existing invoice or webhook record
with the same account, provider, and document ID is skipped unchanged. Each
page is one database transaction, so provider or persistence errors do not
partially import that page. Replaying a page is safe. Provider pagination is a
best-effort view rather than a frozen snapshot; `has_more: false` means the
provider reported no further page at that time. Repeat backfill later to find
newly surfaced or recently created documents.

Imports require USD totals and tax, a supported invoice state, and an explicit
billing period. Rows without enough information are counted as skipped rather
than assigned guessed dates or amounts. Imported invoices have an explicit
unknown historical Gregale plan because provider history does not reliably
prove the plan that governed past usage. Credit-based proration for those rows
fails closed until the plan can be independently established. Refresh imported
documents with `gregale billing refresh-invoice INVOICE_ID` to retrieve their
provider line facts for FOCUS exports.

### Limitations

Only locally persisted invoices are projected; the export does not fetch or
reconcile the provider's complete invoice history. Refunds and credit notes
need their own financial documents and original-invoice links before they can
be exported as separate adjustments. Conditional payment-currency conversion
and purchase-order data also need provider ingestion.

Lifecycle tracking starts with local ingestion. Existing invoices cannot recover
unknown historical record creation times. Their available local observations
are retained and flagged; exports count both untracked and legacy records and
declare this historical gap when present. Facts and lifecycle history are
updated in one transaction so downloads cannot see mismatched snapshots.

The mapping is based on the official
[FOCUS 1.4 Invoice Detail specification](https://focus.finops.org/docs/specification/v1-4/datasets/invoice-detail/).

## Monitored preview stopping

Set `mode=monitored`, `action=stop_previews`, `meters=[compute]`, a drain interval
from 0 to 300 seconds, and an explicit `manual` or `next_period` resume rule.
Only persisted preview workloads are selected; production names, environment
names and absence of protection do not establish preview identity.

At a fresh recorded threshold, Gregale records the decision with its evidence
and notifies you. New warm/cold requests, mesh HTTP/TCP calls, queued request
claims and command dispatch are blocked. Existing previews drain until the
configured deadline; their VMs are then destroyed, keeping deployment
snapshots for the next allowed cold wake.

Inspect `runtime.stops[].targets`: `draining` means resident resources remain;
`enforced` requires confirmed teardown and durable settlement; `failed` requires
retry/recovery. Stale observations become `unavailable`. A decision or
email alone is not proof of shutdown. `gregale billing budgets get ID` and the
console expose these states, including a manual hold from a previous month.

Corrections and unavailable costs never automatically release a hold. Disabling,
editing or deleting a policy releases that policy revision only; other budget,
payment, security and user holds remain. An already-started teardown may finish.
`next_period` releases at the next UTC month; `manual` persists until an explicit
policy mutation. Re-enabling evaluates existing monthly spending again.

This is a monitored response: usage ingestion, scheduler sweeps, draining and
teardown can exceed the threshold. Production and uncovered meters can continue
spending. It does not establish a strict compute or full-invoice ceiling.

## Strict compute budgets

Strict budgets, which hold an app's compute when it reaches a funded limit,
are in beta and not released to accounts yet. Creating or enabling one returns
422 `financial_budget_activation_unavailable` ("Strict budgets not released").

A strict budget covers only what its owner pays for.
An app that an organization pays for is never funded, held or stopped by the
strict budget of the member who created it, and it does not have to be idle
for that member's account budget to start. Organizations cannot have strict
budgets yet.
Budgets use USD; historical EUR invoices and budget revisions are retained
without conversion.
