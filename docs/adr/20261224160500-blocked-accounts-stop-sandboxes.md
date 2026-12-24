# A blocked account's sandboxes stop

Date: 2026-12-24
Status: Accepted (owner 2026-12-24)
Amends: ADR-20261027090013 (sandbox sessions, claiming);
ADR-361 decision 6 (the abuse hold's enforcement and drain)

## Context

An account can be blocked in three ways: suspended, held for abuse
(ADR-361) or waiting for deletion. Each of them parks the account's apps and
refuses its API calls and inbound traffic. A sandbox session is not an app,
so none of them stopped one:

- A running session kept its VM until its own limit: 24 hours for an
  ephemeral session on Scale, 7 days for a persistent one. For an abuse hold
  that means the traffic that caused it goes on.
- A queued session still started, because agentd reads the account's plan and
  load but not its status.

Only a Free account stopped for its used-up allowance had its sessions
stopped (ADR-20261214155209 amendment 1, decision 2).

## Decision

1. **The guard pass stops them.** apid's sandbox pass, which already runs
   every 30 seconds, lists the accounts (and organizations) that are
   suspended, held or waiting for deletion and still have a session queued or
   running. It treats them as it treats a used-up allowance: queued sessions
   close, running sessions that keep nothing are asked to close, and running
   persistent sessions are asked to pause. Each closed session's
   `outcome_code` is `account_suspended`, `account_abuse_hold` or
   `account_deleted`, and each stop is audited as `sandbox.account_stopped`.
2. **Persistent sessions pause; they are not destroyed.** An operator can lift
   a suspension or a hold, and an owner can take back a deletion within its
   grace period. A persistent session's disk exists nowhere else, so
   destroying it would lose the customer's work over a block that may be
   lifted. This differs from ADR-361's drain, which destroys a held account's
   app instances: an app cold-starts from its image and loses nothing. A
   paused session runs nothing, and only its owner can resume it, after the
   block is lifted. An operator who wants it gone uses
   `gregalectl accounts close-sandboxes`.
3. **agentd starts nothing for a blocked account.** A claim passes over an
   account that is suspended, held or waiting for deletion, so a session
   queued or resumed between two passes does not boot. This covers the Free
   allowance stop too.
4. **A gateway cannot resume one.** Resuming a paused session for a data-plane
   call, a preview or a file link is refused for a held account, as it was
   for a suspended or deleting one.

## Consequences

- A blocked account's sandbox VM is gone within about 30 seconds, plus the
  time a persistent session needs to pause.
- vmmd can refuse a pause. agentd asks again until the session's run limit and
  then ends it, so an operator who cannot wait closes the sessions by hand.
- Hosted agent runs (behind the `agents` flag) are not covered: a queued run of
  a blocked account still starts, and a running one ends at its own timeout.

## Rejected alternatives

- **Close sessions in each path that blocks an account.** There are five
  (operator suspend, operator hold, schedd's own hold, account deletion,
  organization deletion) in three daemons, and the next one would be missed
  again. The pass reads the resulting state, whoever set it.
- **Close persistent sessions too.** It frees their storage sooner, but a
  mistaken hold would delete a customer's work.
