# Check an app and explain a rollback

Two debugger commands answer the first questions in an incident: is the app
healthy, and if a release was rolled back or is stuck, why. When you need to
save the evidence, check a fix or hand the incident to a teammate, the
[incident guides](#hand-off-an-incident) take over.

## Is my app OK?

```sh
gregale debug status
gregale debug status my-api --env staging
gregale debug status my-api --since 24h
```

Run the first command in a checkout linked to one app. It uses the linked
environment when one is set. Pass a slug or `--app` to select an app explicitly,
and `--env` to select a registered environment. An explicit app with
no environment flag uses that app's default scope.

The current assessment names the scope, observation time, and serving
releases. When the newest release fails while an earlier release still serves,
the next command opens build logs for the failed release.

```text
my-api (staging) — The latest release failed. An earlier release is still receiving traffic.
  Observed  2026-11-28T12:04:31Z
  Serving   3f2a9c41-0000-4000-8000-000000000001
  Latest    7d1e2f3a-0000-4000-8000-000000000002
  Next      gregale logs my-api --deployment 7d1e2f3a-0000-4000-8000-000000000002
```

When scoped request telemetry shows recurring 5xx responses, the next command
opens an exact retained sample when debugger access and evidence are available.
An idle app can be normal for scale-to-zero. Health calls out stale or missing
observations and does not wake the app.

The console Overview and MCP `gregale_get_health` show the same primary
finding. CLI JSON includes `assessment`, `triage`, and, when available,
`next_command` and the typed MCP `next` action. The existing historical JSON
fields are included for the default scope when available.

### Find a failing route

```sh
gregale debug status checkout --env staging --routes
```

Route discovery checks the latest closed five-minute window on the serving
releases, even when app-wide health is green. It shows up to ten findings,
with confirmed failures first, ranked by 5xx count. Each confirmed finding
includes a `debug bundle` command with the exact route, original window end,
and serving releases. A named environment command also carries its original
environment ID. Copy the generated command to open that finding after a new
telemetry window closes. The bundle rereads the original window, so late
telemetry can update its counts. Sparse traffic or incomplete telemetry
shows **insufficient evidence**.

Use `--since` on a default-scope app for historical debugger detail. This
includes rollouts, regressions, recent failures, and memory evidence, subject to
debugger access and plan retention.

When the kernel killed one of your app's processes for using more memory
than its plan allows, the status lists the kill with the app's peak memory
and what to change:

```
Out of memory     11:50:02  peak 600 MB, plan 512 MB  deployment 3f2a9c41  (instance replaced)

Memory:
  • raise the app's memory from 512 MB to at least 608 MB, e.g. `gregale app <app> --ram 1024` (your account plan sets the per-app maximum)
  • trim in-memory state (caches, buffers, large request bodies held in memory)
```

`gregale inspect <app>` reports the same kills from the last 24 hours on
every plan, as the `app_runtime_oom` recommendation of
`GET /v1/apps/{slug}/operational-summary`.

A live release keeps serving after an out-of-memory kill: the instance is
replaced and the next request starts a new one. A deployment that is still
starting or rolling out fails instead (`app_runtime_oom`), and your previous
release keeps serving.

Where Gregale has released memory warnings to your account, the status also
shows when your app ran short of memory in the last day, before any kill, and
the RAM that would have kept 30% of it free, rounded up to 64 MB:

```
Memory pressure   available fell to 40 of 480 MB (8%), 3 episodes in the last day, newest 2026-11-05 10:00 UTC

Memory:
  Raise ram_mb from 512 MB: about 704 MB would have kept 30% free, and the pro plan allows up to 1024 MB.
```

When the suggestion is more than your plan allows, the line names the
smallest plan that allows it. `gregale app health` gives the same suggestion
in its `memory` check, and `--json` returns it as `memory_pressure`.

## Hand off an incident

Save an incident, check the fix, and write a summary for the next person.
`debug start` prints the incident directory it saved; set `INCIDENT_DIR` to
that path.

```sh
gregale debug start --app checkout --env staging
gregale debug verify --incident-dir "$INCIDENT_DIR" --wait 10m
gregale debug handoff --incident-dir "$INCIDENT_DIR"
```

Each step has its own guide:

- [Capture an incident with a debug bundle](debug-capture.md): `debug start`
  and `debug bundle` for failing routes, slowdowns and cold starts.
- [Open the evidence behind an incident](debug-evidence.md): where to look
  first, retained requests and release changes.
- [Verify that a fix recovered an incident](debug-verify.md): `debug verify`
  verdicts, waits and `debug incident advance`.
- [Write an incident handoff with notes and follow-ups](debug-follow-ups.md):
  `debug handoff`, notes and the verification timeline.
- [Find saved incidents and hand off a shift](debug-incidents.md):
  `debug incidents`, open follow-ups and shift summaries.
- [Export, import and merge incident archives](debug-archives.md): move an
  incident between people and machines.

### Review or move a saved incident

`gregale debug incidents` finds saved incidents on disk, including the ones
that are due and their open follow-ups. To move an incident to a teammate,
export it as one archive file, import it on their machine and merge their
copy back when they return it.

```sh
gregale debug incidents --actionable --app checkout --env staging
gregale debug incidents export --latest --output checkout.incident.json
```

See [Find saved incidents and hand off a shift](debug-incidents.md) and
[Export, import and merge incident archives](debug-archives.md).

## Verify recovery after a change

Run `gregale debug verify` against a saved bundle or incident directory after
you ship a fix, roll back or change configuration. See
[Verify that a fix recovered an incident](debug-verify.md) for verdicts, exit
codes and waiting for post-change traffic.

## Why was my release rolled back, or why is it waiting?

```sh
gregale debug explain my-api
gregale debug explain my-api --release 7d1e2f3a-...
```

The command explains your newest canary release, or the one you name.
`gregale debug explain` is the same command. It shows:

- the safe-release decision: rolled back, held, rolling out or complete, with
  the rule and the numbers the decision used;
- your routes on the release compared with the stable release over the same
  window, worst first;
- up to three example requests from the worst route (server errors, or the
  slowest requests when the release was rolled back for latency), each with
  the command that opens its full evidence;
- the release's open regressions and their suspected dependency.

A release rolled back by a route health monitor, an alert or a profile check
shows that reason instead of a decision. The same data is available from
`GET /v1/apps/{slug}/debug/rollout`.

Turn on [request tracing](tracing.md) to see database, cache and HTTP calls and
your app's own log lines on each example request.
