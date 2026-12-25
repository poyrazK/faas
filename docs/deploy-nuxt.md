# Deploy a Nuxt app

**To deploy a Nuxt app on Gregale, keep the scripts `nuxi init` writes and run
`gregale deploy`.** Gregale installs dependencies with the package manager your
lockfile names, runs `nuxt build`, and starts the server Nuxt writes into
`.output`, with no `Dockerfile`. Server routes, API routes and server-side
rendering all work. An idle app is parked and wakes on the next request; ours
was running 158 ms after the request arrived.

```yaml
# gregale.yaml
access: public
hosting:
  health: /healthz
```

```bash
gregale deploy --name my-app
curl -I https://my-app.gregale.app/
```

What every framework shares is on [Deploy a web framework](frameworks.md).

## Prepare the app

Without a `start` script, Gregale starts the server with
`node .output/server/index.mjs`. A `start` script that is exactly that command
works the same way:

```json
{
  "scripts": {
    "build": "nuxt build",
    "start": "node .output/server/index.mjs"
  }
}
```

The server reads the `PORT` Gregale sets and listens on every interface, so
it needs no flags. `nuxt dev` and `nuxt preview` are development commands;
deploy the production server. Leave Nitro's preset at its default,
`node-server`; a preset for another host writes a different folder.

Add a health route that doesn't touch the database:

```ts
// server/routes/healthz.get.ts
export default defineEventHandler(() => ({ ok: true }));
```

With a health path set, a deployment goes live only once it answers 2xx. If a
file in `server/middleware/` redirects signed-out visitors, let `/healthz`
through.

## Who can open the app

On Hobby, Pro and Scale a new app is private, and its URL answers `401` until
you open it. `access: public` opens it from the first deploy. If the app is
already deployed without that line, run:

```bash
gregale app update my-app --no-require-authn
```

To keep a staging copy private, leave the line out or
[ask for a password](app-access-control.md#password-protect-an-app).

## Plans and the app layer

A Nuxt app runs on every plan, Free included. `nuxt build` writes a
self-contained server to `.output`: it bundles the dependencies it needs, so
it runs without `node_modules`. A starter app with its full `node_modules`
needs about 380 MB, more than the Free plan's 256 MB app layer. When the full
app would not fit your plan, Gregale ships only `.output` and `package.json`
(about 66 MB for a starter, most of it the guest runtime) and starts the
server on Node 24. This applies when all of these hold:

- the app starts with `node .output/server/index.mjs`, directly or as a
  `start` script with no `prestart` or `poststart` script;
- `nuxt build` wrote `.output/server/index.mjs` (Nuxt's default `node-server`
  preset);
- the app builds on Node 24, the default;
- the deployment has no release command, which may need your sources or
  `node_modules`.

An app that fits its plan ships whole, as before. Files your server reads at
runtime from outside `.output` are not shipped in the smaller layout; put them
in `public/` or `server/assets/` so Nuxt copies them into `.output`.

See [App layer](build.md#app-layer) and [Plans and pricing](plans.md).

## Configuration and secrets

Declare settings in `nuxt.config.ts` with empty defaults, and set the values on
Gregale:

```ts
export default defineNuxtConfig({
  runtimeConfig: {
    apiSecret: '',
    public: { siteUrl: '' },
  },
});
```

```bash
gregale deploy --create-only --name my-app
gregale env set --app my-app NUXT_API_SECRET="$API_SECRET" NUXT_PUBLIC_SITE_URL=https://my-app.gregale.app
```

Nuxt replaces a `runtimeConfig` value when the server starts if an environment
variable with the same name and the `NUXT_` prefix exists. Read them with
`useRuntimeConfig(event)` in server code. Everything under `public` is sent to
the browser, so keep secrets out of it.

Don't write `apiSecret: process.env.API_SECRET` in the config. That line runs
during the build, and Gregale builds without your secrets, so the value is
empty in production. See [Secrets](secrets.md).

## HTTPS links and visitor IPs

Gregale handles HTTPS and sends the app plain HTTP, with the original scheme
and the visitor's address in headers. On our deployed Nuxt 4 app:

| Call | Result |
| --- | --- |
| `getRequestURL(event)` | `https://` and the right host, with no settings |
| `getRequestIP(event)` | an internal address |
| `getRequestIP(event, { xForwardedFor: true })` | the visitor's address |

Gregale replaces any `X-Forwarded-For` a visitor sends, so the address can be
used for rate limits. Don't pass `{ xForwardedHost: true }` to
`getRequestURL`: it takes the host from a header any client can send, and the
`Host` header is already right.

## Add PostgreSQL

Declare the database and the migration command in `gregale.yaml`:

```yaml
release:
  command: node scripts/migrate.js
databases:
  - database: my-app-db
    env: DATABASE_URL
    access: read_write
    create:
      postgres_major: 17
  - database: my-app-db
    env: MIGRATION_DATABASE_URL
    access: migration
```

The next deploy creates the database, waits until it is ready, runs the
migration, and only then sends traffic to the new version. If the migration
fails, the previous version keeps serving. `MIGRATION_DATABASE_URL` can change
the schema and reaches only the release command.

`DATABASE_URL` goes through a connection pooler in transaction mode. With
[postgres.js](https://github.com/porsager/postgres), open the pool on first use
in a server utility, and turn off prepared statements:

```ts
// server/utils/db.ts
import postgres from 'postgres';

let sql: postgres.Sql | undefined;

export function db() {
  sql ??= postgres(process.env.DATABASE_URL!, { max: 5, idle_timeout: 20, prepare: false });
  return sql;
}
```

Nuxt imports `db()` into every server route by itself. Query it in
`server/api/`, and fetch from pages with `useFetch`, which runs once on the
server and is not repeated in the browser.

A release command means the deployment ships `node_modules` (see
[Plans and the app layer](#plans-and-the-app-layer)), and Nuxt's build tools
make that large: a small app measured 529 MB, over the Hobby plan's 512 MB.
Keep runtime packages in `dependencies` and the rest in `devDependencies`,
then remove the development dependencies after the build:

```json
{
  "scripts": {
    "build": "nuxt build && npm prune --omit=dev"
  }
}
```

The server in `.output` bundles what it needs, so the same app measured
218 MB this way. The example repository below skips the prune in a git
checkout, so local builds keep their tools.

For an app that is already deployed,
`gregale add postgres --app my-app --with-migrations` creates the same two
bindings. Managed PostgreSQL needs the Hobby plan or higher. See
[Managed PostgreSQL](postgres.md#connect-an-app).

## Scheduled and background work

Nitro's scheduled tasks and other timers stop while the app is parked. Let a
[cron](crons.md) call a route instead; the request wakes the app:

```yaml
triggers:
  - kind: cron
    app: my-app
    schedule: "0 3 * * *"
    path: /jobs/nightly
```

```ts
// server/routes/jobs/nightly.post.ts
export default defineEventHandler(async (event) => {
  if (getHeader(event, 'x-faas-invocation-source') !== 'cron') {
    throw createError({ statusCode: 404 });
  }
  await cleanUp();
  return { ok: true };
});
```

Gregale removes that header from visitors' requests, so only your cron can
pass the check. The route has 30 seconds to answer.

## Static pages, caching and files

`routeRules` with `prerender: true` writes a page during the build, and the
same server sends it. Nitro's own cache (`swr`, `defineCachedEventHandler`)
lives in the instance's memory, so it is empty after a redeploy and not shared
between instances. To answer repeat visits without waking the app, use
Gregale's [response cache](cache.md).

The filesystem is ephemeral, and each instance has its own. Keep uploads in
[object storage](object-storage.md).

## Deploy and check

```bash
gregale deploy --dry-run
gregale deploy --name my-app
curl -I https://my-app.gregale.app/
```

Check one of your own pages with `curl`, not `/healthz`, which Gregale can
answer at the edge without your app. To deploy on every push, see
[Deploy from GitHub](deploys.md#deploy-from-github).

## Use your own domain

```bash
gregale domain create --app my-app --domain www.example.com
gregale domain verify www.example.com --wait --timeout 10m
gregale env set --app my-app NUXT_PUBLIC_SITE_URL=https://www.example.com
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
gregale app health my-app --errors
gregale logs my-app
```

| What you see | Cause and fix |
| --- | --- |
| `401` on every page | The app is private. Add `access: public` to `gregale.yaml`. |
| `Cannot find module '/app/.output/server/index.mjs'` | The build did not run or uses another preset. Keep `node-server`. |
| A runtime setting is empty | It is read from `process.env` in `nuxt.config.ts`. Use a `NUXT_` variable. |
| "App too large" (app_layer_too_large) | A release command ships `node_modules`. Prune the build tools. |
| The build runs out of memory | Each build gets 2048 MB. Turn off `sourcemap`, and see [Builds](build.md). |
| `Hydration completed but contains mismatches` | The server and the browser rendered different text, often a date in two time zones. Format it in one fixed zone. |

## Example repository

[gregale-dev/nuxt-postgres](https://github.com/gregale-dev/nuxt-postgres) is
a Nuxt 4 notes app on this page's setup: server-rendered with `useFetch`, API
routes in `server/api/`, postgres.js, and migrations as the release command.
Its `gregale.yaml` creates the database, so one command deploys both:

```bash
git clone https://github.com/gregale-dev/nuxt-postgres
cd nuxt-postgres
gregale deploy --name my-nuxt-app
```

In our test on December 25, 2026, a deploy took 74 seconds with the database
already there. A parked copy was restored from its snapshot in 72 ms and was
running 158 ms after the request arrived.
