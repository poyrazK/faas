# ADR-20261128120000 · Organizations: invitations and plan changes must fit the seats, and `--org` lists the team's apps

- **Status:** accepted
- **Date:** 2026-11-28
- **Scope:** `pkg/apid/orgseats`, `pkg/apid/apidserver` (invite, accept, org plan change, org app list), `pkg/state` (accept sentinel), `pkg/api` (client app list, errors), `cmd/gregale` (`org` commands), dashboard invitation page, `docs/account.md`
- **Amends:** ADR-061 (organizations; plan caps), ADR-20261127200000 (seats and `--org`)

## Context

A second review of organizations on 2026-11-28 found more dead ends:

1. The pending-invitation cap is separate from the member cap. An organization whose members and pending invitations already fill its seats still minted invitations, and every one failed at accept.
2. The same email could be invited many times, and a member's email could be invited. Each invitation held a pending slot.
3. A plan change did not look at the members. A 30-member organization could move to Hobby (10 seats) or Free and keep everyone.
4. Accepting a live invitation while signed in with another email answered "unknown, already consumed, or revoked". The invitee could not tell that they were on the wrong account.
5. `GET /v1/apps` lists the apps the caller created. With `--org`, a teammate saw their own apps, not the team's, and no CLI command read `GET /v1/orgs/{slug}/apps`.
6. `org delete` promised a restore that does not exist, `org seat-usage` printed "1 used of 0" on Free, and `org members list` refused `--org`.

## Decision

1. **An invitation that could never be accepted is refused when it is made** (`orgseats.InviteProblem`):
   - an email that belongs to an active member: `409 org_already_member`;
   - an email with a pending invitation: `409 conflict`, revoke it first;
   - members plus pending invitations already at the plan's member seats: `403 org_invitation_cap_exceeded`. The inviter is a member, so the detail gives the numbers.

   The store's cap inside the accept transaction stays the back-stop for racing accepts.
2. **A plan change must fit the team** (`orgseats.DowngradeProblem`, on `PATCH /v1/orgs/{slug}/plan`). It is refused with `409 conflict` when the active members exceed the target plan's seats, or the pending invitations exceed its pending cap. The detail says how many members to remove and invitations to revoke. The owner always keeps a seat, so a Free organization holds its owner alone. Subscription ends that the billing provider drives are not refused. An organization already over a cap keeps its members.
3. **An accept with another email names the account to use.** The store returns `ErrOrgInvitationEmailMismatch`, which wraps `ErrOrgInvitationInvalid`, for a live invitation made for another email. apid answers `403 org_invitation_email_mismatch` with the invited email masked and the signed-in email. The dashboard's invitation page compares the two before offering Accept. Terminal invitations still collapse to `410 org_invitation_invalid`.
4. **`--org` lists the organization's apps.** `ListApps` under `--org` reads `GET /v1/orgs/{slug}/apps`, which now also returns each app's `url`. A filtered (selector) app list has no organization form and is refused under `--org`.
5. `org delete` says the organization cannot be restored and that its apps go first. `org seat-usage` on a plan with no seats says the owner holds the only seat and names the upgrade. `org members list` takes `--org` like its siblings.

## Consequences

- Inviting fails fast on a full organization, and the error says how to free a seat.
- Owners downgrading a team must first remove members or revoke invitations.
- The organization app list carries fewer fields than an app (no deployment availability or labels). `gregale --org X apps` shows what it has.
