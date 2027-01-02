# GA capability coverage

Every GA row of `docs/ga-capability-inventory.md`, mapped to the journeys
that test it end to end against a deployed Gregale, and to what is not
covered. Update this table when a journey or a GA row changes.

Preview acceptance is separate from this GA matrix: the opt-in
`TestMCPToolLifecycle` covers verified tool publication, owner grants, scoped
discovery, both hosted invocation protocols, lost-reply recovery without another
runtime call, cancellation and revocation. See the
[staging run instructions](README.md#published-tool-lifecycle-preview).
Local harness checks do not establish that this deployed journey passed.

The separate opt-in `TestMCPPrivateToolLifecycle` covers synthetic JWT-authenticated
publication, owner-provisioned sealed credentials, exact private bindings, both
invocation protocols, result redaction, lost-reply recovery, cancellation,
expiry, rotation, catalog drift and revocation. See the
[private staging instructions](README.md#private-tool-lifecycle-preview).
It does not certify external OAuth provider login/refresh or API/bridge restart
recovery; local preparation checks do not establish deployed acceptance.

Keyless CI agent connections (ADR-20261211105719) have `TestKeylessCIAgent`
(full tier): `trust_the_workflow` (an admin trusts one repository workflow and
branch to an agent key connection; skips on an API without the route),
`only_an_admin_sets_it`, `only_an_agent_key_takes_it`,
`malformed_branch_refused`, `exchange_mints_nothing_unverified` (an unsigned
GitHub-issuer token gets a 401 and no `fp_run_` token),
`run_scopes_need_agent_capability` (amendment 1: `scopes` on a deploy
exchange is a 400), `activity_filters_by_run` (amendment 2: `?run=` lists
one run's requests, none for a run that never ran, and a non-numeric run is a
400) and `revoked_connection_takes_no_trust`. Not covered: a real run token, which
needs a GitHub Actions run (pull request refusal, branch pinning and the
token acting as its key, narrowed to its run scopes, with its run named in
activity, are unit-tested in `pkg/oidc`, `pkg/state` and
`pkg/auth/middleware`), and `mcp connect --ci`, which needs `gh`.

Agent run timelines and results (internal `agents` capability,
ADR-20261222121500, ADR-20261224190100) have `TestAgentRunResults` (full tier):
`timeline_live_and_redacted` (the events arrive while the run works, equal the
stored ones, and keep a tool call without the secret in it),
`missing_result_fails` (`result_schema_mismatch`), and `real_model`, only with
`GREGALE_E2E_AGENT_RUN_INTEGRATION`: Claude Code opens a page under the default
tool policy, corrects a result its schema refused, and stays within its spend cap.

Trying a run's task several times (internal `agents` capability,
ADR-20261224162000) has `TestAgentRunFanout` (full tier; skips while
`agent_run_fanout` is off for the account): `bad_fanouts_are_refused`,
`a_test_command_scores_both_tries` (skips without `agent_run_workspaces`; then makes
the other try the winner and takes that back), `an_easy_task_runs_once` and `the_next_try_starts_after_a_failure`
(`pick: escalate`), `no_try_passes`, and with `GREGALE_E2E_AGENT_RUN_INTEGRATION`
`a_judge_picks`. Not covered: `first`, variants and the files a follow-up gets, which
`TestMetalAgentRunFanout` checks; a try stopped because it cost more, and the shared
budget, which store tests check.

Going back to a step of an agent run (internal `agents` capability,
ADR-20261224211500) has `TestAgentRunRewind` (full tier; skips while
`agent_run_checkpoints` or `agent_run_workspaces` is off for the account):
`refused_without_a_step`, and with `GREGALE_E2E_AGENT_RUN_INTEGRATION`
`steps_are_listed`, `goes_back_and_changes_course` (through the CLI: the files and
the conversation of that step, nothing later, the new instruction, and the first
run unchanged) and `subagents_are_no_steps`. Not covered: Codex and OpenCode, which
`TestMetalAgentRunRewind` checks with a stand-in model; `checkpoints` in
gregale.yaml, which is unit-tested; the size and time limits.

Agent run tools (internal `agents` capability, ADR-20261027090016) have
`TestAgentRunTools` (full tier; skips while `agents` is hidden for the account
or `gregale_browse` is switched off for agent runs). A run of the `codex`
preset makes scripted tool calls, so no model is used:
`allow_within_budget` (the allowed tool is the only one listed and reads the
probe page; the call past `budgets.tool_calls` is refused),
`denied_tool_refused`, `approve_then_deny` (each call waits with reason
`policy`; the approved one runs, the denied one is refused, a decision is
final), `taint_holds_next_call` (after reading a page, the next call to a
`sensitive` tool waits with reason `taint`), `taint_mode_deny_refuses` (a run
started with `input_untrusted` is refused, not asked) and
`cancel_closes_approval`. Not covered: a model choosing the calls through a
preset's own command; `gregale_browser`, `gregale_sandbox`, `gregale_desktop`,
`web_fetch` and `web_search`; the `agent_run.approval_requested` webhook;
approval expiry and deadline credit; a run on a GitHub issue.

Caller tools and tool rules (ADR-20261227160000 §2, ADR-20261228090000) have
`TestAgentToolRules` (full tier; no model; skips while `faas_agent_caller_tools` or
`faas_agent_tool_rules` is off): `own_code_answers_a_call`, `rules_decide_by_amount`
(runs alone, approved, refused), `sum_limit_refuses`, `limit_that_asks` and
`unreadable_argument_asks`. Not covered: the `agent_run.tool_call_requested` webhook;
concurrent calls at a limit, which `TestPostgresAgentToolLimits` covers.

Private access (ADR-20261230130000) has `TestAgentPrivateAccess` (full tier; no model;
skips while `faas_agent_private_access` is off): `app_decides_first`,
`run_reads_and_changes`, `read_only_refuses_a_change`, `outside_content_leaves_reads` and
`app_takes_it_back`. Not covered: connectors, a second environment, an open connection
that ends.

Learning from runs has `TestAgentFailureInsights` (`failed_runs_are_one_group` uses no
model; `explained`, `tested_prompt` and `applied_prompt_fixes_new_runs` need
`GREGALE_E2E_MODEL_INTEGRATION` and spend at most $1) and `TestAgentRunMemory` (also
needs `GREGALE_E2E_MEMORY_MODEL`): `clean_run_is_remembered`, `untrusted_run_waits`
until the owner accepts it, `owner_clears_it`. Not covered: the pull request a fix opens
for an agent as code; a preset's own harness recalling a fact; two tenants.

Agent connections (internal `agents` capability, ADR-20261027090017) have
`TestAgentConnections` (full tier; skips while `agents` is hidden for the
account or `FAAS_OUTBOUND_AGENT_CONNECTIONS` is off). The seller's own MCP
server is an app of the suite: `run_calls_the_server` (only listed tools are
offered, the server learns the tenant and run, the run never sees the
credential), `write_waits_for_approval` (approved once, denied once, one
refund at the server), `sign_in_page` (the CLI makes a link, the page names
seller and customer, revoking ends the link) and `run_without_a_connection`.
Not covered: a sign-in at a real provider, and so its tokens, refresh and
revocation; the connection webhooks.

Agents sold to customers (internal `agent-offers` capability,
ADR-20261222164500) have `TestAgentsSoldToCustomers` (full tier; skips while
`agents`, `agent-offers` or API monetization is hidden for the account). Two
customers each buy one agent, one priced per run and one by usage, and start
the runs with their own tokens; the runs are scripts, so no model is used:
`agents_offered` (a second `agent offer set` keeps the first one's terms),
`customers_see_their_agent` (and nothing of the seller's),
`included_run_is_free`, `next_run_costs_the_price`,
`usage_run_costs_its_memory` (exact amount), `failed_run_follows_its_offer`,
`customers_are_isolated` (runs, events, outputs, cancel, start and the seller's
charges), `bad_inputs_are_refused`, `limits_refuse_starts` (paused, monthly
spend), `statement_bills_the_runs`, `customer_disputes_a_charge`
(ADR-20261230092924: the seller rejects it with a reply), `waived_run_leaves_the_bill`,
`margin_counts_memory`, `page_opens_once`, `widget_opens_on_its_site`
(ADR-20261231165000: a customer the seller vouches for, on a listed site only), `trial_run_is_free`,
`schedule_starts_a_run`, `page_carries_the_seller`, `run_reads_a_file` (and no
other customer's run can), `customer_webhook_gets_its_run`,
`conversation_answers_twice` (skips while hosted conversations are hidden) and
`stranger_signs_up_and_buys` (ADR-20261227203000: signs in on the public page
with an Auth app, uses its free run and rates it while ratings are on, is refused another, is approved, uses the
plan's included run, and pays; skips while `application-auth` is hidden). Not covered: what a
run costs whose outcome checks failed, a sign-up link
that arrives by email, a card saved in Stripe, an offer in `gregale.yaml`, the paused-schedule and limit events,
what a model answers in a conversation, files in a conversation, model cost
and its markup, a customer's own model key, an approval the customer decides, a
waiver after a finalized statement, a suspended customer, a customer's account
at a provider, run emails, the page's logo and own domain, the widget in a
browser, its email link and visitors who have not signed in.

Scenario tests (`gregale test`, beta behind `scenario_tests`, ADR-20261208170000) have
`TestScenarioTests` (full tier): `validate` (offline manifest check),
`preflight` (capability and developer-slot checks; fails when the account has
scenario tests turned off), `passing_run` (a warm real-VM run of the probe reports
`passed` and writes `--report`; logs `scenario_test_warm_run_s`),
`failing_run` (a failed expectation exits non-zero and names it) and
`sessions_removed` (no developer session left). Not covered: cold and
restored profiles, services, chaos, managed PostgreSQL and buckets, suites
and the contained rehearsal features.

Secret sync (ADR-20261218082208, preview behind `secret-sync`) has
`TestSecretSync` (full tier; skips without a Doppler test config and its two
service tokens): `wide_token_refused`, `other_config_refused`,
`dry_run_writes_nothing`, `create`, `values_delivered`,
`reads_name_source_and_hide_secrets`, `hand_edits_refused`
(`secret_key_synced`), `manual_run_applies_change`, `forged_webhook_refused`,
`webhook_applies_change` (before the next scheduled run),
`rotated_webhook_secret_replaces_old`, `scheduled_run_applies_change`,
`key_removed_at_source_goes`, `detached_key_is_ordinary`,
`removing_every_key_is_held` (and clears when the key returns) and
`delete_keeps_values`. `TestSecretSyncOnePassword` (skips without a 1Password
item and service account token) covers `dry_run`, `create`,
`group_names_source`, `no_webhook` and `delete_keeps_values` on a secret
group. Not covered: a webhook sent by Doppler itself (the journey signs the
call), project environment targets, organization syncs, `--adopt`,
`--confirm-removals`, `set-token` and the 24-hour failure email; unit and
store tests cover them.

The customer health score (ADR-20261220191127, internal behind
`customer-health`) has `TestCustomerHealth` (full tier; skips while
`customer-360` or `customer-health` is hidden): `customer_exists` (a stable
`e2e-customer-health` tenant), `overview_carries_health_score` (score 0..100,
band, reasons, trend), `ranking_sorts_by_health` (`api tenant ranking list
--sort health`: lowest first, unscored last), `tenant_token`
(`platform_tenant:health:read`), `customer_reads_own_score` (no margin, no
trend) and `other_scope_is_refused`. The hourly pass and its events are not
driven by the journey; unit and store tests cover them.

Customer 360 (ADR-20261209093623, internal behind `customer-360`) has
`TestCustomer360` (full tier; skips while `customer-360`, `issues` or
`issue-ingest` is hidden): `customer_added` (a stable `e2e-customer-360`
tenant), `status_changes_recorded` (suspend and resume), `issue_reported`,
`issue_linked` (`debug issue customers link --customer ref:...`; linking
again adds nothing), `overview_lists_linked_issue` (`api tenant overview
--external-ref`), `ranking_lists_customer`, `issue_resolved`, `timeline`
(`platform_tenant.status_changed` and the resolved issue) and
`issue_unlinked`. Not covered: usage, cost, health and users (they need
tenant-attributed traffic through a consumer key or JWT rule), Auth
organization linking, the `issue.resolved` event's `linked_customers` and the
`issue-resolved-notify-customers` starter.

Tenant self-serve plan changes (ADR-20261219084814, behind API
monetization) have `TestTenantUpgrade` (full tier; skips while the API
predates the ADR or API monetization is not released): `plans_ranked`
(stable `e2e-upgrade-small`/`-large` plans on the two lowest free ranks),
`customer_on_small_plan` (stable `e2e-tenant-upgrade`, `api tenant plan
set`), `tenant_token` (`platform_tenant:plan:read` + `:manage`),
`offer_lists_ranked_plans` (no AI markup shown), `upgrade_applies_now`,
`upgrade_recorded_as_self_serve` (`api tenant plan history`),
`downgrade_waits_for_next_month` (pending until the next UTC month),
`cancel_by_picking_current_plan` and `hosted_page_lists_plans` (`api tenant
plan link`; a forged token is refused). Three changes per run of the
customer's ten per UTC day. Not covered: the scheduled downgrade applying,
a change through the hosted page, and `upgrade_url` on 429
`tenant_request_budget_exceeded` and `outbound_ai_customer_limit`.

Tenant plan features (ADR-20261221215854, behind API monetization) have
`TestTenantPlanFeatures` (full tier; skips while the API predates the ADR or
API monetization is not released): `features_named`, `plans_list_features`
(stable `e2e-features-small`/`-large` plans on self-serve ranks 19 and 20),
`customer_on_small_plan` (stable `e2e-plan-features`), `app_deployed`,
`customer_calls_app` (the app sees `-`), `path_needs_feature`,
`locked_path_refuses_with_link` (`403 tenant_feature_not_included`, `feature`,
`upgrade_url`), `other_paths_stay_open` (a forged header changes nothing),
`customer_reads_own_features` (needs an API key),
`refusals_are_an_upgrade_signal` (ADR-20261223121500, internal: skips while
`customer-360` or `upgrade-signals` is hidden; the overview names the large
plan and `api tenant ranking list --sort upgrade` marks the customer),
`grant_unlocks_until_revoked`, `upgrade_page_names_features`,
`upgrade_unlocks_path` (through the refusal's own link),
`upgrade_ends_the_signal` and
`used_feature_cannot_be_deleted`. One plan change per run of the customer's
ten per UTC day. Not covered: a grant ending by itself, a scheduled downgrade
locking the path, rewrites, previews, asynchronous requests, WebSockets and
`503 tenant_features_unavailable`, the hourly `customer.upgrade_signal` event
and its Slack starter; unit and store tests cover those.

AI spend per customer (ADR-20261212122309, dark behind the AI gateway) has
`TestAICustomerSpend` (full tier; the run's shared probe as the provider):
`customers_added` (stable `e2e-ai-customer-a`/`-b` tenants), `deploy_caller`,
`add_ai`, `price` (72 millicents a call), `redeploy_caller`, `markup_card`
(`api tenant rate-card-create --ai-markup-basis-points 2000`, waits until in
force), `calls_name_customers` (`X-Gregale-AI-Customer: ref:...`),
`usage_by_customer` (`ai customers`, `--customer`), `customer_own_limit`
(`ai customer-limits --set ref:...:tokens=40`: 429
`outbound_ai_customer_limit` with the limit and `Retry-After`, the other
customer still served), `customer_360_ai` (skips while `customer-360` is
hidden; `ai` part and AI cost in the estimate) and
`statement_bills_ai_markup` (`api tenant statement-draft`: AI lines at cost
plus 20%, half up). Not covered: SDK header forwarding from a signed-in
request, `gregale.ai` limit events, held-limit refusals and invoices.

AI model comparisons (ADR 20261217151500, dark behind
`ai_gateway_model_comparisons`) have `TestAIModelComparisons` (full tier; the
run's shared probe as both targets and the judge, answering every judged pair
a tie): `comparisons_enabled` (the route list's `comparison_enabled`),
`create_integrations` (API: two priced OpenAI integrations on the probe,
throwaway keys), `create_route` (`ai routes create --format openai`, two
targets), `preview_quote` (`ai routes compare`: an estimate, nothing
queued), `changed_quote_refused` (`--approve` with a quote of another request
is a conflict), `approve_comparison` (`--approve --no-wait`, pending),
`comparison_passes` (`ai routes compare <route> show`: two cases scored, no
losses, spend reported), `canary_from_comparison` (`ai routes canary
--comparison`: a 5% canary from the passing comparison),
`comparison_used_once` (a conflict while that canary runs), `stop_canary`,
`worse_model_fails_comparison` (a second route's candidate loses both cases:
verdict `fail`, `show` exits 1) and `failing_comparison_starts_no_canary` (a
conflict). Not covered: captures from an app, JSON assertions, cost and
flagged-rate canary rollback.

The same ADR's three app-level surfaces each have a full-tier journey on an
app of their own, which is also the AI integrations' provider, driven with
`gregale ai studies`, `ai dev` and `ai task-canaries` (the integrations,
bindings and prompt cleanup stay on the API). `TestAITaskStudies` (dark behind
`ai_gateway_task_outcomes`): `deploy_app`, `task_studies_enabled`,
`create_routes` (two routes, each over one integration bound to the app, and
an AI access token), `create_study`, `unbound_route_refused` (`validation_failed` for a route
the app is not bound to), `start_tasks` (until each arm has one),
`replayed_start_keeps_assignment`, `call_with_task_trace` (the task's call on
its assigned route through the public host, naming the study's trace),
`report_outcomes` (one completed, one failed; the same event twice is
accepted), `second_outcome_refused` (a conflict) and
`report_shows_outcomes_and_spend` (each arm's task, call and settled spend).
`TestAIDevelopmentCredentials` (dark behind
`ai_gateway_dev_credentials_and_ci`): `deploy_app`, `development_enabled`,
`issue_credential` (one model, development, USD 0.05, one hour),
`call_with_credential` (public host), `other_environment_refused` and
`other_model_refused` (403 `outbound_ai_development_scope`),
`overview_counts_the_call`, `used_up_budget_refused` (a USD 0.006 credential:
429 `outbound_ai_development_budget`, the first credential still served, spend
within the budget), `suite_verifies_only_its_digest` (`ai dev approve`
and `check` on a fixture file; a conflict for an edited file or a
replacement, `outbound_ai_development_restricted` for an unapproved version),
`revoke_credential` and `revoked_credential_refused` (401).
`TestAITaskCanaries` (dark behind `ai_gateway_task_canaries`, with
`ai_gateway_agent_rehearsals` off): `deploy_app`, `task_canaries_enabled`,
`create_routes_and_prompt` (a managed prompt on the control route),
`launch_canary`, `second_canary_on_prompt_refused` (a conflict), `app_enrolls_tasks`
(the app, through the helper at `GREGALE_OUTBOUND_URL`, until each measured
arm has one), `app_calls_through_canary`, `app_reports_outcomes`,
`review_shows_both_arms`, `promotion_without_evidence_refused` (`promote
--revision`, a conflict),
`stop_canary`, `stopped_canary_serves_normal_traffic`, `launch_failing_canary`
(a candidate whose model fails every call), `failing_candidate_stops_canary`
(three failed calls: stopped by the gateway, `operational_regression`) and
`rolled_back_canary_serves_normal_traffic`.
`TestAITaskCanaryPromotion` (about 1,300 enrolled tasks, six minutes): the
cheaper candidate's canary gathers 55 finished tasks per arm
(`app_finishes_enough_tasks`), then `review_suggests_candidate`,
`outdated_approval_refused` (a conflict), `promote_candidate`,
`promoted_canary_serves_candidate_route`, `stop_canary` and
`stopped_canary_serves_normal_traffic`. `TestAIEvaluationRealProvider` (skips
without `GREGALE_E2E_GEMINI_KEY_FILE`) runs a comparison with a real judge and
a canary against Gemini through the gateway's translation. Not covered: the
Free pilot's own OpenAI key, preview credentials, `--token-out`,
`ai task-canaries plan`, a canary
launched from a comparison, CI evidence or an agent rehearsal, the planner,
agent trials, late evidence after a promotion, quality-cost and fallback reviews.

Gregale Flags (inventory row 154, beta on every plan) has
`TestFeatureFlagsJourney`: a project app evaluating flags with the Node
runtime SDK, a customer rule served to one verified customer (API key),
an `app.plan` attribute rule, a kill delivered by the gateway's
`X-Faas-Flag-Kills` header and undone, and the lifecycle report. It skips
while Flags are off for the account.
Not covered: gateway-verified attributes (`gregale.country`,
`gregale.ua_family`), variants and progression plans.
`TestFlagsFreePlan` (full tier, Free fixture account only) covers the Free
part of the beta: a project deploy, flag create with variants, a rollout,
a rule and `flag inspect` (`customer_missing`, Free has no verified
customers), edge routing set and delete, and 402 `plan_feature_gated` for an
experiment, an ingest key and a saved insight.

Selling an MCP server (API monetization, dark behind the `api_monetization`
flag) is not a GA row either. `TestMCPSeller` (full tier) skips while the
account lacks the flag. It deploys its own OAuth issuer (a static app serving
discovery and the JWKS of a key the journey generates) and a Node starter
private to that issuer, then covers: a free plan with a monthly cap on one
tool (`plan_created`), free-only sign-up with `--oauth-consumers
--account-tools` (`signup_opened`), the listing (`listing_published`;
`listing_public`: the JSON, the page with its CSP, `server.json`;
`listing_republish_keeps_fields`), a customer's first sign-in becoming a
consumer linked to the issuer and subject (`sign_in_becomes_customer`), the
account tools in `tools/list` (`account_tools_listed`), the cap refused in MCP
terms with `consumer_plan_limit_exceeded` while other tools still answer
(`tool_cap_refuses`), seller stats showing the OAuth sign-up and the tool's
units (`seller_stats`), server status and consumer email (ADR-20261209184217,
skipped without the `mcp_server_status` flag: the customer's calls in
`mcp server uptime` with latency (`server_uptime`), no public status block
until `listing publish --show-status`, then a 90-day strip and 30-day window
without call counts (`listing_status_opt_in`), and `mcp server email set
on|off` read back (`consumer_email_toggled`); not covered: an email actually
sent after a breaking deploy, which needs a verified OAuth address and an
inbox), per-customer upstream credentials (ADR-20261206150000,
skipped without the `mcp_consumer_credentials` flag: a required field declared
(`credential_declared`), a tool call refused before wake with `-32042` and the
customer's hosted page (`credential_required_elicits`), the value set on the
page whose state never echoes it (`credential_set_on_page`), the app receiving
`Gregale-Credential-github-token`, proved by a hash the patched starter reports
(`tool_sees_credential`), and the field removed (`credential_removed`)), a
revoked customer refused (`revoked_customer_refused`) and unpublishing
(`listing_unpublished`). Not covered: paid plans and cards (see
`TestPaidAPISeller`), the URL elicitation form of the plan
refusal, fetch-mode credential tickets, oauth-proxy sign-in through Gregale
Auth, and the management MCP tool for seller stats.

`TestMCPGatewaySignIn` (full tier, same flag) covers MCP servers that check no
token themselves, so the gateway is their only access control. It uses
`TestMCPSeller`'s issuer, plan and sign-up, then covers: a deploy refused until
the gateway policy is stored (`deploy_needs_policy`), the first
`mcp server deploy --require-reviewed-tools` of an `oauth-proxy` server promoted
(`server_deployed`), calls without a token, with a broken signature or with a
forged gateway header refused with 401 and the issuer named in the resource
metadata (`strangers_refused`), a strict redeploy promoted while the gateway
adds the account tools (`redeployed_with_reviewed_tools`), and an `api-key`
server deployed and called with a consumer key only (`key_server_deployed`,
`key_callers_only`). Not covered: sign-in through a Gregale Auth app.

The service marketplace is internal. `TestServiceMarketplace` (full tier) skips
without `GREGALE_E2E_OTHER_TOKEN`, the `service-marketplace` capability on both
accounts, or $1 of test money for the buyer. It covers: our document summary
deployed and published with a real example call (`service_published`), the sold
route refused on the app's own URL (`direct_calls_refused`), a second account
finding, enabling and calling it (`buyer_finds_service`,
`buyer_enables_service`), a price per page (`call_charged_by_page`), free
failures (`failed_call_is_free`), the monthly limit (`limit_stops_calls`), a
refund (`seller_refunds`) and unpublishing (`unpublished_takes_no_calls`). Not
covered on production: background calls, MCP tools and agents.

Selling for money (API monetization) is not a GA row. `TestPaidAPISeller`
(full tier) skips without `GREGALE_E2E_STRIPE_TEST_KEY` or the
`api_monetization` flag, and refuses a live key. In that Stripe test account it
covers: connecting with `--collection charge` (`stripe_connected`), two paid
plans on the sign-up form (`paid_plans_offered`), sign-up handing off to
Checkout with no key before a card is saved (`signup_needs_a_card`), a customer
with a card (`customer_with_a_card`), metered calls (`customer_calls`), the
customer moving to the bigger plan (`customer_upgrades`), each call priced at
its plan (`usage_priced`), the statement charged to the card for the exact
amount (`customer_charged`), the paid invoice read with the customer's key
(`customer_sees_paid_invoice`), billing the period again
(`not_billed_twice`), the Stripe customer portal (`customer_portal_opens`), a
refund made in Stripe (`refund_reaches_customer`) and the customer closing the
account (`customer_closes_account`). Completing the hosted Checkout needs a
person and `GREGALE_E2E_STRIPE_CHECKOUT_WAIT`. Not covered: declined cards and
overdue holds, monthly billing runs, taxes, credit packs (live mode only) and
the card upgrade link of a free OAuth customer. This journey has not run
against Stripe yet. Without a key, `TestPaidSellerFlow` and
`TestPaidSellerFlowDeclinedCard` in `pkg/apid/apidserver` take the same path,
and a declined card, through the API against a stand-in for Stripe.

Consumer teams (ADR-20261209184216) are not a GA row. `TestConsumerTeams`
(full tier) skips without the `api_monetization` or `api_consumer_teams`
flag. On a probe app that requires consumer keys it covers: a plan given
three seats (`plan_has_seats`), the owner's key calling (`owner_subscribed`),
the owner inviting with `mcp server team invite` (`member_invited`), the join
URL posting its token once for the member's own key (`member_joined`), that
key calling (`member_key_calls`), a member cap refusing only the member with
`429 consumer_member_limit_exceeded` (`member_cap_refuses`), and removing the
member revoking their key (`member_removed`). Not covered: the invite email
(needs a verified inbox), the OAuth join on a verified email, the hosted team
page and the member webhooks.

Static egress IPs (inventory row 71, preview, behind the `static_egress_ip`
flag, ADR-20261128090000) are covered by `TestStaticEgressIP` (full tier). It
skips unless the account is on Scale, has the flag and has an address an
operator assigned with `gregalectl static-egress-ips set`. It deploys the probe,
checks the unpinned app does not already leave from the address
(`shared_egress_first`), pins it (`pin`: `show` reads it back active), restarts
the app onto the address's node (`restart_onto_the_address_node`), checks the
probe's `/source-ip` reports the address (`leaves_from_the_pinned_address`), and
clears the pin (`clear`: outbound traffic stops leaving from it). Not covered:
the inactive pin after a downgrade, a wake refused while the address's node is
down (`static_egress_node`), and operator inventory changes (both need an
operator session).

Route resource peaks and route splits (ADR-20261121170000, dark behind the
`route_resource_peaks` flag) are not a GA row. `TestRouteSplit` (full tier,
about 25 minutes) skips when the account records no resource minutes. Over 12
minutes the probe's `/grow` retains 256 MB in three of them while `/` is
called in every one (`heavy_route_traffic`); then `app scale --suggest` names
`/grow` (`suggests_the_heavy_route`), `--apply-split` reaches `done`
(`apply_split`), `/grow` on the app's URL is served by the route's app, as its
logs show (`route_served_by_the_route_app`), `/` stays (`other_paths_stay`),
the route's app refuses requests on its own URL (`route_app_not_served_directly`),
and `--undo-split` brings `/grow` back (`undo_split`, `route_back_on_the_app`)
and deletes the route's app (`route_app_deleted`). Not covered: CPU splits,
apps with bindings, the main app's resize, custom domains on the route's app,
and the post-split rule guard.

Flags, experiments and product analytics are a beta row (154), not GA:
the capability registry lists them as `feature-flags`, `flag-notifications`,
`product-analytics` and `saved-insights`. `TestFlagsAndExperiments` skips when
Flags answer anything but 404 for a missing project. It deploys a one-service
Compose project whose Node server uses the repository's flags SDK source
(`sdk/node/src/flags.ts`, loaded with Node 24 type stripping), registers eight
platform tenants with consumer keys as verified customers, and checks that the
SDK's variant matches `flag inspect`, that an experiment counts every
exposure and conversion in the served arm, that the holdout is refused while
it runs, that promoting a variant serves it to everyone, layer and holdout
management, a kill switch, and, when product analytics is on for the account,
that the tracked events are queryable, a saved insight, a two-step funnel
(checkout viewed, then ordered) and a retention cohort, a cohort of buyers
that a flag rule targets, and, where event sources are released, an event
sent with a server ingest key to `POST /v1/events` and downloaded again with
`insight export`. Bucket and webhook export delivery are not covered: they
need an endpoint outside Gregale. A failing step logs the app's `/debug`
view: the SDK refresh error and the workload-identity and runtime-flags
statuses. Subject units, ratio, percentile, bandit and segment results stay
with the apidserver tests.
`TestFlagsSDKs` runs the same contract against the Python and Go flags
SDKs (`sdk/python/gregale/flags.py`, `sdk/go`), each in its own
one-service project built from the repository's source: the SDK's variant
matches `flag inspect`, `track()` accepts a verified customer's conversion
and drops nothing, and a kill serves the fallback until it is unset.
Experiment counting is server-side and stays with the Node journey.
`TestFlagNotifications` (ADR-20261125085913) runs when neither
`flag-notifications` nor `notification-channels` is hidden for the account
(the `flag_notifications` platform flag). In a one-service flags project it
sets a Slack channel no workspace owns as the environment's notification
channel and reads it back, creates a flag that expired yesterday, waits up to
70 minutes for the hourly lifecycle check to send the expiry (the channel
records the refused send), and clears the setting. Experiment decisions,
rollback alerts, the weekly digest's text and retries stay with the
apidserver and `pkg/flagnotify` tests.
`TestFlagsCustomerTargeting` (ADR-20261217171317, ADR-20261218100941, ADR
20261117084505) targets a flag by what is known of four verified customers. A
`tenant_plan` rule follows two customers as they swap plans, `flag inspect`
explains it without being told the plan, and the plan it names cannot be renamed; an unknown plan or
external reference is refused; a `ref:` rule matches only its customer. Two
cohorts with events on (bought, did not buy) publish to a subscribed function:
one purchase is `cohort.entered` in one and `cohort.left` in the other,
customers who stayed put have no event, and a cohort with events off is
silent. A release review of a saved funnel counts customers and requests per
flag value, from the publication's own minute on, and is read back; a stale
flag version is refused; the event and funnel comparisons around a published
release set say when they are ready; and
the funnel release monitor is set and removed. Not covered: a finished
before/after comparison or a monitor alert (both need 24 hours on each side
of a release), recoveries and dashboards. Its two free tenant plans
(`e2ej-flags-paid`, `e2ej-flags-basic`) and four tenants stay on the account
between runs.

`TestFlagsAnalyticsLoad` (ADR-20261210122852) is opt-in
(`GREGALE_E2E_FLAGS_LOAD=1`) and is the beta's production load run, approved
by the owner each time (`docs/ops/flags-analytics-load-runbook.md`): runtime
reads from many instances across a configuration change, ingest at and above
the key's rate limit, series and export counts against accepted events, and,
on a Hobby account, events past the monthly quota dropped and never exported.

Sandbox sessions (ADR-20261027090013) are switched off in production, so they
are not a GA row either. `TestSandboxes` (full tier) skips when the sandbox
routes answer 404, `capacity_unavailable` or the plan's zero session limit.
Through the public API with a `deploy:write` key and the session token, it
creates a `codex` preset session, then checks commands as the guest user and
as root (and `sudo`), exit status and streams, a background command's handle
and output, workspace file write/read/list with paths and symlinks outside
`/workspace` refused, `registries` egress (npm reachable, the open web not),
an idle freeze and the thaw on the next command (logged, not yet budgeted),
workspace persist and a second session started from it, one folder saved and
mounted twice as private copies (ADR-20261225190000), a private preview
port reachable with its token and 404 without it, and close revoking the data
plane. It downloads a workspace file through a read file link and uploads one
through a write link, neither carrying another credential; forwards a local
port to a guest TCP echo server with `gregale sandbox session port-forward`;
runs commands over the real ssh with `gregale sandbox session ssh`;
and reaches that server through a public TCP port (`tcp: true`), which
survives the port being exposed again without `tcp` and closes once the port
is removed. Workspace sync (ADR-20261218140941) goes through the CLI, in
`TestSandboxSync` on a session of its own, which `free-plan-journeys` runs daily
on the Hobby fixture: a two-way sync that sends only the changed chunks of a large file, conflicts and
keep-both, merged edits, the bulk-delete stop and `undo`; a Git repository;
a push whose answer is lost, after which the next sync reports no conflict and
overwrites nothing;
`sync -- <program>` with a failing program's exit code and files, its time
limit, and nothing run after a conflict; `--diff`, then `--only` with the
reviewed version, refused once the file changed. `TestSandboxes` has
`sandbox dev`, and a fork's first sync
starting from its source's record, then `transfer` back into the source (dry
run, the source's own edit kept, a conflict that changes nothing), with the
conflict settled by `gregale_transfer_sandbox_files` over hosted MCP. On its own persistent session (ADR-20261122132055) it pauses,
resumes with a file and a running process kept (not `resumed_cold`), and
forks one ephemeral session that holds both. On another it checks implicit
resume: with the session paused its public TCP port refuses connections
without resuming it, and an exec with the token from before the pause resumes
the session, runs, and answers a fresh `X-Gregale-Sandbox-Token`; the TCP
port reaches the session again after. Persist, previews, public TCP ports and
persistent sessions skip when their switches are off (`sandbox_unsupported`,
`sandbox_previews_off`) or the plan has none (`SandboxPersistentMax`,
`SandboxForkMax`, `SandboxTCPPublicPortsMax`). On its own `desktop` preset
session (ADR-20261124075005) it checks the screen size, a PNG screenshot and a
pointer move through `gregale-desktop`, and with previews on, the noVNC page on
6080 and 6081 each with its own token and the view-only token refused on 6080;
it skips when desktops are off (`sandbox_unsupported`) or the plan has none
(`SandboxDesktopEnabled`). Checkpoints and named volumes
(ADR-20261209094558): it checkpoints a running session, deletes the source
and starts two sessions from the checkpoint that each hold its file outside
`/workspace` and its background process. A named volume's writer stores a
version as it closes and a reader mounts it read-only and cannot write it; a
version asked of a running writer reaches a new reader while the first keeps
its pinned one; a volume made `from_version` holds the data once its copy is
stored; a fork of a reader mounts the same version. The same flow runs
through the CLI (`gregale sandbox volume|checkpoint|session`): a second
read-write attach, a checkpoint of the writer and a delete of the written
volume are refused (`sandbox_volume_in_use`, `sandbox_volume_rw_attached`);
`volume publish` stores a version `volume version list` shows; a checkpoint
of a read-only reader carries its version into sessions from both
`checkpoint start` (no token printed) and `session create --checkpoint`; and
`checkpoint delete` and `volume delete` clean up. All skip when switched
off (`sandbox_unsupported`) or the plan has none (`SandboxCheckpointsMax`,
`SandboxNamedVolumesMax`). `TestSandboxImages` (full tier) starts sessions
from public Debian, Ubuntu, Python and Alpine images and checks what differs
from Docker when it breaks: files keep the dates the image gives them, `/tmp`
takes hard links and renames and is writable for the session user, a package
installs, and the image's own program runs. `TestSandboxAdapters` (full tier) drives the
framework adapters, and through them the E2B shims, by running each one's live
smoke program (`make sandbox-adapters-smoke ADAPTERS=<adapter>`) with the
journey's key: `langchain-gregale` and `@gregale/deepagents-sandbox` (Deep
Agents: execute, exit status, write, edit, read, grep, glob, upload and
download in and outside `/workspace`), `openai-agents-gregale` (the Agents
SDK: a manifest file, exec with client envs and as root, workspace persist with
a root-owned file and hydrate, state with neither token nor envs, resume, a
private preview port with and without its token), `@gregale/mastra-sandbox`
(commands, the workspace filesystem, a background process and a private
preview URL), `acp-gregale` and `@gregale/acp-sandbox` (an ACP agent process:
handshake, updates, a 2 MB prompt, a refused file request, stop),
`harbor-gregale` (a Harbor environment from a public image: workdir, env, users,
exit status, a timeout, file modes, an allowlist) and `verifiers-gregale` (a
verifiers RL runtime: users, files, a streamed process, a background server, and
the network closing for the agent and opening for grading). The TypeScript adapters skip without `node`; preview checks skip
when previews are off. The TypeScript Agents SDK client
(`@gregale/agents-sandbox`) is not driven here yet. `TestSandboxBrowserAccess`
(ADR-20261202083459, full tier) drives a browser session over Gregale MCP
(`gregale_create_sandbox`, navigate, snapshot with refs, a JPEG screenshot)
and skips when browsers are off; with extraction switched on
(ADR-20261210083758) it then has `gregale_sandbox_browser_extract` refuse an
integration the account lacks and read the page through an AI integration
whose provider is the shared probe (its stand-in answers the page's title and
heading from the prompt), and skips that part while extraction is off; with an operator's proxy
(`GREGALE_E2E_EGRESS_PROXY_URL`, `GREGALE_E2E_EGRESS_PROXY_IP`, optional
`GREGALE_E2E_IP_ECHO_URL`) it registers it with `gregale sandbox browser
proxies add`, starts a web session through it and sees the proxy's address
from a command and from the browser.

`TestSandboxStaticEgress` (ADR-20261220090000, full tier) lists the published
addresses with `gregale sandbox egress address list`, starts a session with
`gregale sandbox session create --static-egress shared`, reads the setting back,
and sees one of those addresses from inside the session (optional
`GREGALE_E2E_IP_ECHO_URL`), over IPv6 too when the list has IPv6 addresses and
the session has IPv6 (`GREGALE_E2E_IP6_ECHO_URL`). It also has the API refuse static egress on a
session without a network. It skips where the pool is empty or static egress is
off. Not covered: a session on every address of the pool (placement picks the
node) and dedicated addresses, which are not offered.

The `private_app_calls` step of `TestSandboxes` also reads the history of the
calls it made (ADR-20270101075000), from the session and from the app, with the
refusal the app gave before it allowed sandboxes. It skips that part while the
traffic log is off. Not covered: the history of calls between sessions, of
connectors and of apps that connect to a session, and expiry (unit tests cover
them).

`TestSandboxTraffic` (ADR-20261228185458, full tier) gives a web session rules
with `gregale sandbox session network update --report-only`, reaches a host
inside and one outside them, and waits for `gregale sandbox session traffic
list` to mark only the second. It reads `network suggest`, enforces the rules,
sees the second host refused, and finds that refusal with its reason. It skips
while the log is off. Not covered: ports other than 443, UDP and expiry (unit
and kernel tests cover them).

`TestSandboxNames` (ADR-20261224200000 §1, full tier) creates a session by name
with `gregale sandbox session create --name --get-or-create` twice and gets the
same one, has a plain create refuse the taken name, extends it with `session
update --lifetime`, closes it, and gets a new session under the name.

`TestSandboxRequestRules` (ADR-20261224200000 §3) lets a session only GET one
host it holds no credential for, sees another method refused with 403 and plain
HTTP closed, then changes and clears the rules while it runs.
`TestSandboxForwardRule` (§6) sends a session's requests to the shared probe and
checks the signature as the docs say; a service that does not exist gives a
502. Both skip while credential rules are off. Not covered: npm tokens and
model credentials.

`TestSandboxNetworkPolicy` (ADR-20261230143000, full tier) makes a named
network policy with the CLI, starts a session on it, checks what the session
reaches, edits the policy and waits for the running session to lose one host
and gain another. It also checks that a policy in use cannot be deleted. It
skips while named network policies are off.

`TestSandboxPreviewAllowlist` (ADR-20261224140700, full tier) serves a page in
a session, limits its port to every address and gets the page, limits it to an
address nobody has and gets 404 with the right token, exposes the port again
without a list and still gets 404, then clears the list. It also sets, reads
and clears the account's list with `gregale sandbox preview policy`, with
ranges that admit everyone, because the list holds on the sessions other tests
run at the same time. It skips where allowlists are off or the plan has none.
Not covered: a blocked client on a public TCP port and on the account's list
(unit tests cover both).

`TestSandboxBrowserFeatures` (full tier) starts a browser session with a
locale, timezone, viewport, `dialogs: accept` and request rules
(ADR-20261214102716: a header on `/api`, images blocked), serves its own pages
from a small server on the guest's loopback, and drives the HTTP API and CLI:
the page sees `de-DE`, `Europe/Berlin` and the width (ADR-20261204171327,
ADR-20261205144118); the create-time rules hold (no image reached the server,
`/api` carried the header), show on the session read, the rules route (revision
1 applied, hits) and `gregale sandbox browser rule get`; a live PUT mocks `/api`
(the server sees nothing, the page gets the mock) and an empty PUT clears them;
the network read marks the mocked request and the console read has the page's
log line (ADR-20261206083500); select, check, type and click by CSS selector
fill a form (ADR-20261211201414); a `confirm()`, opened by a click on a snapshot ref (no form actions needed), is answered by the policy
(ADR-20261206152828); a pdf action and a full-page screenshot download
(ADR-20261208072512); and `storage_state_export` writes the page's cookie
(ADR-20261206194509). A feature switched off answers its `*_unavailable` code
and its check skips: request rules are left out of the create, form actions
skip their checks.

`TestSandboxBrowserRegressions` (full tier) holds the rc.415 hand-test fixes
(#9079) on an `iphone-15` browser session serving its own pages: a same-origin
iframe's button is in the snapshot and its ref clicks; `tab_open` lists the
new tab with its url; a 100-entry network read past 64 KiB comes back whole; a
viewport screenshot is the whole 393x852 CSS viewport; `gregale sandbox
browser action run ... wait` exits 1 when its text never appears; and
navigating to a closed port fails with `page_load_failed`. Its
`cross_origin_frame` check (ADR-20261128180713 §4) loads a cross-site iframe
(`localhost` inside a `127.0.0.1` page, out of process): its elements are in
the snapshot with `frame` set to its origin, and their refs click and type.
The guest fixes ship with the agent-base image, so an older image fails these
checks.

`TestSandboxBrowserCardDetails` (full tier, ADR-20261128180713 §4) starts a
recorded web session with `allow_payment_frames` whose request rule answers
`example.com` with a page holding Stripe's real card number field, under the
sample key of Stripe's public docs. It types two test numbers in turn, there
and into the page's own field, and submits nothing: screenshots, Playwright
MCP screenshots and the recorded frames show the same dots in Stripe's field
for both numbers while the page's own field differs, the snapshots leave the
number out of Stripe's field, and the page still prints. It needs egress to
`js.stripe.com` and skips where request rules or recordings are not offered.
The guest change ships with the agent-base image, so an older image fails it.

`TestSandboxBrowserTypeSecret` (full tier, ADR-20261202083459 amendment 2)
creates a browser session with a typed credential for `example.com` and has
`type_secret` type it into a login page there. The page's title proves the
value arrived; the create answer, snapshots, network read and Playwright MCP
snapshot never carry it, though the page prints it and sends it in a URL. The
same credential is refused on `example.org` and in a checkbox. Both pages are
request rule mocks. It skips where typed credentials on browser sessions or
request rules are off.

`TestSandboxBrowserRecording` (full tier) starts a browser session with
`record: true` (ADR-20261201081510), loads a few pages it serves on the
guest's loopback, closes the session and waits for the recording to finish:
it has frames and segments, its timeline joins the navigate actions with no
gaps, a segment downloads as gzip, the replay page is HTML, `gregale sandbox
browser recordings get` shows it, and `DELETE …/recording` removes it (then
`browser_recording_not_found`). Where recordings are off or the plan has
none, it skips.

`TestSandboxDesktopRuns` (full tier, ADR-20261215080439) gives a desktop
session goals with `gregale sandbox desktop run`. The model is the shared
probe's Anthropic stand-in playing scripted turns, so it needs no provider key.
`run_answers` types in a terminal and checks what the commands wrote, the
screens the model got back and the usage; `trace_and_grouping` that a turn's
actions ran as one, that its screenshot downloads as a JPEG and that nothing
after a failed call ran; `schema_answer_retried` that an answer off the schema
is asked for once more; `one_active_run_and_cancel` the refused second run
(`sandbox_desktop_run_active`) and a cancel that sticks; `step_limit`
(`sandbox_desktop_run_step_limit`), `unknown_integration_refused` and `list` the
rest. `help_and_hand_back` has a run ask for a person, takes the interactive
live view over VNC, types there, and checks that the run waits until the view
is left and then goes on; each time it sends the account holder's help
notification. `openai_run` does a scripted run through an OpenAI integration
and the Responses API's computer tool; the stand-in checks the history it gets. `one_call_run` starts a run without a
session and checks that the desktop it opened closed with it (`run_ended`). `real_model` runs only with `GREGALE_E2E_DESKTOP_RUN_INTEGRATION`. It
skips where desktops or runs are not offered. It does not cover OpenAI's own answer to these requests
or the account's active-run cap, which
`TestSandboxDesktopRunsActiveCapPerPlan` (`pkg/state/agents`) does.

`TestSandboxBrowserRuns` (full tier, ADR-20261223230500) gives web pages goals
in one call. The model is the shared probe's Anthropic stand-in. `run_signs_in`
signs in to a mocked page with a credential the model knows only by name, and
the page proves by length and sum that the value arrived; no answer carries it.
`session_closed_and_run_readable` checks the `run_ended` close and the trace,
`retry_answers_the_same_run` the Idempotency-Key, `cli_run` `gregale sandbox
browser run` on a public page, and `cancel_closes_the_session` a cancel. It
skips where browser runs are not offered. It does not cover the screenshots
view, a person's help or a real model, which `TestMetalBrowserRun` does.

`TestSandboxBrowserRecipes` (full tier, ADR-20261226090000 and
ADR-20261226110000) saves a run on a mocked price page as a recipe and repeats
it with other inputs: every step runs and the model is called once, for the
answer. When the page's button has another name, the model takes over at that
step, and its run is saved over the recipe. A batch answers for three inputs, a
second batch is cancelled, and a schedule due in two minutes runs the recipe
with no model call. A recipe that signs in keeps the login's name only: a
repeat without that login is refused, and one with another value types that
value. The model is the shared probe's stand-in. It skips where recipes,
batches or schedules are not offered. It does not cover signed requests or a
real model; `TestMetalBrowserRecipes` checks a
signature inside a VM.

`TestSandboxBrowserRunSites` (full tier) measures how often a real model
finishes ten known errands on public practice sites (search, tables, forms,
dialogs, sign-in, a checkout up to the order) and logs the steps and tokens of
each. It runs only with `GREGALE_E2E_BROWSER_RUN_INTEGRATION`, and fails below
8 of 10. `GREGALE_E2E_BROWSER_RUN_TASKS=hard` runs 20 longer errands instead
(several pages, lists that load as they scroll, frames, windows, shadow DOM,
dragging, carts) and fails below 16. A run that asks for a person counts as a
miss.

`TestSandboxEvents` (full tier, ADR-20261210083328) deploys
`testdata/sandbox-event-worker`, a function subscribed to `gregale.sandboxes`
(`sandbox.ready`, `sandbox.ended`), points an account webhook receiver
(`sandbox.ended`, CloudEvents format) at the same function, opens and closes a
labelled session, and checks the function's log for `sandbox.ready` and
`sandbox.ended` from the bus and `sandbox.ended` as a signed webhook, each
carrying the session's label, and that the webhook payload's `event_id`
equals the bus event's `id` (ADR-20261210083328 amendment 1). It skips where
events, account webhooks or sessions are not offered.

`TestSandboxTools` (full tier, ADR-20261218142233) checks that `gregale sandbox
tool list` follows the account's capability view, then writes a small program
into a session, publishes the session (`gregale sandbox tool publish`, one
example) and closes it. It calls the version over the CLI: the result is right
and lacks the session's `/tmp` (disk only), the same `--key` answers with the
first call, a failing command is `tool_error` with its exit code, an input the
schema refuses is `sandbox_tool_input_invalid`, and a file the command leaves
downloads as an archive. An agent key lists the tool under its own name on
`/mcp` (toolset `sandbox-tools`) and calls it. With a second account
(`GREGALE_E2E_OTHER_TOKEN`) it grants the tool, calls it there as `OWNER.NAME`
for the version's price, sees one charge on the owner's open statement and none
for a failed call, and a call after the revoke is refused. An agent also
publishes a tool over MCP, calls it and deletes it with
`gregale_delete_sandbox_tool`: unconfirmed it deletes nothing, confirmed the
tool is gone or a person is asked. Then the journey deletes the first tool. It skips where the capability is hidden or the plan has none
(`SandboxToolsMax`). `free-plan-journeys` runs it daily on the Hobby fixture
and requires every step to pass but the second account's, which skips there.

`TestSandboxJobs` (full tier, ADR-20261206154100) runs multi-step sandbox
jobs from a version 1 definition (`gregale sandbox job run --file`):
`steps_outputs_cache_miss` (two steps share the source, the cache is a saved
miss and `outputs.read` is `true`), `cache_hit` (a new sandbox restores the
marker from the cache) and `fifo_queue_and_cancel_waiting` (three jobs in one
`queue` group: the second waits at position 1 and ends `released` after the
first, the third is cancelled while waiting with reason `cancelled`) and
`secret_reference` (`gregale sandbox job secret set` in a non-production
environment of a project the step deploys; a job checks the value by its digest
and its receipt names the reference at version 1; a key without
`secrets:read` gets `insufficient_scope`; after `revoke` a new job gets
`sandbox_job_secret_unavailable`) and `pipeline` (two saved definitions
bound to the shared probe app, a stored workflow `build` → `verify`:
`POST /v1/sandbox-pipelines/check` plans both stages, the run succeeds, build
saves `dist` and `outputs.files`, verify starts from `dist`, reads
`.gregale-inputs.json` and returns `verified`; deleting a definition the
workflow names is `sandbox_job_definition_in_use`, and after the workflow is
deleted both definitions delete and read 404) and `template` (publishes a
one-layer sandbox template, runs a job with `template`, reads the template's
file through `outputs.marker` and checks `template` and `template_build_id`,
then deletes the template) and `saved_definition` (`gregale sandbox job
definition set`, `run --snapshot` and `delete`). It skips where jobs, steps,
queueing, job secrets, pipelines or job templates are not offered
(`sandbox_unsupported`).
`free-plan-journeys` runs it daily on the Hobby fixture and requires every step
to pass.

`TestSandboxJobPullRequests` (full tier, ADR-20261223224611) opens a pull
request in the fixture repository with two saved definitions triggered on it
and reads their GitHub Checks: one ends `success`, one `failure`, and a second
push gets its own two Checks. It passed on production on 2026-12-26 (rc.423). It
skips while the feature is switched off (`FAAS_SANDBOX_JOB_PULL_REQUESTS`).
`TestSandboxJobTriggers` (full tier, same fixture and switch) covers the other
events: `push`, `matrix` (two jobs, one set up to fail), `schedule` (a slot two
minutes away) and `pipeline_on_pull_request` (two stages, one Check; the second
reads the event, which needs the release after rc.425), and `secrets` (a job and
the last stage of a pipeline get a stored secret on a push; needs
`FAAS_SANDBOX_JOB_TRIGGER_SECRETS`). Re-run and a
fork were checked by hand on 2026-12-26: Re-run needs GitHub's own button, and a
fork needs a second account.

`TestSandboxJobOptions` (full tier, same fixture and switch) covers what depends on
GitHub's own answers: `imported_job` (a job converted from a GitHub Actions
workflow, with a step output and conditions, on a push and a pull request),
`merge_result`, `merge_conflict` and `paths` (one job that the changed files
start and one that they do not). `paths` needs the release after rc.425: before
it, path filters ran every job.

`TestSandboxFreePlan` (full tier, Free account only, ADR-20261222150000) checks
what Free gets of sandboxes: `plain_session` (an ephemeral session starts, runs
a command and closes), `paid_features_refused` (persistent, browser, Docker,
`web` network and template sessions each get 403 `agent_limit` naming the limit)
and `jobs_refused` (a sandbox job from a local directory or a repository gets
`sandbox_unsupported` with a plans link, because Free stores no job source).
`free-plan-journeys` runs it daily on the Free fixture and requires every step
to pass.

Application Auth (ADR-1190) is dark-launched, so it is not a GA row either.
`TestApplicationAuth` runs when the account's `gregale feature list` does not
report `application-auth` hidden (the `application_auth` platform flag), and
skips otherwise. It creates a managed database and an Auth app, then checks
the ES256-only JWKS, the 8-character and leaked-password defaults, sign-up,
the hold after 10 wrong passwords, and a `users:read` admin key that reads
users but cannot sign one out. Parking and wake, row-level security through
the Data API, bans and import stay with `make auth-staging-canary`.

Redis-compatible caches (ADR-20261116192126, row 174) are a beta behind the
`managed-redis` capability (ADR-20261208222405), so they are not a GA row either. `TestManagedRedis`
runs when the account's capabilities do not report `managed-redis` hidden, and
skips otherwise. It creates a 64 MB cache, binds it to a probe app
(`testdata/redis-probe`, which speaks RESP to `REDIS_URL`), writes through the
app's public URL, reads through `redis connect --read-only` (a write there
answers `NOPERM`), and checks the data is kept across the cache parking and
waking, `redis restart`, and `redis resize` to 96 MB (the replication handoff).
Last, `redis export` writes an RDB file, and `redis import --replace` brings
back exactly that data. The cache counts in its own pool, not the plan's app
slots, so the journey takes one app slot (for the probe app). It passed 8/8 on
production on v0.1.18-rc.401 (2026-12-09), the evidence for the beta flip
(ADR-20261208222405).
Many back-to-back handoffs under write load stay with the metal soak
`TestManagedRedisHandoffSoakMetal` (`FAAS_E2E_REDIS_SOAK=1`).

Keyless bucket bindings (ADR-20261208152756) are a preview behind the
`object-storage-keyless-bindings` capability, so they are not a GA row either.
`TestKeylessBucketBinding` skips while `add bucket --keyless` answers
`object_storage_keyless_unavailable`. It deploys `testdata/keyless-bucket`, an
app whose `@aws-sdk/client-s3` client sets only path-style addressing, binds a
bucket with `gregale add bucket --keyless` (no access key in the result, AWS
SDK defaults set), checks no stored key reaches the app, writes and reads an
object through the SDK's own default credential chain with a `GRGW` workload
credential, and checks that revoking the binding stops the app's access.
It then binds the bucket again with a stored key, checks that
`app binding object-storage audit` lists that binding, switches it with
`convert --all --yes --wait`, and checks that the app reads and writes with a
`GRGW` credential and no key in its environment, and that audit lists nothing
(ADR-20261210085843).

Versioned buckets (ADR-20261220081023) are preview, like versioning, so they
are not a GA row. `TestVersionedBucket` skips while `add bucket --versioning`
answers `object_storage_versioning_unavailable`, which production does until
its region gets versioned storage. It creates a bucket with `--versioning`,
checks that `bucket versioning status` reads `Enabled` and settled from the
start and that `bucket versioning suspend` answers
`object_storage_versioning_permanent`, overwrites one key through the AWS SDK
and lists two distinct version IDs, reads the older version, then deletes
every version and the bucket.

`TestKeylessBucketClone` is the beta gate's clone step (ADR-20261208152756
amendment 1). It deploys the same app as a one-service project, binds a bucket
keyless in production, and makes a full environment clone
(`env create --full --wait`). It then checks that the clone's workload sees a
keyless binding with no stored key and reads and writes its own bucket with a
`GRGW` credential, and that `audit` lists no stored-key binding. It skips while
full environment clones are not admitted on the target (ADR-590), or keyless
bindings are not released to the account. The bucket is created with
`--versioning`, because a full clone refuses an unversioned one
(`object_versioning_required`). It is a GA check, not a beta gate step
(ADR-20261210085843 amendment 3); `TestPGFullCloneCopiesKeylessBindingKeyless`
covers the copy against Postgres. It needs a release with the bucket copy proof
(ADR-20261103160000 amendment 2026-12-30).

`TestFullEnvironmentClone` (full tier) is the beta gate for full environment
clones. Production holds two services: one with a managed database and a
secret, one with a versioned keyless bucket. After `env create --full --wait`
it checks that the receipt names every kind of resource (`full_clone`), that
both services answer at their own addresses with the secret
(`clone_has_its_own_services`), that rows and objects are copies a write on
either side does not cross (`rows_are_a_copy`, `objects_are_a_copy`), and that
deleting the clone leaves production's data (`delete_clone_keeps_production`).
It needs two databases, so it skips on Hobby. Not covered: crons, event
subscriptions and stored workflows copied paused (apid tests), refused sources,
company projects.
gregale.yaml `keyless: true`, staging bindings and the 30-minute credential
expiry are not run either.

Verification contracts (ADR-20261122220000, row 177) are a preview behind the
`verification-contracts` capability, so they are not a GA row either.
`TestVerificationContracts` runs when the account's capabilities do not report
`verification-contracts` hidden, and skips otherwise. It deploys the probe app
with a `gregale.verify.yaml` whose checks pass, one sending an app secret in a
header (`${secret:E2E_VERIFY_TOKEN}`, checked by its SHA-256) and one POST
that production skips; then a release whose required check fails, which is
refused while v1 keeps serving; then a release whose header names an unset
secret, refused with `verify_secret_missing`. MCP and SQL checks, GitHub
pushes and PR previews stay with the package tests.

| # | GA capability | Journeys and steps | Not covered |
|---|---|---|---|
| 1 | Apps: create, update, rename, delete, restore | `TestAppSettingsAndRename` (update, rename), `TestDeleteAndRestore`, every `deployProbe`; `TestAppNameTakenByAnotherAccount` (a deploy under another account's name gets the same `<name>-<suffix>` app twice with a notice; rename onto it answers `app_rename_failed`; needs `GREGALE_E2E_OTHER_TOKEN`), `TestAppNameBlocked` (a blocklisted name: suffixed app, "not available" notice, rename answers `app_name_unavailable`; needs `GREGALE_E2E_BLOCKED_NAME`) | suffixed names for dashboard, MCP and project deploys (only the CLI deploy suffixes) |
| 2 | Source deploys: local tree, tarball, Dockerfile, resumable uploads | `deployProbe` (local tree), `TestDeploySourceFiles` (offline payload JSON/text, ignore reasons and no API calls), `TestDockerfileTarballAndSecretReload` (tarball + Dockerfile), `TestPythonSourceDeploys` (Python requirements.txt and `uv run` apps on the shared Python runner base), `TestJSFrameworkSourceDeploys` (ADR-20261124160000: a Next.js 16 app (standalone tree when its full `/app` is over the plan's app layer cap) with `/_next/static` and `public` files, a Bun app on mise's Bun on the shared Node runtime, and pnpm and yarn apps whose start script runs on the runner base's Node (ADR-20261125170000); each parks and wakes) | resumable upload resume after an interrupted upload |
| 3 | Builds in builder microVMs, build logs, cache | every source deploy (cache hits reported), `TestBuildsAndProvenance` (list, status, provenance, SBOM, build log) | — |
| 4 | Container image deploys, image preflight | `TestImageRegistryAndDeployTokens/image_deploy`, `TestImagePreflight` | image-published deployments (`registry published`) need a project workload (preview) |
| 5 | GitHub: install, push-to-deploy, Checks status | `TestGitHubDeploys` (bind, push_to_deploy, checks_status) | App installation itself (done once for the fixture); push-to-deploy is a known failure (no deployment on push, 2026-10-27; an app bind had no project for the push to find, fixed by ADR-20261101160300 and known until released) |
| 9 | Starter templates | `TestTemplateDeploys`: the 11 templates that need no backing service | templates needing Postgres, object storage, AI keys, Upstash (cron-worker), event subscriptions (event-worker), queues (queue-worker) or MCP hosting |
| 11 | `gregale.yaml` deploy overrides | `TestDeployOverrides` (port, start, health path) | — |
| 13 | Per-app deploy tokens | `TestImageRegistryAndDeployTokens` (API: list, mint, deploy through the API and the CLI, token reaches nothing else, revoke, revoked token refused) | `gregale app deploy-token` (added in #5794): the suite runs the released CLI, so it mints through the API until a CLI release carries the command; `gregale deploy` with a deploy token is a known failure (insufficient_scope) |
| 15 | Private registry credentials | `TestImageRegistryAndDeployTokens/registry_credentials` | pulling a real private image |
| 16 | Stateless-contract checks and source review | `TestGitHubDeploys/source_review` | stateless advisories |
| 19 | Projects: multi-app apply, submissions, project previews | `TestMultiServiceProject` (`deploy_project`: a Compose repository as one project; `project_lists_services`); `TestDeclaredServiceAccess` (`x-gregale-access: public`: the plan names the public service, it answers without an API key, an undeclared sibling keeps the key, and removing the declaration needs the key again; gate checks skip on Free); `TestSDKReviewedProject` (built Node SDK: preview API/worker/PostgreSQL, hard process exit after acceptance, source-free receipt resume and public API read; requires `GREGALE_E2E_NODE_SDK` and a token); `TestComposeLocalImages` (`deploy --local-images`: services built by local Docker deploy without a registry, and a redeploy reuses the previous images' layers; skips without local Docker or where local image deploys are off); `TestProjectAddApp` (ADR-20261223170000: `publish_first_release` starts releases from the running deployment, which keeps its version and variables, or publishes through the API while `project_release_start_enabled` is off; ADR-20261219113705: a standalone app added to a project that has published a release keeps its URL and its own deployments, wakes, is left alone by an atomic deploy that does not name it, is copied by a full clone, and joins with the atomic deploy that names it; skips while `project_add_app_managed_enabled` is off on the target) | `--only`/`--exclude`, renames |
| 24 | Rollback to a named revision | `TestReleaseAndRollback` (checked rollback) | — |
| 27 | Pull-request previews | `TestGitHubDeploys`: `pull_request_preview` (preview serves the PR, production unchanged), `preview_created_on_pr_open`, `preview_removed_on_pr_close` (the close is recorded with its 24h grace), `preview_destroy` | automatic creation on PR open and the recorded close are known failures until #5862 is released (the App webhook URL and secret were wrong until 2026-10-29, and githubd rejected real pull_request payloads); the lifecycle falls back to `preview create` and `preview destroy` |
| 38 | Scale to zero | `TestScaleToZero`, `TestGuestGuarantees` (burst wake, wake latency) | — |
| 39 | Browser wake page | `TestBrowserWakePage` (shown when a wake exceeds 1.5 s; never for fetch) | forcing a wake slower than 1.5 s |
| 40 | Firecracker isolation | `TestGuestGuarantees` (egress denylist, refused attempts listed by `app network blocked` with their reason, RNG and clock after restore) | jailer/cgroup internals (metal tests) |
| 41 | Function runtimes | `TestTemplateDeploys` (Node 22/24, Python 3.12/3.13, Go, Rust); `TestFunctionSnapshotHooks` (Node `init`, `beforeSnapshot`, `afterRestore` in code, ADR-20261110190000: `init_before_serving`, `hooks_around_restore`); `TestFunctionCalls` (two-function project, ADR-20261111150000: `deploy_project`, `callables_set`, `call_returns_output`, `bad_input_refused` (422 `function_input_invalid`), `send_enqueues_invocation` (202 then the invocation completes), `map_returns_every_result` (ADR-20261225120000: six inputs, one failing its schema)); `TestFunctionBatching` (Python `batched` handler, ADR-20261225210000: `concurrent_requests_share_a_call`, `failed_item_fails_alone`); `TestFunctionImage` (system packages and a build command declared in a Node 24 and a Python 3.13 handler, ADR-20261225170000: `deploy_project`, `node_runs_the_package`, `python_runs_the_package`) | alpine Go variant; Python snapshot hooks; a failing `init` (`function_init_failed`); typed calls through the published SDK clients and `gregale function types` output |
| 42 | Manual park / wake, prewarm | `TestScaleToZero` (park, wake --wait) | prewarm (no CLI command) |
| 43 | Autoscaling and min instances | `TestScaleToZero/min_instances`, `TestResourcesAndAutoscaling` (target RPS/CPU, max instances), `TestRecoverableScaling` (guarded CLI writes, recovery after a later revision, stale refusal, public probe), `TestSpareInstances` (Pro and Scale: `--spare-instances 1` keeps a second instance under light traffic, a quiet app still parks) | scheduled scaling; scale-out under load |
| 44 | Service wake-ahead | `TestMultiServiceProject/wake_ahead_on_by_default` | that a caller's cold wake restores its dependencies (not observable from outside) |
| 46 | Instances: list, restart | `TestScaleToZero` (ps, fresh restart) | — |
| 47 | Health probes and auto-restart | `TestHealthGate`, `TestDeployOverrides` (health path) | liveness restarts, restart policy, stop signal |
| 49 | Resource sizing | `TestResourcesAndAutoscaling` (RAM, CPU, effective limits), `TestRecoverableScaling` (durable scaling receipts) | scratch disk, disk I/O profile, workload classes |
| 60 | Env vars | `TestEnvLifecycle` (push, deliver, pull preview with local content preserved, key-only pull, diff, history, rollback), `TestEnvPullPreview` (built CLI with isolated metadata API: preview/apply parity, CRLF and no-op identity), `TestSecrets/env_history`, `TestEnvExec` (`env exec` on a per-run non-production scope of the shared probe: `production_refused_by_cli` (refused before a code is asked for), `set_values`, `code_required` without a terminal; with `GREGALE_E2E_TOTP_SECRET`: `wrong_code_refused`, `exec_runs` (sealed and plain values reach the child process; never reuses a 30-second code window), `production_refused_by_apid` (raw API call with a valid code)), `TestMultiServiceProject/environment_env_set`, `environment_env_history` and `environment_env_unset` (`environment env` key by key: sealed by default, `--plain`, one kind per key, list and history never show a sealed value, history lists the plain key added then removed) | environment clone (preview projects); `env exec` without the test account's authenticator secret; the browser-session step-up path of `env exec`; the hourly open limit |
| 61 | Secrets | `TestSecrets`, `TestDockerfileTarballAndSecretReload` (hot reload without restart, ACK, revocation), `TestSecretGroups` (account secret group: `create_and_link` to an app, `first_value_delivered`, `rotate_restart` (receipt names the app, new value delivered), `history_hides_values`, `undo_restores_previous` (`rotate --undo --restart`)) | secret references (project environments) |
| 63 | Custom domains with managed TLS | `TestCustomDomainBinding` (add, pending, records, remove) | DNS verification, TLS issuance, serving (no test DNS zone). On 2026-10-27 production refused `domains add` ("not available on this Gregale installation"), so the step is a known failure |
| 64 | Streaming, SSE, WebSockets, gRPC | `TestServeAndObserve/server_sent_events`, `TestWebSockets` | gRPC |
| 65 | Internal services (call apps by name) | `TestMultiServiceProject`: `api_has_no_public_url`, `call_by_internal_name` (`<service>.internal`), `call_over_private_https` (`https://<service>.internal`), `parked_service_wakes_on_call` | raw TCP services; the HTTPS step skips where the installation has not enabled private service HTTPS, as on production on 2026-10-29 |
| 66 | Service bindings, verification and probes | `TestMultiServiceProject`: `call_by_injected_url` (`GREGALE_SERVICE_<NAME>_URL` from `depends_on`), `explain_authorization` (`gregale app binding service explain`), `declared_policy_allows_the_declared_call`, `declared_policy_refuses_an_undeclared_call`, `allowlist_refuses_other_callers` | call scopes, `gregale bindings verify`, project previews (need a multi-service GitHub fixture) |
| 77 | App access control | `TestMaintenanceAndAccess` (require-authn, basic auth, IP allowlist) | public bearer auth |
| 92 | Crons, fire-now | `TestCronDelivery`: `manual_run` (followed to `succeeded`), `scheduled_fire`, `trigger_inventory` (refuses `--kind cron`); `TestCronFrequencyLimit` (a five-minute cron is refused with 402 `plan_cron_too_frequent` on Free and created on every other plan) | command crons (preview); Free's one-cron account limit and the downgrade pause of a too-frequent cron |
| 109 | Managed Postgres: create, bind, rotate, resize, idle wake, point-in-time restore, delete, recover, purge | `TestManagedPostgres`: `postgres_available` (provisioning open, region, database limit), `create_database`, `deploy_app` (`testdata/postgres-probe`, a dependency-free PostgreSQL client), `attach_database` (binding ready, fresh restart), `binding_verify`, `write_and_read` (rows through the delivered URL), `credential_rotation` (rotate --wait, fresh restart, rows still read), `resize` (to burstable on Pro and Scale, rows survive), `idle_wake` (6 min idle, then the first read's app-plus-database wake time as `postgres_idle_wake_read_s`), `restore_point_in_time` (a point between two writes, read through a second binding; on a one-database plan the copy holds the restore slot), `purge_restored`, `scheduled_delete` (undo window about 7 days, name stays taken), `recover` (rows back), `purge`; `TestManagedPostgresRollbackRestore` (#6146 PG-03, skipped while the preview `database-rollbacks` or `release-commands` is hidden, or with fewer than 10 free database slots): `create_database`, `deploy_app`, `attach_database` (`DATABASE_URL` and a `migration` binding), `release_v1` (a release command creates the table, then a row), `bad_release_v2` (a release command deletes every row; a later write), `rollback_restores_database` (`rollback --restore-databases` to v1: the row is back on the copy; `postgres_rollback_restore_s` from the rollback to the first read, `postgres_rollback_unavailable_s` from the fence), `restored_copy` (restore point recorded, no restore slot), `original_keeps_later_writes`, `undone_release_refused`; `TestManagedPostgresRollbackCancelled` (same setup and skips): `cancel_switch` (`rollback --restore-databases --no-wait`, then `rollback status --cancel --wait` ends `cancelled`; skips if the switch reached `switching` first), `current_release_keeps_serving` (v2 on the original database, the later write there), `restored_copy_kept`; `TestManagedPostgresRestoreSwitch` (same skips): `create_database`, `deploy_app`, `writes` (two good rows, a bad one 20 s later), `restore_switch` (`postgres restore --point-in-time --switch` to 1 s after the last good commit: both good rows on the copy, not the bad one; `postgres_restore_switch_s` from the command to the first read, `postgres_restore_switch_unavailable_s` from the fence), `source_keeps_every_write`, `restored_copy` | compute policy (beta), organization databases (beta), `gregale.yaml` databases and `add postgres`, the pooler's transaction-mode limits, compute and storage caps (would need a month's usage), read-only access, an interrupted database switch |
| 109 | Custom Postgres roles (beta) | `TestPostgresCustomRoles` (full tier; skips while `postgres-custom-roles` or `release-commands` is hidden): `postgres_available`, `create_database`, `declare_roles` (`journey_user`, then `journey_admin` with `--bypass-rls --member-of journey_user --default-for read_write`; both `ready`), `deploy_app` (`testdata/postgres-probe`), `attach_database`, `migrate` (a release command on a `migration` binding creates an RLS table, its policy for `journey_user`, two rows and a function, and grants the table), `default_role` (the `read_write` login starts as `journey_admin`: both rows, the owner's function runs), `set_role` (`SET LOCAL ROLE journey_user`: only alice's row), `restored_copy_keeps_roles` (a restored copy settles both declarations), `switch_keeps_roles` (`restore --switch` moves the app, with its `migration` binding, to a copy; both roles still read as before; skips while `database-rollbacks` is hidden, on a one-database plan, and when no database frees up within 10 minutes), `delete_roles` (both dropped), `purge` | the Free plan refusal, the 16-role limit, `BYPASSRLS` refused with Data API or Auth, `grant`/`revoke`, read-only and session logins |
| 118 | Logs, tail, archive | `TestServeAndObserve` (runtime/HTTP logs and a structured deployment explanation), `TestLogExplanationSnapshot` (built CLI, isolated metadata/log API: bounded JSON and partial EOF), `TestTailAnalyticsAndMetrics/tail`, `TestLogArchive` | HTTP request logs while the production debugger (ADR-127) is not released for the account: the step skips on the CLI's explanation |
| 121 | Metrics, request analytics | `TestServeAndObserve/metrics`, `TestTailAnalyticsAndMetrics`, `TestRequestAnalyticsCountsExactly` (exact count of tagged requests; p50/p95/p99 between the app delay and client latency; status filter, status classes, 5-minute series, previous-period comparison, and a quiet window that reads complete) | service metrics |
| 136 | Wake timeline | `TestWakeTimelineAndCosts/wake_timeline` | — |
| 138 | Audit log | `TestAccountAndKeys/audit_log_records_key` | — |
| 140 | Per-app costs | `TestWakeTimelineAndCosts/app_costs` | cost trend |
| 141 | Public status page and incidents | `TestPublicSurface` (status API, page, incidents API) | — |
| 142 | Signup, login, MFA, reset, verification, CLI login, account self-service | the CLI login every journey uses; `TestAccountAndKeys/account_security_surface` (display name, sign-in providers, browser sessions, verification status), `TestAccountAndKeys/email_verify_link` (`account email verify LINK` reaches the confirm route; a link without a host is refused locally) | signup, password and magic-link login, MFA, reset, spending a real verification link (CLI or browser), email change, unlinking a provider, leaving an org (no disposable accounts or inboxes) |
| 143 | Customer notification emails | — | all (no test inbox) |
| 144 | API keys with scopes | `TestAccountAndKeys` | — |
| 151 | Plans, usage, invoices, overage cap, costs, forecast, egress overage election, checkout and subscription changes | `TestBillingAndUsage` (read-only views); `TestEgressOverageElection` (read, toggle and restore the election); `TestBillingCheckout` (Free fixture account: hosted checkout hand-off, nothing changes before payment, cancel refused without a subscription; with `GREGALE_E2E_BILLING_CHECKOUT_WAIT` a person pays and the webhooks move the plan to Hobby and invoice the order); `TestBillingSubscription` (paid fixture account: status, invoice periods, card or portal, spend cap set and restored, cancel and keep, scheduled downgrade and undo) | the payment journeys need live billing and fixture tokens, so they skip while a target's billing is off; upgrading a paid subscription (prorated charge), dunning, FOCUS export |
| 152 | Budgets (monitored; strict budgets stay beta) | `TestBudgets`: `preview`, `create` (monitored notify, active, not enforcing), `list`, `get`, `update` (revision 2), `history`, `channels` (read, clear), `delete` | threshold and projected-overrun alerts (thresholds set above the account's spend: no test inbox), channel delivery, preview stops, organization budgets, strict budgets (beta) |
| 153 | GDPR export, account deletion and restore, DPA | `TestAccountExportAndDPA` (export, status, DPA) | deletion and restore (no disposable accounts) |
| 156 | `gregale` CLI | every journey, `TestCLITools` (version, context, doctor, completion, man, help), `TestJSONHelpIsolatedCLI` (offline command discovery, compatibility paths and structured errors), `TestJobWaitRecoveryResumesSameRun` (structured wait errors and exact-run inspection/resumption), `TestJobImageWaitRecoveryIsReadOnly` (image preparation recovery never submits a run), `TestWorkflowWaitRecoveryResumesSameRun` (exact-run read-only recovery after wait/run/resume/retry), `TestAppHealthWaitRecoveryReadOnly` (same-scope health reads after timeout, refusal and interruption), `TestErrorRequestIDLiveAPI` (correlation on read-only API errors), `TestErrorRequestIDIsolatedAPI` (built CLI: text/JSON errors, invalid IDs and proxy bodies), `TestHTTPTimeoutLiveAPI` (read-only API with explicit request budget), `TestHTTPTimeoutIsolatedAPI` (built CLI: body deadline, invalid duration, unchanged stdout, invocation isolation), `TestHTTPReadRetriesLiveAPI` (read-only retry policy), `TestHTTPReadRetriesIsolatedAPI` (built CLI: transient recovery, attempt diagnostics, budget and stdout), `TestHTTPDebugLiveAPI` (read-only API diagnostics), `TestHTTPDebugIsolatedAPI` (built CLI: success/error captures, unchanged stdout, credential redaction), `TestJobLogReconnectIsolatedAPI` (disconnect, overlap, retention and attempt changes), `TestJobLogReconnectInterrupt` (SIGINT closes the stream, exit 130), `TestJobLogFollowLiveAPI` (read-only existing successful task) | interactive `start` and `menu`; live Job-log check skips if no successful retained task is available |
| 157 | Web dashboard | — | all (dashboard journeys not enabled) |
| 159 | Public OpenAPI spec and capabilities endpoint | `TestPublicSurface/openapi_spec`, `TestAccountAndKeys/capabilities` | — |
| 161 | Docs site and trust pages | `TestDocsPages` (every route not marked `unpublished` in `docs/customer-pages.json`), `TestPublicSurface/security_txt` | pages of preview and internal capabilities, which are deliberately unpublished |

`TestListExportProgressIsolatedCLI` extends row 156: live stderr events while
output is private, publication/receipt agreement, API correlation, deadline and
signal stopping events, and absence of user inputs in progress metadata.

`TestListOverallTimeoutIsolatedCLI` extends row 156: a shared budget cancels
blocked list bodies, preserves partial-stream diagnostics, leaves exports
unpublished, and keeps signal cancellation at exit 130 with a timeout selected.

`TestJSONHelpFlagRulesIsolatedCLI` extends row 156: discovers dependency
rules offline, follows structured help after rejection before login, satisfies
the declared requirements, and checks disabled streaming reaches authentication.

`TestJSONHelpOutputIsolatedCLI` extends row 156: offline format discovery
selects parsers for both list commands, buffered/stream/file output, empty
inventories, completion integrity and partial API-error Problems.

`TestListFileExportIsolatedCLI` extends row 156: private list exports become
visible only after completion, preserve racing files, retain API correlation,
and cancel live HTTP reads on SIGINT without publishing a partial destination.

`TestListStreamingIsolatedCLI` extends row 156: early invocation rows, partial
API failures with progress/correlation, and SIGINT cancelling the active read.

`TestExportVerificationIsolatedCLI` extends row 156: saved build/invocation
export receipts are verified offline by a built CLI; tampered files and malformed
inputs fail without extra API requests or content leakage.

`TestExportDiffIsolatedCLI` extends row 156: offline keyed inventory comparison,
exact numeric changes, deterministic reports, opt-in CI failure and malformed
input refusal without API access or row-body leakage.

45 of the 47 GA rows have at least one journey; 143 and 157 need a test
inbox and a browser. The "Not covered" column lists the remaining gaps.

`TestJSONInputLocationsIsolatedCLI` extends row 156: malformed file input
returns a typed source/line/column, then returned offline help is followed,
with zero API requests and no invocation submission.

`TestCLIArgumentCountsIsolatedCLI` extends row 156: missing invocation IDs and
extra flag-only positionals expose counts and offline help without API requests.

`TestCLICommandCorrectionsIsolatedCLI` extends row 156: misspelled invocation
commands and help topics return canonical argument arrays; following help makes
zero requests and never replays the failed invocation.

`TestCLIFlagCorrectionsIsolatedCLI` extends row 156: a misspelled deploy flag
returns structured advice, and its help argument array discovers the suggested
flag from another directory, with zero requests and no deployment submission.

`TestJSONHelpGlobalFlagsIsolatedCLI` extends row 156: it discovers global
connection/automation options without API requests, then constructs and runs a
profile-scoped, read-only invocation list from another working directory.

`invoke --async --wait` is covered by `TestInvokeAsyncWaitLiveAPI` (one
health request through the durable queue, compared with its stored record) and
`TestInvokeAsyncWaitIsolatedAPI` / `TestInvokeAsyncWaitInterrupt` (terminal
results, timeout and Ctrl-C recovery, exactly one submission and no remote
cancellation). The live check requires a plan that permits async invocation.

## GA candidates

Rows not yet GA whose journeys exist ahead of a promotion, so the
evidence is in place before the tier changes. A step whose capability is
hidden for the account (`gregale capabilities`) skips, so the evidence
needs the capability released to the test account first; on 2026-10-29
custom metric history, SLOs and synthetic checks were hidden for it.

| # | Capability (tier today) | Journeys and steps | Not covered |
|---|---|---|---|
| 1 | Resource labels and selectors on apps, crons, jobs and managed databases (preview; inventory row 1 carries them) | `TestResourceLabels`: `manifest_labels_applied` (a `gregale.yaml` `labels` map applied on deploy), `set` (`app label set`, labels in the app view), `unset` (twice: idempotent), `limit_refused` (past 32 labels: `label_limit_exceeded`, nothing written), `app_list_selector` (`=`, `in`, `notin`, `!key`), `api_selector` (`GET /v1/apps?selector=` filters on the server; an invalid selector is a 400 `invalid_label_selector`), `app_wait_selector` (`app wait -l` to Ready; exit 4 when nothing matches), `domain_list_selector`, `cron_labels` (set, `cron list -l`), `job_labels` (set, unset, list, `job list -l`). Every selector carries the run's own `e2ej-run` label. It skips while `resource-labels` is hidden for the account | managed database labels (a database holds the account's only database slot on most plans), the Kubernetes importer's labels, domain selection with a real custom domain (no test DNS zone), the dashboard's labels column and selector box, the MCP server's `selector` |
| 25 | Progressive rollouts: canary ladder, traffic split, automatic rollback on 5xx (beta) | `TestTrafficSplitAndRollback`: `stage_v2_without_traffic` (`deploy --no-traffic` on a parked app), `production_wakes_v1_while_staged`, `staged_preview_serves_v2`, `split_50_50` (`release traffic set`, both weights in `release traffic status`), `split_serves_both`, `version_key_keeps_one_revision` (`Gregale-Version-Key`), `promote_refuses_changed_serving` (`--if-serving` while split: `traffic_serving_changed`), `promote_v2`, `rollback_on_5xx` (`--rollback-on-5xx` under the `immediate` release policy: a v3 answering 5xx rolls back to v2; skips below Pro); the default safe ladder in `TestSafeReleaseZeroDowntime` | `fast` and custom ladders, a gate holding or aborting a canary, `canary advance`, scheduled promotion (`--at`), version-affinity cookies |
| 192 | Visual checks of releases (preview, ADR-20261229210000) | `TestVisualCheck`: `turns_on`, `first_check_finishes`, `changed_page_waits`, `accepted_release_goes_on` | pictures of a page taller than one screen, a page that moves by itself (unit tests) |
| 189 | Migration check (preview, ADR-20261227090000) | `TestMigrationCheck`: `first_release_has_no_risks`, `new_migration_is_reported`, `blocked_deploy_leaves_the_release_serving`, `accepted_deploy_goes_on` | table locks and rebuilds (unit tests) |
| 186 | Release notes (preview, ADR-20261225190000) | `TestReleaseNotes`: `first_release_has_nothing_before_it`, `second_release_lists_its_changes`, `the_next_release_is_announced_once`, `no_summary_without_commits` | commits and pull requests of a release deployed from GitHub, a written AI summary, and the Slack and email messages (unit tests) |
| 187 | Release report (preview, ADR-20261225200000) | `TestReleaseReport`: `counts_releases`, `rollback_is_a_failed_release`, `account_report_lists_the_app` | an aborted canary and a replaced one (state tests) |
| 28, 29, 30, 31 | Release gates, approvals, freezes and scheduled releases (beta) | `TestReleaseControls`: `freeze_refuses_release` (`release_frozen`, the old release serves), `ci_key_cannot_lift_freeze`, `override_freeze`, `lift_freeze`, `schedule_release` (built, no traffic), `scheduled_release_starts` (`schedule set --at now`), `gate_aborts_canary` (a `--new-errors` gate on a route that answers 422, so no 5xx signal sees it), `release_waits_for_approval` (an immediate rollout is refused first), `cli_cannot_approve`, `ci_key_cannot_remove_policy`, `reject_release` | approving (needs a signed-in person), weekly and after-rollback freezes, organization freezes, SLO, synthetic, metric and AI gates, a schedule blocked by a freeze, delivery to a real channel |
| 25 | Canary by customer (preview, ADR-20261224150000) | `TestCanaryAudience`: `unknown_customer_refused`, `chosen_customer_gets_the_release` (`deploy --canary-audience`, 0% general traffic), `everyone_else_stays` (another customer and requests without one), `stage_waits_for_requests` (the set time passes with fewer than 20 requests), `canary_reaches_everyone` | plans and cohorts (gateway tests), the 24-hour abort, a regression during the customer stage |
| 25 | Old tab protection (preview, ADR-20261225160000) | `TestOldTabProtection`: `turn_it_on`, `deploy_v2`, `old_tab_gets_its_script` (v1's script after v2 serves), `next_requests_follow_the_tab` (`X-Deployment-Id`), `everything_else_gets_v2`, `next_build_carries_its_id` | a real browser; server actions; expiry after the window (state tests) |
| 74 | Edge rules, rule lists (beta) | `TestEdgeRules` (redirect, response header and its update, IP refusal covering HEAD, a list-keyed rule and the list's edit, history and rollback, delete; each change checked on 12 requests across the edge gateways as soon as the CLI returns, #2683); `TestEdgeTrafficPolicies`: `route` (a path of one app served by a second app), `rule_change_keeps_serving` (every request to the app is served while a rule is created and deleted, ADR-20261101141123), `throttle` (429 `rate_limited` with `X-RouteRateLimit-Limit`, at most 3 of 10 admitted at burst 2), `budget` (503 `request_budget_exceeded` at `budget_ms` 1000), `total_deadline` (the same at `total_deadline_ms` 1500 under a 10 s execution budget) ; `TestEdgeWAFEmergencyRules`: `list` (an app's view of the Gregale WAF emergency rules, ADR-20261202210153), `unknown_rule_refused`, `disable` and `enable` (exclude and include the first running rule; skipped while Gregale runs none); `TestEdgeWAF`: `observe` (a detection is served and listed), `block` (403 `waf_blocked`, ordinary requests served), `review` (the group names the field and suggests its exclusion), `exclude_field` (that field on that path served; the same text in another field or on another path still 403) and `include_again` (ADR-831) | the other kinds, throttle `key_by` and `count_statuses`, a client budget override header, route rules on custom domains, `gregale.yaml` routing and trace (covered by `TestE2E_EdgeRules_*` in `cmd/e2e`), WAF request bodies and challenge |
| 96 | Async invocations: the loop guard | `TestAsyncLoopGuard` (full tier), two functions (`testdata/async-loop`) that `send()` to each other forever, forwarding the async hop by hand as the SDKs do: `deploy_project`, `start_chain`, `loop_dead_lettered` (the 17th delivery lands in pong's dead letters naming `async_loop_detected`), `each_hop_ran_once` (hops 1 to 16 ran once each, alternating, and none past 16). Skips on a plan without async invocations | the guard on queue sends, event publish and `invoke/async` chains; the SDKs forwarding the hop themselves (the fixture has no SDK dependency); replaying a loop dead letter |
| 98 | Events: publish, subscriptions, deliveries, dead letters and replay (beta, ADR-20261225004730; event GA gate, ADR-20261029093000) | `TestEventDelivery` (full tier): `publish_before_subscriber`, `deploy_subscriber` (`testdata/event-worker`, a function subscribed to `e2ej.journeys`/`journey.ping`), `subscription_listed`, `publish_and_deliver` (receipt shows the handler completed), `handler_saw_envelope`, `republish_is_idempotent`, `identity_conflict_refused`, `filter_skips_event`, `replay_reaches_later_subscriber` (`event backfill create` runs the handler for the earlier event; a second backfill skips it), `schema_validates_publishes` (register, changed version 409, missing version and invalid data 422, valid data delivered), `dead_letter_and_replay` (retries exhausted, origin `event_subscription`, `dlq replay` after the handler recovers, the replay completes) | broker triggers (Kafka, NATS, Redis Streams: no journey), ordered delivery, work policies, batch publish, workflow replays and recovery jobs, delivery controls |
| 99 | Queues: pull leases and queue bindings (beta) | `TestQueuePullLeases`, over the HTTP lease API with an API key: `queues_enabled`, `create_pull_binding` (`queue bindings create --mode pull` on an app made with `deploy --create-only`), `send_messages` (`queue send`, two messages), `lease_messages` (attempt 1), `leased_message_hidden`, `nack_redelivers` (same message, attempt 2: at-least-once delivery), `extend_lease`, `ack_messages`, `superseded_receipt_refused` (`lease_expired`), `queue_drained`, `retire_binding`. `TestQueuePush`, the `queue-worker` starter and its push binding: `queues_enabled`, `deploy_starter`, `sent_message_runs`, `batch_drains` (20 messages, metric `queue_push_drain_seconds`), `failing_message_is_dead_lettered` (after the binding's three attempts, listed by `gregale dlq list`) | a push waking a parked app, the Node and Python SDK consumers, workload-identity tokens from inside a worker (and their production-only rule), lease expiry and dead letters, `queue_depth` scaling, organization queues, the SQS-compatible API. Neither skips while queues are unavailable: `queues_enabled` fails and the steps after it report blocked |
| 100 | Worker pools, queues, pull leases, dead letters (beta) | `TestWorkers`, a worker deployed from `gregale.yaml` (`worker:` block, pull `queue_bindings`; the fixture leases with its workload token): `deploy` (binding applied), `idle_pool_scales_to_zero`, `batch_send` (`queues/send-batch`), `pool_drains_the_queue` (metric `worker_drain_seconds`), `failed_message_is_dead_lettered` (nack with one attempt), `dead_letter_replays` (`gregale dlq replay` records `replayed_at` and the queue redelivers), `redeploy_drains` (a redeploy with messages queued loses and dead-letters none), `pool_scales_back_to_zero`. Skips while `worker-pools` is hidden for the account. Fails on production-us until the deployment manifest sets `workload_identity` (the worker's token endpoint answers 503 `identity_unavailable`, 2026-11-09) | push bindings, external broker triggers (`queue_lag`), frozen worker thaw, the SDK consumers (not yet published) |
| 102 | Durable inbound webhooks: Standard Webhooks, GitHub and Shopify | `TestInboundWebhookProviders` (full tier), a receiver function (`testdata/webhook-receiver`) with one endpoint per provider: `<provider>_endpoint`, `<provider>_bad_signature_refused` (400 `inbound_webhook_bad_signature` naming the provider's signature header), `<provider>_signed_accepted` (202, a new receipt), `<provider>_redelivery_duplicate` (same receipt, `duplicate: true`), `<provider>_reaches_handler_once` (the handler logs the provider and event id once). `TestHarnessWebhookSignersVerify` checks the journey's signers against the platform's verifiers without a target. Skips on a plan without inbound webhooks | Stripe and `generic` endpoints, Svix-prefixed headers, secret rotation, stored workflow bindings, the backlog and rate-limit 429s, a stale Standard Webhooks timestamp |
| 104 | Operations: typed customer work (preview; beta path ADR-20261017102231 amendments 1–2; the Stage B gate) | `TestCustomerOperations` (full tier; skips while `operations` is hidden unless `GREGALE_JOURNEY_REQUIRE_OPERATIONS=1`), one subtest per kind (`http`: `customer-operation-export`, `workflow`: `customer-operation-workflow-export`, `job`: `customer-operation-job-export` with a Job on public `node:22-bookworm-slim` that installs the published `@gregale/sdk-node` at start). Each starter is patched for the journey (checked offline by `TestCustomerOperationStarterPatches`): a completion-webhook route, a held export (count 99), a `customer-export-bounded` copy with a 60 s deadline (job: a Job with a 240 s run timeout, which also covers the SDK install), and for the workflow a leading `payment` event wait. Steps: `reserve_app`, `completion_webhook` (`webhook create --event operation.finished`), `create_job` (job), `deploy_starter`, `tenant_credential`, `submit_to_result` (tenant submit, workflow signal, progress + typed result + artifact; metric `operations_<kind>_start_to_success_s`), `completion_delivered` (`completion_delivery.state` succeeded), `owner_sees_success`, `cancel_running` (tenant cancel of a running attempt; cancelled, or reconciliation resolved `cancelled`; no result), `deadline_recovery_decision` (deadline cut → `requires_reconciliation` → owner `recover --resolution failed`) | Approval forms, schedules, children, concurrency (stay preview); webhook-started Operations and `safe_to_retry` re-execution (native lanes only) |
| 108 | Object storage: buckets, signed URLs, S3 gateway, multipart uploads (preview) | `TestObjectStorage`: `object_storage_enabled`, `create_bucket` (`add bucket` on an app made with `deploy --create-only`), `list_bucket`, `retried_create_keeps_one_bucket` (CLI and API), `signed_url_unicode_key`, `signed_url_empty_object`, AWS SDK for Go v2 on `s3.gregale.dev` with an API-minted credential (`s3_put_get`, `s3_multipart_upload` (5.5 MiB in two parts), `s3_copy_object`, `s3_list_objects` (paged), `s3_delete_object`), `other_tenant_credential_denied`, `forged_signature_denied`, `unsigned_request_denied` (list, read, write), `delete_non_empty_bucket_refused` (binding kept), `empty_bucket`, `revoked_credential_denied`, `delete_bucket` | versioning, Object Lock, retention and legal holds, lifecycle rules, change notifications, CORS rules, encryption defaults and keys: all still preview. Also public buckets, upload routes, API-key bucket grants, an app reading its injected `GREGALE_S3_*` settings, `gregale bucket upload/download`, cross-bucket copy, and flexible checksums (the SDK sends them only where required). The suite runs as one account, so a second app's same-named bucket stands in for another account's credential. Unlike the other journeys here, it does not skip while the capability is unavailable: `object_storage_enabled` is a known failure (`known_failures.json`) and the other steps report blocked |
| 109, 110 | Managed Postgres and the Data API (preview) | `TestDataAPI`: `data_api_enabled`, `create_database` (followed to `ready`), `create_single_app_api` (`data-api create --migrations`: the release task applies an RLS table and a row), `health_reports_ready` (and, from ADR-20261031095954, the current runtime), `anonymous_read_of_public_relation` (`--public-read`), `other_relations_need_a_token` (unlisted relation, write), `exact_numeric_types` (matching ExactNumber types and fingerprint, followed by --check), `app_delete_refused_while_bound` (`app_has_postgres_bindings`), `data_api_delete` (bindings revoked, app deleted); cleanup purges the database | signed-in requests with a real application JWT; server keys, storage, live reads, usage caps and change hooks; point-in-time restore, resize and overage. |
| 109, 110 | Switching to the Data API (preview; ADR-20261208120000) | `TestDataAPISwitching` (full tier; skips without the PostgreSQL programs, see README): `data_api_enabled`, `old_host_started` (a throwaway PostgreSQL on the runner with a Supabase-style table, an `anon` policy and three rows), `create_database`, `create_single_app_api`, `move_copies_schema_policy_and_rows` (`data-api move postgres`: 3 rows, 1 policy), `verify_matches` (`--verify`), `anonymous_read_with_publishable_key` (`apikey` from `data-api keys`, the `anon` policy decides rows; NULL and empty-string notes survive), `top_up_merges_later_writes` (an insert and an update on the old host make `--verify` fail, `--since` merges both), `verify_matches_after_top_up`, `csv_import` (`data-api import`: 2 rows, `""` stays an empty string and an empty field is NULL), `data_api_delete`; cleanup purges the database | moving from a real Supabase project (`data-api move supabase`, Auth users and `--storage`), supabase-js itself, signed-in requests through `/auth/v1`, imports under RLS with `--as`, `--resume`, JSON and NDJSON files |
| 109, 110 | Data API for agents and search (preview; ADR-20261129150000, ADR-20261129170000) | `TestDataAPIAgentsAndSearch`: `features_enabled` (managed-postgres, data-api, ai-gateway; with `GREGALE_E2E_DATA_API_NO_AI=1` the AI gateway is not required and `add_ai_and_redeploy`, `search_status_reports_backfill` and `mcp_searches_by_text` report skipped, so such a run does not cover search), `create_database`, `write_migrations` (`init --template data-api-starter`, a seeded RLS table whose migration runs `CREATE EXTENSION IF NOT EXISTS vector` (`postgres extensions enable` is native-only), `data-api search add --embed-with text-embedding-3-small --source title,body`), `create_api` (`data-api create --migrations`), `add_ai_and_redeploy` (`add ai --app` with the shared probe's `/v1/embeddings` as provider, `data-api deploy`), `search_status_reports_backfill` (`data-api search status`: seeded rows embedded, none failed), `mcp_on` (`data-api configure --mcp on`, an agent key's session lists the data tools), `mcp_reads_schema_and_rows` (schema without the embedding queue, rows under the server policy), `mcp_searches_by_text` (`gregale_call_data_function` with `query` text: the row sharing its words first), `mcp_write_waits_once_approvals_opted_in` (ADR-20261104140058 amendment 2026-12-06: a new connection asks only for `billing`; after `mcp connection approval set ID production`, `gregale_insert_data` answers `approval_required`; `--reset` returns it to the default), `drain_schedule_set_and_removed` (`data-api search drain --every 10m|off`, the cron listed), `agent_scope_holds_tables_subject_and_claim` (ADR-20261205134954: `data-api agents add --connection --tables --subject --read-only` reads only the row its `gregale_agent` claim and subject pick, its schema hides other tables, another table answers `data_api_mcp_agent_scope`, `data-api agents activity` shows the refusal, and with `agents mode only-listed` an unlisted agent key answers `data_api_mcp_agent_not_listed`), `data_api_delete`; cleanup removes the AI integration and purges the database | approving and repeating an agent write (needs a signed-in session, covered by `TestHostedMCP`); embedding while parked through the drain cron (waits for a cron run); a real provider's model. Needs a CLI and control plane release carrying ADR-20261129170000 |
| 27, 109 | PR preview databases (preview; ADR-20261102123523) | `TestPreviewDatabases` (full tier, needs `--github-repo`; skips while `preview-databases` or `release-commands` is hidden): `postgres_available`, `create_database`, `deploy_app`, `attach_database`, `migrate_production` (a `migration` binding kept, a release command creates the table, a production row), `previews_empty` (`postgres previews set empty`), `open_pull_request` (a fixture branch whose tree is `testdata/postgres-probe` with a release command), `preview_database_ready` (`POST /v1/apps/{slug}/previews`; the preview's development database and its copies of both bindings ready), `preview_deploy` (`preview create --repo --ref --pr-number`), `preview_reads_its_own_database` (the release command migrated it; it starts empty, takes a write, production keeps its row), `preview_delete_purges_database` | `copy` previews, the GitHub App's automatic preview with its build waiting for the database, the 80% compute hold, the sweep of databases whose preview closed, organization databases |
| 112 | Realtime channels: resume, tickets, access, occupancy (preview) | `TestRealtime`, the app as its own OIDC issuer (ES256 tokens the journey signs; the probe serves the JWKS and answers callbacks with the callback token): `realtime_enabled`, `deploy_issuer_app`, `jwks_served`, `create_endpoint` (`realtime create`, callback token on stdin), `v1_connect`, `unsigned_handshake_refused` (no token, another key's token), `connection_listed` (`realtime connections --principal`), `server_subscribe`, `live_publish_delivered`, `direct_send_delivered`, `close_connection`; on the resumable protocol `resumable_protocol_offered`, `subscribe_with_presence`, `retained_publish_delivered` (API, `delivery=retained`), `retained_replayed_to_late_subscriber` (`after: 0`), `presence_seen_both_ways` (snapshot, joined, updated), `occupancy_counts_both` (API and live counts), `authorize_callback_refusal`, `subscriptions_per_connection_limit` (ninth refused), `presence_left_on_close`, `ticket_read_only_and_revoked`, `usage_reports_connections`, `delete_endpoint` (sockets close, handshake refused) | SSE subscriptions, consumer groups and workers, inbox, push, schedules, snapshots and reducers, principal access controls, realtime function triggers, static bearer rotation, drains, channel rules and `gregale.yaml` endpoints, Gregale Auth sign-in, the account and per-node connection limits (they need hundreds of sockets). Like `TestObjectStorage`, it does not skip while realtime is unavailable: `realtime_enabled` and `resumable_protocol_offered` are known failures (`known_failures.json`) until the e2e account is released, and the steps after them report blocked |
| 114 | AI gateway (beta, ADR-20261208115402): calls, caps and usage | `TestAIGateway`, the run's shared probe as an OpenAI-compatible provider and a second probe app as the caller: `ai_gateway_enabled`, `deploy_caller`, `add_ai` (CLI: `add ai --provider openai --origin`, key from `OPENAI_API_KEY`, never printed), `price_and_cap` (`ai prices set`, `ai policy --daily-cost 0.05`), `redeploy_caller`, `call_settles_at_price` (the SDK's `OPENAI_BASE_URL`; the provider sees the app's `max_tokens` and the stored key, reported only as its SHA-256), `output_capped_to_budget` (no `max_tokens`: answered with `X-Gregale-AI-Output-Capped`, the ceiling the provider saw), `named_ceiling_over_budget_refused` (429 `outbound_ai_reservation_exceeds_budget`, no `Retry-After`), `usage_reported` (`ai usage`: 72 millicents a call), `remove_integration` | streaming, other providers, caching, guardrails, access tokens and routes (settlement per provider format is `pkg/outbound` `TestProviderResponsesSettleAtTheProvidersBill`) |
| 184 | AI models supplied by Gregale (internal, ADR-20261223123851) | `TestGregaleModels` (full tier; skips while `gregale-models` is not released to the account or no chat model is on sale; calls a real model for under a cent): `credit_available`, `deploy_caller`, `add_ai_without_a_key` (`add ai --provider gregale`, and an app token limit), `redeploy_caller`, `model_answers` (the supplier honors `max_tokens`; no supplier header), `model_streams`, `unsupported_field_refused` (`store`, 400), `app_limit_holds` (429), `usage_and_balance_match_the_price` (`ai usage` and `ai credit` move by the same amount, at the listed price) | buying credit (a real Polar payment), running out of credit (`pkg/outbound` `TestSuppliedModelSpendsAllowanceThenCredit`), embeddings, operator setup |
| 178 | Managed prompts and AI access tokens (preview): managed prompts | `TestAIManagedPrompts`: `prompts_enabled`, `create_ai_integration` (API: an OpenAI AI integration, no key), `push_first_version` (CLI, YAML file, live v1), `identical_push_unchanged`, `push_second_version` (not live without `--live`), `diff_versions`, `render_locally` (variables and defaults; a missing variable fails), `promote_and_roll_back`, `delete_prompt` | prompt calls through `/p/{name}`, canaries, stats and evaluations (they need a provider key); the rest of the AI gateway. Like `TestOutboundIntegrations`, `prompts_enabled` is a known failure until the e2e account is released |
| 115 | Outbound integrations and bindings (preview) | `TestOutboundIntegrations`, the run's shared probe as the provider and a second probe app as the caller: `outbound_enabled`, `deploy_caller`, `create_integration` (API: HTTPS origin, `GET` on `/outbound-echo`), `set_credential` (sealed `Authorization`), `credential_never_returned`, `bind_app`, `call_through_relay` (the caller's `GREGALE_OUTBOUND_URL`; the provider sees the sealed credential, reported only as its SHA-256), `route_policy_refused` (403 `outbound_route_not_allowed`), `usage_counted` (integration and binding), `binding_cannot_widen` (400), `unbind_app`, `unbound_app_refused` (403 `outbound_app_not_attached`), `delete_integration` | AI integrations and the AI gateway, credential key pools, request policy and daily budgets being enforced, Runs grants, probe policies and `binding verify --outbound`. Like `TestObjectStorage`, it does not skip while outbound integrations are unavailable: `outbound_enabled` is a known failure (`known_failures.json`) until the e2e account is released, and the steps after it report blocked |
| 127 | Gregale Issues: ingest, grouping, triage and lifecycle webhooks (preview; ADR-1111 onward) | `TestIssues` (full tier; skips while `issues` or `issue-ingest` is hidden). The journey is the instrumented process, posting with deployment-bound `g_issue_` tokens as the SDK reporters do: `deploy_v1`, `ingest_token` (`debug issue token create --release`), `report_exception` (202), `retry_is_duplicate`, `changed_payload_conflicts` (409 `issue_event_conflict`), `ingest_token_cannot_read`, `grouped` (one open issue), `webhook_subscribed` (`issue.*` lifecycle events, the probe as receiver), `deploy_v2`, `same_failure_across_releases` (another line number, same issue, both releases in its history), `assign_to_me` (`--assignee me` lists it), `resolve_in_v2`, `regression_reopens` (a new occurrence in the fixing release regresses it), `ignore_then_reopen`, `activity_recorded`, `webhook_delivered` (assigned, resolved, regressed, ignored, reopened delivered 200), `otlp_logs` (an OTLP JSON log export becomes its own issue), `http_5xx_grouped` (gateway-observed 500s from `/status` grouped as an `HTTP 500` issue whose route list has `/status`, ADR-20261207120000), `release_comparison` (`debug issue releases compare` v1 vs v2), `frequency_and_compound_alerts` (a frequency rule and an event-only compound rule, `minimum_customers: 0`, deliver `issue.frequency_threshold_reached` and `issue.compound_threshold_reached`), `ownership_rule_assigns_team` (a team and an exception-type ownership rule assign a new issue to the team), `saved_view_lists_issue` (`debug issue views save`/`apply`), `split_rule_moves_route` (split preview and rule on `route` move one route's occurrence to a branch and route the next one there), `revoked_token_refused`. The in-app steps skip while their capability (`issue-alert-policies`, `issue-ownership`, `issue-saved-views`, `issue-split-rules`) is hidden; they are the Issues beta checks (ADR-20261207194149). `TestIssuesRuntimeFailures` (ADR-20261215205834): `deploy_small`, `out_of_memory` (the probe's `/grow` past a 256 MB plan; the kill shows in `debug status`), `oom_issue` (a `RuntimeOutOfMemory` issue; skips while the `issue_runtime_failures` flag is off for the account), `oom_issue_shape`, `oom_log_lines` (the occurrence's archived last lines carry the probe's marker). `TestIssuesAutoCapture` (ADR-20261223211542; skips while the `issue_auto_capture` flag is off for the account): a new Express app with no SDK, `deploy`, `on_by_default`, `request_error_opens_issue`, `occurrence_shape` (route pattern and status, never the real URL), `groups_after_park_and_wake`, `crash_opens_issue`, `client_error_opens_nothing` (a 418), `off_stops_running_app`. `TestIssueExplain` (needs `--github-repo` and an AI integration, skips while `issue-explanations` is hidden; spends about $0.10): `deploy_from_repository`, `report_exception`, `explain`, `read_the_failing_commit` (an app linked without a project), `found_the_cause_in_the_source`, `within_the_spend_cap`, `listed_on_the_issue`. `TestIssueFix` (as `TestIssueExplain`, skips while `issue-fixes` is hidden; at most $1.50): `explain`, `draft_a_fix`, `diff_changes_the_cause`, `within_the_spend_cap`, `nothing_pushed_without_the_digest`, `open_a_draft_pull_request` (skips where GitHub's plan allows no drafts, once the changes are on the branch). `TestIssueTrackers` (needs `--github-repo`; Linear needs its test workspace secrets): `report_exception`, `bind_repository`, `link_existing_issue`, `native_ticket`, `closed_ticket_keeps_issue_open` | runtime boot failures, liveness failures and restart loops (the node rule needs other boots on the same node), the Node/Python SDK reporters (not published to npm/PyPI), OTLP traces, worker events and invocation links, request-debugger links and customer impact (needs verified identity), source maps and symbolication, manual merge/split, CODEOWNERS, impact alerts, Slack, Linear OAuth (needs a browser), retention and quotas. `webhook_subscribed` and `frequency_and_compound_alerts` are known failures until a CLI with `issue.*` webhook events and `debug issue frequency set` is released |
| 134, 135 | Debug and the production debugger (beta; ADR-127, developer debugger ADR-741) | `TestDebugger` (full tier), a traced probe (`testdata/probe-debugger` wraps the probe: OTLP spans with planted secrets, `GET /` delay per release): `spans_arrive` (`debug coverage` span evidence), `status` (5xx reported, recent failures), `find_request`, `request_get`, `span_tree` (`debug trace`), `evidence_and_explain`, `dependencies` (query pattern scrubbed to `?`), `issues`, `export` (metadata-only NDJSON), `bundle` (schema v2), `no_planted_values` (no planted secret in any output); then a slower release: `regression_detected` (latency regression of `GET /` within ~2 detector passes), `compare`, `acknowledge`. `TestDevDebugger`: `gregale dev --debug` on a local port, `inspector_up` (target discovery), `cdp_evaluate` (DevTools protocol `Runtime.evaluate` in the remote process, `FAAS_DEVELOPER_ENVIRONMENT=1`), `discovery_polls`, `attached_audited`, `audit_not_flooded` (one session per gateway, not per tunnel), `detached_audited` (tunnel count), `refuses_non_developer_app` (409)  `TestAutomaticTracing`: `tracing.enabled` alone, no tracing code, records the app's outbound call under its request for a Node function, a Python function and a Node Dockerfile app | safe replay (needs a mirror rule), `debug requests watch`, `debug running`, regression rollback and webhooks, on-demand profiles (row 168, `TestProfileCaptures`), breakpoints held across requests, function-shape `--debug`, Bun/Deno refusal. |
| — | Remote developer loop (`gregale dev`) | `TestDevLoop` (full tier): `first_sync` (environment built from a local checkout with a 1 MiB `.venv` file, listed by `gregale dev list`, serving the checkout), `edit_to_live` (an edit serves without a redeploy; logs `dev_edit_to_live_s`), `stop` (`--stop --yes`, gone from `dev list`). `TestDevPostgres` (full tier): `gregale dev --postgres` with the Postgres probe, `first_sync`, `rows` (the release command creates the table through `MIGRATION_DATABASE_URL`; the serving app writes and reads a row through `DATABASE_URL`), `stop` (the environment and its database are gone) | live patches vs rebuild fallback, the localhost browser proxy for `require_authn` environments, `--postgres-seed`, buckets, `--all`, `--offline`, stop by `--app` from another directory |
| 122 | Custom metrics and OTLP metric ingest (beta) | `TestCustomMetricsSLOsAndSynthetics`: `custom_metric` (push and read back through the API), `otlp_metrics` (OTLP/HTTP JSON gauge, name normalised) | OTLP protobuf exports; counters; custom metric history (`gregale metrics --custom`, internal); OTLP needs the custom metric history operator switch |
| 125 | Alerts and notification channels (beta) | `TestAlertsAndChannels`: `rule_fires` (request_count rule), `webhook_verified` (the probe's `/hook` answers 200 only for a valid signature), `channel_notified` (the fire is recorded on a Slack channel), `channel_test_send` | real Slack, PagerDuty and email deliveries (no test workspace or inbox: the channel targets a Slack webhook Slack refuses); alert presets; incidents. Rollback actions: `TestAlertRollback` (a finished release that answers 5xx is rolled back: `back_on_v1`, `receipt`) |
| 128 | SLOs and error budgets (beta) | `TestCustomMetricsSLOsAndSynthetics/slo` (create, status) | attainment, budget and burn numbers (hourly rollups; a fresh app has none); SLO alerts |
| 129 | Synthetic checks (beta) | `TestCustomMetricsSLOsAndSynthetics/synthetic_check` (create, first run passes, delete) | 24 h and 7 d uptime; failing runs; synthetic check alerts |
| 160 | Gregale management MCP server, hosted at `api.<platform>/mcp` (preview) | `TestHostedMCP`: `discovery` (an unauthenticated call is challenged with protected resource metadata naming `/mcp` and an authorization server), `agent_key_session` (a read-only agent key opens a session listing read tools and no write tools), `lists_account_apps` (`gregale_list_apps` names the shared probe), `non_agent_key_refused` (an `apps:read` key: 403 `insufficient_scope`), `approval_key` (an agent key with `--approvals delete`), `delete_waits_for_approval` (deleting an app that never exists answers 428 `approval_required` with a delete approval and its review link; nothing is deleted), `approval_pending_listed` (`/v1/agent-approvals` lists it pending), `cli_waits_for_approval` (`--wait-for-approval app delete` prints the review link and waits), `mcp_waits_for_approval` (the core catalog lists `gregale_wait_for_approval`, which answers pending with `await_approval`), `approve_and_retry` (with `GREGALE_E2E_SESSION`, a person approves on the review page, the request reads approved, the agent's retry passes the gate once (404 for the missing app) and consumes it, and a further delete asks again; skipped without a session), `activity_recorded` (an ungated write appears in `mcp connection activity --self`; the gated delete does not), `undo_restores_setting` (the agent changes the probe app's idle timeout; `mcp connection undo --entry` restores it), `budget_key` (an agent key with `mcp connection budget --set 0`), `budget_preview_prices_floor` (a `Gregale-Agent-Preview: budget` PATCH adding a warm instance to the probe answers its cost past the zero budget and a budget approval; the floor is unchanged), `over_budget_waits_for_approval` (the real PATCH: 428 with a budget approval, floor unchanged), `budget_tool_reports` (`gregale_agent_budget`: zero budget, nothing spent), `connection_status_shows_budget` (`mcp connection status <id>`: the zero budget and the pending budget approval), `limits_set_and_reset` (ADR-20261213183141: `mcp connection limits <id> --sandboxes 1 --writes-per-minute 30` shows them as the agent's own; `--default` returns the plan's defaults; the key is not paused), `agent_reads_own_limits` (`/v1/agent-connections/self/limits` with the agent key), `agent_cannot_set_limits` (the agent's own PUT answers 403), `mcp_connect_codex` (`mcp connect --client codex` writes `[mcp_servers.gregale]`, finds the endpoint reachable; a second run is already connected), `connection_listed` and `connection_revoked` (`/v1/agent-connections`; the session is refused after revocation), `org_created`, `org_policy_read_only` (`org agent policy set --capabilities ""`), `org_policy_refuses_deploy_key` (an org agent key with `deploy:write` is refused), `org_key_lists_org_apps` (an org agent key does not see the account's probe), `org_connection_listed`, `denying_agents_revokes` (`--agents deny` revokes the org key at once) | the browser sign-in and consent (OAuth with a person), tripping an agent's write rate or failure breaker (either would pause the shared key; covered by `TestHandlers_AgentGuardrails`), approving a budget request (it would raise the shared probe's floor), budget previews of Git source deploys (need a connected repository), undo of traffic splits and named-environment variables, deciding an agent approval (needs a dashboard session) and the retry it allows, `mcp connect` for Claude Code, the org picker on the approval page, write tools (deploys, provisioning, secret requests), local `gregale mcp serve` |
| 167 | Gregale Agents: stateless agents (internal) | `TestStatelessAgent`: `create_database`, `deploy_agent` (once per template: `agent-stateless-node`, and `agent-infinity-rust` on Infinity's step mode, whose tool answers with a RAP `tool_result`), `inbox_declared` (its `gregale.yaml` endpoint, group and trigger), `attach_store`, `ask` (a user message published into `agent-inbox`), `tool_call_dispatched` (the agent issued a callback URL with its workload token), `agent_parks`, `tool_answers` (a callback post wakes the parked agent; a repeated `message_id` lands once), `agent_answers` (written once), `answered_thread_refuses_callbacks` (answering revoked the thread's URLs), and for `agent-infinity-rust` `agent_sleeps` (a `gregale_sleep` call to Gregale's RAP toolset), `sleeping_agent_parks`, `agent_wakes` (the wake-up is the platform's tool result) and `agent_runs_with_its_credential` (a `gregale_run` call carrying the app's workload token gets the platform's `Agent not found` refusal as its tool result) and `agent_subscribes_to_github` (a `gregale_github_subscribe` call carrying the workload token gets the subscription as its first result). It skips while `agents` or `realtime` is hidden for the account or managed Postgres provisioning is closed | harness runs, `gregale_sleep` from `agent-stateless-node`, a `gregale_run` that starts a run (agent runs are off in production), a GitHub event reaching a subscribed thread (needs a repository in the journey account's GitHub installation), the per-thread callback rate limit, a model through the AI gateway (the template's model is scripted) |
| 167 | Gregale Agents: missions between agents (internal; `agent_missions` and `agent_directory` platform flags, ADR-20261218143724) | `TestAgentTeam` (full tier; skips while `agents` or `realtime` is hidden, managed Postgres provisioning is closed, or the mission or directory API answers 404). Deploys `agent-team-node` as a lead and as its reviewer: `create_database`, `deploy_team`, `inboxes_declared`, `attach_store`, `reviewer_in_directory` (the reviewer's card), `team_answers` (one task; two queued jobs, a worker pool and a handoff to the other app), `mission_finished` (2 jobs, 1 handoff), `mission_timeline`. Then the journey is the root thread of a second mission: `start_budget_mission` (one cent), `budget_reached` (two 2,048 MB sandboxes spend it), `job_waits_for_budget`, `raise_runs_the_job` (CLI raise; the waiting call is answered), `cancel_stops_the_mission` (the sandboxes and the job are cancelled) and `cancelled_mission_admits_no_work`. The three budget steps skip where `gregale_sandbox` is unavailable | the mission channel, cross-account handoffs and listings, A2A in and out, spend from model calls, agent runs or handoff prices, the budget notification, mission expiry, `max_depth` and other limits, waiting calls answered by a cancel |
| 167 | Gregale Agents: mission tasks (internal; `agent_missions`, `agent_mission_tasks`, `agent_mission_workers` and `agent_mission_model_stop` platform flags, ADR-20261225073835) | `TestMissionTasks` (full tier; skips when the mission task API answers 404 or the login is a plain API key). No model runs: `plan_tasks` (a YAML plan; the second task waits for the first), `agent_key_needs_invitation`, `command_works_on_a_task` (`task run`; a result that breaks the schema or lacks the task's output file is refused, then a good one with its cost), `files_are_shared` (the file the command attached), `question_and_answer`, `hosted_agent_reviews` (a worker's run reads the first task's result and file, and its output file is put on the task; skips while workers are off), `feed_tells_the_story`, `tagged_model_call_allowed`, `reported_cost_reaches_budget` (new tasks answer `mission_budget_reached`), `budget_stops_model_calls` (403; skips while the model stop is off unless `GREGALE_JOURNEY_REQUIRE_MISSION_MODEL_STOP=1`), `raise_continues`, `cancel_ends_the_work` | Task tools over MCP and from hosted threads, wake-ups, apps as participants, organization readers, leases that run out, calls of hosted runs stopped at the budget |
| 167 | Gregale Agents: agents declared in `gregale.yaml` (internal; ADR-20261223120000) | `TestAgentsAsCode`: a scripted harness answers from the prompt file, so no model runs. `validate`, `release_v1` (an `agents_only` repository whose test case runs first), `runs_use_v1`, `api_cannot_change_it` (409 for an agent an app manages), `replay_compares_versions` (a changed answer is reported; a run that no longer succeeds fails the command), `run_becomes_a_test_case` (`agent capture`, then `agent test`), `failing_case_blocks_release` (version 1 stays live), `gradual_rollout_completes` (the new version takes all runs after 5), `failing_version_goes_back` (2 failed runs return the runs to the old version), `rollback_restores_v1`. `TestAgentStarter` deploys the `pr-reviewer` starter with a real model: its two test cases gate the release (needs `GREGALE_E2E_AGENT_STARTER_INTEGRATION`). Both skip while `agents` or `agents-as-code` is hidden for the account. `TestAgentTypeScriptStarter` (ADR-20261226200000) makes the `agent-node` starter and installs it from npm: `install_and_unit_test` (a scripted model), `a_model_passes_the_test_cases` (the deploy builds the image and runs the agent's tool in both cases), `typed_client_gets_the_answer` (`ask.ts`), `client_reports_a_refusal`; it needs Node 22.18 and `GREGALE_E2E_AGENT_RUN_INTEGRATION`, and skips while `agent-sdk` is hidden | triggers, a rollout judged on spend and its email, `harness.build` images, pull request previews, `agent dev`, `agent pull` and `agent adopt`, the network and secrets of an agent in TypeScript |
| 167 | Gregale Agents: conversations (internal; ADR-20261224213000) | `TestAgentConversations`: `start`, `turns_remember` (a message sent during a turn waits, and its turn is given the earlier ones), `browser_token`, `browser_chat` (a page's token streams and sends, and the reply arrives without run IDs), `token_limits` (a spent token, another origin, a revoked token), `reply_webhook` (an account receiver is sent `agent_conversation.replied`; skips on a release without the event), `stop`, `budget`, `sends_files` (the agent reads a file sent with a message, and its own file is downloaded; skips while `agent_conversation_files` is off), `delete`. A scripted harness answers, so no model runs. It skips while `agents` or `agent-conversations` is hidden for the account or the `agent_conversation_turns` flag is off | live drafts, a resumed harness session, kept files, expiry |
| 167 | Gregale Agents: agent context packages (internal; ADR-20261218233807) | `TestAgentContexts` (full tier; skips while `agent-contexts` is hidden for the account; the shared probe is the provider and reports the text it received): `push_package` (version 1 live, an unchanged push stores nothing, version 2 is a draft, diff), `read_and_search`, `call_gets_the_rules` (only the rules, as one system block), `run_inspected` (turn, cost, the file read in the run, segments without text), `rule_joins_its_task` (a rule for SQL files is added to a call that names one, and to no other), `outcome_recorded`, `usage_counts_the_files`, `unknown_package_refused`, `binding_needs_no_header` (and unbind), `failing_canary_rolls_back` (half the runs on version 2, all recorded as failures; every call of a run gets one version), `promote_and_rollback`, `delete_package`. `TestAgentContextGitSync` (also needs `--github-repo`; works on branches of its own): `connect_stores_a_draft`, `push_stores_a_draft`, `unrelated_push_stores_nothing`, `pull_request_comment`, `comment_updated_in_place`, `disconnect_keeps_versions` | pull request checks (amendment 11), a renamed repository, a removed and reinstalled GitHub App and a source set `live` or connected before its first push (by hand), hosted agent bindings, needs and proposals (and a proposal opened as a pull request), corrections suggested by a model and their replays (amendment 15), search by meaning (also for rules), replay and suite evaluations, canaries judged on tokens or cost, drive contexts (builds and `/context`; bare-metal tests) |
| 168 | On-demand profile captures (preview) | `TestProfileCaptures`: `capture` (CPU and heap of the running probe while requests keep it busy; ready, both views, CPU not empty), `capture_listed`, `pprof_download` (merged gzip pprof per kind), `capture_diff` (a second heap capture against the first), `delete` (the capture is gone), `slow_request_captured` (the probe's `/slow` held past 10 s yields an automatic `slow_request` capture). It skips while `profile-captures` is hidden for the account or the installation has on-demand profiling off | automatic memory-pressure and CPU-saturation captures and OOM linking (`cmd/e2e` metal tests cover the first and the last), Go block and mutex profiles and `pprof_port` (the probe is Node), Node stuck-thread stacks, opting out with `profiling.automatic_captures`, the dashboard capture page, `profile.capture_ready` webhooks |
| 169 | Product Control: priced product features for your customers (internal; `product_control` platform flag) | `TestProductControl` (full tier; skips when the owner API answers 404 unless `GREGALE_JOURNEY_REQUIRE_PRODUCT_CONTROL=1`; needs Operations admission like `TestCustomerOperations`). Deploys the `customer-operation-export` starter. Steps: `reserve_app`, `publish_catalog` (`product init --operation customer-export`, `validate`, `apply`, `inspect`), `deploy_operation`, `assign_customer` (platform tenant + `product customers assign --revision`), `quote_and_start` (as the tenant: `product quote`, `product start --quote --key`; metric `product_control_start_to_success_s`), `customer_usage` (`product usage --self`: one start, one success, €0.25), `owner_usage_and_review` (owner usage, `statements review` charges it, `statements finalize` of the open month refused `product_billing_period_open`), `explain_run`, `idempotent_retry` (same key and input: same Operation, charged once), `owner_lists_customer_keys` (`product customers keys --tenant`: the owner reads the customer's API keys, none for a tenant-token customer), `owner_webhook` (a product-app webhook naming `product.customer.created` and `product.run.finished`, ADR-20261217075549) and `owner_webhook_events` (one delivery each: the customer on starter, the run succeeded at €0.25), `publish_usage_catalog` (republish with `usage` on export and the starter's unit terms, reassign; skips while `product_control_plan_pricing_enabled` or `product_control_usage_pricing_enabled` is off unless `GREGALE_JOURNEY_REQUIRE_PRODUCT_USAGE=1`), `usage_quote_and_start` (`product quote --max-units 10` shows `max_charge_millicents`; `--max-units 101` refused `product_usage_limit`; 3-row export), `usage_billed` (review bills 3 rows, 1 included, 2 at the usage price), `finalize_closed_month` (the UTC month before the customer existed: `statements review --period` is closed with nothing charged, `statements finalize` issues a zero statement, a retry returns the same one), `statement_listed` (owner and `--self` customer list that one statement), `credit_needs_charge` (`statements credit --fee` on it refused `product_billing_conflict`, no credit note), `statement_webhook` (`product.statement.issued` delivered once for the statement, no `product.credit.issued`) | Closing a month that has charges: an issued credit note and `product.credit.issued`, handoff, provider export and Stripe credit notes (need a charged month to end; covered by unit and store tests), plan fees, trials, emails |
| 169a | Product Control customer API keys (internal; `product_control` flag and Application Auth) | `TestProductControlKeys` (full tier; skips while `application-auth` is hidden and when the owner API answers 404 unless `GREGALE_JOURNEY_REQUIRE_PRODUCT_CONTROL=1`). Steps: `reserve_app`, `create_database`, `create_auth_app` (`auth create --autoconfirm`), `publish_catalog` (starter catalog with `auth_app`, default access roles), `owner_webhook` (names `product.key.created`/`rotated`/`revoked`), `sign_up` (Auth sign-up, `POST /authz/v1/orgs`: the customer owns a workspace), `link_customer` (`product customers assign --auth-org`), `customer_session` (portal sign-in `POST /v1/product-control/customer/{slug}/session`), `create_key` (a `work:read` key, `gpk_` secret shown once), `key_calls_product` (Bearer key, no session: 200), `new_key_usage_is_zero` (the customer's key list shows this month's zeros), `deploy_operation` (the `customer-operation-export` starter; needs Operations admission like `TestCustomerOperations`; it and `key_starts_run` are checks, so their failure does not stop the later key steps), `key_starts_run` (the key reads its quote and starts one export without a session), `key_usage_counts_run` (the customer's and the owner's key lists show one start, one verified success and its price on that key; both usage checks skip on a release without per-key usage, and when the UTC month turns after the start), `rotate_key` (both keys work), `customer_revokes_old_key` (old key 401), `owner_revokes_new_key` (`product customers revoke-key`: 401), `owner_sees_revoked_keys` (both revoked, no secrets; the run stays on the key that started it), `owner_webhook_key_events` (one created, one rotated naming the key it replaces, two revoked by customer and owner; no secret in any payload) | Per-key monthly caps (`TestProductControlKeyCaps`), the charge hidden from a member without `billing:view` (apidserver test), the portal's browser UI |
| 169b | Product Control customer MCP server (internal; `product_control` flag, Application Auth and the operator's `product_control_customer_mcp_enabled` setting; ADR-20261223083954) | `TestProductControlMCP` (full tier; setup as `TestProductControlKeys`; the whole journey skips when the catalog's `mcp` block is refused with `product_customer_mcp_unavailable` or as an unknown field, or the MCP address answers 404, unless `GREGALE_JOURNEY_REQUIRE_PRODUCT_MCP=1`). Steps: `reserve_app`, `create_database`, `create_auth_app`, `publish_catalog` (starter catalog with `auth_app` and `"mcp": {}`), `sign_up`, `link_customer`, `customer_session`, `create_key` (`work:read` + `work:run`), `list_tools` (JSON-RPC `tools/list` on `/v1/product-control/customer/{slug}/mcp` with the key: `get_product`, `get_run`, `list_runs`, `cancel_run`, `start_export` requiring `max_price_millicents`), `no_key_is_challenged` (401 with `WWW-Authenticate` naming `resource_metadata`; that document names the server and its authorization server), `deploy_operation`, `read_price` (`get_product`: the next export costs €0.25), `start_above_max_price_is_refused` (one millicent under: "Not started", names the price, `list_runs` empty), `start_run` (at the price, with an `idempotency_key`), `retry_returns_same_run` (same key, also offering 0: the same run), `run_succeeds` (`get_run` until succeeded), `run_is_listed`, `charged_once` (the key's month: one start, one success, €0.25), `app_domain_serves_mcp` (`tools/list` at `https://<app>/mcp`), `custom_path_serves_mcp` (republish with `mcp.path` `/agents/mcp`; `tools/list` at that path on the app domain) | OAuth sign-in as a workspace member (needs the Auth app's `--oauth-org-resources` and a browser consent), `?workspace=`, custom domains, usage-priced features with `max_units`, `cancel_run`, a real MCP client |
| 169c | Product Control per-key monthly cap (internal; `product_control` flag and Application Auth; ADR-20261216185411) | `TestProductControlKeyCaps` (full tier; setup and skips as `TestProductControlKeys`). Steps: `reserve_app`, `create_database`, `create_auth_app`, `publish_catalog`, `owner_webhook` (names `product.cap_reached`), `sign_up`, `link_customer`, `customer_session`, `create_capped_key` (`monthly_starts: 1`), `key_list_shows_cap`, `deploy_operation`, `first_start_is_accepted`, `second_start_is_refused` (two more starts under new idempotency keys: 429 naming `product_key_monthly_starts`), `retry_of_first_start_returns_it` (the first idempotency key: the same run, not a refusal), `charged_once` (customer and owner key lists: one start, one success, €0.25), `owner_webhook_cap_reached_once` (one `product.cap_reached` naming the key, the cap and its limit, after two refusals) | `monthly_units` on a usage-priced feature, the plan-level `product_monthly_starts` and `product_usage_limit` caps, the cap's reset at the month's turn |
| — | Jobs over a bucket prefix (preview, `job-object-prefix-runs`) | `TestJobOverBucketPrefix`: `bucket_with_inputs` (S3 SDK puts `in/a.txt`, `in/b.txt`, `in/c.bin` and an existing `out/b.txt`), `create_job` (`amazon/aws-cli`, reads and writes through the run-scoped container credential), `run_over_prefix` (`job run --prefix --match '*.txt' --skip-if-exists 'out/{stem}.txt' --output-prefix out/ --wait`: one object selected, one skipped, one task), `task_wrote_its_output`, `credential_writes_only_under_output_prefix` (a write to `escaped/` is refused), `rerun_skips_done_outputs` (listing `empty`, no task) | `--per-task` batches, `--presign`, size and time filters, version pinning, incremental scheduled runs and checkpoints, cancelling while listing. It skips while the preview is not released to the account (`job_prefix_unavailable`) |
| 181 | Environment branches (beta; ADR-20261031193635) | `TestEnvironmentBranches`: `deploy_project`, `branch_production`, `branch_lists_under_parent`, `first_request_starts_the_branch`, `status_names_the_branch`, `extend_moves_the_expiry`, `reset_keeps_the_url` (the workload serves at the same URL after a reset), `delete_branch`, `production_unchanged`. `TestEnvironmentBranchData` (needs managed PostgreSQL and release commands): `attach_and_migrate`, `write_in_production`, `branch_production` (database copy ready), `branch_reads_production_rows`, `writes_stay_on_their_side` (a branch write stays out of production; a later production write stays out of the branch), `reset_copies_production_again`, `delete_branch`, `production_rows_unchanged`. `TestEnvironmentBranchPRPreviews` (needs `--github-repo`; ADR-20261113121342): `base_branch` (a two-service project branch of the fixture: web depends on api, each in its own directory), `deploy_project_from_base`, `branch_previews_on` (`github setup --preview-mode branch`), `open_pull_request`, `branch_serves_the_pull_request` (the GitHub App makes `pr-<N>`; production keeps the base), `push_rebuilds_only_the_changed_service` (a web-only push reaches the same branch URL and leaves api's branch deployment in place), `close_starts_the_grace`. All skip while branches are off | object-storage overlays, contained and simulated egress, private networks, capture restore, company projects, branch-preview fallback to app previews at the branch limit (would fill the plan's branch allowance), branch deletion when previews are turned off |
| — | Environments and promotions (beta; ADR-20261225141924) | `TestEnvironmentPromotion` (full tier): `deploy_production`, `create_database` (plans with two databases and release commands), `copy_production_to_staging` (`environment create --from`; nothing shared), `release_to_staging` (own URL and variables; production unchanged), `staging_has_its_own_rows`, `promote` (production runs staging's build with its own variables and rows), `skipped_release_command` (refused until `--skip-release-command`), `roll_back` (also in `environment history`), `api_key_cannot_unprotect`, `delete_staging` (the preview names the database copy), `production_unchanged` (a fresh boot after staging is gone). With an API key, which cannot promote into protected production, it checks that refusal (`api_key_cannot_promote_to_production`), that the key can ask a person and gets nothing when nobody answers (`api_key_asks_a_person_to_approve`), and promotes into an unprotected copy (`copy_production_to_live`). Run it on a Hobby fixture too: the owner's account has every preview on | resuming an interrupted promotion and concurrent promotions (apid tests), approval of a promotion into a protected environment (needs a signed-in person), bucket copies, company projects, promotion across several services |
| 182 | Unfinished deploy work: `gregale resume` without a URL, `GET /v1/unfinished` (ADR-20261219224215) | `TestUnfinishedDeployWork`: `review_first_deploy` (an unsubmitted first deploy saved locally), `resume_lists_it` (`--json resume` lists it with `start --resume RUN_ID`; every item names a next step), `plain_list_prints_commands`. `TestUnfinishedWaitingWork` (full tier): `stage_v2_without_traffic`, `resume_lists_staged_release` (the promote command), `schedule_it`, `resume_lists_schedule_instead` (a `scheduled_release` item with `wait` replaces the staged one), `cancel_schedule`, `resume_lists_staged_release_again` | first Git previews, split/rolling releases, release approvals, environment promotions, agent approvals and `gregale_context` `unfinished` (covered by apid, CLI and MCP unit tests) |
| 183 | Web agents: `gregale agent create`, `gregale agent update`, `gregale agent knowledge import`, `gregale agent connect`, `gregale agent settings`, `gregale agent checks` and `gregale agent questions` (ADR-20261223163000) | `TestWebAgent` (full tier): `ai_gateway_enabled`, `create` (stand-in key, never printed; both caps in the receipt), `only_the_site_may_show_it`, `visitor_sees_a_plain_error`, `signed_in_visitor` (`env set AGENT_USER_SECRET`; a token signed with another secret gets 401), `update_finds_nothing`, `learns_a_site` (five pages of the public docs, then a refresh), `slack_setup_link` (the link without secrets), `other_ai_apps_search_it` (`connect mcp` deploys; `search` over MCP finds a learned page), `hands_over_and_saves_questions` (`connect handoff` and `connect questions`; the chat says it is saved; an empty list), `changes_without_a_deploy` (skipped while `web-agents` is off; the running agent shows a new greeting, `restore` brings the old one back), `tests_a_change_first` (skipped while `web-agents` is off; with the stand-in key each question ends in an error with its reason, and nothing is published); with `GREGALE_E2E_WEB_AGENT_INTEGRATION`, `real_model_uses_a_page_tool`. `TestWebAgentFreePlan` (Free account only; skips while `ai_gateway_free_agents` is off; daily in `free-plan-journeys`): `create` (default caps), `shows_the_plan_limit` (1,000 calls a day), `a_call_reaches_claude_and_counts`, `own_lower_limit_stops_the_agent` (the visitor gets `limit_reached`; a refused call does not count), `one_integration_only`, `rest_of_the_gateway_refused`, `new_integration_keeps_the_day`; with `GREGALE_E2E_ANTHROPIC_KEY_FILE`, `real_model_answers` | the chat page and script tag in a browser, Free's 2 calls at once and its 1,000th call (Postgres tests in `pkg/outbound`), updating an agent from an older release, `POST /v1/web-agents`, the `web-agents` MCP tools and key page, a test run that passes and publishes, answers in a real Slack workspace or Discord server, a chat that reaches a person, a saved question, the daily cleanup |
| — | Disposable runs: `gregale run` (code runs preview, ADR-171; image runs ADR-1161) | `TestDisposableCodeRuns` (full tier): `code_runs_enabled` (`runs capabilities`; skips when the plan has no runs), `python_run`, `node_run`, `typescript_file` (`--file job.ts` in both Node runtimes), `runs_execute_concurrently` (4 runs overlap; skips on plans allowing fewer), `timed_out_run_is_billed` (nonzero `usage.wall_time_ms`), `usage_reports_cpu_and_memory` (`usage.cpu_time_ms` and `usage.peak_memory_mb` of a succeeded and a failed run), `default_runs_start_from_templates` (a default-shape run in each runtime reports `start_path: template` within 6 tries; skips when receipts have no `start_path`), `no_network` (an outbound connection fails), `failing_program` (exit 3 is not succeeded), `detached_run_listed_and_read` (`runs get`, `runs list`), `cancel` (`runs cancel` ends a sleeping run cancelled). `TestRunExtensions` (full tier; each check skips while `runs capabilities` does not offer the feature): `numpy_and_pandas` (profile `python-data-v1`), `stored_files_and_schemas` (2 MiB input file, stored output, input refused by its schema), `five_minute_class` (a run outlives the standard class), `named_hosts` (`--allow-host example.com` reaches that host's web ports and no other host, port, raw address or outside DNS answer; without the flag nothing is reachable), `own_packages` (builds a hash-pinned environment and imports from it). `TestImageRuns` (full tier): `image_runs_enabled` (`run --image alpine:3.20 echo`: output and pinned digest; skips when the plan has no jobs), `exit_code_passes_through`, `env_user_workdir` (`-e`, `-u`, `-w`), `detached_cancel` (`run -d`, `job cancel`). `TestImageRunsPrivateRegistry` (full tier, needs the private-image fixture): `no_credential_refused` (runs first; a leftover runner job is deleted), `username_and_password_stdin`, `docker_config`; the password never appears in output and the runner job is deleted afterwards. `TestRunsFreePlan` (Free accounts only, daily in `free-plan-journeys`): `image_run_refused` (402 `jobs_not_allowed` with a plans link), `plain_code_run` (a node24 run succeeds; skips until `runs capabilities` entitles Free), `named_hosts_refused`. `code_runs_enabled` is a known failure while code runs are off on production; image runs are on (TestImageRuns 4/4 on production 2026-12-10) | interactive `-it` (needs a terminal), `--dir` bundles, inline artifacts, npm and system-package environments |

## Regression journeys

`--wait` alone selects async submission in the invocation family journeys,
including timeout and interruption; explicit async contradictions are covered
by CLI validation tests.

`TestInvocationFamilyIsolatedAPI` exercises submission, list, get and wait through
the single `invocation` family. The invocation wait journeys also use its
canonical `run` leaf; unit routing tests cover the earlier `invoke` spelling
and apps named after lifecycle verbs.

`TestInvokeIdempotencyKeyLiveAPI` covers async CLI receipt replay and changed-input
refusal against the deployed API. `TestInvokeIdempotencyKeyIsolatedAPI` checks
human/JSON key validation before network access and explicit-key submission.
The live check requires a plan that permits async invocation.

`TestBazaarRegressions` replays the bugs that three rounds of deploying a
multi-service project (bazaar) by hand found, one subtest per area, each
check naming the change that fixed it (#5934, #6001, #6060): an
unpublished Compose service created internal with its `gregale.yaml`
workflows (rows 19, 65); a burst over a throttle rule answered 429, never
503, and a cache hit sending each `X-RateLimit-*` header once (row 74); an
alias whose revision a rollback superseded answering 409 (row 24); a job
that exits at once keeping its output, its command given after `--`; the
standalone default RAM; and `metrics --services` explaining a hidden
service map. A check fails on a release cut before its fix.

The same preview journey can select hosted source publication with
`--mcp-hosted-tool-lifecycle`: remote starter retrieval, connection-owned archive
upload, verified publication by a separate publishing key and native receipt
recovery before exact grants and invocation. This remains opt-in preview coverage.

`TestJSONInputLocationsIsolatedAPI` adds GA row 156 coverage for shared JSON
input diagnostics: inline/file/stdin sources, human and JSON errors, CRLF
locations, omitted payload values and zero API calls on malformed input.
`TestJSONInputValidPayloadIsolatedAPI` verifies that the built CLI still sends
valid input with large numbers and Unicode text intact.

`TestExportDiffExplainIsolatedCLI` extends row 156: offline JSON Pointer field
explanations, human and environment JSON, exact integer drift, whole-field
subtree changes, empty explanations, opt-in/false behavior, CI exits, help,
invalid-input privacy, unchanged files and zero API requests. A core-only pass
does not qualify the built-CLI journey.

`TestExportDiffIgnoreIsolatedCLI` extends row 156: explicit exact-path exclusions,
visible deduplicated policy, ignored-only CI success, remaining exact-number
drift and explanations, human/environment JSON, protected IDs, record additions,
invalid excluded data, help, unchanged inputs and zero API requests. Core tests
do not establish built-CLI journey qualification.

Moving a project or app between organizations (ADR-20261129140000, dark
behind `org_resource_moves`) is not a GA row. `TestOrgMoveBrowserHandoff`
covers the CLI hand-off to the confirm page: `project move` and `app move`
print the page URL and send no move with the key. The move itself needs a
browser sign-in with step-up, which the journeys do not drive; PostgreSQL
contract tests in `pkg/state` cover what moves, the blockers and the plan fit.

## First-hour acceptance lane

`TestFirstHourCLI` is separately opt-in: private response evidence, anonymous
refusal, source edit, interruption and continuation of the accepted release,
failed-startup diagnosis, repair and verified cleanup. The
[first-hour guide](../../docs/first-hour-acceptance.md) defines the measurements
and the separate human install/login and interactive Start checks. A deployed
scripted run does not qualify those human lanes or all account plans.
