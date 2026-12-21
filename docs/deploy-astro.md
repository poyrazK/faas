# Deploy an Astro site

Gregale deploys an Astro site from its source as a Node app: it installs
dependencies with the package manager your lockfile names, runs your `build`
script (`astro build`), and starts the server that
[`@astrojs/node`](https://docs.astro.build/en/guides/integrations-guide/node/)
builds into `dist/`. No `Dockerfile` is needed. What every framework shares
is on [Deploy a web framework](frameworks.md).

The site runs as a server, so pages rendered on request and API endpoints
work.

## Prepare the site

Add the Node adapter:

```bash
npx astro add node
```

It installs `@astrojs/node` and sets it as the adapter in
`astro.config.mjs`. Use standalone mode, so the adapter builds its own
server. With `output: 'server'` every page renders on request; leave it out
to keep pages prerendered unless they set `export const prerender = false`:

```js
// astro.config.mjs
import { defineConfig } from 'astro/config';
import node from '@astrojs/node';

export default defineConfig({
  output: 'server',
  adapter: node({ mode: 'standalone' }),
});
```

Add a `start` script that runs the built server:

```json
{
  "scripts": {
    "build": "astro build",
    "start": "node ./dist/server/entry.mjs"
  }
}
```

The server reads the `PORT` Gregale sets, so it needs no flags. `astro dev`
and `astro preview` are development commands; deploy the production server.

Add a health endpoint that doesn't touch the database,
`src/pages/healthz.ts`:

```ts
export const prerender = false;

export const GET = () => Response.json({ ok: true });
```

```yaml
# gregale.yaml
hosting:
  health: /healthz
```

## Deploy

```bash
gregale deploy --dry-run
gregale deploy --name my-site
```

If the deployment fails:

```bash
gregale app health my-site --errors
gregale logs my-site
```

## Plans and the app layer

An Astro site runs on every plan, Free included. On Node 24, the default,
Gregale ships only the `node_modules` files the server loads (see
[Only the dependencies the app loads](build.md#only-the-dependencies-the-app-loads)):
a minimal Astro 7 site with the Node adapter ships about 62 MB, well under
the Free plan's 256 MB app layer. See [Plans and pricing](plans.md).

## Configuration and secrets

```bash
gregale env set --app my-site API_KEY="$API_KEY"
```

Values reach the server when it starts. Read secrets at runtime: declare
them in `astro.config.mjs` with
[`astro:env`](https://docs.astro.build/en/guides/environment-variables/)
as `context: 'server', access: 'secret'` and import them from
`astro:env/server`, or read `process.env`. Values read through
`import.meta.env` are fixed at build time, and Gregale builds without your
secrets. See [Secrets](secrets.md).

## Example repository

[gregale-dev/astro-node-starter](https://github.com/gregale-dev/astro-node-starter)
is an Astro site with `@astrojs/node` in standalone mode, content
collections, a page rendered on each request and an API endpoint. It
deploys on the Free plan. Clone it, or create your own repository from it
as a GitHub template.
