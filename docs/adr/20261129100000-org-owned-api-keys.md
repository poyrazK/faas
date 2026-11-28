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
into CI therefore lost CI the moment the member who minted it left, was
removed, or was demoted, with nothing warning the team beforehand. No path
moves a key to another member. The owner chose (2026-11-28) keys that belong
to the organization.

## Decision

1. `api_keys.org_role` (admin, developer, viewer, billing; NULL otherwise)
   marks a key the organization owns. A key minted in a shared organization
   takes its minter's role when it is minted; an owner's key gets `admin`, so
   a key can never transfer or delete the organization (those stay
   browser-only, ADR-20261128150000). A rotation keeps its predecessor's role.
   A `BEFORE INSERT` trigger (`api_keys_default_org_role`) assigns it, so every
   writer agrees. Personal keys have none.
2. A request through such a key acts with the key's role. The auth middleware
   stamps the key on the context (`state.WithOrgKeyPrincipal`), and the
   store's membership read, access snapshot and write fence answer for the
   key: the fence locks the key row (`FOR SHARE`) instead of the minter's
   membership, so revoking the key still orders against an in-flight write.
3. Removing a member no longer revokes the keys the organization owns.
   `check_org_credential_membership` lets such a key rotate and change status
   without its minter; minting a new key still needs an active member.
4. The key's rows still name the minter (`account_id`) for audit and
   listing. An admin revokes it like any key (`gregale org key delete`).
5. An organization key cannot make its minter leave the organization
   (`POST /v1/orgs/{slug}/leave` refuses it with 403).
6. Existing live keys of shared organizations whose minter is an active
   member become the organization's with that member's current role. Keys
   already revoked with a departed member stay revoked.

## Consequences

- CI keeps working when the person who set it up leaves; the team revokes
  the key deliberately instead.
- A key's role is fixed when it is minted: demoting the minter afterwards
  does not narrow the key. Admins see and revoke every organization key.
- An organization key does not answer to the organization's two-factor
  requirement, which is about people signing in; it never had a second
  factor of its own.
- Deleting the minter's account still deletes their keys (`ON DELETE
  CASCADE`); leaving or removal does not.
- Not done yet: choosing a narrower role when minting, and showing the
  role in key listings.

## Rollout

Data first: the migration adds the column, triggers and backfill (expand).
apid N-1 ignores the column and keeps checking the minter's membership, so
during the window a departed minter's key is refused by old apids and
accepted by new ones. The CLI does not change.
