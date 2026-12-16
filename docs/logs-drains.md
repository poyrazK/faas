# Send logs to another service

A log drain forwards your app's runtime lines to your own logging service as
they are written, as JSON or OpenTelemetry (OTLP) over HTTP. Drains are
available on Hobby and above.

## Create a drain

```sh
LOG_TOKEN='Bearer …' gregale logs drain create --app my-api \
  --url https://logs.example.com/ingest --auth-header-env LOG_TOKEN
```

- `--kind http_json` (the default) posts each line as one JSON object.
  `--kind otlp` sends OTLP log records.
- `--auth-header-env` names an environment variable holding the header your
  service expects, such as `Authorization: Bearer …`. A value without a colon
  is sent as `Authorization: <value>`. The credential is stored encrypted and
  shown masked.
- `--disabled` creates the drain without starting it.
- The destination must be a public `https://` or `http://` URL; private,
  loopback and link-local addresses are refused, including ones a hostname
  resolves to later. A drain can't point back at the app itself, and an app
  can't have two drains to the same URL.

## What a drain sends

- An `http_json` drain sends one JSON object per request.
- An `otlp` drain sends OTLP/HTTP JSON (not protobuf) in batches of up to 100
  lines or 512 KiB.
- Requests carry `Content-Type: application/json` and
  `User-Agent: gregale-log-drain/1`.

OTLP records use the standard fields, so your backend can link lines to
traces, filter by level and group by app without custom mapping:

- the request's trace id is the record's `traceId`;
- the line's level is `severityText` and `severityNumber` (`ERROR`, `WARN` or
  `INFO`), using the same detection as `gregale logs --level`: a structured
  `"level"` field, a marker such as `[error]` or `level=warn`, or a crash line
  such as `Traceback` or `panic:`;
- the resource carries `service.name` (the app's slug), `service.instance.id`,
  `service.version` (the deployed commit), `deployment.environment.name` and
  `cloud.region`.

The `faas.*` record attributes (app, deployment, request and trace ids) are
sent too.

## Check a drain's health

```sh
gregale logs drain list my-api
gregale logs drain health my-api <drain-id>
```

`health` shows the drain's status, its queue, how many lines were delivered,
failed or dropped, retries, and the last error. Health is updated about every
15 seconds.

| Status | Meaning |
|---|---|
| `healthy` | the latest lines were delivered |
| `degraded` | lines are failing, being retried or being dropped |
| `inactive` | the drain is disabled or paused by your plan |
| `unknown` | no delivery has been reported yet |

The app's **Log drains** page in the dashboard shows the same health and the
last 24 hours of deliveries.

## Retries and dead letters

- Each request has 5 seconds to answer, and redirects aren't followed.
- A connection error, `408`, `429` or `5xx` is retried for up to 10 minutes,
  waiting from 100 ms up to 30 seconds between attempts.
- Any other `4xx` answer is final: the lines are dead-lettered at once and
  counted in `health`. Dead-lettered lines aren't sent again.
- A drain picks up where it left off after a restart or a change: lines still
  held by the running instances are forwarded once, and lines that were no
  longer available are counted as gaps in `health`.

A drain that keeps failing never holds up your app.

## Change, disable or delete a drain

```sh
gregale logs drain update my-api <drain-id> --disable
gregale logs drain update my-api <drain-id> --enable --url https://logs.example.com/v2
gregale logs drain delete my-api <drain-id>
```

Moving a drain to a different host needs `--auth-header-env` again, so a
credential is never sent to a host it wasn't set for.

## Drains per plan

| Plan | Drains per app | Drains per account |
|---|---|---|
| Free | 0 | 0 |
| Hobby | 3 | 10 |
| Pro | 10 | 30 |
| Scale | 25 | 100 |

- A drain delivers at most 1 MiB of lines a second (bursts to 4 MiB); lines
  past that are dropped and counted in `health`.
- Bytes a drain delivers count toward the app's monthly egress, like the
  app's own traffic ([plans](plans.md#what-each-limit-means)).
- Drains follow your current plan. The plan's limits apply when you create a
  drain and again when logs are delivered: if you move to a plan with fewer
  drains (or to Free, which has none), your oldest enabled drains keep
  delivering up to the new limits and the rest pause, with `health` showing
  them as `inactive`. A company app's drains follow the organization's plan
  once the organization pays for its apps. Disable or delete drains to choose
  which ones deliver; upgrading resumes them all.
- You can list, read, disable and delete drains on every plan; creating,
  enabling or changing one needs a plan that includes drains.

## Who sees the full URL

Many destinations (Sumo Logic and Loggly, for example) put their ingestion
token in the URL, so only whoever may change a drain sees its full URL: you
in a browser session or with an `admin` or `deploy:write` key, and on a
company app the organization's owners and admins. Everyone else (viewers,
developers, `apps:read` keys) sees the destination without its path and
query, as `https://collectors.example.com/***`.

## Over the API

| Route | What it does |
|---|---|
| `POST /v1/apps/{slug}/log-drains` | create a drain: `kind`, `target_url`, `auth_header`, `enabled` |
| `GET /v1/apps/{slug}/log-drains` | list drains |
| `GET`, `PATCH`, `DELETE /v1/apps/{slug}/log-drains/{id}` | read, change or delete one |
| `GET /v1/apps/{slug}/log-drains/{id}/health` | health and delivery counts |
| `GET /v1/apps/{slug}/log-drains/{id}/analytics` | hourly deliveries, failures, retries and latency for `window=1h`, `24h` (default), `7d` or `30d` |

Analytics are kept for 31 days.

## Related

- [Logs](logs.md)
- [Plans](plans.md)
