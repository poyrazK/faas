# ADR-20261225143614: Agents buy a plan within a mandate

Date: 2026-12-25
Status: Accepted (owner 2026-12-26, with decisions 1–4 below). Slices 1 and 2
are built; slice 2 is dark behind the `agent_plan_purchase` platform flag.
Slice 3 waits for the Polar sandbox checks in §3.
Amends: ADR-20261104140058 (human approval for risky agent actions)
Related: ADR-20261111114059 (agent budgets), ADR-20261124080000 (claimable
deploys), ADR-20261107140000 (agent approval notifications),
ADR-20261107220000 (agent activity log), ADR-20261127160000 (Connect
consent), ADR-20261028101500 (Polar usage and order periods), ADR-1430 (plan
prices)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

An agent that deploys for a person runs into plan limits: a second app on
Free, a cron, more RAM. A higher plan lifts the limit, and the agent cannot
get one.

- **An agent cannot change the plan, even with approval.**
  `PATCH /v1/account/plan` and `PATCH /v1/orgs/{slug}/plan` need the `admin`
  scope, which an agent key can never hold (`NormalizeCreateKeyScopes`). They
  are also `billing` routes (`pkg/agentapproval/classify.go`), and the
  approval gate runs before the scope check. So the agent gets
  `428 approval_required`, a person approves, and the retry is refused with
  `403`.
- **An organization's plan needs a person.** `requirePersonCredential`
  refuses every key bound to an organization on its plan and billing routes.
- **A first paid plan needs a browser.** With no subscription the route
  answers `402 payment_required` with a `checkout_url`
  (`beginHostedCheckout`, `pkg/apid/apidserver/billing_checkout.go`), and
  the plan changes when the provider's webhook confirms payment. With a
  subscription the upgrade is charged in place to the card on it
  (`ChangeSubscriptionPlan`).
- **A refusal does not say what to buy.** A plan refusal's problem carries
  `limit`, `observed`, `limit_kind`, `docs_url` and a `fix` sentence
  (`api.Problem`). Nothing a program can read names the plan that lifts the
  limit, or its price.
- **The agent budget does not cover it.** A budget prices the standing
  capacity an agent's changes add (ADR-20261111114059), not a subscription.
- **An unclaimed account cannot buy.** Billing and plans answer
  `403 claim_required` (ADR-20261124080000).

Polar, the billing provider, now lets a buyer's agent pay a checkout without
a browser. From API version `2027-01` the agent confirms a checkout with a
Stripe shared payment token, which its person issued with limits on amount,
currency and time: `POST /v1/checkouts/client/{client_secret}/confirm` with
`shared_payment_token_id`. Polar charges renewals to the token and calls the
agent back when the token can no longer pay. Our provider
(`pkg/billing/polar/provider.go`) reads only `id` and `url` from a checkout
and sends no `Polar-Version` header.

So an agent stops at the moment its person is most likely to pay, and cannot
even tell them which plan to buy.

## Decision

An account that sets nothing sees one change: refusals say more (§1). With the
flag on, an agent can also ask to upgrade the plan, and a person approves each
request (§2).

### 1. A plan refusal names the plan that lifts it

A refusal that a higher plan would lift carries `plan_upgrade` in its problem:

```json
"plan_upgrade": {
  "plan": "hobby",
  "monthly_price_cents": 1000,
  "currency": "usd"
}
```

- `plan` is the lowest plan whose limits admit the refused request, read from
  the plan table in `pkg/api/limits.go`. A refusal that no plan lifts has no
  `plan_upgrade`, and neither does a refused downgrade.
- `monthly_price_cents` and `currency` are that plan's list price before
  tax, from the plan's `PriceMillicents`. No price is written anywhere else.
- Every credential gets it. It changes no behavior, so it is not behind the
  flag in §5.
- The CLI prints it as one line with the command to run. The MCP bridge
  puts it in the tool error, so the model reads the plan and the price.
- When the plan that refused is an organization's, `plan_upgrade` also carries
  `organization`, its slug. A route can judge an app by its organization's
  plan although the request named only the app, and upgrading the caller's own
  account would buy the wrong plan. An app of an organization that does not
  pay for itself yet runs on its creator's plan; it gets no offer, because the
  caller may be someone else. Neither does a refused move into an organization: a client
  would apply it to the account the move starts from, and the hint already
  names the target.
- The name is not `upgrade`, because `upgrade_url` on the same problem already
  means a seller's own customer's plan.

`PlanUpgradeFor` in `pkg/api` finds the lowest admitting plan. Slice 1 covers
the refusals an agent meets first: the deployed-app count, app RAM, crons
(count and frequency), and managed PostgreSQL when the plan has none or the
requested size is over its allowance. A refusal for too many databases carries
no offer yet. The rest follow by code.

### 2. A person gives one agent a plan mandate

**The agent's own route.** `POST /v1/agent-connections/self/plan-upgrade` with
`{"plan": "hobby"}` moves the account to a higher plan. It takes an agent key
only and refuses anything that is not an upgrade. The admin plan routes do not
change and stay closed to agents.

- Without a mandate that covers the plan, the request answers `428` in the
  `billing` category. It always asks, even when the key's own categories leave
  `billing` out (`PlanUpgradeRule`, `Required`): accounts that turned the
  category off did so when it could not lead to a charge. The server writes
  the reason on the review page, with both plans and the price.
- The change itself is the code `PATCH /v1/account/plan` runs: a prorated
  charge on an existing subscription, or `402` with a checkout.
- An answer to the agent never carries `billing_portal_url`. A provider's
  portal link is a signed-in session that changes the card and cancels the
  subscription, so a failed charge tells the agent to ask its person instead.
- An `Idempotency-Key` covers the whole route, so a repeat of an accepted
  upgrade gets the first answer even after the plan has changed. An answer that
  waits for a person is not stored: the same key runs once they approve.

**The mandate** lets one agent connection use that route up to a ceiling
without asking.

- **What it holds.** `max_plan` (`hobby`, `pro` or `scale`) and
  `expires_at`. The lifetimes are constants in `pkg/api/limits.go`:
  `AgentPlanMandateDefaultDays` (90) and `AgentPlanMandateMaxDays` (365).
- **What it covers.** An upgrade whose target is above the current plan and
  not above `max_plan`. apid writes the audit event
  `agent_approval.plan_mandate` for each request it lets through.
- **What it does not cover.** Everything else. A downgrade, a cancel, a
  payment method, a spend cap and every other `billing` route are unchanged,
  and the key gains no scope.
- **Who sets it.** Only a person, through the checks a plan change has: an
  admin credential, MFA, a verified email and a recent step-up. An agent
  credential is refused.
  `GET`, `PUT` and `DELETE /v1/agent-connections/{id}/plan-mandate`;
  `gregale mcp connection mandate set <id> --max-plan PLAN [--days N]`
  and `--clear`.
- **Organizations are left out.** An agent bound to an organization can
  neither use the route nor hold a mandate, because Gregale already decided
  that an organization's plan needs a person. See decision 4.
- **Limited agents are left out.** A key limited to projects, or bound to one
  app, cannot reach the route.
- **When it ends.** At `expires_at`; when the connection is revoked; when a
  person clears it; and when a person downgrades or cancels the plan through
  Gregale. A downgrade is a person saying the plan is too much, so apid
  clears every mandate of the account before it asks the provider, on the API
  and in the dashboard. If it cannot clear them it changes nothing: the API
  answers `503` and the dashboard says the downgrade failed.
- **What the person hears.** The account gets an email when the provider
  accepts an upgrade a mandate let through: the agent, the old and the new
  plan, the price before tax and how to change it back. These mails have their
  own hourly cap (`AgentPlanUpgradeMailsPerHour`) and no minimum gap, so two
  upgrades in a minute send two. The request is in the
  agent's activity (ADR-20261107220000). The approval channels of
  ADR-20261107140000 do not get this notice yet.
- **Budget.** The plan's price is not counted against the agent budget. A
  budget measures standing capacity at the overage rate; a mandate is a
  separate consent with its own ceiling.
- **Storage.** `agent_plan_mandates (key_id PK → api_keys ON DELETE CASCADE,
  max_plan, expires_at, created_at, created_by)`, with a CHECK on `max_plan`.
  apid is the only writer.

A mandate needs a way to pay. With a subscription the upgrade is charged in
place as today, and a declined charge answers as today: `402`, and nothing
changes. Without a subscription, §3 applies; until §3 is built, the agent
hands its person the checkout link.

### 3. A first checkout an agent can pay

When an upgrade needs a checkout, the `402 payment_required` problem keeps
`checkout_url` and gains:

```json
"checkout": {
  "id": "…",
  "client_secret": "…",
  "expires_at": "…",
  "provider": "polar",
  "provider_api_version": "2027-01"
}
```

- An agent whose person gave it a shared payment token confirms the checkout
  at Polar itself. Gregale is not in that call, never receives the token and
  stores nothing about it. The token's own limits bound the charge.
- An agent without a token shows `checkout_url` to its person, as today.
- Either way the plan changes when the provider's webhook confirms payment,
  by the path that exists. This record adds no plan-activation code.
- The upgrade route checks the mandate or the approval first, so a checkout is
  created only for a request that a mandate covers or a person approved.
- A plan that ends outside Gregale, for example in Polar's customer portal,
  must clear the account's mandates before this slice ships: with a token, a
  mandate could otherwise buy the plan again.

Provider changes:

- An optional interface beside `CustomerPortalProvider` returns the
  checkout's `client_secret` and `expires_at`. Polar implements it. A
  provider that does not leaves `checkout` out of the problem.
- The Polar provider sends `Polar-Version` on every request, so the API's
  shape does not change under it. A sandbox run of the billing journeys
  decides the version.
- When a token can no longer pay, Polar calls the agent's callback. Gregale
  sees the subscription go past due and follows the failed-payment path
  (`docs/billing-failed-payment.md`). See decision 3.

Checks in the Polar sandbox before this slice is built:

1. A checkout our provider creates can be confirmed with a shared payment
   token, and which request needs the `2027-01` version.
2. A token-paid order delivers the same webhooks as a card-paid one.
3. An in-place upgrade on a token-paid subscription charges the token.
4. What `PaymentMethodSummary` and the customer portal show for it.

### 4. An unclaimed account still cannot buy

`403 claim_required` stays for billing and plans, and covers the new route:
unclaimed accounts reach only listed routes. Letting a purchase be the claim is a
later record: it needs abuse limits this one does not set.

### 5. Rollout

§2 and §3 are behind the platform flag `agent_plan_purchase`, default off.
Off, the routes answer `404`. §1 is additive and has no flag.

## Slices

1. `plan_upgrade` in refusals: the helper, the refusals in §1, CLI and MCP
   bridge output, regenerated SDKs, `docs/errors.md`. **Built.**
2. Mandates: migration, store, the agent's route, the three mandate routes,
   clearing on downgrade and cancel, the email, the CLI, and
   `docs/agent-plan-upgrade.md`, unpublished while the flag is off.
   **Built.** Not built: an MCP tool for the route. Until then an MCP agent
   needs the CLI or the API.
3. Agent-payable checkout: the sandbox checks, `Polar-Version`, the optional
   provider interface, `checkout` in the 402, and a journey that pays a
   sandbox checkout with a test token.

## Validation

- `TestPlanUpgradeIsLowestAdmittingPlan` walks every plan and limit boundary:
  the offered plan admits the request, and no lower one does.
- `TestAgentPlanMandateCovers` walks every ceiling, current and target plan.
- `TestAgentPlanUpgradeAsksAPerson`, `…WithinMandate`, `…Refusals`,
  `…RefusesOrganizationAgents` and `TestLoweringThePlanEndsMandates` cover the
  route, the ceiling, the email and the clearing.
- `TestAgentPlanUpgradeRetriesWithTheSameKey`,
  `…NeverReturnsABillingPortal` and `…MailsEachUpgrade` cover a repeated
  request, a failed charge and two upgrades in a row.
- `TestPlanUpgradeOfferNamesTheOrganization` and
  `TestMoveRefusalsOfferNoPlanUpgrade` cover whose plan an offer is about.
- Planned with slice 3: a journey that upgrades Free to Hobby from an agent
  key, on a subscription and through a sandbox checkout.

## Consequences

- An agent with a mandate can commit its person to the ceiling plan's price
  every month. The exposure is one number, shown on the page and in the
  command that set it. An agent misled by its input can reach that ceiling
  too, which is why a mandate is off by default, set only by a person with
  MFA, and announced on every use.
- Without a mandate an agent can ask to upgrade, which it could not do before,
  and a person approves every request.
- An agent that calls the admin plan route still gets `428`, then `403`. The
  CLI sends an agent key to the new route instead.
- Every client learns the price of the next plan at each refusal. The
  dashboard can use the same field.
- A mandate works with any billing provider, because the in-place upgrade
  does. Only Polar gets the `checkout` object.
- One table, four routes, one platform flag, three constants in
  `pkg/api/limits.go`, and with slice 3 one optional provider interface.

## Alternatives considered

- **Let a mandate through on the admin plan route.** The route needs the
  `admin` scope, so the exception would also have to waive a scope check, on a
  route that can downgrade as well.
- **Take `billing` out of the default categories.** An agent could then
  change any billing setting, with no ceiling.
- **Count the plan's price against the agent budget.** Existing budgets were
  chosen for standing capacity. A plan's price would not fit most of them,
  and raising the defaults to make room would loosen the capacity limit.
- **A standing approval for the whole `billing` category.** It would cover
  cancels and payment methods as well as upgrades.
- **apid confirms the checkout with the agent's token.** The token would
  pass through apid and its logs for no gain: Polar's confirm call needs no
  Gregale credential.
- **The agent fills in the hosted checkout page.** The agent would hold card
  details. There is nothing to build, and the docs should not recommend it.

## Owner decisions

The owner accepted all four on 2026-12-26.

1. **The ceiling is a plan only.** There is no monthly amount beside it. A
   plan has one list price, and a second number can disagree with it once tax
   and proration apply.
2. **No self-serve refund in the first release.** The notice links to the
   plan page, a downgrade applies at the end of the period as today, and
   support can refund with `Provider.Refund`. A refund window needs rules for
   apps that already use the higher plan.
3. **A warning before a token-paid plan lapses.** When the subscription goes
   past due, the billing address gets the portal link and the apps that would
   be parked, with the mail the failed-payment path already sends. This
   belongs to slice 3.
4. **Organizations stay out until one asks.** An organization's agent would
   need the owner's mandate, an organization ceiling
   (`org_agent_policies.max_agent_plan`) and an exception to
   `requirePersonCredential`.

## Not included

- Paying other sellers through Gregale. Polar's acceptable use policy
  prohibits marketplaces.
- Payment per request by an agent with no account.
- Buying credits, add-ons or a higher spend cap.
- A purchase before the claim.
