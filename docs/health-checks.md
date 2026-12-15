# Health checks and restarts

Gregale checks an app three ways: once when an instance starts, before it gets
traffic; repeatedly while it runs, to take a struggling instance out of
routing; and for signs that the instance has stopped answering, which replace
it. This page shows how to set each check, what happens when the app crashes,
and how it shuts down.

## Check that a new instance is ready

Before an instance gets traffic, at deploy time and on every cold boot, Gregale
waits until the app is ready. By default, ready means the app accepts
connections on its port. To require an HTTP answer instead, name a health path
in `gregale.yaml`:

```yaml
hosting:
  port: 8080
  health: /healthz
```

or for one deploy:

```sh
gregale deploy --healthcheck-path /healthz
```

The path must answer with a 2xx. Keep it cheap and free of side effects, and
don't use `/`: Gregale answers the health path itself at the edge while the app
is parked.

A deploy that never gets ready fails with one of these codes:

| Code | What happened |
|---|---|
| `app_not_listening` | Nothing accepted connections on the port. A different port in the message means the app listens somewhere else. |
| `app_startup_timeout` | The app answered, but not with a 2xx, or not over HTTP, before the startup deadline. |
| `app_startup_crash` | The app exited before it was ready. |

A cold boot that times out after the deployment is live fails only that
instance; the deployment keeps serving.

### Give a slow app more time to start

The startup deadline is how long an instance may take to become ready.

```yaml
lifecycle:
  startup_deadline_s: 60
```

| Plan | Default | Most you can set |
|---|---:|---:|
| Free | 15s | 30s |
| Hobby | 30s | 30s |
| Pro | 30s | 60s |
| Scale | 30s | 120s |

## Take a struggling instance out of routing

A readiness probe checks a running instance on a schedule. When it fails
several times in a row, Gregale stops sending requests to that instance;
when it passes again, the instance gets traffic back. The instance is never
restarted for failing it.

```yaml
hosting:
  readiness_probe:
    path: /readyz
    period_s: 5          # 1–60, default 5
    timeout_s: 2         # 1–5, default 2
    failure_threshold: 3 # 1–10, default 3
```

`gregale deploy --readiness-path /readyz` sets the path for one deploy. A gRPC
app can check a service with `grpc.service` instead of `path`. A new instance
gets traffic only after its first pass. For the same probe in an API deploy,
see [deployment overrides](deploy-overrides.md).

Use this for a dependency your app can't work without, such as a database
connection: the instance stops getting requests while the dependency is down,
without restarting.

## Replace an instance that stops answering

Gregale also checks that a running app still answers. Every 5 seconds it sends
`GET /healthz` with a 2-second timeout:

- If your health path is `/healthz`, it must answer with a 2xx.
- With any other health path, or none, any answer below 500 counts as alive:
  a 404, a 401 from an auth layer or a redirect.
- A timeout, a refused connection or a 5xx counts as a failure.

After 3 failures in a row, Gregale destroys the instance. The next request
cold-boots a fresh one, because a snapshot of a broken app would restore the
same problem. If `/healthz` is your health path and it answers 401 or 403, the
deployment is also marked `app_healthz_unauthorized`: make it answer without
credentials.

This check isn't run for apps on a raw TCP port, background workers, images
that declare their own Docker `HEALTHCHECK` (see
[Docker health checks](container-healthchecks.md)), or gRPC apps below Pro.
You can't change it in `gregale.yaml` or the CLI, because a strict check is
the usual cause of restart loops; an API deploy can set its own
`liveness_probe` (see [deployment overrides](deploy-overrides.md)).

### When an app keeps failing

If an app's instances are replaced 3 times within 5 minutes, Gregale parks the
app and refuses new wakes, so a broken release doesn't cold-boot forever. The
deployment shows the reason `liveness_exhausted`. Problems on Gregale's side
don't count toward the limit.

Find the cause in the [logs](logs.md), fix it and deploy, then wake the app:

```sh
gregale app wake my-api
```

## When the app crashes

When the app's process exits, Gregale restarts it inside the same instance,
according to `restart_policy`:

```yaml
lifecycle:
  restart_policy: on-failure
  max_retries: 5
```

| `restart_policy` | Restarts the process |
|---|---|
| `on-failure` | after it exits with a non-zero code. The default for HTTP apps. |
| `always` | after any exit. The default for services and workers. |
| `unless-stopped` | the same as `always`. |
| `no` | never. The default for jobs; a job can't use `always`. |

`max_retries` is how many restarts an instance gets. Without it, an instance
gets 3. The most you can set is 3 on Free, 5 on Hobby, 10 on Pro and 20 on
Scale. The count starts again each time an instance is restored from a
snapshot.

When the retries run out, the instance stops and is replaced like one that
stopped answering, and the same limit of 3 replacements in 5 minutes applies.

## How an instance shuts down

When an instance parks, restarts or is replaced, Gregale sends the app a stop
signal, waits for it to exit, then kills it.

```yaml
lifecycle:
  stop_signal: SIGINT
  stop_grace_period_s: 20
```

- `stop_signal` is `SIGTERM` by default. `SIGINT`, `SIGQUIT`, `SIGHUP`,
  `SIGUSR1` and `SIGUSR2` are also accepted.
- `stop_grace_period_s` is how long the app gets to finish before `SIGKILL`.
  Without it, an app gets 15 seconds on Free, 30 on Hobby, 60 on Pro and 120
  on Scale, which is also the most it can set.

Finish in-flight requests and close connections when the signal arrives.

## Health checks from uptime monitors

Uptime monitors usually poll a health path. Gregale answers it at the edge
from the app's last known state, so a monitor doesn't wake a parked app and
keep it running. Set the path the edge answers:

```sh
gregale app my-api --health-path /healthz
```

On Pro and Scale, `--health-path-wakes` lets monitor checks wake the app
instead.

## Related

- [Docker health checks on Gregale](container-healthchecks.md)
- [Deployment overrides](deploy-overrides.md)
- [List an app's instances](app-instances.md)
- [Restart an app](app-restart.md)
- [How scaling to zero works](cold-wake.md)
