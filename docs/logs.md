# Logs

Everything your app writes to standard output and standard error is a log
line. Gregale keeps the lines of every running instance, archives them when
the instance stops, and lets you read, follow, filter and forward them.

Read an app's logs and errors from the CLI:

```sh
gregale logs my-api                # recent lines
gregale logs my-api --follow       # stream until Ctrl-C
gregale logs my-api --since 1h --level error
```

The dashboard shows the same stream on the app's **Logs** tab.

## Where lines come from

- **Running instances.** Each instance keeps its most recent lines in memory
  (about 10 MiB). `gregale logs` and `--follow` read them directly, so new
  lines show up within a second.
- **Parked and stopped instances.** Gregale scales idle apps to zero. When an
  instance stops, its lines go to the log archive, where they can be read
  within about five minutes. A long-running instance also archives its oldest
  lines once it has written more than its in-memory buffer holds.
- When the app is parked, `gregale logs my-api` shows the archived lines of
  its most recent instance, and `--since 3h` shows every instance that ran in
  those three hours.
- **Build and deploy output** is kept separately: `gregale logs my-api
  --latest-failure` shows the latest failed deployment's build log.

When part of a window can't be shown, for example because an instance wrote
faster than its buffer could hold before the lines were archived, the output
says so instead of skipping silently.

## Retention

How long logs and request events are kept depends on your plan:

| Plan | Archived logs readable for | Job task output kept for | HTTP request events | Log drains |
|---|---|---|---|---|
| Free | 1 day | 1 day | — | — |
| Hobby | 7 days | 7 days | 3 days | 3 per app, 10 per account |
| Pro | 30 days | 30 days | 7 days | 10 per app, 30 per account |
| Scale | 90 days | 90 days | 14 days | 25 per app, 100 per account |

The archive deletes logs 90 days after they are written, whatever your plan,
and deletes all of them when your account is deleted. Lines still in a
running instance's memory are lost if the node
running it fails before they are archived; use a [log drain](#log-drains) when
every line matters.

[Job](jobs.md) task output, what `gregale job logs` and the attempt history
show, is deleted once the run finished longer ago than your plan's window. The
run, its tasks and their attempts stay, with their statuses and exit codes;
their output reads as empty and truncated (`gregale job logs` prints only
`...[truncated]`). Deleting your account deletes all of it.

## Filtering

| Flag | What it shows |
|---|---|
| `--since 15m` or `--since 2026-10-25T08:00:00Z` | Lines from a lookback duration or a time onward |
| `--level info\|warn\|error` | Lines at that level or higher |
| `--grep TEXT` | Lines containing the text (case-insensitive) |
| `--deployment v12` | Lines from one deployment (Hobby and above) |
| `--source http` | HTTP request events instead of runtime lines (Hobby and above) |
| `--status 500`, `--route "GET /orders"` | HTTP events with that status or route |
| `--request ID`, `--trace TRACE_ID` | One request, or every request of a trace |
| `--explain` | A short summary of the latest failure and repeated errors |

`--deployment ID` on a deployment that never served (failed, cancelled or
still building) prints its build and deploy log, then its failure reason. With
`--json` each entry is a `{"type":"log"}` record and the last record is a
`{"type":"summary"}` with the deployment's `status`, `error` and `error_code`.

### Structured deployment explanations

```bash
gregale logs my-api --deployment DEPLOYMENT_ID --explain --json
gregale logs my-api --release v12 --explain --json
```

An unfiltered deployment snapshot with `--explain --json` uses the same severity
and pattern model as text explanations. It emits one `type: explanation` object,
with no log rows or human summary mixed into stdout. It records the app, deployment ID,
status read before the snapshot, selected `source`, persisted failure reason,
error/warning/info counts, last error, the top three patterns and inspection
commands. Patterns use the existing 64-byte message-prefix buckets. A successful
read exits zero even when the deployment itself failed.

Failed, cancelled and still-building deployments use build/deploy logs; served
deployments use runtime logs. The command verifies that the selected deployment
belongs to the selected app before opening the stream. The snapshot reads at
most 500 log records within a 30-second operation budget. Message excerpts are
redacted before being shortened to 4096 bytes. Existing text log routing,
multiline build output and streaming behavior are preserved. `--explain --json` requires
`--deployment` or `--release` and excludes follow, archive, project and log-filter
options. `--dry-run` continues to preview the query locally.

`complete` describes the selected returned window, not all deployment history
or application health. Retention and server-side windows may omit earlier
output even on a complete read. A clean explicit end marks that window complete;
EOF without an end, gaps, malformed records, degraded streams and record limits
are reported as partial, with a nonzero exit. The receipt includes
`observed_lines`, `skipped_records`, `entry_limit`, `end_reason`, `warnings` and
`messages_shortened`. Read errors retain already observed counts and use exit
1; partial reads and deadlines use 3; cancellation uses 130. Failed stream opens
also produce an incomplete report once deployment identity is verified.
The read requires metadata access to the selected app and deployment. Where the
server supplies a typed read failure, `read_error_code` and `read_status` retain
it. `unclassified_count` records returned legacy rows without a recognized level.

Ordinary `--json` log records keep their existing format. These explanations
perform metadata/log reads only and do not probe health, retry deployments or
change configuration.

`--level` reads the `level` or `severity` field of JSON log lines (the
format Pino, Zap, Logrus and Cloud Logging use) and common text shapes such as
`[ERROR]`, `level=error`, or a line that starts with `ERROR `, `WARN ` or
`INFO `. Lines with no recognisable level are left out when you filter by level.

An app's stdout and stderr reach Gregale through one console, so every app
line is labelled `stdout` whichever stream the app wrote it to. Mark severity
in the line itself rather than relying on the stream.

Save filters you use often with `gregale logs views save NAME ...` and reuse
them with `--view NAME`.

## Reading a whole project

`--project` reads the runtime logs of every service of a
[project](multi-service-apps.md) together, each line prefixed with its
service, as `docker compose logs` does:

```sh
gregale logs --project shop --follow
gregale logs --project shop --service api,billing --since 15m --level error
```

```text
[api] GET /orders 200
[billing] charge ok order=1042
```

`--service` takes service names in either form (`billing_api` or
`billing-api`). With `--follow`, a parked service is asked again every few
seconds, so its lines appear once a call wakes it. Without `--follow`, each
running service prints its recent lines and a parked service is named with
the command that reads its retained logs. `--since`, `--grep` and `--level`
apply to every service; `--json` adds a `service` field to each line. To
follow one request across services, use `--trace` on the app that received it.

## Exporting a time range of project runtime logs

Export runtime output from selected project services to a local NDJSON file:

~~~sh
gregale logs export --project shop --service api,billing \
  --since 2026-12-08T12:00:00Z --until 2026-12-08T12:15:00Z > incident.ndjson
~~~

Both times must be RFC3339 timestamps with a timezone. The start is included;
the end is excluded. Select up to 20 services and a window of at most 24
hours. The `--until` flag distinguishes this command from reading an app
named `export`. Each line records the service and app as well as the log timestamp and
instance. The export uses the existing app log permissions, reads retained
runtime logs only, and does not wake services. It does not export HTTP request
metadata or build logs.

The final NDJSON record has `type: summary` and reports counts and any
detected gaps by service and source (live output or an instance's UTC archive
day). Check it before sharing or automating on the result. The command exits
3 for a partial export, keeping captured rows. `no_detected_gaps` means the
queried retained sources reported no gaps; it does not prove that every line
ever emitted was retained or that an empty service emitted no logs. The CLI
rechecks instance history after each live snapshot to look for replicas that
parked during the read. An archive ending normally proves it was readable,
not that the replica uploaded its final batch. For archived rows from a
parked or stopped replica, the export keeps the rows, reports
`archive_flush_unverified`, and exits 3. This also applies when the current
day's archive stands in for an unavailable live snapshot of a replica still
listed as live. A missing final summary is not a complete export.

The command caps the work at 64 archive reads, approximately 32 MiB of stream
input, and 10,000 output rows. Updated gateways filter both runtime and
archive responses before sending rows. Archive storage still scans the
selected UTC day. Older gateways may send the entire day, so a short window
can still hit `archive_stream_byte_limit`; narrowing the window alone won't
fix that on those gateways. Try fewer services for export-wide limits.
Treat the file as sensitive: it contains application output.

## Reading one archived day

To read one instance's archived lines for one UTC day:

```sh
gregale logs my-api --archive --instance 3e55c98a-5ce8-4a14-a53f-61e645bead56 --date yesterday
```

The full instance id is printed when `gregale logs` shows a parked instance,
and is part of every line in `gregale logs my-api --json`.

## Log drains

A log drain forwards your app's runtime lines to your own logging service as
they are written. Drains are available on Hobby and above.

```sh
LOG_TOKEN='Bearer …' gregale logs drain create --app my-api \
  --url https://logs.example.com/ingest --auth-header-env LOG_TOKEN
gregale logs drain health my-api <drain-id>
```

- `--kind http_json` (the default) posts each line as one JSON object;
  `--kind otlp` sends OTLP/HTTP log records in batches of up to 100 lines,
  as does the Datadog integration.
- OTLP records use the standard fields, so your backend can link lines to
  traces, filter by level and group by app without custom mapping: the
  request's trace id is the record's `traceId`; the line's level (the same
  detection as `gregale logs --level`: a structured `"level"` field, a marker
  such as `[error]` or `level=warn`, or a crash line such as `Traceback` or
  `panic:`) is `severityText` and `severityNumber` (`ERROR`, `WARN` or
  `INFO`), and Datadog drains send it as `status`; and the
  resource carries `service.name` (the app's slug), `service.instance.id`,
  `service.version` (the deployed commit), `deployment.environment.name` and
  `cloud.region`. The `faas.*` record attributes (app, deployment, request
  and trace ids) are still sent.
- A drain picks up where it left off after a restart or a change: lines
  still held by the running instances are forwarded once, and lines that
  were no longer available are counted as gaps in `health`.
- The credential is read from an environment variable, stored encrypted, and
  shown masked.
- The destination must be a public `https://` or `http://` URL; private,
  loopback and link-local addresses are refused, including ones a hostname
  resolves to later.
- `health` shows the queue, delivered and failed counts and the last error.
  Lines a destination keeps refusing are retried and then dead-lettered, so a
  broken drain never holds up your app.
- Drains follow your current plan. The plan's limits apply when you create a
  drain and again when logs are delivered: if you move to a plan with fewer
  drains (or to Free, which has none), your oldest enabled drains keep
  delivering up to the new limits and the rest pause, with `health` showing
  them as `inactive`. A company app's drains follow the organization's plan
  once the organization pays for its apps. Disable or delete drains to choose
  which ones deliver; upgrading resumes them all. You can list, read, disable
  and delete drains on every plan; creating, enabling or changing one needs a
  plan that includes drains.
- Many destinations (Sumo Logic and Loggly, for example) put their ingestion
  token in the URL, so only whoever may change a drain sees its full URL: you
  in a browser session or with an `admin` or `deploy:write` key, and on a
  company app the organization's owners and admins. Everyone else (viewers,
  developers, `apps:read` keys) sees the destination without its path and
  query, as `https://collectors.example.com/***`.

## Limits

- A line is at most 1 MiB. Output without a newline beyond that is dropped.
- An account can hold a limited number of log streams open at once (Free 2,
  Hobby 5, Pro 20, Scale 50); more answer `429 log_streams_limit`.
- `--follow` reconnects by itself after ten quiet minutes.
- Each instance can write a limited amount of log output per UTC hour:
  Free 16 MiB, Hobby 64 MiB, Pro 256 MiB, Scale 1 GiB. Past it, Gregale
  writes one line saying so and drops the rest of the hour's output.
- A log drain delivers at most 1 MiB of lines a second (bursts to 4 MiB);
  lines past that are dropped and counted in `health`.
- Logs have no separate charge. Bytes a drain delivers count toward the app's monthly egress, like the app's own traffic ([plans](plans.md#what-each-limit-means)).
