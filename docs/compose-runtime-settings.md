# Process, files and limits for a Compose service

The Compose keys that shape how a container runs carry over to Gregale: the
start command and user, secret and config files, host entries, process
limits, memory and instance counts. Each deployment keeps the values it was
planned with, so queued deployments and rollbacks use them too.

## Override the image's process

```yaml
services:
  api:
    image: ghcr.io/team/api:production
    entrypoint: [tini, --]
    command: [node, server.js]
    user: "1000:1000"
    working_dir: /srv/app
    stop_signal: SIGINT
    stop_grace_period: 20s
```

- `entrypoint` replaces the image's ENTRYPOINT and, as in Docker, drops its
  CMD, so `command` supplies the arguments. `entrypoint: []` clears it and
  needs a `command`.
- String entrypoints are split on spaces. Anything with quotes or shell
  syntax needs the list form.
- `user` takes a name or id with an optional `:group`, looked up in the
  image's `/etc/passwd` and `/etc/group`.
- `working_dir` must be an absolute path.
- `stop_signal` accepts SIGTERM, SIGINT, SIGQUIT, SIGHUP, SIGUSR1 and
  SIGUSR2. `stop_grace_period` is capped by your plan.

Source-built services take the same keys. An `entrypoint` is folded into the
start command, and `user`, `working_dir` and the stop settings apply as a
Dockerfile's `USER`, `WORKDIR` and `STOPSIGNAL` would.

### Make sure your app gets the stop signal

Gregale signals the process it started. A Node or Python app built from
source whose start command is one simple command runs with `exec`, so the
app gets the signal. A compound command such as `cd src && node server.js`
stays under `/bin/sh`, which does not pass the signal on. Write
`cd src && exec node server.js` if the app drains on SIGTERM.

## Secrets as files

A service's `secrets` become files in `/run/secrets`:

```yaml
services:
  db-client:
    image: example/app:1
    environment:
      DB_PASSWORD_FILE: /run/secrets/db_password
    secrets:
      - db_password                 # /run/secrets/db_password, mode 0444
      - source: api_key
        target: api.key             # /run/secrets/api.key
        mode: 0400
secrets:
  db_password:
    environment: DB_PASSWORD        # gregale env set DB_PASSWORD
  api_key:
    environment: API_KEY
```

Each entry names a top-level secret. Where the value comes from depends on how
the secret is declared:

| Declaration | The file holds |
|---|---|
| `environment: NAME` | The app secret `NAME` (`gregale env set NAME`) |
| `file: ./path` | The local file's content. `gregale deploy` reads it from your checkout and stores it as the app secret `COMPOSE_SECRET_<NAME>`, with the name upper-cased and other characters turned into `_`. The file itself is never uploaded with the source. |
| `external: true` | The app secret named by `name:`, or by the secret's own name |

The value is also in the app's environment under that name.

- `target` is a file name in `/run/secrets`. A target elsewhere is left out
  with a warning. An undeclared name fails the scan.
- A `file:` secret must be a file inside the project: a path outside it, or a
  symlink that leads outside it, is not read. A file that is missing when you
  deploy is skipped with a note. A file that is not text, or larger than your
  plan's secret size, stops the deploy.
- `mode` defaults to `0444`. The file belongs to the user the service runs
  as; `uid` and `gid` are ignored.
- The files are in memory and written before the service starts. A secret
  that is not set has no file.
- Only the main process gets them, not sidecars, jobs or app tasks. At most 16
  files per service.

## Config files

A service's `configs` are written into its filesystem at deploy time:

```yaml
services:
  proxy:
    image: nginx:1.27
    configs:
      - source: nginx_conf
        target: /etc/nginx/conf.d/default.conf
      - motd                        # /motd, mode 0444
configs:
  nginx_conf:
    file: ./nginx/default.conf      # a file in the deployed source
  motd:
    content: |
      hello
```

- Declare each config with `file:` (a path in the uploaded source, relative
  to the Compose file) or `content:`. Both take `${VAR}` values.
- A config declared with `environment: NAME`, or `external: true` (read as
  `name:` or the config's own name), holds the value of the app's variable or
  secret `NAME`. The guest writes it before the service and its release
  command or jobs start, so it is not part of the image. A variable with no
  value writes nothing, and a file the image has there stays.
- `target` is an absolute path, `/<source>` by default, and replaces any file
  the image has there. Targets under `/proc`, `/sys`, `/dev`, `/tmp`,
  `/run/secrets`, `/run/faas` or `/etc/faas` are left out with a warning.
- Files belong to root with mode `0444` by default, so give a service that
  does not run as root a mode it can read.
- Configs are part of the image, so changing one deploys a new version. They
  are not secret: use `secrets` for credentials.
- At most 32 configs per service, 64 KiB each and 256 KiB together.

## Hostname and extra hosts

```yaml
services:
  api:
    image: ghcr.io/acme/api:1
    hostname: api-1
    extra_hosts:
      - "billing.partner.example:203.0.113.10"
```

The hostname resolves to the guest's own address, and each `extra_hosts`
entry becomes a line in `/etc/hosts`. The names only resolve: the address
must still be one the service may reach, and private and link-local ranges
stay blocked. `host-gateway` is left out with a warning, since a service has
no host machine; call other services through `depends_on`. At most 64
entries, and a hostname of at most 64 characters.

## Process limits (ulimits)

```yaml
services:
  search:
    image: docker.elastic.co/elasticsearch/elasticsearch:8.15.0
    ulimits:
      memlock: -1                       # soft and hard; -1 is unlimited
      nofile: {soft: 65536, hard: 65536}
```

Names are Docker's (`memlock`, `nofile`, `nproc`, `stack`, `core` and so on).
Without `ulimits`, an app already gets 65,536 open files (1,048,576 hard).
`nofile` can be at most 1,048,576 and never unlimited. A value that cannot be
applied is left out with a warning. Limits apply to the main process and what
it starts, not to sidecars, jobs or `gregale app exec` sessions.

## Memory, CPU and instances

```yaml
services:
  api:
    image: example/api:1
    deploy:
      replicas: 3                   # at most 3 instances; they still park when idle
      resources:
        limits:
          memory: 512M              # 512 MB of RAM
          cpus: "0.5"               # half a CPU
```

- `memory` (or `mem_limit`) takes bytes or a `k`, `m` or `g` suffix, rounded
  up to whole MiB. More than your plan's RAM per app fails the plan.
- `cpus` is rounded up to 0.25, 0.5 or 1, with a warning; more than 1 is
  lowered to 1.
- `replicas` (or `scale`) caps a web service's instances and fixes a worker's
  count, within your plan's limits. It does not apply to jobs, and
  `replicas: 0` is ignored with a warning.

Declared values are written on every deploy and replace values set with
`gregale app <slug> --ram` and similar. Settings the file does not declare
keep the app's.

**A new service without `memory` starts with 128 MB**, not the default a
standalone app gets. The plan lists such services under "Starts with the
default 128 MB". Node and Python services often need more, so declare
`memory`, or raise it after the deploy with `gregale app <slug> --ram`.

## Related

- [Build options in a Compose file](compose-build-options.md)
- [Which Docker Compose keys Gregale supports](compose-keys.md)
- [How a container runs on Gregale](container-runtime.md)
- [Container compatibility](container-compatibility.md#override-an-images-process)
