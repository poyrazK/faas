# Deploy an Express app

**To deploy an Express app on Gregale, listen on `process.env.PORT`, add a
`start` script to `package.json`, and run `gregale deploy`.** Gregale reads
`package.json`, installs dependencies with the package manager your lockfile
names, builds the app without a `Dockerfile`, and serves it over HTTPS. An idle
app is parked and wakes on the next request; ours was running 137 ms after the
request arrived.

```yaml
# gregale.yaml
access: public
hosting:
  start: node server.js
  health: /healthz
```

```bash
gregale deploy --name my-api
curl https://my-api.gregale.app/
```

Fastify, Hono and other Node servers deploy the same way, and
[NestJS has its own guide](deploy-nestjs.md). What every framework shares is on
[Deploy a web framework](frameworks.md).

## Prepare the app

Listen on the port Gregale gives you, on every interface:

```js
import express from "express";

const app = express();
app.set("trust proxy", 1);

app.get("/healthz", (_req, res) => res.json({ ok: true }));
app.get("/", (_req, res) => res.json({ message: "hello" }));

const port = Number(process.env.PORT ?? 3000);
const server = app.listen(port, () => console.log(`listening on ${port}`));

process.on("SIGTERM", () => server.close(() => process.exit(0)));
```

- `app.listen(port)` without a host listens on every interface. Passing
  `"localhost"` or `"127.0.0.1"` as the host makes the app unreachable.
- The `/healthz` route is optional; with one, a deployment goes live only once
  it answers 2xx. Keep database calls out of it, so a slow database does not
  make Gregale replace a healthy instance.
- The `SIGTERM` handler finishes open requests when an instance is replaced.
  The app gets 15 seconds on Free and 30 on Hobby before it is killed; see
  [How an instance shuts down](health-checks.md#how-an-instance-shuts-down).
- `trust proxy` is explained in
  [HTTPS, cookies and visitor IPs](#https-cookies-and-visitor-ips).

Give `package.json` a `start` script that runs the production server:

```json
{
  "scripts": {
    "build": "tsc",
    "start": "node dist/server.js"
  }
}
```

Gregale runs `npm run start:prod` when that script exists, otherwise
`npm run start`, otherwise `node` on `main`, `server.js`, `app.js` or
`index.js`. `hosting.start` in `gregale.yaml` skips that search. A `start`
script that runs `nodemon`, `tsx watch` or another development server gets a
`development_start_command` warning. For a TypeScript app, the start script
must run the compiled output.

## Who can call the API

On Hobby, Pro and Scale a new app is private, and its URL answers `401` until
you open it. `access: public` opens it from the first deploy. If the app is
already deployed without that line, run:

```bash
gregale app update my-api --no-require-authn
```

That `401` comes from Gregale, before your code runs. For your own sessions,
API keys or JWTs, set `access: public` and check them in your middleware. A
private Gregale app takes the `Authorization` header for its own key and does
not pass it on.

## HTTPS, cookies and visitor IPs

Gregale handles HTTPS and sends the app plain HTTP, with the original scheme
and the visitor's address in headers. Express ignores those headers until you
set `trust proxy`. We deployed the same routes both ways:

| | Default | With `app.set("trust proxy", 1)` |
| --- | --- | --- |
| `req.protocol` | `http` | `https` |
| `req.ip` | an internal address | the visitor's address |
| `express-session` with `cookie.secure: true` | **sends no cookie** | sets the cookie |
| `express-rate-limit` | logs `ERR_ERL_UNEXPECTED_X_FORWARDED_FOR` and counts everyone as one visitor | counts each visitor |

The missing cookie is the one that costs an afternoon: login works on your
machine, and in production every request starts a new session with nothing in
the logs.

`1` means one proxy, which is what sits in front of your app. Gregale replaces
any `X-Forwarded-For` a visitor sends, so `req.ip` can be used for rate limits.
Build absolute links from a configured public URL or `req.get("host")`, not
`req.hostname`: with `trust proxy` on, `req.hostname` prefers
`X-Forwarded-Host`, which any client can send.

In Fastify the setting is `fastify({ trustProxy: true })`. Hono reads the headers
directly: `c.req.header("x-forwarded-for")`.

If a browser app on another domain calls the API, add the `cors` package with
that domain in `origin`.

## Choose the Node version

With no declaration the app builds on Node 24. `"engines": {"node": "22"}` or
`22` in `.nvmrc` selects Node 22. See
[Runtime versions](frameworks.md#runtime-versions) for other versions.

## Configuration and secrets

```bash
gregale deploy --create-only --name my-api
gregale env set --app my-api SESSION_SECRET="$(openssl rand -base64 32)"
```

Values arrive in `process.env`. The first command reserves the app, so the
secret is there for the first deploy; skip it when the app exists. Don't deploy
a `.env` file. See [Secrets](secrets.md).

Express's built-in session store keeps sessions in memory, so they are lost on
a redeploy and differ between instances. Use `connect-pg-simple` with the
database below, or `connect-redis`.

## Add PostgreSQL

Declare the database and the migration command in `gregale.yaml`:

```yaml
release:
  command: node migrate.js
databases:
  - database: my-api-db
    env: DATABASE_URL
    access: read_write
    create:
      postgres_major: 17
  - database: my-api-db
    env: MIGRATION_DATABASE_URL
    access: migration
```

The next deploy creates the database, waits until it is ready, runs the
migration, and only then sends traffic to the new version. A failed migration
leaves the previous version serving. `MIGRATION_DATABASE_URL` can change the
schema and reaches only the release command; `DATABASE_URL` can read and write
rows.

```js
import pg from "pg";

const pool = new pg.Pool({
  connectionString: process.env.DATABASE_URL,
  max: 5,
  idleTimeoutMillis: 10_000,
});
```

`DATABASE_URL` goes through a connection pooler in transaction mode, so
session state does not carry between transactions, and a small pool is enough.
`idleTimeoutMillis` closes unused connections, so an idle database can suspend.
Close the pool in the `SIGTERM` handler too, with `pool.end()`.

The migration script connects with `MIGRATION_DATABASE_URL`. Any tool works:
`node-pg-migrate`, Drizzle and Knex all take a connection string. The
[example repository](#example-repositories) has a 40-line script with no
extra packages.

For an app that is already deployed,
`gregale add postgres --app my-api --with-migrations` creates the same two
bindings. Managed PostgreSQL needs the Hobby plan or higher. See
[Managed PostgreSQL](postgres.md#connect-an-app).

## Memory and concurrency

Run one Node process. It handles many requests at once as long as nothing
blocks the event loop, and Gregale starts another instance when one has 80
requests in flight, up to your plan's limit. PM2 and the `cluster` module add
memory and little else here: an instance of up to 1 GB has one vCPU.

If the app is killed for using too much memory, raise it with
`gregale app update my-api --ram 1024` on Pro or Scale, and look for a cache
that never shrinks.

## Scheduled and background work

`setInterval`, `node-cron` and work left running after a response stop while
the app is parked. Let a [cron](crons.md) call a route instead; the request
wakes the app:

```yaml
triggers:
  - kind: cron
    app: my-api
    schedule: "0 3 * * *"
    path: /jobs/nightly
```

```js
app.post("/jobs/nightly", async (req, res) => {
  if (req.get("X-Faas-Invocation-Source") !== "cron") return res.sendStatus(404);
  await cleanUp();
  res.json({ ok: true });
});
```

Gregale removes that header from visitors' requests, so only your cron can
pass the check. The route has 30 seconds to answer.

Server-sent events work without extra settings. WebSockets need one switch,
`gregale app my-api --websocket-enabled`; an open socket keeps the instance
running. See [Public WebSockets](networking.md#public-websockets).

## Static files and uploads

`express.static` works as usual for files in your repository. The filesystem is
ephemeral, and each instance has its own, so `multer` should write to memory or
`/tmp`, and uploads belong in [object storage](object-storage.md), which works
with the AWS SDK.

## Deploy and check

From the project root, preview what Gregale detects, then deploy the
Express API:

```bash
gregale deploy --dry-run
gregale deploy --name my-api
curl -i https://my-api.gregale.app/
```

`--dry-run` shows the detected framework, start command, port and health
path. Check one of your own routes with `curl`, not `/healthz`, which Gregale
can answer at the edge without your app. To deploy on every push, see
[Deploy from GitHub](deploys.md#deploy-from-github).

## Use your own domain

```bash
gregale domain create --app my-api --domain api.example.com
gregale domain verify api.example.com --wait --timeout 10m
```

The first command prints what to add at your DNS provider, and the second
waits until the domain works over HTTPS. See [Domains](domains.md).

## What it costs

You pay for memory while an instance runs, and nothing while the app is
parked. Hobby costs $10 a month and includes 200 GB-RAM-hours, about 394 hours
of a 512 MB instance or 776 hours at 256 MB, and one PostgreSQL database with
1 GiB of storage. Usage past that is $0.05 per GB-RAM-hour, up to your
[spend cap](billing.md#spend-cap). See [Plans and pricing](plans.md).

## Common errors

Start with these two commands:

```bash
gregale app health my-api --errors
gregale logs my-api
```

| What you see | Cause and fix |
| --- | --- |
| `401` on every route | The app is private. Add `access: public` to `gregale.yaml`. |
| "No process listening on $PORT" (app_not_listening) | The port is fixed in the code. Read `process.env.PORT`. |
| Login never sticks in production | `trust proxy` is missing, so `secure` cookies are not sent. |
| `ERR_ERL_UNEXPECTED_X_FORWARDED_FOR` | `express-rate-limit` needs `trust proxy`. |
| `Cannot find module '/app/dist/server.js'` | The TypeScript build did not run or writes elsewhere. Check the `build` script and `outDir`. |
| `Warning: connect.session() MemoryStore is not designed for a production environment` | Use a session store backed by PostgreSQL or Redis. |
| `permission denied for schema public` | The app creates tables at startup. Move that to the migration. |

## Example repositories

[express-postgres](https://github.com/gregale-dev/express-postgres),
[fastify-postgres](https://github.com/gregale-dev/fastify-postgres) and
[hono-node-postgres](https://github.com/gregale-dev/hono-node-postgres) are
the same small notes API in each framework, with PostgreSQL, a migration
script run as the release command, and tests. Clone one, or create your own
repository from it as a GitHub template:

```bash
git clone https://github.com/gregale-dev/express-postgres
cd express-postgres
gregale deploy --name my-api
```

On December 15, 2026, that took about 70 seconds, first migration included. A
parked copy was restored from its snapshot in 86 ms and was running 137 ms
after the request arrived.

[gregale-dev/node-api-worker](https://github.com/gregale-dev/node-api-worker)
is an Express API and a private worker with a durable job queue in
PostgreSQL, deployed as one project from its Compose file with
`gregale deploy --project`. The API wakes the worker only when there's work,
so both stop when idle. See [Multi-service apps](multi-service-apps.md) for
how the Compose file maps to Gregale.
