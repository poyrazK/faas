# Read the wake timeline

The wake timeline shows what happened while a parked app woke up: how long the
request waited, whether the instance was restored from a snapshot or
cold-booted, when the app became ready and when it sent its first byte. Use it
to find out why a wake was slow or why one failed.

## Read the latest wake

```sh
gregale app wake-timeline my-api
```

With only an app name, the command shows the app's most recent wake.
The output starts with what triggered the wake, then a `cold start:` line that
times each phase:

| Phase | Meaning |
|---|---|
| `queue_to_admit` | how long the request waited before the wake was admitted |
| `restore` or `cold_boot` | restoring from a snapshot, or booting without one; `cpu` shows the CPU the boot ran with |
| `readiness` | until the app passed its [startup check](health-checks.md#check-that-a-new-instance-is-ready) |
| `first_byte` | how long the first request sent to the new instance waited for the app's first response byte |
| `wake_to_running` | the whole wake |

Below it, one row per event shows its time, the component that recorded it
and the event, with details such as why the wake was a cold boot rather than a
restore (`cold_reason`), how many requests were queued (`q`) and
how many were in flight when it was admitted (`c`). `--verbose` breaks each
phase down further.

## Read one wake

Pass a wake ID, from the `X-Faas-Wake-Id` header of a response that woke the
app, [`gregale app instances`](app-instances.md) or a restart:

```sh
gregale app wake-timeline my-api "$WAKE_ID"
gregale app wake-timeline my-api "$WAKE_ID" --json
```

`--limit` sets how many events to show (default 50, up to 1000), `--since`
starts at a time (RFC 3339), and `--all` reads every page; with `--json`,
`--all` prints one JSON object per line.

## Events you'll see

Each event has a time, a kind, an actor and data. The ones you're most likely
to look for:

| Event | Meaning |
|---|---|
| `wake.queue_accepted`, `wake.admitted` | the request joined the wake queue and the wake was admitted |
| `wake.boot_started`, `wake.boot_completed` | the instance started and finished booting or restoring |
| `wake.boot_failed` | the instance didn't start; the data says why |
| `wake.readiness_200` | the app passed its startup check |
| `wake.proxy_first_byte` | the app's first response byte |
| `wake.page_served` | a browser got the [waking page](scale-to-zero-wake-page.md) during this wake |
| `wake.app_readiness` | the instance's [readiness probe](health-checks.md#take-a-struggling-instance-out-of-routing) changed |
| `wake.park_started`, `wake.park_completed`, `wake.park_failed` | the instance parked, or failed to |
| `wake.stalled` | the wake stopped making progress |

`wake.restore_breakdown`, `wake.cold_boot_breakdown` and
`wake.thaw_breakdown` time the steps inside a restore, a cold boot and a thaw
from a frozen instance.

## In the dashboard

The app's **Wake timeline** page in the dashboard shows the last 24 hours: how
many wakes there were, how many found the app at its instance limit, what
triggered them, and the 50 most recent wakes with their method and time to
ready.

## Over the API

| Route | What it returns |
|---|---|
| `GET /v1/apps/{slug}/wakes/{wake_id}/timeline` | one wake's events, oldest first, 200 per page by default (up to 1000), with `next_cursor` |
| `GET /v1/apps/{slug}/wake-timeline` | the last 24 hours (`since` and `until` change the window): wake counts, triggers and recent wakes |

## Plans and retention

Reading the timeline from the CLI or the API needs Hobby or above; on Free it
returns `plan_per_app_metrics_not_allowed`. Events are kept for 90 days. The
24-hour summary and the latest-wake lookup are built from the app's recent
instances, so to read an older wake, pass its wake ID.

## Related

- [How scaling to zero works](cold-wake.md)
- [Make the first request after a wake faster](scale-to-zero-faster-wakes.md)
- [What browsers see while an app wakes](scale-to-zero-wake-page.md)
- [List an app's instances](app-instances.md)
- [Health checks and restarts](health-checks.md)
