# Application companions

Gregale can attach a small helper workload to every instance of an
application. Typical uses are an OpenTelemetry collector, a database proxy,
or a custom reverse proxy. The helper shares the application's lifecycle and
loopback network, but has its own image filesystem and resource controls.

Declare helpers under `companions` in `gregale.yaml`:

```yaml
companions:
  - preset: opentelemetry
    env:
      OTEL_EXPORTER_OTLP_ENDPOINT: https://telemetry.example.com
```

The built-in presets are `opentelemetry`, `sentry`, and
`datadog-dogstatsd`. A preset supplies a stable name, port, environment
defaults, and a digest-pinned image that Gregale maintains. Explicit fields
override the defaults. If a preset is not available for your account yet,
deployment fails with `companion_preset_unavailable`; use a custom
digest-pinned `image` instead.

## Custom companions

A custom helper uses an immutable OCI image reference:

```yaml
companions:
  - name: database-proxy
    image: registry.example.com/database-proxy@sha256:<64-hex-digest>
    port: 5432
    ram_mb: 128
    depends_on:
      - name: main
        condition: started
```

Every process receives loopback discovery variables such as
`FAAS_WORKLOAD_DATABASE_PROXY_ADDR=127.0.0.1:5432`. The application is
available to the helper as `FAAS_WORKLOAD_MAIN_ADDR`. A helper without a port
is valid for background processing.

The application and its helpers share one network namespace, so each port
must be unique. The application's port is the one it actually listens on:
the deploy's explicit port, otherwise the image's single exposed port,
`hosting.port` in `gregale.yaml`, or the detected framework's port (for
example 8000 for gunicorn). Without an explicit port, Gregale compares the
application's port with the helpers' once the build has decided it. A
collision then fails the deployment with
`workloads "main" and "<name>" both claim port <port>`.

## Command and arguments

`cmd` works like an image's `CMD`: it replaces the image's default arguments
and keeps its `ENTRYPOINT`. For an image with an entrypoint, list only the
arguments. The entrypoint of `hashicorp/http-echo` is `/http-echo`, so:

```yaml
companions:
  - name: echo
    image: docker.io/hashicorp/http-echo@sha256:<64-hex-digest>
    cmd: ["-listen=:5678", "-text=hello"]
    port: 5678
```

`cmd: ["/http-echo", "-listen=:5678", "-text=hello"]` would run
`/http-echo /http-echo -listen=:5678 -text=hello`, and http-echo exits with
`Too many arguments!`. For an image without an entrypoint, `cmd` is the whole
command. `gregale deploy check --image <ref>` prints an image's entrypoint and
default command.

A companion is essential unless it sets `essential: false`. When an essential
companion exits and its restarts run out, the instance stops, and a
deployment fails with `app exited during startup` and the companion's last
output.

## Writable paths

A companion's image filesystem is read-only. Its only writable path is
`/tmp`, a private in-memory filesystem sized by `scratch_mb` (derived from
`ram_mb` when omitted), plus the shared directory described below. An image
that writes anywhere else at startup exits with a read-only filesystem
error. The stock `nginx` image, for example, fails with
`mkdir() "/var/cache/nginx/client_temp" failed (30: Read-only file system)`.
Use an image built for a read-only root, or point the program's cache, PID
and temporary paths at `/tmp` with `cmd` or `env`. Anything written to
`/tmp` is lost when the instance stops.

## Public hostname for a companion port

A companion that declares a `port` is also reachable from the internet. The
edge routes `<app>--<companion>.<apps domain>`, for example
`shop--database-proxy.gregale.app`, straight to that port on a running
instance, the same way it routes the application's own hostname. The
companion above is therefore public at that hostname, not only on loopback.

- The declared port also sets the helper's `FAAS_WORKLOAD_<NAME>_ADDR`
  discovery variable and its default probe port. A helper that needs neither,
  for example one the application reaches through its shared directory, can
  omit the port and has no public hostname.
- A helper that keeps a port but should serve only the application must
  authenticate its callers, for example with a shared secret from the
  application's environment.
- Edge rules that name only the application's main hostname do not cover a
  companion's hostname. Use an app-wide rule (match host `@app`) to protect
  every hostname the app serves, or a rule for the companion's hostname. The
  edge-rules page lists each companion hostname and the rules that apply to
  it.
- During a traffic-split rollout the hostname is routed only when every
  deployment carrying traffic declares that companion with the same port.
- `gregale deploy --dry-run` lists companion changes against the live
  deployment, and the hostname each companion port opens.

Public listeners declared under `ports` follow the same pattern at
`<app>--port-<name>.<apps domain>`; a listener marked `internal` gets no
public hostname.

## Startup, liveness, and readiness probes

`startup_probe` gates a workload's `healthy` dependency state. It may use an
exec command, an HTTP GET, or a TCP connection check. Omit it to use the image's
OCI `HEALTHCHECK`. A separate `liveness_probe` monitors a running companion;
if omitted, Gregale keeps the previous behavior and reuses the effective
startup probe for liveness. Set `startup_probe: {test: [NONE]}` to disable the
baked image check when no startup or liveness check is desired; set
`liveness_probe: {test: [NONE]}` to keep startup gating but disable ongoing
liveness checks.

For a `primary_ingress` companion, `readiness_probe` gates its initial serving
state. Later failed thresholds withdraw that instance from public routing
without killing it; passing thresholds restore routing. This is independent of
liveness, which can still restart a process that is unhealthy.

```yaml
companions:
  - name: metrics
    image: registry.example.com/metrics@sha256:<64-hex-digest>
    startup_probe:
      http_get:
        path: /ready
        port: 9090
      period_s: 2
      timeout_s: 1
      failure_threshold: 15
    liveness_probe:
      tcp_socket:
        port: 9090
      period_s: 10
      failure_threshold: 3
```

Use `exec: {command: [...]}`, `http_get: {path, port}`, or
`tcp_socket: {port}`. A zero/omitted probe port uses the companion's declared
port, then the image port, then Gregale's default port. Typed probes default
to a 10-second period and 1-second timeout; legacy OCI `test` probes retain
Docker's 30-second defaults and `interval_s`/`retries` aliases. Probe timeouts,
periods, initial delay, and thresholds are bounded by API validation.

Each companion also gets a named, in-memory shared directory at
`/tmp/gregale/companions/<name>`. The same path is visible to the application
and the other companions, and its location is exported as
`FAAS_WORKLOAD_<NAME>_SHARED_DIR`. Use it for Unix sockets or transient files.
It is instance-local, not replicated, not persistent storage, and disappears
on a cold replacement or redeploy. Never use it as the source of truth.

## Primary ingress

A long-running custom reverse proxy can receive the application's normal
public hostname and custom domains:

```yaml
companions:
  - name: edge-proxy
    image: registry.example.com/edge-proxy@sha256:<64-hex-digest>
    port: 8081
    primary_ingress: true
    readiness_probe:
      http_get:
        path: /readyz
        port: 8081
    depends_on:
      - name: main
        condition: started
```

Only one companion may set `primary_ingress`, and it must declare a port. It
may also declare `readiness_probe`; failed checks temporarily remove that
instance from request routing without killing the process, and passing checks
restore it. Readiness gates initial traffic independently of liveness.
During a traffic-split rollout, all traffic-bearing deployments must agree on
the primary companion and port. Gregale never routes around the proxy: if two
serving deployments disagreed, the app would answer no request at all.

### Changing the proxy

Adding, removing or renaming the primary companion, or changing its port,
cannot go through a canary or a traffic split. Production deploys use a canary
by default, so Gregale refuses the deploy with `release_ingress_mismatch`
before anything is built. Move all traffic at once instead:

```sh
gregale deploy --rollout immediate
```

The same check covers `gregale release traffic set`, scheduled releases,
automatic promotion and progressive rollbacks. It runs again when a build
finishes: if another release took the traffic meanwhile and its proxy differs,
the new release fails with the same code and the serving one stays. A new image or environment for the same companion and port can use a
canary as usual. If the app requires release approvals, which need a canary,
turn the approval policy off for this one deploy.

GitHub pushes and project deploys do not include companions. If the serving
release has a primary companion, Gregale refuses the push's canary; deploy that
app with `gregale deploy`.

## Multiple long-running companions

A deployment may include up to four long-running companions, plus one optional
one-shot setup helper. Use `depends_on` to order startup; `healthy` waits for a
dependency's startup probe to pass before the dependent workload starts:

```yaml
companions:
  - name: metrics
    image: registry.example.com/metrics@sha256:<64-hex-digest>
    type: sidecar
    port: 9090
    startup_probe:
      http_get: {path: /ready, port: 9090}
  - name: proxy
    image: registry.example.com/proxy@sha256:<64-hex-digest>
    type: sidecar
    port: 8081
    env_secrets:
      DATABASE_URL: secret:DATABASE_URL
    depends_on:
      - name: metrics
        condition: healthy
```

Each sidecar receives only app secrets listed in its own `env_secrets` map;
it never inherits the main workload's secret set or another sidecar's grants.
References resolve in the deployment's environment scope. They are delivered
at cold boot and on a Gregale-managed restart after rotation. A long-running
sidecar image can opt into in-process reload by declaring the
`com.gregale.secret-reload-signal` OCI label (`SIGHUP`, `SIGUSR1`, or
`SIGUSR2`). The sidecar then receives its own `FAAS_SECRETS_FILE` projection
and acknowledgement endpoint; only keys in its `env_secrets` grant are
refreshed. Init helpers and sidecars without the label remain restart-delivered.
This is a per-workload delivery allowlist, not a hostile-workload isolation
boundary: workloads share the guest kernel, so use separate deployments when
one workload must not be trusted with another's runtime state.

Each companion retains its own memory, CPU, scratch, and I/O limits. The
instance admission and billing reservation includes the RAM configured for
every companion; dependency ordering does not change resource accounting.

The primary application starts independently of long-running companions by
default. Add top-level `main_depends_on` entries when it needs a helper first;
conditions are `started`, `healthy`, or `completed_successfully`. `healthy`
waits for that companion's startup probe, while an omitted condition defaults
to `started`:

```yaml
main_depends_on:
  - name: proxy
    condition: healthy

companions:
  - name: proxy
    image: registry.example.com/proxy@sha256:<64-hex-digest>
    startup_probe:
      http_get: {path: /ready, port: 8081}
```

The equivalent `gregale.toml` declaration uses an inline dependency array and
the usual companion tables:

```toml
main_depends_on = [{ name = "proxy", condition = "healthy" }]

[[companions]]
name = "proxy"
image = "registry.example.com/proxy@sha256:<64-hex-digest>"
```

Each dependency must name a declared long-running companion. Init companions
already gate the primary application implicitly and cannot be named here.

## Limits and lifecycle

- A deployment accepts at most five helper entries: one one-shot setup helper
  and up to four long-running companions.
- Helpers must be stateless and safe to restart. Database server images and
  other stateful images are rejected.
- Each helper has its own memory, CPU, scratch, and disk-I/O controls. Its
  reserved RAM is billable in addition to the application RAM.
- Long-running helpers receive graceful shutdown and are health-monitored.
  An essential helper failure fails or restarts the workload set; set
  `essential: false` only when the application can safely continue alone.
- Logs go to stdout and stderr. Secrets belong in the normal sealed
  environment/secrets flow, not in the shared directory.

To recover from a bad helper release, redeploy the last known-good companion
digest or remove the companion declaration and redeploy. Removing
`primary_ingress` restores the normal application listener after the serving
deployments converge. Existing clients may still send the deprecated
`sidecars` API field and manifests may still use `extensions`; new
configurations should use `companions`.
