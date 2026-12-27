# ADR-20261222164500 · A seller offers hosted agents to its own customers

- **Status:** accepted (owner, 2026-12-22); slices 1 to 6 built, slice 7
  written and not yet run, see Amendments 1 to 9
- **Date:** 2026-12-22
- **Builds:** ADR-20261027090010 §11 and rollout step 14 (tenant attribution,
  meters, seller API), which are not built
- **Amends:** ADR-20261212122309 (AI spend per customer), ADR-1307 (tenant
  plans), ADR-247 (tenant self-service), ADR-20261209093623 (Customer 360)
- **Related:** ADR-20261027090011 (run compute billing), ADR-20261027090016
  (capability gateway), ADR-20261027090017 (tenant connections),
  ADR-20261219084814 (hosted plan page), ADR-20261222121500 (run timeline)

## Context

A seller runs one agent for many customers (platform tenants). A run already
carries its tenant, and the relay checks it. Little after that uses it: a
run's model spend is not automatically recorded against the customer,
statements and Customer 360 have no agent part, and a customer cannot see or
start a run. A seller would have to build pricing, metering, a portal, key
storage and abuse limits before the first sale.

Tenants, plans, statements, AI limits, scoped tokens and a hosted plan page
all exist. This ADR connects hosted agents to them.

## Owner decisions (2026-12-22)

1. **Pricing:** both models in the first version, chosen per agent: a fixed
   price per successful run, or usage (compute and AI cost) plus a markup.
2. **Model key:** both, chosen per agent: the seller's key or the customer's.
3. **Customer view:** a Gregale-hosted page and a customer-scoped API.
4. **Starting runs:** customers can start runs too, within limits.

Everything else below is this ADR's proposal.

## Decision

### 1. An offer sells an agent

An **offer** makes one agent sellable. An agent has at most one.

| Field | Meaning |
|---|---|
| `title`, `description` | What the customer sees. The prompt template, tools and model are never shown |
| `version` | A pinned agent version, or `latest` |
| `input_schema` | JSON Schema for a customer's inputs, bounded in size and depth |
| `pricing` | `{model: "per_run", price_millicents}` or `{model: "usage", markup_basis_points}`. USD only, as the AI markup is |
| `model_key` | `seller` or `customer` |
| `customer_start` | Whether customers may start runs. Off by default |

Every change writes a new immutable offer revision. A run records the revision
it was admitted under, so a price edit never changes a run already queued.

A run started for a tenant without an offer is attributed and never charged
to the customer.

### 2. Runs are attributed to the customer

- For a tenant's run, outboundd takes the AI customer from the verified run
  identity and ignores `X-Gregale-AI-Customer` from the guest. For a run with
  no tenant, the header is ignored too. ADR-20261212122309 §1 trusts that
  header because the caller is the seller's own code; a run also reads
  untrusted input, and here the value decides a bill. Today
  outboundd reads the header on run calls as well, so a misled harness can
  book its spend to another customer of the same seller. Slice 1 closes this.
- The call then uses the existing customer rollups, daily limits, plan limits
  and `gregale.ai` events.
- A run's calls count in the customer's daily rollup but are left out of the
  per-minute rollup that statements bill (Amendment 1). The run's own ledger
  holds their cost.
- A customer's run cannot create an AI batch
  (`outbound_agent_run_batch_unsupported`).
- When a tenant is suspended, its queued runs are cancelled and a running
  run's next model call is refused.

### 3. One charge per run

`agent_run_charges` holds at most one row per run (primary key `run_id`):
tenant, agent, offer revision, pricing model, amount, parts and reason. meterd
writes it from finished runs, so a retry or a second replica cannot charge
twice.

| Run ended | Per run | Usage |
|---|---|---|
| Succeeded | The fixed price, or 0 when the plan's included runs cover it | Cost plus markup |
| Failed, timed out or cancelled | 0 | Cost plus markup |
| By a platform fault | 0 | 0 |

- **Success** is the run state `succeeded`. A delivery that fails afterwards
  does not change it.
- **A platform fault** is an outcome code on an explicit list. A test fails
  when an outcome code is not classified.
- **Usage cost** is AI cost on the seller's key plus compute. Compute is the
  run's billable GB-hours at the rate Gregale charges the seller, so it waits
  for the conversion factor of ADR-20261027090011. meterd charges once the
  run has no live AI reservation.
- **Attempts.** Platform requeues belong to the same run and are not charged
  separately.
- The seller can waive a charge with a reason. A finalized statement gets a
  credit adjustment, never an edit.

### 4. Statements and margin

- A tenant statement gains the source kind `agent_id`: one line per agent and
  offer revision, with the runs charged and the amount.
- A tenant card's `ai_markup_basis_points` never sees an agent's calls, because
  the rollup it reads leaves them out. Otherwise a per-run agent's AI use would
  be billed twice.
- Customer 360 gains an `agents` part: runs by outcome, revenue, AI cost,
  compute cost and margin per agent. Failed runs count as cost, since the
  seller pays for them.
- Saving a per-run offer whose price is below the version's AI budget cap
  succeeds with the warning `agent_price_below_ai_cap`: one costly run could
  lose money.
- Gregale takes no share and moves no money. The seller invoices from
  statements as today.

### 5. The customer's own model key

- With `model_key: customer`, each customer stores one key per provider. It is
  sealed to outboundd's domain (ADR-253). No API returns it, and it never
  enters the VM.
- The customer enters it on the hosted page or with its own token, so it need
  not pass through the seller's backend.
- **No fallback.** A missing key refuses admission with
  `409 agent_customer_key_required`. A key the provider rejects fails the
  call. The seller's key is never used instead.
- Usage on a customer's key is shown as tokens, and its cost is excluded from
  the charge and from margin. The run's AI budget still applies.
- Deleting the tenant wipes its keys.

**Claude Code.** ADR-20261027090010 §7 requires a Claude Code run for a tenant
to use that tenant's own key, and its open question 5 still waits for
Anthropic's written confirmation. So an offer on the `claude-code` preset is
refused (`agent_preset_not_offerable`) until an operator turns on
`agent_offers_claude_code`, and even then only with `model_key: customer`.
Gregale cannot tell that a custom image runs Claude Code or the Agent SDK; the
docs state that the seller is responsible for the provider's terms.

### 6. Plans include agents

A tenant plan gains `agents`: a list of
`{agent, included_runs, max_runs_per_day, max_concurrent}`.

- `included_runs` applies to per-run pricing and resets each UTC month. Runs
  use it in the order they are charged.
- A customer may start an agent only when its plan lists it. This differs from
  plan features, where no list means allowed, because a start spends the
  seller's money.
- Runs started by the seller's backend do not need the plan to list the agent.
  They still count toward included runs.

### 7. Customers start runs

`POST /v1/platform-tenant-self/agents/{agent}/runs` takes
`{inputs, dedupe_key?}`. The customer cannot set the prompt, version, checkout,
GitHub target, tools or budget.

Admission checks, in one transaction under the existing account lock:

1. the offer allows customer starts, the plan lists the agent, and the tenant
   is active;
2. the inputs match `input_schema` and the size limit;
3. a required customer key exists;
4. the customer is within its concurrent, daily and monthly spend limits. The
   monthly check counts charges plus the highest possible charge of unfinished
   runs;
5. the account is within its limits. Customer-started runs may hold at most
   `AgentCustomerStartSharePercent` of the account's concurrent runs, so
   customers cannot block the seller's own.

A customer's dedupe keys are scoped to that customer, so one customer's key
can never return another's run.

A customer-started run always sets `input_untrusted`, so it starts tainted and
its acting tools follow the taint rule. The seller can pause customer starts
at once, for one agent or for the account.

A refusal by a plan limit carries `upgrade_url` when a bigger self-serve plan
would lift it, as existing refusals do.

### 8. What the customer sees

| Route under `/v1/platform-tenant-self` | Token scope |
|---|---|
| `GET /agents`, `GET /agent-runs[/{id}]`, `/events`, `/outputs` | `platform_tenant:agents:read` |
| `POST /agents/{agent}/runs`, `DELETE /agent-runs/{id}` | `platform_tenant:agents:run` |
| `POST /agent-runs/{id}/approvals/{approval_id}` | `platform_tenant:agents:approve` |
| `PUT`, `DELETE /agent-model-keys/{provider}` | `platform_tenant:agents:keys` |

- **Shown:** state, a reduced timeline, the result, output files and the
  charge.
- **Never shown:** the seller's cost or margin, prompt template, model, tool
  arguments, log tail, or another customer's data. Another tenant's run
  answers 404.
- **Approvals.** A tool in the capability policy gains
  `approver: seller | customer`, default `seller`. A customer sees and decides
  only its own runs' calls marked `customer`.
- The scopes extend the token table's CHECK constraint, which needs a
  migration that N-1 daemons tolerate.

### 9. The hosted page

The seller mints a link for one customer
(`POST /v1/account/platform-tenants/{id}/agents-link`) and chooses which of the
four scopes it grants. Read only is the default.

The plan page's 24-hour reusable link is too weak here, because this page shows
results and can spend money. So a link is single-use, expires after 10 minutes,
and is exchanged for a session cookie (`HttpOnly`, `Secure`, `SameSite=Lax`) of
at most 8 hours. Opening the link shows a button that makes the exchange, so an
email scanner that fetches the URL does not use it up. Suspending the tenant
ends its sessions. Writes check a CSRF token.

Results are untrusted text: the page escapes them, renders no HTML from a run,
and serves files as downloads.

### 10. Who writes what

| Data | Only writer |
|---|---|
| Offers, revisions, plan agents, sealed customer keys, page links and sessions, waivers | apid |
| `agent_run_charges` | meterd; apid records a waiver in its own table |
| Run state | agentd, unchanged |
| Rollups | outboundd, unchanged |

Every state column has a CHECK, and amounts are integer millicents.

## Limits (`pkg/api/limits.go`)

Plans without agents get none of these.

| Name | Hobby / Pro / Scale |
|---|---|
| `AgentOffersPerAccount` | 3 / 20 / 100 |
| `AgentCustomerStartsPerTenantPerDay` (ceiling; tenant plans lower it) | 50 / 500 / 5,000 |
| `AgentCustomerStartSharePercent` | 50 |
| `AgentCustomerMonthlySpendDefaultCents` (the seller can change it) | 5,000 |
| `AgentCustomerInputBytes` | 64 KiB |
| `AgentCustomerLinkTTL`, `AgentCustomerSessionTTL` | 10 min, 8 h |

## Slices

Each is dark behind a new internal capability, `agent-offers`, which also needs
`agents`. Both pricing models and both key modes are released together.

1. **Attribution:** the AI customer from the run identity, suspended customers,
   and the Customer 360 `agents` part without revenue.
2. **Offers and per-run charges:** offers, revisions, charges, included runs,
   statement lines and waivers.
3. **Customer keys.**
4. **Customer API:** scopes, reads, usage, starts, limits and approvals.
5. **Hosted page.**
6. **Usage pricing:** blocked on ADR-20261027090011's conversion factor.
7. **Production journey:** two customers, one per pricing model. The second
   must never see the first's runs.

Slice 1 is useful alone: sellers see what each customer's runs cost.

## Property tests

- A run has at most one charge, under retries and concurrent meterd replicas.
- A model call of an agent run is billed through at most one statement line.
- Customer-started runs never take a customer past its monthly limit.
- No customer route returns another tenant's row.

## Overlap with work in progress

- **Beta session:** account compute billing and release of the `agents`
  capability. This ADR reads its rate and adds none.
- **#9124 (plan features):** also changes tenant plans. Land it before slice 2.
- **#9181 (run timeline):** the customer timeline filters its events. Needed
  for slice 4.
- **`feat/agent-connections`:** its customer sign-in should open from the same
  hosted page. Whichever lands second adopts the other's session.
- **`feat/agent-missions-adr`:** charges another Gregale account for a priced
  handoff. That is agent to agent; this is seller to customer. Both add
  statement lines, so the second to land checks that one run cannot appear in
  both.

## Rejected

- **Per-run prices derived from AI usage.** They cannot express a fixed price
  or an included run.
- **Falling back to the seller's key.** It would silently move cost to the
  seller, and break the Claude Code credential rule.
- **Letting customers send a prompt.** The seller sells a defined task. A
  free-text field in `input_schema` covers chat-like agents.
- **Gregale collecting payment and paying sellers out.** That is a marketplace,
  with its own tax and compliance duties.

## Questions for the owner

1. Under usage pricing, should a customer pay for a failed run? Proposed: yes,
   unless Gregale caused the failure.
2. Is $50 a month per customer the right default limit for runs that customers
   start?
3. Who asks Anthropic for the written confirmation? Without it, offers launch
   with Codex, OpenCode and custom images only.

## Amendment 1 (2026-12-22): slice 1 as built

- **No new rollup columns.** The accepted text added `agent_id` and `key_owner`
  to both customer rollups. That changes the unique key of live tables, and an
  older outboundd's `ON CONFLICT` would fail during a release. Leaving a run's
  calls out of `platform_tenant_ai_usage_minutes` gives the same guarantee. The
  key owner will come from the offer revision (slice 3).
- **Batches are refused for a customer's run.** A batch counts against its run at
  its reservation, mostly more than it costs, and its real cost is known only
  after the run (ADR-20261027090010, 2026-12-24). Runs without a customer may
  create them.
- **Suspended customers.** agentd does not start their queued runs and cancels
  them with the outcome `tenant_suspended`. A running run is refused at its next
  model call.
- **Customer 360.** Runs count when they finish. Their model spend is part of
  the customer's cost and margin when the cost currency is USD. Compute is shown
  as a quantity only, until ADR-20261027090011 sets its rate.
- **Moved:** the customer's own usage view goes to slice 4, with the other
  customer reads.
- Slice 1 needs no `agent-offers` capability: it changes only accounts that run
  agents for platform tenants.

## Amendment 2 (2026-12-23): slice 2 as built

- **Only settings that work.** An offer has `title`, `description`, `version`
  and `pricing` with the model `per_run`. `model_key`, `input_schema`,
  `customer_start`, `max_runs_per_day`, `max_concurrent` and usage pricing
  arrive with the slice that uses them, and a request naming one is refused.
- **A failed delivery is charged.** The accepted text said a delivery that
  fails does not change `succeeded`. It does: the run ends as `failed` with
  `delivery_failed` or `delivery_outcome_unknown`. Such a run did its work and
  kept its result, so it is charged like a succeeded one, and the seller can
  waive it. The outcome code list for platform faults matters only to usage
  pricing and moves to slice 6.
- **A queue, not a scan.** Admission adds the run to `agent_run_charge_queue`
  in its own transaction and meterd removes it with the charge, so no charge
  is lost while meterd is down and meterd never searches finished runs. One
  replica charges at a time, which also keeps the count of included runs exact.
- **Admission.** A tenant's run of an offered agent uses the offer's version
  unless the request names one. It is refused when that version uses the
  `claude-code` preset (`agent_preset_not_offerable`) or when a rate card of
  the tenant in effect is not in USD (`agent_tenant_currency`), because the
  statement could not bill it.
- **Included runs** have their own routes,
  `/v1/account/platform-tenant-plans/{plan_id}/agents`, so the public plan
  schema does not change while the capability is internal. A run uses the plan
  the tenant had when the run finished.
- **Statements.** Only runs with a price above 0 make a line; included runs do
  not. `platform_tenant_statement_agent_runs` records which runs a revision
  bills. Finalizing refuses a draft with a run that was waived or billed since.
- **Waivers.** A waiver supersedes an open draft that bills the run. If a
  finalized statement bills it, the statement stays and the tenant gets prepaid
  credit for the amount, instead of the credit adjustment planned above.
  Waiving again returns the first waiver.
- **Not counted:** a tenant's spend cap does not include agent charges yet.
  Slice 4 needs that for customer-started runs.
- **No CLI yet.** Offers, plan agents, charges and waivers are API only.

## Amendment 3 (2026-12-23): slice 3 as built

- **Offer.** `model_key` is `seller` (default) or `customer`, part of the
  revision. A run uses the key its revision named, whatever the offer says
  later.
- **Storing keys.** A tenant token with the new scope
  `platform_tenant:agents:keys` stores, lists and deletes keys at
  `/v1/platform-tenant-self/agent-model-keys`. The seller can list and delete
  them, but not store one. Lists name the provider and dates only. Anthropic
  subscription tokens (`sk-ant-oat`) are refused: only API keys are accepted.
  The other agent scopes come with slice 4.
- **Where a key goes.** The seller chooses an integration's origin and allowed
  paths, so either could be used to take the key or read the customer's
  provider account. On a customer's key outboundd therefore checks every call:
  - the origin must be `https://api.openai.com` or `https://api.anthropic.com`
    (`outbound_agent_run_customer_key_origin`). Offers and admission check it
    too (`agent_customer_key_integration`);
  - only model calls, token counting and the model list pass
    (`outbound_agent_run_customer_key_endpoint`). Files, stored responses,
    batches and realtime sessions are refused.
- **Admission** needs a key for every provider the version names, or answers
  `409 agent_customer_key_required`. Deleting a key, or suspending the tenant,
  stops a running agent at its next model call.
- **Cost.** The run's own ledger and spend cap count the real cost. Usage
  rollups, request logs and Customer 360 record the tokens at zero cost, and
  the integration's cost caps do not apply. Its request, token and rate limits
  still do.
- **Shared health.** A customer's provider rate limit does not start the
  integration's cooldown, trip its circuit breaker or use its retry budget, so
  one customer cannot stop the others.
- **Still on the seller's integrations:** Gregale's own tools (web search,
  browse extraction, hosted desktop) and the content moderation check. The
  integration also still needs a credential of the seller's.
- **Claude Code** stays refused for every offer. `agent_offers_claude_code` is
  not built until Anthropic confirms in writing (question 3).
- **Fixed from slice 2:** a stored workflow step whose agent the tenant cannot
  buy now fails with the reason. Before, it retried without end.

## Amendment 4 (2026-12-23): slice 4 as built

**Offers.** A revision also holds `input_schema`, a JSON Schema of at most
32 KiB whose root is an object, and `customer_start`, which needs a schema.
`customer_start` is refused for a version with a `github_comment` delivery: a
customer cannot name the issue. A plan's agent gains optional
`max_runs_per_day` and `max_concurrent`.

**Settings.** `agent_customer_settings` holds the account's row and, per
tenant, its own: `starts_paused` and `monthly_spend_millicents`. Starts are
paused when either row says so. The tenant's spend limit beats the account's,
which beats the default. Routes: `GET`, `PUT
/v1/account/agent-customer-settings` and `GET`, `PUT
/v1/account/platform-tenants/{id}/agent-settings`. To pause one agent, save its
offer without `customer_start`.

**Starts.**

- `agent_runs.customer_started` marks them. The per-agent, daily, monthly and
  share limits count only these runs; the seller's own runs for a tenant use
  none of them up.
- The monthly limit counts each unfinished run at its full price, also when
  the plan may include it: which runs are included is known only when they
  finish. A price of 0 is never refused by it.
- `AgentCustomerStartSharePercent` applies to the account's concurrent, queued
  and daily runs. agentd rechecks the concurrent share under the account lock
  when it claims a run, and passes over customers' waiting runs to start the
  seller's.
- A tenant at its spend cap or with an overdue hold cannot start runs.
- A customer's dedupe key is stored with the prefix `customer:`. Otherwise a
  customer could take a key the seller's backend is about to use for it and
  suppress that run.
- When the account is at a limit the customer reads `agent_starts_busy`,
  without the seller's limits. A fault only the seller can fix reads
  `agent_unavailable` and is logged.

**What a customer sees.**

- Only runs admitted under an offer. A run the seller started for a tenant
  with an agent it does not sell answers 404.
- Inputs only of runs the customer started.
- States `queued`, `running`, `succeeded`, `failed`, `timed_out`, `cancelled`.
  A run whose only failure is a delivery to the seller's systems reads
  `succeeded`, as its charge does.
- The timeline holds state changes, cancel requests and the customer's own
  approvals. It is read as pages; there is no event stream for customers.
- `GET /agent-usage` and `GET /agent-runs/{id}/approvals` are added to §8's
  routes. The approve scope reads approvals too.
- **Deviation from §8:** an approval marked `customer` shows its customer the
  tool's name and the argument summary, and says when the call sends more than
  the summary shows. Nobody can approve a call they cannot see. The seller opts in per tool, and `agent_run.approval_requested` carries
  `approver` so the seller can tell who is asked.
- The seller can still decide every approval. A customer cancels only the runs
  it started.

**Spend caps.** The check that skips an unchanged tenant now also looks for new
agent charges and waivers.

## Amendment 5 (2026-12-24): slice 5 as built

**The link.** `POST /v1/account/platform-tenants/{id}/agents-link` takes
`scopes` and an optional `seller_name`, which the page shows its customer, and
returns the URL once. `platform_tenant:agents:read` is always granted. The
secret sits in the URL's fragment (`/v1/customer-agents#link=…`), so no server,
log or link scanner receives it, and the page removes it from the address bar.
`DELETE` on the same path ends every link and session of the customer.

**The session.** `agent_page_sessions` holds a link until a browser uses it,
then that browser's session, in the same row; one conditional update makes the
exchange, so a link opens once. Only SHA-256 hashes are stored. A trigger on
`platform_tenants` deletes a customer's rows when it stops being active, and
reactivating it does not bring them back. The break-glass revocation covers
them as `agent_page_sessions`.

**The page's calls.** `/v1/customer-agents/self/…` serves slice 4's handlers
with a principal like a tenant token's, so the two cannot drift. The routes are
a fixed list, each with its scope. Writes need the CSRF token from
`GET /v1/customer-agents/session` in `X-Gregale-CSRF`, and any request another
site made is refused. The cookie has the `__Host-` prefix and opens nothing
else.

**Untrusted text.** The page writes everything as text. Its policy also turns
off HTML parsing (`require-trusted-types-for 'script'`, `trusted-types 'none'`),
so a later mistake in the script is blocked by the browser.

**Overlap, settled.**

- Agent connections landed first and have a one-time link, not a session, so
  there is nothing to adopt. The page does not offer their sign-in yet: a
  sign-in needs the provider scopes an agent uses, which an offer does not
  name. The seller's app starts it, as today.
- Agent missions bill an app's API consumer per handoff
  (`agent_task_charges`). A sold run bills a platform tenant
  (`agent_run_charges`). The two reach different statements, so one run cannot
  appear in both.

## Amendment 6 (2026-12-24): slice 6 as built

**Owner decisions (2026-12-24).** The seller sets its own compute price, so
usage pricing no longer waits for the conversion factor of
ADR-20261027090011. Each offer says whether runs that do not succeed are
charged. This answers question 1.

**Pricing.** `{model: "usage", ai_markup_basis_points,
compute_millicents_per_gb_hour, charge_failed_runs}`, in place of §1's
`markup_basis_points`. A run costs what its model calls cost the seller plus
the markup, and its measured memory (`agent_run_usage.billable_mb_ms`) at the
seller's price per GB-hour. All fields are required, and a field of the other
model is refused. With `model_key: customer` the customer pays its provider
itself, so the markup is refused and only memory is charged. The markup is at
most 100,000 basis points, as a tenant card's, and the compute price at most
`AgentOfferComputePriceMaxMillicents` ($100).

**A maximum per run.** When a run is admitted, `agent_run_charge_queue` keeps
the most it can charge: the version's AI budget with the markup, and its full
memory for its whole timeout, at most `AgentOfferPriceMaxMillicents`. The
charge never passes it. The customer sees this maximum before it starts a run,
and the monthly limit counts it for each unfinished run, so the limit holds.
What the cut leaves out, such as a last model call that ran past the budget,
the seller pays; the charge then reads `capped`.

**When a run is charged.**

| Run ended | `charge_failed_runs` on | off |
|---|---|---|
| Succeeded, or only its delivery failed | `succeeded` | `succeeded` |
| Failed, timed out or cancelled | `unsuccessful`, or `not_succeeded` when it used nothing | `not_succeeded`, 0 |
| By a platform fault | `platform_fault`, 0 | `platform_fault`, 0 |

- An included run covers any run that would be charged, also an unsuccessful
  one.
- `charge_failed_runs` belongs to usage pricing. A per-run price stays a price
  per successful run.
- `api.AgentRunPlatformFault` classifies outcome codes, and a test reads the
  sources for codes it misses. An unknown code is free. `invalid_result` is
  Gregale's only when the VM returned no result.
- meterd charges a usage-priced run once none of its AI reservations is live.
- A run without a usage record is charged for its model calls only.

**Statements.** Usage-priced runs of one offer revision share a line at price 0
with their total, and all of them share one invoice item without a unit price.

**What a customer sees.** `max_run_millicents` and `charge_failed_runs`, not
the markup or the compute price: the markup next to a charge would give away
the seller's cost. The seller's charge list shows each run's AI cost and
memory.

**After code review (2026-12-24).**

- **Other currencies.** App rate cards can price a customer's requests in
  another currency than USD, and a card can change after a run was charged. A
  statement revision in another currency now leaves agent runs out instead of
  failing. They stay unbilled until that revision is finalized; the next draft
  of the same month then bills them alone, in USD. A spend cap in the other
  currency does not count them.
- **Usage records.** agentd stores usage it could not record earlier together
  with the run's end, so a failed write does not make memory free.
- **Page calls** have a budget per session (`AgentCustomerPageCallsPerMinute`)
  and do not use the seller's API request budget.
- **Offboarding** a customer deletes its model keys.

## Amendment 7 (2026-12-25): commands, memory in margin, guide, slice 7

**Commands.** `gregale agent offer` covers the seller's routes: offers, plan
agents, limits, page links, charges, waivers and customers' keys. The catalog
gives them to `agent-offers`, so they stay hidden until it is released. The API
replaces an offer, a plan's agent and the settings as a whole; `set` reads the
current terms first and changes only the flags given. Two changes made at the
same moment can therefore lose one of them. `set` fills in no price term by
itself, as the API has no default for `charge_failed_runs`. Offers in
`gregale.yaml` wait for agents as code.

**Memory in margin.** ADR-20261214155209 set `AgentUsedRAMConversion` to 1, so
Customer 360 now prices a run's measured memory at the overage rate, $0.05 per
GB-hour, and adds it to a customer's cost when the cost currency is USD (method
`..._plus_ai_gateway_plus_agent_compute_v4`). This replaces "compute is shown
as a quantity only" in Amendment 1.

- It is the memory's value, also when the plan's included GB-hours cover it, as
  a sandbox session's usage value is. A margin is never too good because the
  allowance was not used up yet.
- Runs on the customer's own model key count: the seller still pays for memory.
- Margins of accounts that run agents for tenants fall by this amount, and so
  negative margin alerts can fire that did not before.

**Guide and starter.** `docs/sell-agents.md` (unpublished while the capability
is internal) and the unlisted starter `agent-seller-node`: a site with a
sign-in that opens the customer's page.

**Slice 7.** `TestAgentsSoldToCustomers` sells one agent per pricing model to
one customer each. It calls no model, so it does not cover model cost, the
markup or a customer's model key. It needs a release with `agent-offers` on for
the test account and has not run yet.

## Amendment 8 (2026-12-25): connected accounts, schedules, free runs, branding

Four additions to what a customer gets. All of them belong to `agent-offers`
and stay off with it.

**Free runs.** An offer has `trial_runs` (at most
`AgentOfferTrialRunsMax`): how many charged runs each customer gets free, once
per agent and for life. A new price or a new revision gives no new ones.

- A run is a free one from its admission on: `agent_run_charge_queue.trial`,
  with a maximum of 0, so it does not count toward the monthly limit. Runs
  admitted at the same time cannot all take the last place.
- When it finishes and would be charged, the charge reads `trial`, 0. It uses
  no included run. A run that would not be charged gives its place back.
- The agent must still be in the customer's plan. To offer a trial without a
  paid plan, list the agent in the free plan.
- A meterd from before this amendment does not read `trial` and would charge
  such a run. No release with `agent-offers` on has run one, so turn it on for
  an account only once every meterd runs a release with this amendment.

**Connected accounts.** An offer names the accounts its agent works on:
`connections: [{provider, scopes}]`, at most `AgentOfferConnectionsMax`, and
only providers the version's capability policy uses. The customer signs in
through the seller's OAuth client (ADR-20261027090017) from its page.

- A customer cannot start the agent before each account is connected with those
  scopes (`agent_connection_required`). The seller's own starts for a customer
  are not held back; the run's tool call then fails as before.
- A tenant has one connection per provider, so the page asks once for what all
  of the customer's agents need there. An offer whose scopes cannot be combined
  with another offer's is refused.
- Connecting needs a browser, so only the page can do it, with the new scope
  `platform_tenant:agents:connect`. A tenant token cannot have that scope.
- A sign-in started from the page returns to the page, so the client need not
  list the page's origin in `return_origins`.

**Schedules.** A customer runs an agent at planned times: a five-field cron
expression, at most hourly, a time zone, and inputs fixed when it is saved. At
most `AgentCustomerSchedulesMax` per customer. A scheduled run is a run the
customer starts, so every limit of §4 applies.

- apid looks for due schedules every 30 seconds. It leases a schedule before it
  starts the run, and the run's dedupe key names the planned time, so a time
  runs once however many apids there are.
- A refusal that may pass within minutes (the agent is busy, the last run has
  not finished) is tried again every 10 minutes for an hour. One that passes by
  itself later (daily or monthly limit, starts paused, spending on hold) skips
  that time. Any other counts, and three in a row pause the schedule
  (`refused`). Five failed runs in a row pause it too (`failing`).
- After an outage a late schedule runs once, not once for each time it missed.
- The seller can list and delete a customer's schedules.

**Emails.** A customer can hear by email that a run finished: scheduled runs
only, or every run it starts. Gregale sends the emails and names the seller in
them.

- One address per customer. It gets a confirmation, and nothing else until its
  owner confirms it. Every later email has a link that stops them.
- Both links put their secret in the fragment and wait for a button, so a mail
  scanner that opens links confirms and stops nothing.
- An email has the agent's title, how the run ended and a link. It never has
  the result: the agent wrote that, and it can be private.
- Limits per UTC day: `AgentCustomerEmailsPerDay` for one customer, and for
  confirmations `AgentCustomerEmailConfirmsPerDay` and
  `AgentCustomerEmailConfirmsPerSellerDay`, so the page cannot be used to send
  mail to strangers.

**Branding.** `PUT /v1/account/agent-page` sets the seller's name, its own page
(where customers get a new link), a button color, a logo and a domain. The logo
is a PNG or JPEG that must decode; SVG is refused because it can hold scripts.

- The domain is a verified custom domain of one of the seller's apps. While it
  is set, the edge gives the **whole host** to the page and the app does not
  answer on it, `/.well-known/` included. If the app served anything there, a
  script of the app would have the page's origin and could act as the
  signed-in customer. So the seller needs a hostname only for the page, such as
  `agents.example.com`.
- The edge drops all cookies on such a host except the page's session, in both
  directions. A session works on Gregale's host and on its own seller's domain,
  and on no other host.
- The edge keeps the list of these hosts in memory and reads it again every 30
  seconds, so requests to apps never wait for it. A new domain works within
  that time.

**Not built.** Chat with a sold agent; it waits for hosted chat.

## Amendment 9 (2026-12-26): files, conversations, webhooks, offers in gregale.yaml

The owner chose these four. They belong to `agent-offers`; conversations also
need the conversations switch (ADR-20261224213000).

**Files.** An offer has `files`: `none`, `optional` or `required`. A customer
uploads at most `AgentCustomerFilesMax` files as multipart/form-data and names
the upload in `files_id` when it starts a run.

- apid makes one tar.gz from the upload and stores it as a run's input drive,
  the way a dev run's working files travel. The customer never sends an
  archive, so no archive of its own is unpacked.
- The files land in `/input/repo/files`, below the folder a harness starts in:
  a customer's `AGENTS.md` or `opencode.json` must not become the agent's
  settings. Names have no folders and do not start with a dot. agentd adds the
  names to the prompt, quoted as JSON.
- Each archive carries a random ID, so two uploads never share a stored object
  and deleting one never deletes another's.
- The row is written before the archive, so the sweep finds every archive. An
  upload is deleted `AgentCustomerFileTTLSec` after its last use, never while
  an unfinished run or an open conversation needs it. Offboarding a customer
  expires its uploads at once.
- A VM has one input drive, and a run that continues a workspace gets none. So
  a conversation takes files with its first message only, and keeps them. A
  schedule takes none: an offer that requires files cannot be scheduled.

**Conversations.** An offer has `chat`. The customer opens a conversation with
inputs, files and a message. It uses the store of ADR-20261224213000.

- **Each message is one run the customer starts.** It is priced, counted,
  limited and refused as one, and takes an included or a free run as one.
- **The seller can charge a conversation once instead** (owner decision,
  2026-12-26): `chat_pricing: conversation` with a fixed price and
  `chat_messages_max`. The first message that succeeds pays, or uses the
  included or free run; the later ones are charged 0 with the reason
  `conversation`. A unique index lets one message pay. Usage pricing cannot do
  this: it already charges what each message uses.
  - A conversation keeps the offer revision it was opened under, so neither a
    dearer offer nor one that charges each message changes what an open one
    costs. A withdrawn offer, or one without `chat`, still ends it.
  - The offer's `files` rule holds when a conversation opens. Later messages
    keep the files it has, or has not, when the seller changes the rule.
  - Every message counts against the limits on starts. A message reserves the
    price until one has succeeded, and nothing after that.
  - The rule is the same for a conversation the seller opens for a customer.
  - An older meterd would charge every message, so every meterd needs this
    release before `agent-offers` is on.
- Every turn starts tainted. Only the customer sends messages, because it pays
  for each; the seller can read, stop and delete the conversation.
- The page asks for changes every two seconds. A run in a conversation sends no
  email.
- One customer has at most `AgentCustomerConversationsMax` open conversations,
  and all customers at most half of the account's.
- A message that got no answer has a reason in the customer's words. The
  seller's own problems read `unavailable`.

**Webhooks.** The seller's account receivers get `agent_schedule.paused` and
`agent_customer_limit.reached` besides `agent_run.finished`. A tenant's
receivers get `platform_tenant.agent_run.finished`,
`platform_tenant.agent_schedule.paused` and
`platform_tenant.agent_limit.reached`.

- The customer can set one receiver itself (`app_webhooks.customer_owned`). It
  is an ordinary platform-tenant webhook: the same egress check, signature,
  retries and delivery log. It is outside the seller's quota, and the seller
  can see and delete it. The server makes its secret and shows it once; saving
  again makes a new one.
- A customer's event says what its own API says of a run: no model, cost, log
  or delivery of the seller's. A run whose only failure was the seller's
  delivery reads `succeeded`.
- Like `agent_run.finished`, the events stay out of the public API spec and the
  SDKs while `agent-offers` is internal. Before it opens, both `event_filter`
  enums of the platform-tenant webhooks need them: an SDK that checks enums
  cannot list a tenant's webhooks once the customer has set its own.
- A limit is announced once per UTC day, or month for the monthly limit. A
  limit on concurrent runs is not announced: it passes by itself.

**Offers in `gregale.yaml`.** An agent of ADR-20261223120000 can have an `offer`
block. It is part of the agent version's content, so a changed price makes a
new version, and the released version's block is the agent's offer.

- A deploy makes every check `PUT /v1/agent-offers/{agent}` makes and fails
  with the same answers. It checks the file's offers together: their number
  against the plan, and the access they ask for at each provider. It changes
  no offer. A worker applies the block within
  a minute of the release, so a deployment that never goes live changes
  nothing a customer sees, and a rollback restores the old offer.
- While the app sets the offer, the API and the CLI refuse to change it
  (`agent_managed`). An agent whose release has no block keeps an offer made
  through the API; an offer the file set is withdrawn when the block is gone.
- Plans, limits, page settings and tenants are not in the file: they belong to
  the account, not to an agent's code.
