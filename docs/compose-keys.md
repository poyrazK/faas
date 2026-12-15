# Which Docker Compose keys Gregale supports

Gregale reads your Compose file as Docker Compose does, applies the keys that
make sense for a microVM service, and reports every other key in the plan
instead of dropping it silently. Run `gregale deploy --diff` to see what your
file produces.

## Applied, ignored and warned

| Keys | Result |
|---|---|
| `build` (`context`, `dockerfile`, `dockerfile_inline`, `args`, `target`, `secrets`, `ssh`, `cache_from`, `network`, `extra_hosts`, `shm_size`, `ulimits`, `labels`), `command`, `cpus`, `depends_on`, `deploy` (`replicas`, `resources.limits.memory`, `resources.limits.cpus`), `entrypoint`, `expose`, `extra_hosts`, `healthcheck`, `hostname`, `image`, `mem_limit`, `ports`, `profiles`, `scale`, `secrets` (`environment:`, `file:` and `external:` sources), `configs` (`file:`, `content:`, `environment:` and `external:` sources), `stop_grace_period`, `stop_signal`, `ulimits`, `user`, `working_dir`, `x-gregale-*` | Applied |
| `sysctls`, `cap_add`, `cap_drop`, `shm_size`, `tmpfs`, `volumes` of `type: tmpfs` | Applied inside the service's microVM, within limits. See [kernel and capability keys](#kernel-and-capability-keys). |
| `environment`, `env_file` | Names applied. Variables without a value are listed under **Needs a value**. See [environment variables](compose-environment-variables.md). |
| `container_name`, `init`, `stdin_open`, `tty`, `platform: linux/amd64`, other `x-*` extensions | Ignored without a warning |
| `volumes` other than `type: tmpfs` | Warning: no persistent volumes or bind mounts; each start gets a fresh filesystem |
| `restart` | Warning: Gregale starts, parks and restarts services |
| `networks`, `network_mode`, `links`, `external_links` | Warning: services reach each other through `depends_on` |
| `privileged`, `devices`, `security_opt` and other kernel controls | Warning: each service runs in its own microVM |
| `dns`, `dns_search`, `domainname`, `mac_address` and other guest networking keys | Warning: the platform manages guest networking |
| Other `deploy` keys (`restart_policy`, `placement`, `update_config`, `resources.reservations`, …), `cpu_shares`, `cpu_quota`, `cpuset`, `mem_reservation`, `memswap_limit` | Warning, with the reason for each |
| `extra_hosts: name:host-gateway` | Left out with a warning: a service has no host machine to reach |
| `labels`, `logging`, `pull_policy`, any other `platform` | Warning |
| `build.cache_to` and other `build` keys | Warning: Gregale keeps its own build cache and uses only the `build` keys listed as applied |
| Any other key | Warning: not supported |

Datastore services such as `postgres` do not report their keys: the managed
resource replaces the container. See
[Databases, caches and buckets in a Compose project](compose-databases.md).

## Kernel and capability keys

Each service runs in its own microVM, so these keys change only that
service's guest. They apply to the main app process. Sidecars, workers and jobs
keep the defaults. A value Gregale cannot apply is listed as a warning and
left out; the deploy still goes ahead.

| Key | What Gregale does |
|---|---|
| `sysctls` | Sets `net.*`, `fs.mqueue.*`, the kernel IPC keys (`kernel.shm*`, `kernel.msg*`, `kernel.sem`), `vm.overcommit_memory` and `vm.max_map_count`. Other keys are left out: they control parts of the guest kernel the platform relies on. |
| `cap_add` | Grants a non-root app user Docker's default capabilities plus `NET_ADMIN`, `NET_BROADCAST`, `IPC_LOCK`, `IPC_OWNER`, `SYS_NICE`, `SYS_RESOURCE`, `LEASE`, `WAKE_ALARM` and `BLOCK_SUSPEND`. `SYS_ADMIN`, `SYS_PTRACE`, `SYS_MODULE`, `SYS_RAWIO`, `SYS_TIME`, `DAC_READ_SEARCH`, `BPF` and the other capabilities that reach the guest's platform processes are left out. A service with `user: root` already has every capability. |
| `cap_drop` | Removes capabilities from the app, root included. `ALL` drops every capability `cap_add` does not list. |
| `shm_size` | Resizes `/dev/shm`. |
| `tmpfs`, `volumes` with `type: tmpfs` | Mounts a RAM-backed directory, with `size`, `mode` and `noexec` honoured. Up to 8 per service; not over `/`, `/tmp`, `/proc`, `/sys`, `/dev`, `/run` or other paths the platform manages. |

What `/dev/shm` and a `tmpfs` hold counts against the service's memory. A
size above half the service's RAM is lowered to half, the size these
directories get when no size is given.

## Gregale keys

Other Compose tools ignore `x-gregale-*` keys, and `gregale project export`
writes them back. `gregale guide compose-keys` prints this list in your
terminal.

| Key | Where | Values | Effect |
|---|---|---|---|
| `x-gregale-access` | service | `public`, `key` | Whether the public URL needs a Gregale API key ([public and internal services](compose-public-internal.md#who-may-open-a-public-url)) |
| `x-gregale-allow-callers` | service | list of service names | Only these services may call it; `[]` denies all ([internal services](internal-services.md)) |
| `x-gregale-allow-call-scopes` | service | map of caller to `methods`, `path_prefixes` | What each caller may call ([internal services](internal-services.md)) |
| `x-gregale-app-protocol` | service | `http1`, `http2`, `grpc` | The protocol the service speaks ([service calls](compose-service-calls.md#grpc-services)) |
| `x-gregale-env-import` | top level | `true` | Import plain `environment:` values on reviewed deploys ([environment variables](compose-environment-variables.md#import-plain-values-from-compose)) |
| `x-gregale-preview-calls` | service | `allow`, `deny` | Whether pull request previews may call this production service ([internal services](internal-services.md)) |
| `x-gregale-public-auth` | top level or service | `open`, `bearer` | Public URL auth of a new app; `bearer` needs Hobby or above |
| `x-gregale-renamed-from` | service | previous name | A renamed service keeps its app ([rename a service](compose-rename-remove.md#rename-a-service)) |
| `x-gregale-service-policy` | top level or service | `project` (default), `declared`, `account` | Which apps the service may call ([service calls](compose-service-calls.md#limit-which-services-a-service-may-call)) |
| `x-gregale-service-reliability` | service | map of dependency to `timeout_ms`, `max_attempts`, … | Timeouts and retries for calls to a dependency ([internal services](internal-services.md)) |
| `x-gregale-slug-prefix` | top level | a prefix | New apps are named `<prefix><service>` ([service names](compose-services.md#service-and-app-names)) |
| `x-gregale-startup-deadline` | service | seconds or a duration, at most 120 s | How long a new instance may take to become ready ([startup deadline](container-healthchecks.md#startup-deadline)) |
| `x-gregale-streaming` | service | `true`, `false` | Response streaming |
| `x-gregale-wake-ahead` | service | `true`, `false` | Wake-ahead ([service calls](compose-service-calls.md#streaming-and-wake-ahead)) |

`x-gregale-public-auth` and `x-gregale-startup-deadline` apply when an app is
created; change an existing app with `gregale app update`.

Some settings use standard Compose keys instead: memory and CPU,
`deploy.replicas`, a migration step, and `healthcheck:`. See
[Process, files and limits for a Compose service](compose-runtime-settings.md#memory-cpu-and-instances)
and [Run migrations and order service releases in Compose](compose-migrations.md).

## extends and include

`extends` and top-level `include` resolve as Compose resolves them:

```yaml
include:
  - services/api/compose.yaml        # build: . there builds services/api
services:
  worker:
    extends: {file: common/base.yaml, service: node}
    command: [node, worker.js]
```

- A service merges onto its base with the override-file rules: mappings
  merge, `ports`, `env_file`, `profiles`, `depends_on` and `environment`
  append, and other values are replaced.
- Build contexts and `env_file` paths stay relative to their own file.
- A service defined in two files, an unknown base, a cycle or a missing file
  fails the scan, as in Compose.
- Remote includes are not loaded and warn. An include's `project_directory`
  is not applied and warns.
- At most 32 files are linked in one scan.

An included file is filled in with the including project's values, overlaid
by the files its `env_file` option names, or else by the `.env` beside the
included file.

## profiles

A service with `profiles:` is deployed only when one of its profiles is
active. Set `COMPOSE_PROFILES` in the `.env` at the source root:
comma-separated names, or `*` for every profile. Other services are skipped
with a warning naming their profiles, and a service hidden this way counts as
removed on the next reviewed deploy.

## Related

- [Build options in a Compose file](compose-build-options.md)
- [Process, files and limits for a Compose service](compose-runtime-settings.md)
- [Container compatibility](container-compatibility.md#compose-key-reference)
