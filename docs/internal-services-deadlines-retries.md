# Set a timeout and retries on calls between services

Gregale's service proxy can give each declared dependency its own timeout and
retry policy, so a slow or restarting service fails fast
instead of holding the caller.

## In a Compose project

Put the policy beside `depends_on`, keyed by the service it applies to:

```yaml
services:
  public-api:
    build: ./public-api
    depends_on: [billing]
    x-gregale-service-reliability:
      billing:
        timeout_ms: 1500
        max_attempts: 2
        min_remaining_ms: 200
        retry_budget_percent: 10
```

A policy can name only services in the caller's `depends_on`.

## For a standalone app

Add `service_reliability` to the app's binding settings:

```json
{
  "service_binding_targets": ["billing"],
  "service_reliability": {
    "billing": {"timeout_ms": 1500, "max_attempts": 1}
  }
}
```

```sh
gregale app binding service configure public-api --file policy.json
```

The policy must name one of the app's `service_binding_targets`. See [Call
another app from an app without a Compose
file](internal-services-without-compose.md).

## The settings

| Field | Meaning | Limit |
|---|---|---|
| `timeout_ms` | Deadline for the whole call | up to 300,000 (5 minutes) |
| `max_attempts` | Attempts including the first. `1` turns retries off. | up to 3 |
| `min_remaining_ms` | A retry starts only if at least this much of the deadline is left | up to 30,000, and no more than `timeout_ms` |
| `retry_budget_percent` | Share of the caller's calls that may be retried, across all of them | 0–100 |

Settings you leave out keep the platform defaults.

## What the deadline covers

The deadline starts after the call is authorized and covers routing, waking a
parked service, forwarding, and any retry. If the caller's own request has an
earlier deadline, that one wins.

A WebSocket handshake must finish within the deadline, but an open WebSocket
session is not cut off by it.

## When the proxy retries

The proxy retries only an attempt that failed because the instance it reached
had gone away, and only when all of these hold:

- the method is safe (such as GET), or the policy sets
  `allow_non_idempotent: true`;
- the request body can be sent again;
- enough of the deadline is left (`min_remaining_ms`);
- the retry budget has room.

Set `allow_non_idempotent: true` only when the target honors an
`Idempotency-Key`, since a POST may then reach it twice.

## Leave room for a wake

A call to a parked service waits while it is restored, so set the deadline
above the wake time plus your handler's own time. A chain of parked services
(`public-api` → `auth` → `billing`) pays each wake in turn; see [Call a
service that has scaled to zero](internal-services-parked-targets.md).

## Change or remove a policy

In a project, a deploy that leaves out `x-gregale-service-reliability` keeps
the stored policies, and removing a service from `depends_on` removes its
policy.

For a standalone app, leaving `service_reliability` out of a change
keeps it, `null` or `{}` clears it, and an object replaces it. Removing a
target also removes its policy.

## Related

- [Let only some apps call a service](internal-services-allowed-callers.md)
- [Internal services](internal-services.md#deadlines-retries-and-call-scopes)
