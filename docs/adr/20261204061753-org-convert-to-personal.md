# ADR-20261204061753 · Convert an organization to a personal account

- **Status:** accepted
- **Date:** 2026-12-04
- **Scope:** `pkg/state` (one-transaction conversion), `pkg/apid/orgmoves` (conversion over the move rules), `pkg/apid/apidserver` (convert route and confirm page), `cmd/gregale` (`org convert`), `docs/account.md`
- **Uses:** ADR-061 (organizations; replaces its "personal-org downgrade" sketch), ADR-20261129140000 (moving resources between organizations), ADR-20261129100000 (organization-owned API keys), ADR-20261128150000 (owner actions in the browser)

## Context

A team that shrinks to one person keeps paying for, and managing, an
organization that is now just them. ADR-061 sketched a "convert to personal"
that flips the organization's `personal` flag. That cannot work: every account
already has exactly one personal organization (`orgs_one_personal_per_account_uniq`),
created at sign-up. What the owner wants is their projects and apps in their
own account and the organization gone.

ADR-20261129140000 already moves a project, or an app outside a project, with
its bound resources from one organization to another, including into the
caller's personal account when the resources live in the caller's namespace
(rule 9).

## Decision

1. **Convert = move everything home, then delete.** `POST /v1/orgs/{slug}/convert`
   moves every project and every app outside a project from the organization
   into the caller's personal account, then deletes the organization as
   `DELETE /v1/orgs/{slug}` does. One request; the owner does not move things
   one by one.
2. **Who.** The caller must be the organization's only active member and an
   owner, signed in in a browser with a recent sign-in (as for deleting an
   organization). The CLI (`gregale org convert --org SLUG`) opens the confirm
   page; the page runs a dry run first and lists what would move. Pending
   invitations are revoked by the conversion.
3. **One transaction for the moves.** Every project and standalone app moves in
   a single transaction, each with the checks of ADR-20261129140000 (blockers,
   locks, fit). Because they share the transaction, each fit check counts what
   the earlier moves added, so the personal plan must fit everything at once;
   either everything moves or nothing does.
4. **Refusals name what to fix.** The conversion refuses, listing every
   resource of the kind it hit (resources in other namespaces are checked
   before anything moves, unbound data after the moves), when:
   - an app or project lives in another account's namespace (a member who has
     left created it; rule 9 of ADR-20261129140000): delete it or move it to
     another organization first;
   - a managed database, cache or object bucket is bound to no app, so no move
     carries it: delete it or bind it first;
   - the personal plan does not fit what would move (apps, RAM, crons,
     databases): upgrade the personal plan first.
5. **Keys are revoked.** The organization's API keys are revoked in the same
   transaction and their creators are mailed. No organization key becomes a
   personal key: a CI key would otherwise silently reach everything else in
   the person's account.
6. **Billing.** Usage up to the conversion stays with the organization
   (ADR-20261129140000 rule 5). The organization's subscription is cancelled
   at the end of the billing period, as deleting an organization or
   downgrading to Free does today; nothing is prorated.
7. **After the moves.** The deletion runs after the moves commit. If it fails
   (billing provider down), the organization is left empty and the owner
   retries: a conversion with nothing to move only deletes, and records and
   mails nothing again. If something was added to the organization during the
   conversion, the deletion refuses and converting again moves it. Each move
   is recorded in the activity feeds as a single move is; the owner gets one
   summary mail instead of a mail per move; the audit log records one
   `org.converted_to_personal` event, and each other revoked key's creator
   gets one mail naming their keys.
8. **Rollout.** The route is behind the `org_resource_moves` flag, the same
   flag as moves, since a conversion is a set of moves.

## Consequences

- A conversion cannot be undone in one step: the organization is deleted.
  The owner can create a new organization and move projects into it.
- A large organization's conversion holds row locks on all its apps for one
  transaction; organizations that can convert have one member, so they are
  small.
- ADR-061's "personal-org downgrade" section is replaced by this ADR.
