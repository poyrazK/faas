# Redis-compatible caches (Valkey)

> Beta. Redis-compatible caches are available on Hobby, Pro and Scale.

Gregale runs Redis-compatible caches on [Valkey](https://valkey.io), the
open-source fork of Redis. Every Redis client library and `redis-cli` work
unchanged. A cache runs in its own isolated VM, is reachable only from your
apps, and scales to zero when nothing uses it.

## Create a cache

```bash
gregale redis create sessions --memory 128
```

- `--memory` is the data size in MB: a multiple of 32, from 32 up to 512
  (384 on Hobby). Default 128. The cache's VM, which is what you are billed
  for, is the size plus 64 MB plus an eighth of the size (a 128 MB cache
  runs in a 208 MB VM), so memory fragmentation never takes the cache down.
- `--eviction-policy` decides what happens when the cache is full. Default
  `allkeys-lru` (evict the least recently used key). `noeviction` refuses
  writes with an `OOM` error instead. Also `allkeys-lfu`, `allkeys-random`,
  `volatile-lru`, `volatile-lfu`, `volatile-random`, `volatile-ttl`.
- `--idle-timeout` is how long the cache stays up with no traffic before it
  parks, in seconds: 300 (5 minutes) to 86400 (24 hours) on every plan.
  Default 900 (15 minutes). Change it later with
  `gregale redis resize sessions --idle-timeout 3600`, which needs no new VM.

| Plan | Caches |
| --- | ---: |
| Free | — |
| Hobby | 1 |
| Pro | 3 |
| Scale | 10 |

Caches have their own limit and do not use any of your plan's app slots.

A running cache is billed like an app: its VM's memory plus 8 MB for every
second it runs, counted against your plan's included GB-h. A parked cache
costs nothing but snapshot storage. `gregale redis create` and `gregale redis
get` print the VM size and how many GB-h a month the cache uses if it never
parks (a 128 MB cache: a 208 MB VM, about 154 GB-h). `gregale billing costs`
lists each cache on its own line, marked `(Redis cache)`, with a subtotal.

## Declare it in gregale.yaml

The easiest way to give an app a cache is to declare it next to the app's
code:

```bash
gregale add redis sessions
```

This adds the entry to the checkout's `gregale.yaml` (creating the file when
there is none):

```yaml
caches:
  - cache: sessions
    create: true
```

`--memory`, `--eviction-policy` and `--idle-timeout` go into `create:`, and
`--environment-key` sets `env:`.

Every production deploy then creates `sessions` if it does not exist yet and
sets `REDIS_URL` on the app before the upload, so even a brand-new app starts
with it. When the app already exists, `gregale add redis` also creates and
binds the cache right away.

- `cache`: the cache's name. Without `create`, a cache of that name must
  exist, or the deploy fails.
- `env`: the variable that gets the URL. Default `REDIS_URL`.
- `app`: limit the entry to one app when several apps deploy from the same
  `gregale.yaml`.
- `create`: create the cache when it is missing, with `memory`,
  `eviction_policy` and `idle_timeout` as in `gregale redis create`
  (`create: true` takes the defaults). It applies only when the cache is
  created: a deploy never resizes a cache. If the cache's settings differ,
  the deploy prints the `gregale redis resize` that changes them.

Remove an entry and the next deploy unbinds the cache and removes the
variable it set, if it still holds the cache's address. A deploy removes only
bindings that `gregale.yaml` made: a cache you bound with `gregale redis bind`
or through Compose stays bound. Deploys to an environment (`--environment`)
do not apply `caches:`.

## Connect an app by hand

```bash
gregale redis bind sessions --app web
```

This sets `REDIS_URL` on `web` (use `--env` for another name) to
`redis://sessions.svc.gregale:6379`. System variables such as `PATH`, `HOME`,
`LD_PRELOAD` or `NODE_OPTIONS` are refused. If `web` already has the variable
and is not bound to this cache, the bind is refused with
`409 redis_binding_env_exists`; bind under another name or pass `--replace`. The app picks it up at its next deploy or
wake. A cache binds only to an app that exists; for a new app, declare the
cache in `gregale.yaml` instead, so its first deploy has the URL.

Binding also lets a project app call the cache. An app in a project reaches
only its own project's services under the default `project` policy, and a
cache is not part of any project, so the binding is what lets it connect. To
take that away:

```bash
gregale redis unbind sessions --app web
```

The project app's `REDIS_URL` stays set until you remove it with
`gregale env unset`; its connections are refused from then on.

**An app outside a project reaches every cache in the account, bound or not.**
Standalone apps keep `account` service reachability unless they opt into a
declared policy ([internal services](internal-services.md)), so for them a
binding only sets `REDIS_URL` and `unbind` does not refuse connections. To
limit a standalone app to the services it names, set
`service_binding_policy: "declared"` with its `service_binding_targets`.

Caches have no password and no per-key or per-app permissions: any app that
can connect can read, write and delete every key, `FLUSHALL` included. A
cache has no public address, and only apps in the same account that are
allowed to call it can connect, so clients configured with a bare
`host:port` work too. An app that calls with the `account` service policy
(`x-gregale-service-policy: account`) reaches every service in the account,
caches included, without a binding. Keep data that one app must not see from
another in a separate account, or put the apps in projects and bind only the
apps that need each cache.

### Environments

A binding serves one environment of the app's project. Without
`--environment` it is production's; to give staging its own cache:

```bash
gregale redis create sessions-staging
gregale redis bind sessions-staging --app web --environment staging
```

The variable is set in that environment only, and only that environment's
deployments may connect: a staging deployment that still has production's
URL is refused (`environment_denied`). Copying an environment does not copy
its cache URLs (the copy lists them under `cache_variables_removed`), so a
new environment has no cache until you bind one. Deleting an environment
removes its bindings; the caches themselves stay until `gregale redis delete`.
`gregale project get` lists the caches bound to the project's apps.

## Run a command from your machine

```bash
gregale redis exec sessions PING
gregale redis exec sessions LRANGE queue 0 -1
gregale redis exec sessions --app worker -- GET user:42
```

A cache has no public address, so `gregale redis exec` sends the command from a
short task in an app bound to the cache (`gregale redis get` lists them under
*Bound to*). It uses the only bound app, or the one named with `--app`. The
command goes through the same private address and binding as the app's own
connections, and the reply prints the way `redis-cli` prints it. The app's image
needs no Redis client; an app deployed before this command existed needs one
redeploy.

It sends one command per call and waits for one reply, so commands that stream
(`SUBSCRIBE`, `MONITOR`) are refused. Put `--` before a command whose first
word starts with a dash. An error reply (`WRONGTYPE …`) prints as the error and
exits 1; `--json` prints the reply, error and exit code as one object.

Each command runs as an app task, so `gregale app tasks` lists it. A key
without `deploy:write` (an `apps:read` key, say) sees only the command's name
there, not its arguments or reply.

### Open an interactive client

```bash
gregale redis connect sessions
gregale redis connect sessions --read-only --env staging
gregale redis connect sessions --proxy --port 6380
```

`gregale redis connect` opens a session VM of an app bound to the cache, relays
a local port to the cache through it, and runs `valkey-cli` or `redis-cli`
against that port. Without either installed it opens its own prompt, with
redis-cli's quoting, line editing and history, and replies printed the same
way; `quit` or Ctrl-D leaves. Arguments after `--` go to the client (the prompt
sends them as one command and exits). `--proxy` only keeps the tunnel open, for
a GUI or another client: connect to the printed host and port. There is no
password to copy: the cache admits the bound app's session VM.

The session uses the binding for production, or for the environment named
with `--environment`, and the first app bound there unless `--app` names
another. A deleted app's binding is skipped. A cache with no binding there
is refused with a `redis bind` hint.

With `--read-only`, and always for a key without `deploy:write` (an
`apps:read` key, say), the session may send read commands only: `GET`,
`SCAN`, `HGETALL`, `XRANGE`, `SUBSCRIBE` and the like. Scripts are not
allowed, not even `EVAL_RO`. Every other command answers `NOPERM this
session is read-only`. The cache proxy enforces this, so no client can write
through a read-only session. Read-only sessions are on by default; an
installation whose operator has turned them off answers `--read-only` with
`redis_read_only_unavailable`, and there a session needs a key with
`deploy:write`.

The session VM is a task of the bound app: `gregale app tasks` lists it, it
counts toward the plan's app-task sessions and is billed like the app's other
tasks, and it needs interactive sessions (as `gregale app exec -it` does).
Opening the tunnel does not wake a parked cache; the first command sent to it
does, and an idle session lets the cache park like any idle client.

Agents connected over MCP can ask for a cache with `gregale_plan_redis`:
the review names the cache it creates or reuses and the variable it sets,
and `gregale_apply_provision` creates and binds it.

## Docker Compose

When you deploy a Compose project, a `redis` or `valkey` service becomes a
managed cache named `<project>-<service>`. Every service that pointed at it
gets the cache's address in the same form it used: `REDIS_URL=redis://redis:6379/0`
becomes `redis://<project>-redis.svc.gregale:6379/0`, and
`REDIS_ADDR=redis:6379` becomes `<project>-redis.svc.gregale:6379`, and each
of those services may call the cache. A key you have already set keeps its
value; for a service that already had its key set before caches granted calls,
run `gregale redis bind` once to let it connect. The deploy plan shows each cache it will
create, or why it will not.

The cache takes its size from the service's `--maxmemory` (for example
`command: redis-server --maxmemory 256mb --maxmemory-policy allkeys-lfu`),
or else its `mem_limit` or `deploy.resources.limits.memory`, rounded up to
32 MB and held to the plan's largest cache; `--maxmemory-policy` sets its
eviction policy. A non-production environment gets its own cache,
`<project>-<environment>-<service>`. `gregale project export` writes each
bound cache back as a `valkey` service with its size and policy.

## Scale to zero

An idle cache parks. Its memory is saved with it, so keys are still there when
it wakes. The next connection wakes it, and the first command waits for the
wake.

Idle means no commands that read or write data. An app's open connection
pool does not keep the cache up: its connections stay open while the cache
parks, `PING` and other housekeeping are answered without waking it, and the
next data command wakes it. A connection with a pub/sub subscription,
client-side tracking or an open `MULTI` or `WATCH` does keep the cache up for
as long as it stays open. `gregale app park NAME` parks it now, with its data, instead of waiting
for the idle timeout.

## What is kept

The cache is a cache: it has no disk persistence or replica.

- Kept: data across parking and waking, also when the machine of a parked
  cache fails.
- Lost: data when the cache crashes or its machine fails while it runs. The
  cache then starts empty; it never comes back with older data.

Keep data you cannot lose in [managed PostgreSQL](postgres.md) or object
storage.

## Export and import

Copy a cache's keys to a standard RDB file, and load one into a cache:

```bash
gregale redis export sessions --output sessions.rdb
gregale redis import sessions sessions.rdb
```

Both run through a session of an app bound to the cache, like
`gregale redis connect`, and take the same `--app` and `--env`.

- Export reads every key with `SCAN`, `DUMP` and `PTTL` while the cache keeps
  serving. Each key is copied whole, but keys written during the export may
  be missing or newer. Stop the apps that write for an exact copy.
- With `--output`, a failed export leaves no file. Without it the dump goes to
  standard output, and a failed export leaves whatever was already written
  there; delete it. With `--json`, the result goes to standard output when
  you use `--output`, and to standard error otherwise.
- The file loads in Redis and Valkey (`valkey-server --dbfilename
  sessions.rdb`) as well as with `gregale redis import`.
- Import loads each key with `RESTORE`. It refuses a cache that already
  holds keys unless you add `--merge` (overwrite the keys the file has, keep
  the rest) or `--replace` (empty the cache first; it asks you to type the
  cache's name, or pass `--yes`; reading the dump from standard input with
  `-`, pass `--yes`).
- Import reads RDB files of Valkey and of Redis up to 7.2. A damaged file,
  or one from Redis 7.4 or later, is refused before the cache is changed.
  With `--replace`, a dump read from standard input is first copied to a
  temporary file and checked the same way; otherwise a damaged stream stops
  the import part way, keeping the keys already loaded.
  Only database 0 is loaded. Keys whose expiry has passed are skipped, and
  function libraries are not loaded.
- A key the cache refuses, for instance because it is full, stops the
  import; the keys already loaded stay, and the command says how many.

## Resize, update and restart

```bash
gregale redis resize sessions --memory 256
gregale redis update sessions
gregale redis restart sessions
```

All three keep your data. A resize or update starts a new VM that copies the
cache before it takes over; open connections are closed at the switch, so a
client reconnects (most Redis clients do on their own). Shrinking
below the data the cache holds needs `--evict`, which lets the cache evict keys
by its policy. A restart saves the cache's memory and restores it. A parked
cache, or one switching to its new VM during a resize or update, has nothing
running to restart; its next connection starts it with its data.

One change runs at a time: a resize or update while an earlier create, resize
or update is still starting its VM answers `409 redis_change_in_progress`.
Retry when `gregale redis get sessions` shows it active.

## Usage and alerts

`gregale redis get sessions` shows the cache's latest usage sample: memory
used out of its limit, keys, hit rate, evicted keys and connected clients.
The counters run from the cache's last start.

```text
Used:      92.4 MiB of 128.0 MiB (72.2%)
Keys:      18342
Hit rate:  94.1%
Evicted:   0 keys since start
Clients:   3
Sampled:   2026-11-30T10:42:07Z
```

Samples are taken while an app is connected, at most once a minute, on that
app's own connection, so sampling never wakes a parked cache or keeps it
awake. A cache nobody has used yet shows no sample. Samples are kept for 7
days.

Alert on a cache like on an app, by its name:

```bash
gregale alert preset enable cache_memory_high --app sessions --channel OPS_SLACK_ID
gregale alert preset enable cache_reset --app sessions --channel OPS_SLACK_ID
gregale alert create --app sessions --metric cache_evicted_keys \
  --name evictions --comparison gt --threshold 100 --window-spec 1h --channel OPS_SLACK_ID
```

- `cache_memory_used_pct`: the highest memory use within the window, as a
  percentage of the limit. The `cache_memory_high` preset fires at 90% over
  15 minutes.
- `cache_evicted_keys`: keys the cache evicted within the window to stay
  under its limit.
- `cache_resets`: times the cache came back empty within the window, because
  its VM restarted instead of resuming with its data. A resize or update
  keeps the data and does not count. The `cache_reset` preset fires on any
  reset within an hour.

These alerts notify only (channels or webhook) and read samples, so a cache
with no connected app does not fire them; a below-threshold rule (`lt`,
`lte`) reports no data then instead of zero. They take windows of 5m, 15m,
1h, 6h or 24h. A cache takes only these three metrics, so no alert can roll
back or otherwise change it, and they work only on a cache. After a resize
the memory metric reads only the new cache, so the alert clears at once.

## Limits

- Commands that change the server (`CONFIG`, `DEBUG`, `MODULE`, `SHUTDOWN`,
  `SAVE`, `BGSAVE`, `BGREWRITEAOF`, `REPLICAOF`, `SLAVEOF`, `FAILOVER`,
  `CLUSTER`, `ACL`, `MONITOR`, `SYNC`, `PSYNC`, `REPLCONF`) are refused, and so
  is `MIGRATE`, which would make the cache open its own connection to another
  host. To copy keys between caches, read them in your app and write them to
  the other cache. Lua scripts, functions, pub/sub, streams and transactions
  work.
- Only `gregale redis` commands change a cache. App commands that would
  change it (`deploy`, `app restart`, `app rename`, `app delete`, `env set`,
  `domains add`, scaling and auth settings) answer `409 managed_cache_app`
  and name the `gregale redis` command to use: `resize` to change its size,
  `update` to move it to the current Valkey release, `restart` to restart it
  with its data, `delete` to delete it. Reads such as `gregale logs` and
  `gregale app instances` work, and so does `gregale app park`. A cache has
  no public address, so it takes no custom domain; `gregale domain delete`
  still removes one attached before that refusal.

## Delete a cache

```bash
gregale redis delete sessions
```

The cache and its data are deleted. A cache that apps are still bound to is
not deleted: the refusal names each app and its `gregale redis unbind` step.
Unbind them, remove their `REDIS_URL` with `gregale env unset`, then delete the
cache. Otherwise each app's `REDIS_URL` would point at a deleted cache, which
answers every command with `ERR cache unavailable`.

## Example repository

[gregale-dev/redis-cache-node](https://github.com/gregale-dev/redis-cache-node)
is an Express API that declares a cache in `gregale.yaml`, caches
PostgreSQL reads with cache-aside, and limits requests per client with
`INCR`. Clone it, or create your own repository from it as a GitHub
template.
