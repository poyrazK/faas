# ADR 20261224150000 · Customer outreach: email the customer when a signal fires

- **Status:** accepted 2026-12-24 (owner decisions)
- **Date:** 2026-12-24
- **Amends:** ADR-20261209093623 (Customer 360), ADR-20261220191127 (health
  score), ADR-20261223121500 (upgrade signals)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

Gregale knows when a platform tenant keeps reaching its plan's limits, has a
trial about to end, owes an overdue statement or is losing health. All of it
goes to the owner: Customer 360 and Slack starters. The customer hears
nothing unless the owner writes to it by hand.

Product Control already mails its own customers about trials and payment, with
consent and unsubscribe. This record covers platform tenants only and changes
nothing there.

## Decision

### 1. Four triggers (owner decision 1)

| Trigger | Fires when |
|---|---|
| `trial_ending` | the trial ends within `CustomerHealthTrialEndingAhead` (3 days) and no plan was assigned since it started |
| `statement_overdue` | an exported statement is unpaid past its due date, by a fresh payment status (the health score's rule) |
| `upgrade` | the tenant is an upgrade signal **and** a self-serve plan would help |
| `health_drop` | `customer.health_dropped` was published in the last UTC day |

An upgrade signal that no plan fixes sends nothing: a link would not help.
`upgrade` needs the `upgrade-signals` capability and `health_drop` needs
`customer-health`; without it the trigger reports that it is unavailable.

When several fire, the first in the table's order that is not off is used,
even while §4 holds it back: a customer with an overdue statement is not sold
a bigger plan instead. A suspended tenant is told only of an overdue
statement. A customer that cannot be mailed (§2) gets no draft.

### 2. Gregale sends it, through the owner's Auth app (owner decision 2)

The mail goes out through `POST /admin/v1/orgs/{org}/notify` of the Auth app
whose organization the tenant is. So it uses the owner's own sender, email
provider and `customer_update` template, reaches the organization's owners
and admins, and Gregale stores no customer address.

The owner gives Gregale an admin key of that app with the scope
`members:notify`, which can do nothing else. It is sealed at rest and never
read back. A tenant with no linked organization cannot be mailed; the
overview says so.

### 3. Each trigger is off, draft or automatic (owner decision 3)

Every trigger starts `off`. `draft` queues a message the owner approves or
dismisses; `auto` sends it. Turning a trigger on without a mode picks
`draft`.

A draft expires after `CustomerOutreachDraftTTL` (7 days), a trial's at the
trial's end. The cause is checked again just before sending, so a customer
that has since upgraded or paid is not mailed. A message about another plan
or trial end than today's is dropped too, and the next pass writes a right
one. A health drop still counts while the score is `CustomerHealthDropPoints`
below its high from before the message.

### 4. At most one per customer per 7 days (owner decision 4)

- One customer gets at most one outreach email in
  `CustomerOutreachInterval` (7 days), and the same trigger at most once in
  `CustomerOutreachTriggerInterval` (30 days).
- `trial_ending` ignores the 7 days, not the 30: its date cannot wait. It
  still counts for the emails after it.
- A dismissed draft counts as that trigger's email, so it is not drafted
  again an hour later.

The database enforces this when a message is created and again when it is
claimed, so replicas and a late approval cannot get past it. A send whose
answer was lost counts as sent.

### 5. The customer can say stop

Every message ends with a link to stop these emails. It opens a page with a
button, because mail scanners follow links. Pressing it stops all four
triggers for that customer, open drafts included. The choice is the whole
organization's, not one person's. The owner can also set it, and only the
owner can clear it.

The law on commercial email also asks for a postal address. It belongs in the
owner's `customer_update` template, and the docs say so before a trigger is
turned on.

### 6. The text

Each trigger has a built-in title and body. The owner can replace either with
its own, using `{{customer}}`, `{{plan}}`, `{{link}}` and `{{date}}` where the
trigger has them. The stop link is always added. A customer that cannot
choose a plan itself has no link: an ending trial then asks it to get in
touch, also in place of an owner's text that uses `{{link}}`.

`health_drop` never mentions a score: it asks whether something is wrong.
The upgrade link in a message opens for `CustomerOutreachLinkTTL` (7 days)
instead of 24 hours, as mail is read late.

### 7. Sending once

The rendered message is sealed and stored before the first attempt, and every
retry sends those bytes with the outreach ID as the idempotency key. A
provider that honours the key therefore mails each member once. A send is
tried at most `CustomerOutreachMaxAttempts` (5) times. A refusal that
retrying cannot fix, such as a revoked key, fails at once, says why and does
not use up the customer's 7 days. That trigger then waits
`CustomerOutreachFailedPause` (24 hours) for the customer, or until the owner
saves a new key, so the hourly pass does not repeat the failure.

The Auth app mails members one by one, so a 5xx may have reached some of them:
it counts as sent if no retry succeeds. An organization with no owner or
admin to mail fails with `no_organization`. The key goes only to the app's
hostname on the platform's domain and never follows a redirect.

The sealed bytes are deleted when the message finishes. Finished messages are
kept `CustomerOutreachHistoryDays` (400).

### 8. Gate

The capability `customer-outreach` (internal, parent `customer-360`) gates the
settings, the pass and the sender. Turning it off stops queued messages too.
The stop page always works: its route belongs to `notification-emails`,
which is generally available, and not to this capability.

### 9. What the owner works with

`/v1/account/customer-outreach` lists the triggers and connected Auth apps,
changes a trigger, saves or removes an app's key, and lists, previews,
approves and dismisses messages. `gregale api tenant outreach` does the same.
A key is written, never returned. Only an app with a linked organization
takes one.

A preview is the text as it would be sent now, with placeholders for the two
links: a real link would work for whoever reads the preview. When the message
would not go out, the preview gives the reason instead (`cause_gone`,
`no_organization` or `no_key`). Customer 360 shows a customer's latest
messages, whether it stopped them, and what blocks one.

## Consequences

- The signals reach the person who can act on them, in the owner's name.
- An owner without Gregale Auth cannot use this. The events and workflow
  starters remain for them.
- One admin of a customer can stop the emails for all its admins. That is the
  safe mistake to make.
- New tables and optional fields only: N-1 is unaffected.
- Whether an email led to an upgrade is not measured here. The sent row keeps
  the trigger, plan and time that a later record needs.

## Slices

1. Tables and store: settings, keys, messages, limits and opt-outs.
2. The hourly pass that drafts and queues, and the texts.
3. The sender, the stop page and the longer upgrade link.
4. API and `gregale api tenant outreach`; the Customer 360 part.
5. Docs and a journey.
