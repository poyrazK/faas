# Set how long an app stays up before it scales to zero

An app parks once it has had no requests for its idle timeout: Gregale takes
its instance down to a snapshot on disk and stops billing it. The next request
wakes it. A longer idle timeout means fewer wakes and more billed idle time; a
shorter one means the opposite.

## Defaults by plan

| Plan | Default idle timeout | You can set |
|---|---|---|
| Free | 1 minute | 10 s to 2 minutes |
| Hobby | 1 minute | 10 s to 2 minutes |
| Pro | 5 minutes | 10 s to 10 minutes |
| Scale | 10 minutes | 10 s to 20 minutes |

Functions default to 30 seconds on every plan, because restoring a function is
cheap. Any app or function can set a value from 10 seconds up to twice its
plan's default. Gregale checks for idle instances every 10 seconds, so an app
parks shortly after its timeout passes.

## Set the idle timeout

```bash
gregale app my-api --idle 300   # park after 5 minutes without requests
```

The value is in seconds; `0` goes back to the plan default. A value outside
your plan's range is rejected with a validation error that names the range.

## What runs between requests

An idle instance usually stops costing you before its idle timeout. About a
second after its last request, with nothing in flight, Gregale pauses the VM in
memory, and paused seconds are not billed. The next request resumes it in about
a millisecond with its memory intact. Declare what your app tolerates in
`gregale.yaml`:

```yaml
lifecycle:
  pause: when_idle   # between_requests | when_idle | never
```

| `pause` | Between requests | Choose it when |
|---|---|---|
| not set | paused about 1 s after a request if the app was really idle (at most 10 ms of CPU and 512 bytes of traffic in that second) | most apps |
| `between_requests` | always paused about 1 s after a request; timers stop | the app does no work between requests |
| `when_idle` | keeps running, billed, until the idle timeout | background threads must keep running |
| `never` | keeps running, billed, until the idle timeout, then parks | timers or heartbeats must not be delayed |

Workers, services and jobs accept only `never`, because they never idle out.
Pausing and freezing are enabled per node; on a node without them, an instance
keeps running between requests and parks at its idle timeout.

## Check that it works

Every routed response says how it was served:

```bash
curl -sI https://my-api.gregale.app/ | grep -i x-faas-wake
```

`x-faas-wake: hot` means a running instance answered. `restored` means the
request woke the app from its snapshot, and `cold` means it booted a fresh
instance. The dashboard shows the app as `◌ sleeping` while it is parked.

## Related

- [Keep instances warm](scale-to-zero-keep-warm.md)
- [Make the first request after a wake faster](scale-to-zero-faster-wakes.md)
- [How scaling to zero works](cold-wake.md#when-an-instance-parks)
- [Plans and limits](plans.md)
