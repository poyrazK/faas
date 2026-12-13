# Make the first request after a wake faster

A parked app wakes by restoring a snapshot that Gregale took right after the
app became ready on deploy. The restore itself is fast; what is left of the
first request's latency is usually your own code doing first-time work, such
as compiling, filling caches or opening connections. These settings move that
work out of the first request.

## Measure the wake first

Every routed response says how it was served:

```bash
curl -s -o /dev/null -D - -w 'total: %{time_total}s\n' https://my-api.gregale.app/ \
  | grep -i -E 'x-faas-wake|total'
```

- `x-faas-wake: hot`: a running instance answered.
- `x-faas-wake: restored`: the request woke the app from its snapshot.
- `x-faas-wake: cold`: the request booted a fresh instance, which is slower.

Compare a `restored` request with a `hot` one to see what the wake costs.

## Warm the code a real request runs

Before taking the snapshot on deploy, Gregale sends up to 20 `GET` requests
(at most 5 seconds) to your app's HTTP health check path, or to `/`. The
snapshot then holds a runtime that has already loaded and compiled what that
path touches. JIT runtimes gain the most: in our benchmark the first request
after a wake was 0.5–0.8 s faster on Java.

A health check that only returns `200` warms the server but not your
handlers. Name a path that runs the code a real request runs:

```yaml
lifecycle:
  warmup:
    path: /internal/warmup
```

It applies from the next deploy. The path runs up to 20 times per deploy and
whatever it leaves in memory is in every restore, so it must be safe to call
repeatedly and must not write data, send mail or call a paid API. Priming
requests reach the app directly; they are not billed or counted in analytics.
gRPC, HTTP/2 and raw-TCP apps are primed only when they declare a warm-up
path. Functions are primed only when they declare one too.

## Snapshot a warmed-up instance (Pro and Scale)

A warm snapshot is taken after an instance has served a few real requests, so
wakes skip framework warm-up as well:

```bash
gregale app update shop-api --warm-snapshot
```

It is taken once per deploy, after 5 requests and 2 seconds of readiness by
default (`--warm-snapshot-min-requests`, `--warm-snapshot-min-ms`). Every
woken instance starts from that state, including in-memory sessions, caches,
rate-limit counters and files under `/tmp`. Turn it on only when your app
keeps no per-user state in memory or `/tmp`. `--no-warm-snapshot` turns it
off.

## Overlap restores along a call chain

When a parked app calls other parked apps, their restores happen one after
another. [Service wake-ahead](service-wake-ahead.md) overlaps them.

## When the wake must not happen at all

[Keep instances warm](scale-to-zero-keep-warm.md) with a minimum instance
count. It removes the wake, but you pay for the warm instances all the time.

## Related

- [Set how long an app stays up](scale-to-zero-idle-timeout.md)
- [Reconnect after a wake](scale-to-zero-reconnect-after-wake.md)
- [How scaling to zero works](cold-wake.md#primed-init-snapshots)
