# Deploy a SvelteKit app

**To deploy a SvelteKit app on Gregale, switch to
[`@sveltejs/adapter-node`](https://svelte.dev/docs/kit/adapter-node), add a
`start` script that runs `node build`, and run `gregale deploy`.** Gregale
installs dependencies with the package manager your lockfile names, runs
`vite build`, and starts the server the adapter writes, with no `Dockerfile`.
Server `load` functions, form actions, `+server.ts` endpoints and server-side
rendering all work. An idle app is parked and wakes on the next request; ours
was running 137 ms after the request arrived.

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

Use `adapter-node`. `adapter-auto` doesn't know Gregale and won't produce a
server:

```bash
npm uninstall @sveltejs/adapter-auto
npm install -D @sveltejs/adapter-node
```

Import it where your project configures SvelteKit (`vite.config.ts` in
SvelteKit 3, `svelte.config.js` before that):

```ts
import adapter from '@sveltejs/adapter-node';
// ...
sveltekit({ adapter: adapter() })
```

Add a `start` script that runs the built server:

```json
{
  "scripts": {
    "build": "vite build",
    "start": "node build"
  }
}
```

The server reads `PORT` and listens on every interface (`HOST` defaults to
`0.0.0.0`), so it needs no flags. `vite dev` and `vite preview` are
development servers; Gregale warns about a `start` script that runs them.

Add a health endpoint that doesn't touch the database,
`src/routes/healthz/+server.ts`:

```ts
import { json } from '@sveltejs/kit';

export const GET = () => json({ ok: true });
```

If `hooks.server.ts` redirects signed-out visitors to a login page, let
`/healthz` through, or the health check gets the redirect.

## Who can open the app

On Hobby, Pro and Scale a new app is private, and its URL answers `401` until
you open it. `access: public` opens it from the first deploy. If the app is
already deployed without that line, run:

```bash
gregale app update my-app --no-require-authn
```

To keep a staging copy private, leave the line out or
[ask for a password](app-access-control.md#password-protect-an-app).

## HTTPS, forms and visitor IPs

Gregale handles HTTPS and sends the app plain HTTP, with the visitor's address
in a header. `adapter-node` already assumes HTTPS in production, so this part
needs less work than most guides suggest. On our deployed app:

| What we checked | Result with no settings |
| --- | --- |
| `event.url` | `https://` and the right host, with no `ORIGIN` |
| A form action posted from the page | 200 |
| The same form posted from another site | 403, as it should be |
| `event.getClientAddress()` | an internal address |

Leave `ORIGIN` unset. SvelteKit takes the host from the `Host` header, so the
default address, your own domain and previews all work at once; a fixed
`ORIGIN` makes forms fail with `Cross-site POST form submissions are forbidden`
on every other name.

To get the visitor's address, name the header:

```bash
gregale env set --app my-app ADDRESS_HEADER=x-forwarded-for
```

After that `event.getClientAddress()` returned the visitor's address. Gregale
replaces any `X-Forwarded-For` a visitor sends, so the value can be used for
rate limits.

`adapter-node` refuses request bodies over 512 KB by default. For larger form
uploads, set `BODY_SIZE_LIMIT=10M` the same way.

## Configuration and secrets

```bash
gregale env set --app my-app API_KEY="$API_KEY"
```

Values reach the server when it starts. Read them with SvelteKit's runtime
(dynamic) private module: in SvelteKit 3,
declare them in `src/env.ts` with `defineEnvVars` and import them from
`$app/env/private`; before SvelteKit 3, import from `$env/dynamic/private`.

Static imports (`$env/static/private`) are fixed at build time, and Gregale
builds without your secrets, so a build that uses them fails or ships an empty
value. The app must exist before `gregale env set`: reserve it with
`gregale deploy --create-only --name my-app`. See [Secrets](secrets.md).

## Add PostgreSQL

Declare the database and the migration command in `gregale.yaml`:

```yaml
release:
  command: npm run migrate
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
fails, the previous version keeps serving. The release command receives
`MIGRATION_DATABASE_URL`, which can change the schema; serving instances never
do.

With [postgres.js](https://github.com/porsager/postgres), open the pool on first
use so the server starts and answers `/healthz` without the database:

```ts
import postgres from 'postgres';
import { DATABASE_URL } from '$app/env/private';

let sql: postgres.Sql | undefined;

export function db() {
	sql ??= postgres(DATABASE_URL, { max: 5, idle_timeout: 20, prepare: false });
	return sql;
}
```

Keep this in a server-only module (`src/lib/server/`), so SvelteKit refuses to
bundle it into browser code. `DATABASE_URL` goes through a connection pooler in
transaction mode, which is why prepared statements are off. `idle_timeout`
closes unused connections, so an idle database can suspend. Drizzle works on
top of the same client.

Prerendered routes run during the build, where there is no database. Leave
`prerender` off on pages that query it.

For an app that is already deployed,
`gregale add postgres --app my-app --with-migrations` creates the same two
bindings. Managed PostgreSQL needs the Hobby plan or higher. See
[Managed PostgreSQL](postgres.md#connect-an-app).

## Keep the deployed app small

The app layer is limited to 256 MB on Free and 512 MB on Hobby. The server in
`build/` needs only what is in `dependencies`; Vite, Svelte and the adapter are
build tools and belong in `devDependencies`. Our example measured 228 MB with
its build tools still in `node_modules`. If yours is over the limit, remove them
after the build:

```json
{
  "scripts": {
    "build": "vite build && npm prune --omit=dev"
  }
}
```

Run that build only on Gregale, or it removes your local tools too. See
[App layer](build.md#app-layer).

## Scheduled and background work

Timers and work left running after a response stop while the app is parked. Let a
[cron](crons.md) call an endpoint instead; the request wakes the app:

```yaml
triggers:
  - kind: cron
    app: my-app
    schedule: "0 3 * * *"
    path: /jobs/nightly
```

```ts
// src/routes/jobs/nightly/+server.ts
import { error, json } from '@sveltejs/kit';
import type { RequestHandler } from './$types';

export const POST: RequestHandler = async ({ request }) => {
	if (request.headers.get('x-faas-invocation-source') !== 'cron') error(404);
	await cleanUp();
	return json({ ok: true });
};
```

Gregale removes that header from visitors' requests, so only your cron can
pass the check. The endpoint has 30 seconds to answer.

When an instance is replaced, `adapter-node` finishes open requests and then
emits `sveltekit:shutdown`. Close the pool there:

```ts
process.on('sveltekit:shutdown', () => db().end());
```

## Static pages and files

Prerendered pages are written into `build/` and served by the same server. A
site where every page is prerendered can deploy this way too.

The filesystem is ephemeral, and each instance has its own. Keep uploads in
[object storage](object-storage.md), and put files that never change in
`static/`.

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
```

The first command prints what to add at your DNS provider, and the second
waits until the domain works over HTTPS. With `ORIGIN` unset, SvelteKit needs
no change. See [Domains](domains.md).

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
| `Could not detect a supported production environment` | The project still uses `adapter-auto`. Switch to `adapter-node`. |
| `Cannot find module '/app/build'` | The adapter is not configured, or its `out` folder has another name. |
| `Cross-site POST form submissions are forbidden` | `ORIGIN` names another host. Remove it. |
| A secret is `undefined` or empty | It is imported from `$env/static/private`. Use the runtime module. |
| `413` on a form upload | Raise `BODY_SIZE_LIMIT`. |
| "App too large" (app_layer_too_large) | Build tools are shipped. Prune them after the build. |

## Example repository

[gregale-dev/sveltekit-postgres](https://github.com/gregale-dev/sveltekit-postgres)
is a SvelteKit 3 notes app on this page's setup: a server-rendered page with
a form action, a JSON API, postgres.js, and migrations as the release
command. Its `gregale.yaml` creates the database, so one command deploys
both:

```bash
git clone https://github.com/gregale-dev/sveltekit-postgres
cd sveltekit-postgres
gregale deploy --name my-sveltekit-app
```

In our test on December 25, 2026, a deploy took 61 seconds with the database
already there. A parked copy was restored from its snapshot in 88 ms and was
running 137 ms after the request arrived.
