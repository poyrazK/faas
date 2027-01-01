# Functions and runtimes

Everything a handler receives and can use (request, `ctx`, responses,
platform headers, limits, secrets, databases) is on one page:
[handler API](handler-api.md).

Functions are request handlers packaged with a supported runtime. Explicit
runtime and handler flags make the contract unambiguous:

```bash
gregale deploy --function --runtime node24 --handler handler.handler
gregale deploy --function --runtime python313 --handler handler.handler
gregale deploy --function --runtime binary
```

The current profiles include Node 22/24, Python 312/313, Go 124, and
[`binary`](runtimes/binary.md): one statically linked executable in any
compiled language (Rust, Zig, C, C++, Go), built from a Dockerfile at the
source root and served by the Go runner. Start from the `function-rust`
template. A handler returns one response or streams it: server-sent
events, generated text and large downloads reach the client as they are
produced ([Node](runtimes/node24.md#streaming),
[Python](runtimes/python313.md#streaming), [Go](runtimes/go124.md#streaming)). Gateway streaming is on for Hobby, Pro and Scale; Free buffers the
response. Every `Set-Cookie` header is sent. Node and Python handlers, and Go and `binary` handlers that
speak the [persistent protocol](runtimes/go124.md#persistent-handlers), stay
loaded between requests. Node and Python handlers are also captured warm in
the init snapshot; a Go or `binary` handler is restarted after a snapshot restore. For ordinary framework APIs, omit `--function`
and let source detection select the app profile.

A function request must start its response within 30 seconds by default.
Set a shorter timeout when callers need a fast failure, or a longer one for
slower work:
`gregale app APP --request-timeout SECONDS`, up to 30 s on Free, 1 min on
Hobby, 5 min on Pro and 15 min on Scale. The whole invocation,
a streamed response included, may run for the longer of that timeout and
30 s. The runner passes the time left to the handler in the
`X-Faas-Deadline-Ms` request header. In an event handler, `event.headers` has
lowercase names and ignores case on lookup (`event.headers["x-faas-deadline-ms"]`);
repeated request headers arrive joined into one value. Async, queue and cron invocations
of the function may run just as long: the longer of its request timeout
and 30 s.

A Node or Python function that loads the Gregale SDK runs each call inside
the SDK's request context, with no wrapper of its own. Service calls made
through `createGregaleFetch` (Node) or the SDK's HTTPX transports (Python)
then carry the time still left, the release and the signed chain deadline,
so a downstream service stops when this request runs out. A Go function gets
the same by serving `faas.GregaleReleaseMiddleware(handler)` and calling
services through an `http.Client` that uses `faas.NewGregaleReleaseTransport`.

An idle function parks after 30 seconds by default on every plan; set
`gregale app APP --idle SECONDS` to keep it warm longer (see
[scale-to-zero](cold-wake.md#when-an-instance-parks)).

Between requests a function's VM may be paused: once nothing has been in
flight for 2 seconds, its vCPUs stop until the next request, which resumes
them in under a millisecond. Timers and intervals in your code do not run
while it is paused, as on AWS Lambda; await work that must finish before
the request ends, or deliver it through a durable queue. At the
idle timeout a function may be [frozen](cold-wake.md#frozen-instances)
instead of parked. Set `lifecycle.pause` in `gregale.yaml` to `when_idle` to
keep it running between requests, or to `never` to turn off both.

`gregale deploy` ends with one line showing what the platform applies to the
function, defaults included, for example
`Runs with 256 MB · 30 s timeout · pauses between requests · parks after 30 s idle`.
The same values are in `effective_limits` on the app's API response
(`request_budget_ms`, `idle_timeout_s`, `pause`).

Use `gregale invocation run APP` for a smoke request and `gregale invocation get ID`
for an async result. Runtime-specific limits are in [plans](plans.md).

## Guides

- [Deploy several functions from one project](functions-several-in-one-project.md)
- [Declare a function's settings in its handler file](functions-config-in-code.md)
- [Run functions on a schedule, a queue, a bucket or a webhook](functions-triggers.md)
- [Set RAM, timeouts, env and secrets for each function](functions-per-function-settings.md)
- [Serve several functions from one address](functions-one-address.md)
- [Call one function from another](functions-call-another.md)
- [Run a function as a durable workflow](functions-durable-workflow.md)
- [Let one function worker serve several requests at once](functions-concurrency.md)
- [Handle several requests in one function call](functions-batching.md)

## Several functions in one project

List the functions in `gregale.yaml`. `gregale deploy` deploys each one as
its own function app, named `<project>-<name>`. A function either has its own
directory (`root:`) with a conventional `handler.js`, `handler.py` or Go
`main`, or names its file (`handler:`) in a source tree it shares with other
functions:

```yaml
functions:
  - name: thumbs
    root: functions/thumbs        # handler.js, handler.py, or a Go main
    runtime: node24               # optional; inferred from the handler file
    idle_timeout_s: 60            # optional
    bucket_events:
      - bucket: uploads           # bucket name or ID
        events: ["s3:ObjectCreated:*"]
        prefix: images/
  - name: payments
    root: functions/payments
    webhooks:
      - name: stripe
        provider: stripe          # stripe, generic, standard_webhooks, github or shopify
        signing_secret_env: STRIPE_WEBHOOK_SECRET
        delivery_path: /
  - name: digest
    root: functions/digest
triggers:
  - kind: cron
    app: digest                   # a function name
    schedule: "0 8 * * *"
    path: /
```

```bash
cd shop
gregale deploy            # deploys shop-thumbs, shop-payments, shop-digest
gregale deploy --dry-run  # previews each function without changing anything
```

The project part of each name is the name a plain deploy would use: `--name`,
or the directory's name. Functions deploy in the order listed; if one fails,
the rest are not attempted and the summary says which are live. Inside a
monorepo workspace, a function's build includes the workspace, so functions
can share packages.

### Config in code

A Node or Python handler can declare its own settings, so a new function is
one file. `gregale deploy` reads the config without running your code:

```js
// functions/digest/handler.js
export const config = { cron: "0 8 * * *", ramMb: 512 };

export default {
  async fetch(request) {
    return Response.json({ sent: true });
  },
};
```

`gregale add function NAME --trigger http|cron|queue|bucket|webhook` writes
such a directory with a handler and a test (`--lang python` for Python).
With the SDK, use `defineConfig({...})` from `@gregale/sdk-node` or
`@function(cron="0 8 * * *")` from `gregale`.

- **Keys** are the `functions:` entry fields, in snake_case or camelCase,
  plus `cron` (called on path `/`) and `queue` (pushed to the function).
  `name`, `root` and `handler` come from where the file is.
- **Literals only**: a variable or `process.env.X` is an error naming the
  file and line; put values that change between deploys in `env` or secrets.
- **Discovery**: with no `functions:` key in `gregale.yaml` (or no
  `gregale.yaml`), every `functions/<name>/` directory whose handler declares
  a config deploys as function `<name>`.
- **gregale.yaml wins**: fields a `functions:` entry sets are kept and the
  code fills only the rest; a cron trigger in `triggers:` replaces the code's
  `cron`. `gregale deploy --plan` lists the settings that came from code.

### Functions sharing one source tree

Node and Python functions can live side by side in one tree and share code
with ordinary imports. Name each function's file with `handler:`; `root:`
then defaults to the project directory:

```yaml
functions:
  - name: resize
    handler: api/resize.js        # imports ../lib/images.js
  - name: invoices
    handler: api/invoices.py      # imports helpers from api/
    runtime: python313            # optional; .js → node22, .py → python312
```

Each handler file is loaded where it lives, so relative imports keep working.
Go functions are each built from their own `main`, so give every Go function
its own `root:`.

After each function deploys, Gregale applies its manifest settings:

- **`idle_timeout_s`**: how long the function stays warm after a request.
- **Cron triggers** match `triggers:` exactly; removing one removes it.
- **Realtime triggers** (`kind: realtime`, see
  [function triggers](realtime.md#function-triggers)) match `triggers:` by
  `slug` once a function declares one.
- **`bucket_events`**: notifications from that bucket go to the function.
  Gregale changes only the rules it created for this function and needs the
  permissions of `gregale bucket notifications set`.
- **`webhooks`**: the first deploy creates an inbound endpoint and prints its
  URL once. Endpoints no longer listed are reported but never deleted.
- **`queue_bindings`**: queues pushed to the function, with an app's
  `queue_bindings:` fields; `mode` defaults to `push`. Bindings match the
  list by name, and `queue_bindings: []` removes them all.
- **`event_triggers`**: event subscriptions delivering to the function, added
  and updated on each deploy but never removed by one.

### Per-function settings

A function can also set its app's resources and configuration. Gregale puts
them on the function's app before its deployment is built, creating the app
first when the function is new:

```yaml
functions:
  - name: users
    root: functions/users
    ram_mb: 512                   # within the plan's RAM per app
    request_timeout_s: 120        # within the plan's request ceiling
    min_instances: 1              # applied after the deploy (Hobby and above)
    concurrency: 16               # requests one worker serves at once
    env:
      LOG_LEVEL: info
    secrets_from_env: [DATABASE_URL, STRIPE_KEY]
```

An omitted key leaves the app's setting alone. `env:` keeps keys it does not
list unless `prune_env: true`. `secrets_from_env` reads each value from your
environment at deploy time and seals it; the values never go in the file.
`concurrency` is the function's `function_concurrency`; see
[Concurrent requests](#concurrent-requests-per-worker).

### One address for a function set

Mark one function `entry: true` and give the others `routes:`, request path
globs. Requests to the entry function's address, and to its verified custom
domains, whose path matches a route go to that function; everything else
goes to the entry function:

```yaml
functions:
  - name: web
    root: functions/web
    entry: true                   # serves every path no route claims
  - name: users
    root: functions/users
    routes: ["/users", "/users/*"]
```

`/users/*` matches anything below `/users/`; `/users/**` also matches
`/users` itself, and the more specific route wins. Each route is a
`kind=route` edge rule on the entry app named `functions:<function>`.

Pass `--no-triggers` to deploy code without changing crons, bucket events or
webhooks. A function removed from the list keeps its app; the deploy names
it, and `gregale app delete <slug> --yes` deletes it.

A manifest with `functions:` holds only `functions`, cron `triggers` and
`schema_version`. Other sections apply to a single app, so configure them per
function after deploying. `functions:` is applied by `gregale deploy`, and by
pushes to a connected repository where your account can
[deploy functions from GitHub](#deploy-a-functions-project-from-github);
otherwise a repository deploy ignores it for a function app and refuses it for
any other app.

### Deploy a functions project from GitHub

A functions project can deploy from its GitHub repository instead of a
checkout. This is rolling out: `gregale feature list` shows whether your
account has **Functions projects from repository pushes**
(`repository-functions`). Without it, use `gregale deploy` from a checkout.

Connect the repository through the Gregale GitHub App, then deploy it once as a
project:

```bash
gregale deploy --repo octo/shop --ref main --project
```

The project's production branch is `main` unless you pass
`--production-branch`. Gregale reads `gregale.yaml` and any `functions/<name>/` handlers at that
commit, shows the plan, and creates one function app per function with the
same `<project>-<name>` slugs `gregale deploy` uses. Function apps a checkout
deploy already created are adopted, not duplicated, and an adopted app does
not count against your app limit a second time. Only an app with the
project's owner is adopted: a company project never takes over a personal
app, or the other way round, and the deploy stops with a conflict on that slug.

After that, every push to the production branch:

- deploys each function whose root changed, and every function when the
  root `gregale.yaml` changed;
- creates an app for a function new to the repository;
- applies each function's settings as `gregale deploy` does: RAM, request and
  idle timeouts, minimum instances, concurrency, non-secret `env` (and
  `prune_env`), cron, queue bindings, event triggers and the entry function's
  routes, including config in code;
- keeps the app of a function the repository no longer declares. Its GitHub
  check says it was kept and names `gregale app delete <slug> --yes`.

A push to a branch mapped to another environment (staging, for example) sets
each function's `env` in that environment only, and `prune_env` removes only
that environment's variables. RAM, timeouts and concurrency belong to the
function in every environment, so only a production push changes them.
A push's env changes are one config revision attributed to the pusher
(`github:<login>`): `gregale env history` lists it and config rollback can undo
it, and every setting a push changes appears in the audit log and your
organization's activity. In a protected environment a push does not change
env; it fails for that function and asks for a reviewed `gregale deploy`.

A push runs unattended, so it leaves three steps for a person: creating an
inbound webhook endpoint (its URL is shown once), changing bucket
notifications (they need MFA), and reading `secrets_from_env` (the values come
from your shell, and Gregale never reads secrets from the repository).
Existing webhooks, bucket notifications and secrets stay as they are. The
push's deploy activity lists each step left, and running `gregale deploy` from
a checkout completes them; `gregale org activity` and the dashboard's
activity feed show it.

## Call another function

Functions in one project can call each other by name. A deploy binds every
function to its siblings, so the calls stay on the private network and never
cross the public internet. The platform authorizes each call by the calling
VM, wakes a parked callee, and passes along the request's deadline and
release. To reach another app of your account, list its slug under `calls:`:

```yaml
functions:
  - name: web
    root: functions/web
    runtime: node24
    calls: [billing-api]
  - name: users
    root: functions/users
    runtime: node24
    input:
      type: object
      required: [email]
      properties:
        email: {type: string}
    output: schemas/user.json   # a .json file inside the function's root
```

```js
// functions/web/handler.js
import { functions } from '@gregale/sdk-node/functions/runtime';

export default async function handler(event) {
  const user = await functions.users.call({ email: 'a@example.com' });
  const sent = await functions['billing-api'].send({ user: user.id });
  return { body: { user, invocation: sent.invocationId } };
}
```

In Python, use `from gregale.functions_runtime import functions` and
`await functions.users.call(...)`, or `call_sync` and `send_sync` in a
synchronous handler. A Go function uses `functions.Call` and `functions.Send`
from `github.com/gregale-dev/gregale-go/functions`.

- `call(input)` returns the callee's parsed output, or raises
  `FunctionCallError` with the problem's `code`.
- `send(input)` enqueues a durable async invocation and returns its id at
  once; `wait()` and `status()` read it, and `{ onComplete: 'name' }` calls
  another function when it finishes.
- `input` and `output` are JSON Schema. The callee checks each call's body
  against its `input` and answers 422 `function_input_invalid`.
- `gregale function types` writes typed clients into each function's root;
  `--check` fails in CI when one is out of date.
- `gregale dev --local` runs the same calls between the functions it serves.

## Durable workflow functions

Set `workflow: true` and a function becomes a durable
[code-first workflow](code-workflows.md): its handler takes the run's input
and a `wf` object, and every `wf.step`, `wf.sleep` and `wf.waitForEvent` is
recorded, so the run survives crashes, deploys and parks of any length
without keeping a VM alive.

```yaml
functions:
  - name: order-followup
    root: functions/order-followup
    runtime: node24
    workflow: true            # or {timeout: 60s, retry: {max_attempts: 5}, trigger: {...}}
```

`wf.call('name', input)` calls another function and parks the run while it
runs. Another function starts a run with
`functions['order-followup'].start(input)` and gets a handle with `wait()`,
`status()` and `signal()`; `gregale workflow run order-followup --app <project>-order-followup --input '{...}'`
starts one from the CLI. A workflow function answers plain requests with
`404` `workflow_function_not_invocable`. Node and Python workflow functions
need the SDK in their dependencies, and workflows are available on Hobby and
higher plans. `gregale dev --local` drives them in process.

## Snapshot hooks

A parked function wakes from a snapshot of its workers, so anything they set
up at boot is copied into every instance restored from it. A Node or Python
function can declare three hooks in its handler file to manage that state:

- `init` runs in each worker after the module loads and before the worker is
  ready, on cold boot and before the snapshot is taken. The snapshot waits for
  it, so async setup (a warmed cache, a fetched config) is never captured half
  done.
- `beforeSnapshot` (Python `before_snapshot`) runs in every worker before a
  new snapshot is captured. Close connections and flush buffers here.
- `afterRestore` (Python `after_restore`) runs in every worker after a restore
  and when a [frozen instance](cold-wake.md#frozen-instances) resumes, before
  the instance serves traffic. Reopen connections and refresh values that must
  be unique per instance here.

```js
// handler.js
let db;
export default {
  async init() { db = await connect(process.env.DATABASE_URL); },
  async beforeSnapshot() { await db.end(); },
  async afterRestore() { db = await connect(process.env.DATABASE_URL); },
  async fetch(request) { return Response.json(await db.query("select 1")); },
};
```

```python
# handler.py
db = None

async def init(ctx):
    global db
    db = await connect(os.environ["DATABASE_URL"])

async def before_snapshot(ctx):
    await db.close()

async def after_restore(ctx):
    global db
    db = await connect(os.environ["DATABASE_URL"])

async def handler(event, ctx):
    return {"body": str(await db.fetchval("select 1"))}
```

In Node, hooks are methods on the default export or named exports beside
`handler`; each receives `{signal}`, an `AbortSignal` that fires if the call
is cancelled. In Python
they are module functions, sync or async, with an optional `ctx` argument.

`gregale deploy` finds the hooks in the handler file without running it (for a
[functions project](#several-functions-in-one-project), `gregale deploy --plan`
lists them under "Snapshot hooks in code:") and points the app's `before_checkpoint` and `after_restore` lifecycle at the function
runner, which calls the hook in every worker. A push to a [GitHub-connected
functions project](#deploy-a-functions-project-from-github) does the same. A
hook removed from the code is removed from the app on the next deploy. An
app that already has its own `before_checkpoint` or `after_restore` path
cannot also declare that hook in code; the deploy names the conflict.
Lifecycle settings are app-wide, so only a production deploy changes them.

The hooks have the [lifecycle hook contract](cold-wake.md#refresh-application-state-after-restore):
`beforeSnapshot` and `afterRestore` have 500 ms each. In a functions project,
an entry (or its config in code) can give them up to 2 seconds with
`before_snapshot_timeout_ms` and `after_restore_timeout_ms`
(`beforeSnapshotTimeoutMs` and `afterRestoreTimeoutMs` in Node,
`before_snapshot_timeout_ms` in Python's `@function`). Unlike other entry
keys, an omitted timeout means the 500 ms default, and setting one for a hook
the handler does not declare is refused. A failing `afterRestore`
rejects the restored instance and Gregale cold-boots a fresh one. A failing
`beforeSnapshot` on the first capture fails the deployment with
`before_checkpoint_failed`, and declaring it turns off warm-tier snapshot
captures for the function. A throwing `init` fails the deployment with
`function_init_failed` and its error ([errors](errors.md)); an `init` that
does not finish within the startup deadline fails it with
`app_startup_timeout`.

## Concurrent requests per worker

A Node or Python function runs your handler in up to four worker processes
per instance, each serving one request at a time. A handler that mostly
waits on a database or another service can serve many requests from one
worker instead:

```bash
gregale app shop-users --function-concurrency 16
gregale deploy            # the setting applies from the next deploy
```

or `concurrency: 16` in a `functions:` entry. Each worker then takes up to
16 requests at once, and a second worker starts only when the first is full.
The value can be up to your plan's limit: Free 4, Hobby 5, Pro 25, Scale 80.

- Requests on one worker share its module state; keep per-request data in
  local variables. CPU-heavy Node handlers block the event loop, so leave
  them at 1.
- Python runs an `async def handler` as one asyncio task per request and a
  plain `def handler` on one thread per request, which helps handlers that
  wait, not ones that compute.
- Cancellation is cooperative: Node aborts `ctx.signal` and
  `request.signal`, and Python cancels an async handler's task. A handler
  that cannot finish cancelling within five seconds restarts its worker.
- Go SDK functions keep one request per process. A `binary` function's
  handler can serve several by advertising them in its ready line (see the
  [`binary` runtime](runtimes/binary.md)).

### Database requests and cancellation

Keep one database adapter at module scope and pass each request's own
signal; `gregale init --template rest-api-postgres` provides `database.js`
and its vendored `runtime/`. The SQL connection limit and `maxInFlight` apply
per worker process, so budget for up to four workers per VM and all live
instances. `database_busy` means the local admission bound was reached.
Cancellation closes the checked-out connection but cannot undo a committed
write, and the adapter never replays SQL.

Configured function lifecycle endpoints can inspect `ctx.lifecycle_hook`,
which is `before_checkpoint`, `after_restore` or an empty string. The runner
derives it from guest-init's loopback socket and marker; event headers and
request bodies cannot set it. Match both this context and your configured
hook path before calling `db.checkpoint({signal: ctx.signal})` or
`db.restore({signal: ctx.signal})`. Production function hooks run in one
worker, so they cannot prove that pools in every worker have drained. The
single HTTP-process PostgreSQL starter remains the reference for production
checkpoint pool ownership.

The completion fence covers the handler and its response stream: await work
that must finish with the invocation. `ctx.waitUntil()` does not extend an
instance's lifetime, so work after the response can be lost when a worker or
VM is replaced. Use a durable queue for work that must survive replacement.
Automatic pool ownership needs the current SDK runtime or a regenerated bundled
helper; direct `pg.Pool` instances and older helpers are not registered.
