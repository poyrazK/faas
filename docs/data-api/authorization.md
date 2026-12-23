# Authorizing a Data API

The serving login has restricted PostgreSQL grants; row-level security decides
which rows a user may read or change. Configure the issuer, JWKS and audience
when creating the API, and use verified JWT claims in database policies.

1. Define application tables and RLS in numbered migrations.
2. Exercise both allowed and denied reads and writes for two actual subjects.
3. For tenant policies, also test the same subject with a different tenant claim.
4. Replay the scenarios after policy, membership or function-body changes.

Generated type compatibility does not prove policy or function-body compatibility.
Use the [local inspector's guided checks](../data-api-reference.md#guided-rls-checks-from-a-saved-relationship-view)
and [hosted authorization replay](../data-api-reference.md#replay-authorization-scenarios-against-a-hosted-api).

Anonymous access requires an explicit public-read or public-RPC allowlist.
Server keys stay in trusted backends and can have narrower permissions. Do not
put server keys or migration credentials in a browser.

Live reads share these rules. Access reports resynchronize live endpoints, and
anonymous/server-key leases renew every 30 seconds. A changed access fingerprint
closes affected subscriptions before another result is forwarded. Revocation
is not instant everywhere: until an endpoint receives the change, a
subscription stays bounded by its 30-second renewal or, for a signed-in user,
by the token's expiry. See [Keep Data API results live](../data-api-live-reads.md).

See the [RLS reference](../data-api-reference.md#row-level-security-is-required),
[server-key permissions](../data-api-reference.md#restrict-what-a-server-key-can-do), and
[authorization lifecycle checks](../data-api-reference.md#authorization-lifecycle-checkpoints).
