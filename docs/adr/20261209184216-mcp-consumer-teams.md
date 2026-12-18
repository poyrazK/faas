# ADR-20261209184216: Consumer teams for sold MCP servers and APIs

- Status: Proposed (dark behind the `api_consumer_teams` platform flag and a
  per-plan member cap)
- Date: 2026-12-09
- Related: ADR-120 (consumer keys), ADR-849 (consumer usage alerts),
  ADR-20261123192254 (MCP consumer controls), ADR-20261124094745 (self-serve
  MCP consumers), ADR-20261206150000 (per-consumer upstream credentials),
  ADR-20261209184217 (status and consumer email)

## Context

A sold MCP server's customer is an `api_consumer`: one subscription, one
plan, one Stripe customer, its keys, its quotas and its upstream
credentials. Every consumer is one person. A company that wants five
engineers on a server today either shares one key (no per-person usage, no
way to remove one person) or buys five subscriptions (five bills, five
separate quotas). Business buyers ask for one subscription with members
first.

Most of what a team needs already belongs to the consumer: the plan, the
usage pool and its caps, statements, the Stripe customer, upstream
credentials. `api_consumer_identities` already maps several sign-in
identities to one consumer row. What is missing is people: who belongs,
with what role, and how they join and leave.

## Decision

Owner choices (2026-12-09): a team buys **one subscription**, and the seller
sets how many members each plan allows; usage is a **shared pool**, and a
team admin sees per-member usage and may cap a member; Gregale emails
invites when the seller turns consumer email on (ADR-20261209184217 §5).

### 1. A team is a consumer with members

No new billing entity. The consumer stays the unit of plan, quota,
statements, Stripe customer and credentials. New table
`api_consumer_members` (id, account, app, consumer, role, email,
identity_id, status, monthly_unit_cap, invite token hash, invite expiry,
invited_by, created_at, joined_at, removed_at):

- **Roles.** `owner` (exactly one; billing, plan changes, transfer),
  `admin` (invite, remove, change roles below owner, keys, upstream
  credentials), `member` (own keys, own usage).
- **Status.** `invited`, `active`, `removed`. Removed rows stay for
  attribution of past usage.
- **Existing consumers** get their owner row lazily, the first time any
  team action or member attribution needs it, so there is no backfill.
  Until then the consumer behaves exactly as today.

### 2. Member cap per plan

`api_consumer_plans.max_members integer NOT NULL DEFAULT 1`. `1` is
today's single-user consumer; teams exist only on plans above 1. The seller
sets it with `gregale api consumer plan set PLAN --members N` (flag-gated).
Hard ceiling `api.ConsumerTeamMembersMax = 100` in `pkg/api/limits.go`.

- Active plus invited members count against the cap. An invite past it is
  `409 consumer_team_member_cap` with limit and observed value.
- A plan change to a plan with fewer seats than active members is refused
  (`409 consumer_team_over_member_cap`) until an admin removes members.
  The seller's own plan assignment is refused the same way.
- No per-seat price. The plan's price is the team's price.

### 3. Keys and identities belong to members

- `consumer_keys.member_id uuid NULL`. A key without one belongs to the
  owner (every key issued before this ADR). A member creates and revokes
  only their own keys; owner and admins see all of the team's keys.
  Removing a member revokes their keys in the same transaction.
- `api_consumer_identities` gain `member_id`. An OAuth identity that joins
  a team points at the team's consumer with its member row (the same move
  as ADR-20261124094745 §4's linking).
- The gateway learns the member with the consumer: the key or identity
  lookup that already returns `ConsumerID` also returns `MemberID`.
  Requests are still admitted and billed per consumer, so the shared pool
  needs no gateway change beyond attribution.

### 4. Joining

An owner or admin invites by email (hosted team page, consumer API, CLI).
Each invite carries a random token (stored hashed, valid
`api.ConsumerTeamInviteTTL = 7 days`, at most
`api.ConsumerTeamInvitesPerHour = 20` per team). The join URL is
`/v1/consumer-signup/APP/join?token=…`.

- **Key apps.** The join page accepts the invite and shows the new
  member's first key once, like sign-up does.
- **OAuth apps.** The join page tells the invitee to connect the server in
  their MCP client. On the next identity lookup, apid matches a pending
  invite to the identity only when the issuer's token says the email is
  verified (`email_verified: true`) and it equals the invited address
  (case-folded). An unverified email never joins a team (the reason
  ADR-20261124094745 §4 refuses email matching still holds for typed-in
  addresses).
- **Leaving a solo consumer.** An invitee who already has their own free
  consumer for the app moves into the team; the old consumer closes as
  `linked:<id>` like a linked enrollment. One with a paid plan is refused
  (`409 consumer_team_join_has_subscription`) until they cancel it, so no
  one pays twice by accident.
- The invite email (when the seller turned consumer email on) carries the
  join URL. Otherwise, and always in the API response, the admin gets the
  URL to share.

### 5. Shared pool and member caps

- The plan's caps (requests per minute, units per month, per-tool caps,
  spend caps) stay per consumer, so the whole team shares them.
- Usage events carry `member_id`; apid rolls them into
  `api_consumer_member_usage_days` (consumer, member, UTC day, requests,
  errors, billable units), kept 400 days.
- `monthly_unit_cap` on a member (0 = none) is enforced in the same
  admission transaction as the plan's monthly cap: a member over their cap
  gets `429 consumer_member_limit_exceeded` while the rest of the team
  keeps working. The team's upgrade link is sent only to owner and admins.
- Usage alerts (ADR-849) stay per consumer; the webhook gains `member_id`
  of the request that crossed the threshold.

### 6. Surfaces

- **Consumer API** (consumer key; role checked per call):
  `GET/POST /v1/consumer-team/APP/members`, `PATCH/DELETE …/members/ID`,
  `POST …/transfer`, `GET /v1/consumer-team/APP/usage?months=N` (per
  member). OAuth consumers use the hosted page.
- **Hosted page** `/v1/consumer-signup/APP/team?token=…`, opened by a link
  token like the credentials page's (HMAC over consumer, member, app,
  purpose `team`, expiry; 1 hour). The key page and the upgrade page link
  to it.
- **CLI** `gregale consumer team list|invite|remove|role|transfer|usage`.
- **Seller** sees team size per consumer (`gregale api consumer show`,
  seller stats count teams), never members' emails unless they are the
  consumer's billing contact.
- **Webhooks** `consumer.member_joined`, `consumer.member_removed` through
  the app webhook outbox.
- Upstream credentials (ADR-20261206150000) stay per consumer: one set for
  the whole team, managed by owner and admins.

### 7. Rollout

- `api_consumer_teams` platform flag gates `--members` above 1. Without it
  no plan can have teams, so nothing else changes.
- Withdrawing the flag stops new invites; existing teams keep working.

## Slices

1. Schema (members, plan `max_members`, key and identity `member_id`,
   member usage days), limits, state store with Mem/Pg contract tests.
   Built: migrations `20261218143450100`–`500`, `api.ConsumerTeam*` in
   `pkg/api/limits.go`, `state.APIConsumerTeamStore`
   (`pkg/state/api_consumer_members.go`). The store creates the owner row
   lazily inside the first invite, retires expired invites before counting
   seats, and stores only the invite token's hash. Clone copies of keys do
   not carry `member_id`, because members are not cloned.
2. apid: plan `--members`, consumer team API, invites, join page for key
   apps, hosted team page, CLI.
   Built: `pkg/apid/consumerteam` (consumer API `/v1/consumer-team/APP/…`,
   join at `/v1/consumer-signup/APP/join`, hosted page at
   `/v1/consumer-signup/APP/team`), `gregale api consumer plan-update
   --members N` for the seller, and `gregale mcp server team
   list|invite|remove|role|cap|transfer|usage` for members, next to the
   other consumer-key verbs under `mcp server` instead of the `consumer
   team` the Surfaces section names. A plan change that leaves the team with
   more seats than the plan allows is refused on all three paths (seller
   assignment, upgrade page, billing self-service). A member's first key
   takes the sign-up key scopes, or on an API without self-serve sign-up the
   owner's key scopes without `admin` and `billing`. Members manage no keys
   of their own yet: consumers have no key API today.
3. Gateway attribution (`MemberID` on lookups and usage events), member
   usage rollup, member caps in admission, OAuth join on verified email.
   Built: the key lookup returns the key's member, or for a member-less key
   the consumer's owner member, so solo consumers (no team rows) carry no
   member and cost no rollup write. OAuth enrollment answers the member
   bound to the identity, else the owner (`EnrollOAuthConsumerResponse.
   member_id`). Usage events carry `member_id` (`ConsumerUsageEvent` field
   23); apid adds an applied event to the member's day after recording it,
   so a redelivery is not counted twice and a failed rollup never fails the
   bill. The plan policy carries the team's active members; a capped
   member is admitted against `api_consumer_member_admissions` (migration
   `20261218143450600`), locked after the consumer's and route's rows, and
   a denial consumes nothing and crosses no team alert. The plan refusal's
   upgrade link goes only to owners and admins; the member-cap 429 carries
   none. The OAuth join runs inside enrollment: an invite found by the
   verified address is accepted in the same transaction that links the
   identity to the team (`APIConsumerIdentityLink.InviteMemberID`), which
   closes the caller's own free consumer as `linked:<id>`. The OAuth path
   has no response to put a `409 consumer_team_join_has_subscription` on,
   so a caller whose own consumer is on a paid plan stays on it, the invite
   stays pending, and apid audits `api_consumer.member_join_refused`. A
   caller enrolled before the invite joins at the gateway's next OAuth
   lookup, after its cached answer expires. Removing a member also deletes
   the OAuth identity bound to them, in the same transaction as the key
   revocation, so they lose the team within the gateway's 15 s OAuth cache
   and their next sign-in enrolls on their own.
4. Invite email (needs ADR-20261209184217 §5), webhooks, docs, journey
   (`tests/journeys`: invite, join, member key call, member cap 429,
   remove revokes key).
   Built: the invite is emailed when the seller turned consumer email on
   and the server status is released (ADR-20261209184217 §5); the answer's
   `emailed` says whether it was sent, and `join_url` is always there. The
   invite email has no unsubscribe link and does not count against the
   server's daily email limit: a person on the team asked for this one
   message, and the invite rate (`api.ConsumerTeamInvitesPerHour`) bounds
   it. A failed send is logged and leaves the invite valid.
   `consumer.member_joined` is enqueued in the transaction that activates
   the member (key join and OAuth join), `consumer.member_removed` in the
   one that removes a joined member; a withdrawn invite sends nothing. The
   source id is the member id, so each fires once per member. Migrations
   `20261218143450700`–`900` widen the outbox event CHECK in three steps.
   `consumer.usage_threshold` carries `member_id` for a team member's call
   (not stored on the alert row). Journey `TestConsumerTeams`.

## Compatibility

Expand-only migrations; `max_members` defaults to 1, so every existing plan
and consumer behaves as before. New proto fields optional; new pkg/api JSON
keys `omitempty`. An older gateway sends no `member_id`: its usage is the
owner's, and member caps are not enforced on it (shared pool still is).

## Consequences

- Sellers can sell to companies: one bill, one quota, people come and go.
- Per-person usage and caps without per-seat billing.
- Cost: one more table read on identity/key lookup (cached with the
  consumer), one more row per member per day, and a second cap check in
  admission only for members that have one.
