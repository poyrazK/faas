# Response cache: operator notes

Moved out of the customer page `docs/cache.md` (ADR-20261028200304).

## Distributed caching

Operators can set `FAAS_GATEWAY_RESPONSE_CACHE_REDIS_URL` in
`/etc/faas/secrets/gatewayd-internal/gatewayd-internal.env` to a `redis://` or
`rediss://` URL. The gateway keeps its bounded in-process cache as L1 and uses
Redis as an optional L2. Redis is an optimization, not a source of truth: if it
is unavailable at startup or during a request, Gregale continues with the local
cache and origin.

Cached records expire at the later configured stale boundary. They are not
written to Postgres or gateway disks.

Compare per-app cache outcomes and wakes triggered by background refresh
using the [response cache runbook](../runbooks/FaasResponseCache.md).

## Final canary cache holds

Track the share of releases that hit an actionable cache hold among releases
that passed final rollout checks with cache preparation enabled in the last seven days. Each
release is counted once, including releases that retry or change plans.
Every API replica exposes the fleet counts, so take the maximum per outcome
before calculating the share.

```promql
max(faas_canary_cache_final_step_releases{outcome="held"})
/
sum(max by (outcome) (faas_canary_cache_final_step_releases))
```

The histogram `faas_canary_cache_post_check_wait_seconds` measures the time
from the first accepted final checks to 100% traffic. Compare the
`prestaged` outcome with `prepared` and `regular_refresh` alongside the hold
rate. A prestaged outcome means the published batch was ready when the
checks first passed.
