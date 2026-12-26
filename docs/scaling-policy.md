# Scaling policy

Scaling is configured per app. Keep at least one instance for latency-sensitive services, or allow zero to park idle workloads.

```bash
gregale app APP_ID scale --min 1 --max-concurrency 5
gregale app APP_ID scale --min 0 --max-concurrency 20
gregale app APP_ID scale --max-concurrency 10 --concurrency-overflow drop
gregale app APP_ID scale --concurrency-overflow queue --max-queue-depth 32 --max-queue-wait 2s
gregale app APP_ID
```

The platform uses request concurrency and resource pressure to choose a replica count in the configured range. A zero-min app parks after the plan's idle timeout and cold-wakes on the next request; see [Cold wake](cold-wake.md) for client expectations.

The API validates min/max values against the selected plan and rejects impossible combinations before changing the app. Set a realistic maximum to protect downstream services, and make handlers idempotent because retries can overlap during a scale event.

## Manifest form

For deploys, the policy can be kept beside the source in `gregale.yaml`:

```yaml
scaling:
  min_instances: 1
  max_instances: 4
  targets:
    - metric: concurrent_requests
      value: 80
    - metric: cpu
      value: 70
  scale_out_cooldown_s: 5
  scale_in_cooldown_s: 60
  spare_instances: 1 # ready instances above current demand; Pro and Scale
  concurrency_overflow: queue # queue or drop
  max_queue_depth: 32 # warm-saturation waiters; 0 uses the plan default
  max_queue_wait_ms: 2000 # warm-saturation wait; 0 uses the plan default
  wake_max_queue_depth: 32 # 0 uses the plan default; max 8x plan default
  wake_max_queue_wait_seconds: 30 # 0 uses the plan default; max 120
```

## Spare instances

Scaling out starts after the running instances are busy, so the first requests
of a burst wait for a new instance. On Pro and Scale you can keep some ready:

```yaml
scaling:
  max_instances: 5
  spare_instances: 1
```

```bash
gregale app scale APP_ID --spare-instances 1
```

While the app is serving, Gregale runs the instances its current requests need
plus one more. When a burst takes the spare one, another starts behind it.

- **What current requests need** is the requests in flight divided by what one
  instance should carry: your `concurrent_requests` target when you set one,
  otherwise 80. Set the target if your app handles fewer at once, or one
  instance will look like enough for longer than it is.
- **A quiet app keeps none.** Spare instances start with the second request in
  a minute, or a request that runs for a few seconds. About a minute after the
  load drops they are ordinary idle instances: they stop after the idle
  timeout, and the app scales to zero as before. To keep instances with no
  traffic at all, use `min_instances`.
- **Cost.** Spare instances are billed as running instances and count toward
  the app's instance limit. They are off unless you set them.
- **Limits.** Up to 3 on Pro and 10 on Scale, and always fewer than the most
  instances the app may run. They apply to production, not to other
  environments, and not to workers or jobs. If the plan, a spend cap or
  capacity refuses one, Gregale tries again later and your traffic is
  unaffected.

## Scaling signals

Each entry under `targets` states how much load **one instance** should carry.
Declaring the signals is the whole configuration surface: you do not write a
scaling rule, choose a stabilization window, or decide how signals combine.
To autoscale on in-flight requests per instance, set a `concurrent_requests`
target. Use `rps` to scale on request rate.

| metric | meaning | good for |
|---|---|---|
| `concurrent_requests` | in-flight requests per instance | request apps; the signal a latency target is really reaching for |
| `rps` | requests per second per instance | steady traffic with predictable per-request cost |
| `cpu` | max CPU percent across instances | CPU-bound work whose request count understates its cost |
| `queue_depth` | backlog each worker should drain, in Gregale's own queue | job and worker apps |
| `queue_lag` | backlog still on the external broker | Kafka / NATS / Redis Streams / SQS-compatible triggers |
| `custom` | any number your app pushes | backlogs only your app knows about |

`queue_lag` and `queue_depth` are different quantities and are not
interchangeable. A broker-backed trigger pulls at most one batch of messages
per tick, so `queue_depth` counts what Gregale has **already pulled** while
`queue_lag` counts what is **still waiting on the broker** — a
million-message Kafka backlog with a batch size of 64 shows a queue depth of
64. Scale a broker-backed consumer on `queue_lag`.

For Kafka, `queue_lag` is the topic's high watermark less the consumer
group's committed offset, summed over partitions, so a partition whose
commit is held by a retried record shows its whole backlog.

`queue_lag` reports no signal at all when no broker answers (the trigger is
disabled, the broker is unreachable, or the source does not report lag). It
does not fall back to the local queue depth, so an app declaring only
`queue_lag` simply does not scale on that axis until a reading arrives.

## Custom metrics

Every signal above is something Gregale measures *about* your app. `custom`
is the one you measure yourself — unprocessed rows in your orders table,
documents awaiting OCR, anything not derivable from request traffic. An app
can serve zero requests and still be badly behind.

Push the number, then scale on it by name:

```bash
curl -X PUT https://api.gregale.dev/v1/apps/$APP/custom-metrics/orders_pending \
  -H "Authorization: Bearer $GREGALE_TOKEN" \
  -d '{"value": 1284}'
```

```yaml
scaling:
  targets:
    - metric: custom
      name: orders_pending
      value: 100      # backlog one instance should carry
```

That scales to `ceil(1284 / 100)` = 13 instances.

**The pusher does not have to be your app.** A cron, a database trigger, or
your own infrastructure can push — which is the point: a parked app has no
process, so a signal that only a running instance could produce could never
scale you *up from zero*, which is exactly when a backlog matters most.

Things to know:

- **The value is fleet-total**, not per-instance. `value` is how much backlog
  one instance should carry, and Gregale divides.
- **Push a gauge, not a counter.** Gregale does not validate what your number
  means; a monotonically increasing counter produces monotonic scale-out.
- **Stale metrics stop counting.** A value not refreshed within the freshness
  window (returned by `GET /v1/apps/{slug}/custom-metrics`) reports no signal
  rather than its last value, so a dead pusher makes the app scale *down* on
  its other signals instead of holding the fleet at a frozen backlog. Push at
  least twice per window.
- **Names are capped per app:** 20 on Hobby, 50 on Pro, 200 on Scale (an
  organization's app follows the organization's plan). Pushing a new value
  for an existing metric always works; only a *new* name can hit the cap.
  `DELETE` one to free a slot.
- Paid plans only.

When more than one target is declared, Gregale evaluates each independently
and provisions for whichever asks for the most instances. So:

```yaml
scaling:
  targets:
    - metric: concurrent_requests
      value: 100
    - metric: cpu
      value: 70
```

means "100 in-flight requests per instance is the target, **and** never let an
instance sit above 70% CPU" — if requests stay flat but CPU climbs, the app
still scales out. Each metric may appear at most once, and every value must be
greater than zero.

The single `target:` form is still accepted and behaves as a one-element
`targets` list, so existing manifests keep working unchanged.

### See a custom metric's history

Where custom metric history is enabled (preview), every fresh value
you push is recorded for 15 days, so you can watch the number over time as
well as scale on it:

```sh
gregale metric my-api --custom orders_pending            # last 24 hours
gregale metric my-api --custom orders_pending --range 7d
gregale metric my-api --custom orders_pending --json     # every point
```

`--range` is `1h`, `6h`, `24h`, `7d`, or `15d`. The dashboard's **Custom
metrics** page (`/dashboard/apps/<app>/custom-metrics`) shows every metric with
its latest value and a 24-hour chart, and the API serves the same history at
`GET /v1/apps/{slug}/custom-metrics/{name}/series?range=24h`. A gap means
nothing was pushed in that period: values are only recorded while they are
fresh, so a stopped pusher never looks like a steady value.

### Send metrics with OpenTelemetry

Where custom metric history is enabled, an app already instrumented with
OpenTelemetry can send its metrics over OTLP/HTTP instead of calling the push
endpoint. Point the exporter at the app's metrics URL with a `metrics:write`
key:

```sh
OTEL_EXPORTER_OTLP_METRICS_ENDPOINT=https://api.gregale.dev/v1/apps/my-api/otlp/v1/metrics
OTEL_EXPORTER_OTLP_METRICS_HEADERS="Authorization=Bearer $GREGALE_METRICS_KEY"
OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE=delta
```

Delta temporality is recommended: when several instances of an app send the
same counter, their deltas add up, whereas each instance's cumulative total
would replace the others'.

Both `http/protobuf` and `http/json` work, uncompressed or with gzip
(`Content-Encoding: gzip`, the OpenTelemetry Collector's default); bodies
are limited to 1 MiB, also once decompressed.
Each data point becomes a custom metric under the same per-app name cap:

- **Gauges** are stored like a pushed value and can drive scaling.
- **Monotonic sums** (counters) are stored as counters. Their history shows
  a per-second rate over 5 minutes, and they never drive scaling, because a
  total that only grows would mean scaling out for ever.
- **Send counters with delta temporality.** Each delta is added to a total
  Gregale keeps, so every instance of your app adds to the same counter, and
  a restart, a restore from a snapshot or a new instance changes nothing. A
  cumulative counter is each process's own running total: it is stored as
  sent and only reads correctly from an app that runs a single instance. One
  export cannot mix delta and cumulative points for a series. A delta export
  that is retried after a server error can count twice.
- **Counters stay in the history while they sit idle.** A gauge drops out of
  the history 5 minutes after its last value; a counter's total does not,
  so an increment after a quiet hour still shows in its rate and can fire
  an alert. A rate needs a value before the increase: add `0` to a counter
  when the app starts, or its very first increment only starts the series.
- **Timestamps** may be at most 5 minutes ahead of Gregale's clock. A value
  stamped before the one already stored is ignored, so a delayed export
  cannot move a gauge backwards.
- **Up-down counters** (non-monotonic sums, such as queue depth or open
  connections) are stored as gauges. A delta up-down counter moves the
  stored value, which never goes below 0.
- **Histograms** (explicit buckets) are stored as five metrics:
  `<name>_count` and `<name>_sum` (counters) and `<name>_p50`, `<name>_p95`
  and `<name>_p99` (gauges estimated from the buckets of the newest data
  point, interpolating inside a bucket). With cumulative temporality the
  percentiles describe everything since the process started; set
  `OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE=delta` to have them
  describe each export interval. A histogram uses five of the app's names,
  and its name may be at most 57 characters after normalising.
- **Names are normalised:** lowercase, with `.`, `-` and `/` turned into `_`,
  so `orders.pending` becomes `orders_pending`.
- **Attributes become labels.** A data point may carry up to 3 attributes
  (string, bool, int or double values of at most 128 bytes; keys normalised
  like names). Each distinct label set is a *series* of the metric, for
  example `queue_depth{queue=emails}` and `queue_depth{queue=billing}`. The
  metric itself holds the aggregate of its series: their **sum** for
  counters, the **maximum** of series refreshed in the last 5 minutes for
  gauges. Alerts, release gates, scaling and the metric's history read that
  aggregate unless they name a series. `GET /v1/apps/{slug}/custom-metrics`
  lists each series with its `key`, and the history endpoint takes
  `?labels=<key>` to chart one series. To act on one series, give its exact
  label set: `labels` on a custom scaling target, `custom_metric_labels` on an
  alert rule (`--metric-label queue=emails` in the CLI) and `labels` on a
  `custom_metric` or `metric_change` release gate (`--metric-label`). A
  scaling target on a series reads only gauges, like an unlabelled one.
  A metric holds at most 50 series, and an app at most 100 (Hobby), 500
  (Pro) or 2,000 (Scale). Use attributes with few values (a queue, a route,
  a status class), never a user or request id. Once a metric has labelled
  series, an unlabelled point for it is stored as the series with no labels.
- **Rejected:** more than 3 attributes, attributes that are arrays, maps or
  bytes, exponential histograms, summaries, negative values (except a delta
  up-down counter's decrease), histograms whose buckets do not add up,
  unspecified temporality, timestamps too far ahead, new names beyond the
  cap and new series beyond the series caps. The response's
  `partial_success` says how many points were rejected and why; the rest are
  stored.

## How apps scale back down

Scale-down is deliberately more conservative than scale-out, and the two are
not symmetric:

- **Apps with a legacy `autoscale_target_rps`** get the aggressive path: the
  scheduler computes a desired replica count from rolling request rate and
  parks the surplus above it.
- **Apps scaling on any other signal** (`concurrent_requests`, `cpu`,
  `queue_depth`, `queue_lag`, `custom`) are not offered to that path at all.
  They scale down when each instance individually exceeds its idle timeout
  (30–600 s by plan).

The practical effect is that a multi-signal app holds capacity a little
longer after a burst than an RPS-scaled one. The failure direction is
deliberate — holding an instance too long costs money, parking a busy one
costs requests.

One consequence is worth planning around if you scale on `custom`: a pushed
metric describes a backlog the platform cannot see, and a hot backlog does
not by itself generate the request traffic that keeps an instance alive. If
the work your metric describes is not driven by invocations, instances can be
admitted for the backlog, idle out, be parked, and be admitted again — churn
at the period of your idle timeout, and you are billed for each cycle. Either
make the backlog drive invocations (a queue binding does this for you), or
set `min_instances` for the window in which you expect the backlog.

## Scheduled warm windows

Every target above is reactive: it observes load that has already arrived. If
you already know when the app is busy, say so and skip the cold wake.

```yaml
scaling:
  min_instances: 0
  timezone: Europe/Istanbul
  schedules:
    - cron: "0 8 * * 1-5"
      duration: 12h
      min_instances: 3
```

"From 08:00 on weekdays, keep 3 instances warm for 12 hours." Outside every
window the app falls back to `min_instances` — here 0, so it parks overnight
and at the weekend.

A window is a **cron fire plus a duration** rather than a start/end pair,
which means a window that crosses midnight needs no special syntax:
`cron: "0 22 * * *"` with `duration: 8h` is simply a window.

Rules worth knowing:

- Schedules only ever **raise** the floor. They cannot lower one, and they
  cannot cap `max_instances` — use `max_instances` for that.
- Overlapping windows take the highest `min_instances`, so the order of the
  list does not matter.
- `cron` is evaluated in `timezone` (any IANA zone; default UTC), so daylight
  saving is handled for you: "08:00" stays 08:00 local year-round.
- `duration` accepts Go duration strings (`12h`, `90m`) and must be between
  1 minute and 7 days.
- A scheduled floor is **billed like any other warm capacity**, because it is
  warm capacity. An app with a weekday window is charged for those instances
  whether or not traffic arrives.
- Every schedule's `min_instances` counts toward your plan's `min_instances`
  entitlement and per-plan cap, so a schedule cannot buy a floor your plan
  does not include.

Schedules and targets compose: the schedule sets the floor the app starts the
window at, and the reactive targets scale above it when the day turns out
busier than forecast.

`p99_latency_ms` was accepted by older releases and never did anything — no
component ever measured a per-app p99 for scaling. It is now rejected with a
422 pointing at `concurrent_requests`, which is what rises first when an
instance starts queueing.

The CLI validates the shape and shows the nested policy in `gregale deploy
--dry-run`. The server then applies the complete policy atomically and checks
plan quotas, cooldown bounds, and workload compatibility.

`concurrency_overflow: queue` keeps requests in a bounded FIFO admission queue;
`drop` returns HTTP 429 when the app's concurrency boundary is saturated.
The warm queue is deliberately short and separate from cold-wake admission:
Free defaults to 8 waiters for 1 second, Hobby to 32 waiters for 2 seconds,
Pro to 128 waiters for 2 seconds, and Scale to 512 waiters for 2 seconds.
`max_queue_depth` and `max_queue_wait_ms` override those plan defaults; zero
keeps the default and the API applies plan-specific caps.
The CLI also accepts the more readable `--max-queue-wait 750ms` or
`--max-queue-wait 2s`; `--max-queue-wait-ms` remains available for scripts.

When a queued request reaches an instance, the response includes
`X-Gregale-Queue-Wait-Ms` and a `Server-Timing` entry named `gregale_queue`.
A full warm queue returns HTTP 429 with error code `concurrency_queue_full`;
a request whose wait budget expires returns HTTP 503 with error code
`concurrency_queue_timeout`. Both failure responses include `Retry-After`.

`wake_max_queue_depth` and `wake_max_queue_wait_seconds` independently bound
the per-app cold-wake queue. Zero keeps the plan default; the depth override is
limited to eight times the plan default and the wait override to 120 seconds,
the longest startup window (Scale; see `startup_deadline_s` in [deploy](cli/deploy.md)).
