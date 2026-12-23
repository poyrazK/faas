# Schedule recurring wake-ups for a hosted agent

Use `gregale_create_schedule` to bring a conversation back to work at
a fixed interval. For one wake-up use `gregale_sleep`. For a particular
change, such as a failed build, [subscribe to an event](agent-event-subscriptions.md).

## Check a build every 15 minutes

Call `gregale_create_schedule` on the thread that should receive the task.

```json
{
  "task": "Check the build of my-api. If it has finished, report the result and cancel this schedule.",
  "every": "15m",
  "max_runs": 4
}
```

The tool replies immediately with a `schedule_id`, `first_at`,
`every_seconds`, `max_runs` and `until`. Keep the ID. The function can
park between wake-ups. Each delivery adds a RAP `subscription_event`
for the original call to the same thread's inbox. The event's `text`
contains JSON like the following.

```json
{
  "type": "schedule.tick",
  "schedule_id": "agent-sched-0123456789abcdef0123456789abcdef",
  "task": "Check the build of my-api. If it has finished, report the result and cancel this schedule."
}
```

The agent decides what to do with the event using its existing tools and
permissions. The scheduler delivers the task text. It does not execute
commands or decide when the build has finished. Keep secrets out of the
task. Use the inbox `message_id` to deduplicate redeliveries. Metadata
also contains `schedule_id` and `schedule_occurrence`, starting at 1.

## Choose the timing

| Argument | Meaning |
| --- | --- |
| `task` | Required short description of the work, up to 512 bytes. Extensive escaping can reduce the available space. |
| `every` | Required whole-second duration from `1m` to `720h`. Use `24h` for a daily interval. |
| `start_at` | Optional RFC 3339 first wake-up time in the future. Defaults to one interval from creation. |
| `max_runs` | Maximum number of delivered events, 1 through 1,000. Defaults to 100. |
| `until` | Optional RFC 3339 deadline. Defaults to 30 days from creation, which is also the maximum. The first wake must come before the deadline. |

Use an explicit offset or `Z` on timestamps. For a morning check, set
`start_at` to the next desired morning and `every` to `24h`. Each
interval starts when Gregale publishes the previous event. Delays can
shift later wake-ups and a timezone change can shift the local hour.
Gregale skips catch-up bursts. A slow task can still be running when
the next event arrives. [Use a lock](agent-resource-locks.md) when two
runs must never modify the same resource concurrently.

## Inspect and stop schedules

Replace `ID` with the returned `schedule_id`.

- `gregale_list_schedules` with `{}` returns active schedules for this
  thread. Send `{"after":"CURSOR"}` with `next_after` to continue.
- `gregale_get_schedule` with `{"schedule_id":"ID"}` returns the task,
  delivery count, status, next wake or retry time when pending, and the
  latest five history entries. A `published` entry confirms inbox delivery.
  Check the agent's own result to confirm the work succeeded.
- Pass `{"schedule_id":"ID","after_version":0}` to start from the oldest
  retained entry. Use `next_after_version` on following requests.
  Gregale retains up to 128 history entries per schedule. Terminal
  schedules remain available for 24 hours.
- `gregale_cancel_schedule` with `{"schedule_id":"ID"}` stops future
  deliveries. A message already published can still reach the agent.
  Revoking the thread's callbacks also stops its recurring wake-ups.

A retry of a create call with the same ID and arguments returns the
original receipt while the schedule is retained. Use a new call ID to
schedule a new series. All schedules share the endpoint's 256 realtime
schedule slots, including one-time sleeps and recently finished schedules.

## Runtime setup

The tools are part of the hosted [Gregale toolset](agents.md). Enable
Agents and retained realtime scheduling. Use a callback for this thread
with both `tool_result` and `event` enabled, plus the app's
`gregale:agents` workload identity or an authorized `deploy:write`
credential. The [Rust starter](../cmd/gregale/templates/agent-infinity-rust/README.md#try-recurring-wake-ups)
includes a short example.
