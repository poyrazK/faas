# Deploy a Nuxt app

Gregale deploys a Nuxt app from its source as a Node app: it installs
dependencies with the package manager your lockfile names, runs your `build`
script (`nuxt build`), and starts the server Nuxt builds into `.output`. What
every framework shares is on [Deploy a web framework](frameworks.md).

The app runs as a server, so server routes, API routes and server-side
rendering all work.

## Prepare the app

Keep the scripts `nuxi init` writes. Without a `start` script, Gregale starts
the server with `node .output/server/index.mjs`. A `start` script that is
exactly that command works the same way:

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
deploy the production server.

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
