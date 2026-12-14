# Schedule a stored workflow and preview its runs

A scheduled stored workflow starts on a cron schedule in a timezone you choose.
Preview its next start times, and how it would catch up after a delay, before
turning on automatic starts.

## Set the schedule in the dashboard

In the stored workflow editor, choose the **scheduled-report** starter and set:

- the schedule and an IANA timezone;
- the collect and deliver paths, replaced with routes your app deploys;
- whether an active run skips a new start or allows overlap;
- missed starts: skip them, or recover only the latest one within a window
  (default 1h, allowed 1m to 24h; leave the window empty to skip).

**Use report settings below** applies these fields to the definition and keeps
its other inputs and retries. **Use the JSON editor** edits the same fields
directly, and other step graphs stay available there.

## Preview when it will run

**Preview edited schedule** validates the definition and shows when the
scheduled workflow will run next: five start times, in local time with the
UTC offset and in UTC, following daylight-saving rules. It saves nothing and
starts nothing.
**Published schedule preview** shows the published definition's next starts
from its current position, unaffected by unsaved edits.

## Preview from the CLI

```sh
gregale workflow schedule simulate --app billing --workflow nightly
gregale --json workflows schedules preview --app billing --workflow nightly --count 8
gregale workflow schedule simulate --app billing --workflow nightly \
  --at 2027-03-28T00:00:00Z --since 2027-03-27T00:00:00Z
```

`--at` simulates the time of an evaluation and `--since` the previous one, so
you can see how a delayed scheduler would handle missed starts. Both take
RFC3339 timestamps. The result says whether a start is current, coalesced to
the latest eligible one, skipped, or outside the recovery window.

Through the API: `GET /v1/apps/{slug}/workflows/schedules/{name}/preview`.

## Daylight-saving changes

A fixed wall time that falls in the spring gap runs at the first valid minute
after it. A wall time repeated in the autumn runs once, at its first
occurrence. Interval expressions follow the local clock, so an interval can
repeat in the autumn.

## Turn it on

A report set up through the dashboard form stays off after publishing. Test
the handler routes, then select **Enable automatic starts**. A paused workflow
starts again with `gregale workflow stored resume` and its current
`--expected-version`. A new or changed schedule starts counting from the next
evaluation. A preview reserves no capacity and does not guarantee a run.

## Related

- [Build a stored workflow in the dashboard](stored-workflows-dashboard.md)
- [Recover stored workflow runs](stored-workflow-recovery.md)
- [Preview scheduled fire times](stored-workflow-authoring.md#preview-scheduled-fire-times)
