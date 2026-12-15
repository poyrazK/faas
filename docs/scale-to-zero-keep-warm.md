# Keep instances warm

Scaling to zero means the first request after an idle period wakes the app.
When that wake is not acceptable, keep a minimum number of instances running.
They never park, so requests always find a warm instance, and you pay for them
whether or not traffic arrives.

## Set a minimum

```bash
gregale app my-api --min 1   # always keep 1 instance warm
gregale app my-api --min 0   # back to scale to zero (the default)
```

Or declare it in `gregale.yaml`, which applies on the next deploy:

```yaml
scaling:
  min_instances: 1
```

Hobby can keep 1 instance warm, Pro up to 3 and Scale up to 10. A minimum
above 0 on Free is rejected with `403 plan_min_instances_not_allowed`, and one
above your cap with `422 max_min_instances_exceeded`, which names the cap and
the value you asked for.

## What it costs

A warm instance is billed like any running instance: its RAM for every second
it runs. One warm 512 MB instance for a 30-day month is 360 GB-hours. Check
the cost before raising the floor, and see [plans](plans.md) for the included
GB-hours and overage price.

Gregale keeps your floor when it parks idle instances. Under memory pressure,
the platform can still stop an instance; a request then wakes a new one.

## Keep instances warm only at busy times

If you know when the app is busy, warm it for that window only:

```yaml
scaling:
  min_instances: 0
  timezone: Europe/Istanbul
  schedules:
    - cron: "0 8 * * 1-5"
      duration: 12h
      min_instances: 3
```

From 08:00 on weekdays, 3 instances stay warm for 12 hours; outside the window
the app scales to zero. A window's `min_instances` counts against the same
plan cap, and its instances are billed whether or not traffic arrives. See
[scheduled warm windows](scaling-policy.md#scheduled-warm-windows) for the
rules.

## Cheaper ways to wake faster

A warm floor removes the wake but costs a full instance. If the wake is only
slow, not unacceptable, try these first:

- [Make the first request after a wake faster](scale-to-zero-faster-wakes.md)
  with a warm-up path or a warm snapshot.
- Raise the [idle timeout](scale-to-zero-idle-timeout.md) so the app parks
  less often.
- Turn on [service wake-ahead](service-wake-ahead.md) when one app calls
  others that are also parked.

## Related

- [How scaling to zero works](cold-wake.md#opting-out-keep-n-instances-warm-pro-scale)
- [Scaling policy](scaling-policy.md)
