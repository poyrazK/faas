# ADR-20261129100000 · A shared organization's API keys belong to the organization

- **Status:** accepted
- **Date:** 2026-11-29
- **Amends:** migration 20261018003100001 (removing a member revokes the
  member's organization credentials), org features review round 2
  (2026-11-28).

## Context

An organization API key was its minter's key. It authenticated as the minter's
account, every request checked the minter's current membership and role, and
removing the minter revoked the key in the same transaction
(`revoke_removed_org_member_credentials`). An organization that wires a key
into CI therefore lost CI the moment the member who minted it left or was
removed, with nothing warning the team beforehand. No path moves a key to
another member. The owner chose (2026-11-28) keys that belong to the
organization.

## Decision

1. `api_keys.org_role` (owner, admin, developer, viewer, billing; NULL
   otherwise) marks a key the organization owns. A key minted in a shared
   organization takes its minter's role; the create request may name another
   member role (`role`, CLI `--role`; only owners and admins mint
   organization keys), recorded in `org_role_chosen`. A rotation keeps its
   predecessor's role and choice. A
   `BEFORE INSERT` trigger (`api_keys_default_org_role`) assigns the default,
   so every writer agrees. Personal keys and an agent's sign-in key
   (`mcp-login`, which belongs to the person's agent) have none.
2. While the minter is an active member, a request through the key acts with
   the minter's current role, capped by a chosen role, fenced by both the
   minter's membership (as before) and the key row. An owner's key still
   does owner work, a promoted minter's keys gain the new role, and a
   demoted minter's keys lose it at once.
3. The stored role follows the minter (`org_member_keys_narrowed`): a key
   with the minter's role takes their new role, a chosen role only narrows,
   and removing a member caps their keys at admin. A key never keeps more
   than its minter last had; a transferred-away owner's keys become admin
   keys.
4. Removing a member no longer revokes the keys the organization owns. Once
   the minter is not a member, a request through the key acts with the key's
   role, fenced by the key row alone (`FOR SHARE`), so revoking the key still
   orders against an in-flight write. `check_org_credential_membership` lets
   such a key rotate and change status without its minter; minting a new
   key still needs an active member.
5. The key's rows still name the minter (`account_id`) for audit and
   listing; key listings and reads show the role. An admin revokes it like
   any key (`gregale org key delete`).
6. An organization key cannot make its minter leave the organization
   (`POST /v1/orgs/{slug}/leave` refuses it with 403).
7. Existing live keys of shared organizations whose minter is an active
   member become the organization's with that member's current role. Keys
   already revoked with a departed member stay revoked.

## Consequences

- CI keeps working when the person who set it up leaves. That person may
  still hold the key's plaintext: the team revokes and recreates the keys a
  departing member made, deliberately, instead of losing them by accident.
- Only the key itself (or its minter while a member) rotates it; admins
  revoke it.
- While its minter is a member, a key is held out by the organization's
  two-factor requirement as the minter is. Once the minter has left, the key
  is not: the requirement is about people signing in.
- Deleting the minter's account still deletes their keys (`ON DELETE
  CASCADE`); leaving or removal does not.

## Rollout

Data first: the migration adds the column, triggers and backfill (expand).
apid N-1 ignores the column and keeps checking the minter's membership, so
during the window a departed minter's key is refused by old apids and
accepted by new ones. The CLI's `--role` needs the new apid.

## Amendment 1 (2026-12-18): only the CLI login key crosses into a company organization

Organization routes (`/v1/orgs/{slug}/…`: members, invites, keys, plan,
billing, settings) admitted any key bound to the caller's personal
organization as the caller (`appaccess.keyMayActOnOrg`), and protected
environments counted any such key as the person (`keyActsAsHolder`,
ADR-20261205155648 decision 4). Project and app routes had already been
narrowed to the key `gregale login` mints (ADR-20261205155648 amendment 3),
so an MCP login key or a CI key minted in a personal workspace could not
deploy a company app but could still invite members, mint company keys or
approve a held change.

The owner chose the same rule everywhere:

1. On a company organization's routes, and when deciding whether a key acts
   as its holder in a protected environment, a key bound to the caller's
   personal organization acts as the caller only when an interactive CLI
   sign-in minted it (`authmw.LoginKeyActsAsPerson`: label `cli-login` from
   `gregale login` or `signup` from a password sign-in, bound to the caller's
   personal organization, no app or project limit). This also admits the
   `signup` key on project and app routes, where ADR-20261205155648
   amendment 3 had admitted only `cli-login`. Every other such key,
   MCP login keys included, answers 403 on organization routes and counts as
   a key, not a person, for protected environments (its deploys are held,
   its approvals refused unless it has the direct scope).
2. Account keys (no organization, which predate organizations) keep acting
   as their holder.
3. Keys bound to the organization, and app-bound keys, are unchanged.
4. Rotation keeps a key's label, so an interactive sign-in key (`signup`,
   `cli-login`, `mcp-login`) is rotated only by itself or from a browser
   session (`refuseSignInKeyRotation`, on `/v1/keys/{id}/rotate` and the
   organization twin). Otherwise a confined key could rotate its holder's
   sign-in key into a fresh copy that acts as the person.

Automation that manages a company organization uses a key minted in it. An
agent connected through the hosted MCP server with the personal workspace's
`mcp-login` key cannot read a company organization's members; the tool says
so and names the fix. Journeys that manage a company organization with an
API key need a sign-in key (tests/journeys/README.md).
