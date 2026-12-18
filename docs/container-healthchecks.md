# Docker health checks on Gregale

A Dockerfile `HEALTHCHECK` and a Compose `healthcheck:` both work on Gregale.
A new deployment serves traffic only after its check passes, and repeated
failures on a running instance replace it. Image health checks are not
enabled for every account yet.

## Before a deployment serves

A new deployment needs a fresh passing check before it takes traffic, on top
of the usual readiness and public-route checks. Startup grace, retries and
timeouts all apply within the startup deadline. A failed or missing result
blocks the deployment; a boot, a restore or a resume cannot reuse an earlier
pass.

This applies to:

- an image's own `HEALTHCHECK`;
- a Dockerfile `HEALTHCHECK` in a source build;
- a Compose `healthcheck:`, which for a source-built service is merged onto
  the built image's `HEALTHCHECK`.

The check runs inside the image, so the tools it calls (`curl`, `wget`, a
shell for `CMD-SHELL`) must be installed there.

## While it runs

Each serving instance runs the check at its interval, with its timeout,
startup grace and failure threshold. Repeated failures replace the instance,
even if its HTTP port still answers. The check replaces the implicit HTTP
liveness probe, so the image needs no `/healthz` route; an explicit HTTP or
gRPC liveness check still runs in addition. Failures are reported as
`image_healthcheck_unhealthy`, without the command's output.

## Set or override the check in Compose

```yaml
services:
  api:
    image: ghcr.io/team/api:production
    healthcheck:
      test: [CMD-SHELL, 'curl -f http://localhost:$${PORT}/ready || exit 1']
      interval: 15s
      timeout: 250ms
      start_period: 20s
      start_interval: 500ms
      retries: 3
```

- A string `test` runs with `CMD-SHELL`. A list starts with `CMD`,
  `CMD-SHELL` or `NONE`.
- Omitted or zero timings and retries, and an empty test, inherit the image's
  settings. Positive durations must be at least 1 ms.
- `$$` keeps a literal `$` for the command. The host environment is not read
  to fill in variables.
- The check you set, or the choice to inherit, survives app edits, retries
  and rollbacks.

## curl checks become HTTP readiness

A check that only fetches the service's own serving port with `curl` or
`wget`:

```yaml
healthcheck:
  test: [CMD-SHELL, 'curl -f http://localhost:8080/actuator/health || exit 1']
```

runs from the platform instead. It becomes the service's HTTP readiness check
on that path, with the same interval, timeout, retries and start period, so
the image needs neither `curl` nor `wget`. A check of another port, with
headers, a method other than GET, or any other shell syntax stays a command
check. The plan notes each conversion.

## Turn a check off

To keep ordinary readiness, use `HEALTHCHECK NONE`, drop the instruction, or
set `healthcheck: {disable: true}` on the Compose service. Deployments made
before this behavior arrived keep their readiness until they are redeployed.

## Startup deadline

A healthcheck with a `start_period` also sets how long a new instance may take
to become ready: `start_period` plus `retries` × `interval`, when that is
longer than the default 30 seconds. `x-gregale-startup-deadline` on the
service, or `lifecycle.startup_deadline_s` in `gregale.yaml`, sets it
directly. Either way it is capped by your plan:

| Plan | Longest startup |
|---|---|
| Free, Hobby | 30 s |
| Pro | 60 s |
| Scale | 120 s |

## Waiting for another service

`depends_on` with `condition: service_healthy` holds a service's release until
its dependency's deployment is live. See
[Run migrations and order service releases in Compose](compose-migrations.md).

## Check locally first

`gregale doctor --boot` runs your image's `HEALTHCHECK` with Docker before
you deploy. See [Check that an image boots before deploying](container-boot-check.md#image-healthcheck).

## Related

- [How a container runs on Gregale](container-runtime.md#readiness)
- [Health checks and restarts](health-checks.md)
- [Container compatibility](container-compatibility.md#service-dependencies-and-healthchecks)
