# Deploy a NestJS app

**To deploy a NestJS app on Gregale, listen on `process.env.PORT`, keep the
`build` and `start:prod` scripts Nest writes for you, and run
`gregale deploy`.** Gregale installs dependencies with the package manager
your lockfile names, runs `nest build`, and starts the compiled app, with no
`Dockerfile`. An idle API is parked and wakes on the next request; ours was
restored from its snapshot in 66 to 74 ms.

```yaml
# gregale.yaml
access: public
hosting:
  start: node dist/main.js
  health: /healthz
```

```bash
gregale deploy --name my-nest-api
curl https://my-nest-api.gregale.app/
```

What every framework shares is on [Deploy a web framework](frameworks.md); what
NestJS shares with Express, Fastify and Hono is on
[Deploy an Express app](deploy-express.md).

## Prepare the app

Listen on the port Gregale gives you, on every interface, in `src/main.ts`:

```ts
import { NestFactory } from "@nestjs/core";
import type { NestExpressApplication } from "@nestjs/platform-express";
import { AppModule } from "./app.module.js";

async function bootstrap() {
  const app = await NestFactory.create<NestExpressApplication>(AppModule);
  app.set("trust proxy", 1);
  app.enableShutdownHooks();
  await app.listen(process.env.PORT ?? 3000, "0.0.0.0");
}
bootstrap();
```

- `app.listen(port)` without a host also listens on every interface. Passing
  `"localhost"` or `"127.0.0.1"` makes the app unreachable.
- `trust proxy` is explained in
  [HTTPS, cookies and visitor IPs](#https-cookies-and-visitor-ips).
- `enableShutdownHooks()` runs your providers' `onModuleDestroy` when Gregale
  stops an instance, so a database pool closes cleanly. The app gets 30 seconds
  on Hobby and 60 on Pro to finish.

Add a quick health route that doesn't touch the database:

```ts
import { Controller, Get } from "@nestjs/common";

@Controller()
export class HealthController {
  @Get("healthz")
  health() {
    return { ok: true };
  }
}
```

With a health path set, a deployment goes live only once it answers 2xx. If you
call `app.setGlobalPrefix("api")`, the route moves to `/api/healthz`; exclude it
with `{ exclude: ["healthz"] }` or change `hosting.health`. A global auth guard
must let it through as well.

## Build and start scripts

Gregale runs `npm run build` when the script exists, then starts the app with
`npm run start:prod` if there is one, otherwise `npm run start`. A new Nest
CLI project already has both:

```json
{
  "scripts": {
    "build": "nest build",
    "start": "nest start",
    "start:prod": "node dist/main"
  }
}
```

`start:prod` runs the compiled output, so that's what Gregale starts. Don't
point it at `nest start --watch` or `ts-node`: a development server gets a
`development_start_command` warning and starts slowly on every cold boot.
`hosting.start` in `gregale.yaml` skips that search.

NestJS 12 is ESM-only. A project on it sets `"type": "module"` in
`package.json`, compiles with `module: nodenext`, and imports local files
with a `.js` extension. `tsc` with `experimentalDecorators` and
`emitDecoratorMetadata` builds it without the Nest CLI.

## Keep the deployed app small

The build needs TypeScript and the Nest CLI; the running app doesn't. When
the deploy ships `node_modules`, as it does when a release command runs a
script from it, drop the development dependencies at the end of the build:

```json
{
  "scripts": {
    "build": "nest build && npm prune --omit=dev"
  }
}
```

Run that build only on Gregale, or it removes your local tools too; the
example repository below skips the prune when a `.git` directory exists. The
app layer is limited to 256 MB on Free and 512 MB on Hobby; see
[Plans](plans.md).

## Who can call the API

On Hobby, Pro and Scale a new app is private, and its URL answers `401` until
you open it. `access: public` opens it from the first deploy. If the API is
already deployed without that line, run:

```bash
gregale app update my-nest-api --no-require-authn
```

That `401` comes from Gregale, before your guards run. For your own JWTs or
API keys, set `access: public` and let your guards check them. A private
Gregale app takes the `Authorization` header for its own key and does not pass
it on.

## HTTPS, cookies and visitor IPs

Gregale handles HTTPS and sends the app plain HTTP, with the original scheme
and the visitor's address in headers. Nest runs on Express, which ignores those
headers until you set `trust proxy`. We checked it on a deployed Nest 12 app:
with `app.set("trust proxy", 1)`, `req.protocol` was `https`, `req.secure` was
`true` and `req.ip` was the visitor's address. Without it:

- cookies with `secure: true` from `express-session` are never sent, so logins
  don't stick;
- `ThrottlerModule` counts every visitor as one, because it uses `req.ip`;
- links built from `req.protocol` start with `http://`.

`app.set` exists on `NestExpressApplication`, which is why the type is named in
`create`. On the Fastify adapter, pass it to the constructor instead:
`new FastifyAdapter({ trustProxy: true })`.

Gregale replaces any `X-Forwarded-For` a visitor sends, so the address can be
used for rate limits. Build absolute links from a configured public URL or the
`Host` header, not `req.hostname`, which prefers a header any client can send.

If a browser app on another domain calls the API, use
`app.enableCors({ origin: "https://www.example.com" })`.

## Configuration and secrets

```bash
gregale deploy --create-only --name my-nest-api
gregale env set --app my-nest-api JWT_SECRET="$(openssl rand -base64 32)"
```

Values arrive in `process.env`, where `@nestjs/config`'s `ConfigModule` reads
them. The first command reserves the app, so the secret is there for the first
deploy; skip it when the app exists. Add a `validationSchema` or `validate`
function, and a missing value stops the deploy with a clear message in the
logs, while the previous version keeps serving. See [Secrets](secrets.md).

## Add PostgreSQL

Declare the database in `gregale.yaml`, and the first deploy creates it:

```yaml
release:
  command: node scripts/migrate.js

databases:
  - database: my-nest-db
    env: DATABASE_URL
    access: read_write
    create:
      postgres_major: 17
  - database: my-nest-db
    env: MIGRATION_DATABASE_URL
    access: migration
```

The serving app gets `DATABASE_URL`, which reaches the database through a
connection pooler in transaction mode, so session state doesn't carry
between transactions. node-postgres (`pg`) sends unnamed statements, which
work there as they are; with another client, turn off named prepared
statements. Set the pool's `idleTimeoutMillis` so idle connections close and
the database can suspend:

```ts
import pg from "pg";

const pool = new pg.Pool({
  connectionString: process.env.DATABASE_URL,
  max: 5,
  idleTimeoutMillis: 30_000,
});
```

Run migrations from the release command, not when the app starts.
Only the release command receives `MIGRATION_DATABASE_URL`, a direct
connection that may change the schema; a failed migration keeps the previous
version serving. With TypeORM, that means `synchronize: false` and
`migrationsRun: false` in the app;
[TypeORM migrations in production](https://gregale.dev/articles/nestjs-typeorm-migrations-production)
has the command. For Prisma, see
[NestJS, Prisma and Docker](https://gregale.dev/articles/nestjs-prisma-docker-production).

For an app that is already deployed,
`gregale add postgres --app my-nest-api --with-migrations` creates the same two
bindings. Managed PostgreSQL needs the Hobby plan or higher. See
[Managed PostgreSQL](postgres.md#connect-an-app).

## Scheduled and background work

`@nestjs/schedule` runs timers inside the app, and timers stop while it is
parked. Let a [cron](crons.md) call a route instead; the request wakes the
app:

```yaml
triggers:
  - kind: cron
    app: my-nest-api
    schedule: "0 3 * * *"
    path: /jobs/nightly
```

```ts
@Post("jobs/nightly")
@HttpCode(200)
nightly(@Headers("x-faas-invocation-source") source?: string) {
  if (source !== "cron") throw new NotFoundException();
  return this.reports.sendNightly();
}
```

Gregale removes that header from visitors' requests, so only your cron can
pass the check. In our test the cron's run succeeded and a visitor's `POST` got
404. The route has 30 seconds to answer.

BullMQ processors need a process that keeps running and a Redis server; see
[Run a NestJS BullMQ worker separately](https://gregale.dev/articles/nestjs-bullmq-separate-worker).
WebSocket gateways need `gregale app my-nest-api --websocket-enabled`; see
[Public WebSockets](networking.md#public-websockets).

## Files

The filesystem is ephemeral, and each instance has its own. Have
`FileInterceptor` keep uploads in memory or `/tmp`, and store them in
[object storage](object-storage.md), which works with the AWS SDK.

## Choose the Node version

With no declaration the app builds on Node 24. `"engines": {"node": "22"}` or
`22` in `.nvmrc` selects Node 22. See
[Runtime versions](frameworks.md#runtime-versions) for other versions.

## Deploy and check

From the project root, preview what Gregale detects, then deploy:

```bash
gregale deploy --dry-run
gregale deploy --name my-nest-api
curl -i https://my-nest-api.gregale.app/
```

Check one of your own routes with `curl`, not `/healthz`, which Gregale can
answer at the edge without your app. To deploy on every push, see
[Deploy from GitHub](deploys.md#deploy-from-github).

## Use your own domain

```bash
gregale domain create --app my-nest-api --domain api.example.com
gregale domain verify api.example.com --wait --timeout 10m
```

The first command prints what to add at your DNS provider, and the second
waits until the domain works over HTTPS. See [Domains](domains.md).

## What it costs

You pay for memory while an instance runs, and nothing while the API is
parked. Hobby costs $10 a month and includes 200 GB-RAM-hours, about 394 hours
of a 512 MB instance, and one PostgreSQL database with 1 GiB of storage. Usage
past that is $0.05 per GB-RAM-hour, up to your
[spend cap](billing.md#spend-cap). See [Plans and pricing](plans.md).

## Common errors

Start with these two commands:

```bash
gregale app health my-nest-api --errors
gregale logs my-nest-api
```

| What you see | Cause and fix |
| --- | --- |
| `401` on every route | The app is private. Add `access: public` to `gregale.yaml`. |
| `Cannot find module '/app/dist/main.js'` | The output is in another folder, often `dist/src/main.js` because a file outside `src/` is compiled too. Set `rootDir` to `src`, or fix `hosting.start`. |
| `ERR_REQUIRE_ESM`, or imports without `.js` fail | A NestJS 12 project is not set up as ESM. See [Build and start scripts](#build-and-start-scripts). |
| `Nest can't resolve dependencies of …` | A provider is missing from its module. The full message in the logs names it. |
| "No process listening on $PORT" (app_not_listening) | The port is fixed in the code. Read `process.env.PORT`. |
| Health check fails after adding a guard or prefix | Exclude `healthz` from it. |
| "App too large" (app_layer_too_large) | Development dependencies are shipped. Prune them after the build. |

## Example repository

[gregale-dev/nestjs-postgres](https://github.com/gregale-dev/nestjs-postgres)
is a NestJS 12 notes API on this page's setup: a module with a controller,
a service and validated DTOs, `node-postgres`, SQL migrations as the release
command, and end-to-end tests with Node's test runner. Its `gregale.yaml`
creates the database, so one command deploys both:

```bash
git clone https://github.com/gregale-dev/nestjs-postgres
cd nestjs-postgres
gregale deploy --name my-nest-api
```

In our test it deployed in 81 seconds with a 92 MB app layer, and a parked
app was restored from its snapshot in 66 to 74 ms.
