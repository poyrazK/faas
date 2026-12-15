# Call a service that has scaled to zero

Internal services scale to zero like any other app. You do not need to keep a
dependency running for other apps to reach it: a call to a parked service
wakes it.

## What the caller sees

Gregale's service proxy on the caller's node holds the call while the
service is restored from its snapshot, then forwards it. This is the same
wait a public request gets.

Calls that arrive together share one restore. A burst of callers, or a call
that lands at the same time as a public request for the same app, costs one
wake, not one per caller.

## Leave room for the wake

Give the caller enough time for the wake plus the service's own handler time.
A chain of parked services pays each wake in turn:

```text
public-api  ──►  auth  ──►  billing
```

When all three are parked, the first request waits for `public-api`, then
`auth`, then `billing` to wake. The proxy can enforce [a deadline per
dependency](internal-services-deadlines-retries.md) instead of your code.

## Restore a chain at once

[Wake-ahead](service-wake-ahead.md) restores the dependencies an app usually
uses alongside the app itself, so a chain is not restored one link at a time.
It is on by default for production project services.

## When a wake fails

The proxy answers `503` when it cannot get the service running:

- If the wake queue is full, the response carries `Retry-After`; retry after
  that delay.
- If the service is already at its plan's concurrency limit, the response
  says `service has no healthy replicas`.

## See internal wakes

Wakes caused by service calls appear in an app's wake history with the
trigger `service.mesh`, apart from public `gateway` traffic. To inspect one
wake step by step:

```sh
gregale app wake-timeline billing WAKE_ID
```

## Keep it running instead

If the first call cannot wait for a wake, keep instances running with
`min_instances`, at the cost of the RAM they hold. See [Keep instances
warm](scale-to-zero-keep-warm.md).

## gRPC and WebSockets

Service calls use the target's protocol. A service set to `grpc` or `http2`
is reached over HTTP/2, so an ordinary gRPC client works against
`http://billing.svc.gregale:10081`, and trailers such as `grpc-status` come
through. WebSocket upgrades are passed through as they are, never buffered or
retried, and need WebSockets enabled on the target; otherwise the call gets
`501`.

## Related

- [Internal-only ingress](networking.md#internal-only-ingress)
- [Scale to zero](cold-wake.md)
- [Internal services](internal-services.md)
