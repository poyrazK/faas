# ADR-20261129100000: Nitro output on the shared Node runtime

Status: Accepted

Extends ADR-1500 (shared-runtime source apps) and ADR-20261124160000.

## Context

A Node app built from source on Node 24 ships only `/app` above the shared
runner base (ADR-1500). For JavaScript server frameworks `/app` is mostly
`node_modules`, which Railpack keeps whole. A size check on 2026-11-29 built
minimal SSR apps and sized each the way imaged sizes an app layer (files,
small-file overhead, guest-init and headroom), against the Free plan's
256 MB cap:

| App | All of `/app` | Trimmed |
| --- | --- | --- |
| Nuxt 4 | 377 MB | `.output` only: 66 MB, serves alone |
| Astro 5, `@astrojs/node` standalone | 300 MB | 299 MB: `astro` is a runtime dependency |
| SvelteKit 2, `adapter-node` | 128 MB | fits already |
| React Router 7 | 185 MB | fits already |

So Nuxt and Astro SSR apps do not fit Free; SvelteKit and React Router do.
Nuxt builds with Nitro, whose default `node-server` preset writes a
self-contained server to `.output`: `.output/server` bundles the
dependencies it needs, and `.output/public` holds the client assets and
public files. Railpack starts a Nuxt app without a `start` script with
`node .output/server/index.mjs`.

## Decision

imaged ships only the Nitro output when all of these hold:

- the deployment is on the Node runner base and has no release command;
- the app starts the Nitro server: `node .output/server/index.mjs` (also
  `./.output/...` or `/app/.output/...`), directly or as a package
  manager's `start` script with no `prestart` or `poststart`;
- the filtered layer holds `/app/.output/server/index.mjs` as a regular
  file, and `/app/.output/nitro.json` names the `node-server` or
  `node-cluster` preset. Nitro picks its preset from the build's runtime: a
  build run under Bun gets the `bun` preset, whose server calls `Bun.serve`
  and cannot run on the runner base's Node;
- the app is not a Yarn Plug'n'Play install: dependencies Nitro leaves
  external resolve only through yarn's loader, so those apps keep the
  toolchain (ADR-20261125170000);
- the filtered layer, with guest-init, would be over the plan's app layer
  cap: imaged records every kept file's size while it filters, the way the
  staged tree will hold it (a later layer's file replaces an earlier one, a
  whiteout removes a file or a directory, an opaque whiteout removes what
  earlier layers put in its directory, a hardlink counts again at its
  target's size as `rootfs.InspectStaging` counts it), and runs the same
  `rootfs.CheckCapForStaging` the build runs on the staged tree. When
  imaged cannot read guest-init's size it counts a typical one (48 MB).

It then keeps `/app/.output` and `/app/package.json` and starts
`exec node /app/.output/server/index.mjs` on the runner base's Node. No
builder step is needed: `.output` exists after every `nuxt build`, and the
choice depends only on the artifact, the start command, the release command
and the plan, which the app layer reuse key already names.

An app that fits ships whole, as before, so only apps that could not deploy
at all change. Other Nitro frameworks (SolidStart, TanStack Start with the
node-server preset) qualify when they start the same way.

## Consequences

- A Nuxt starter deploys on Free with a layer of about 66 MB. On Hobby and
  above it fits whole and is unchanged.
- Files the server reads at runtime from outside `.output` (for example a
  path relative to the project root) are missing in the smaller layout. Nuxt
  copies `public/` and `server/assets/` into `.output`; the guide says so.
  Such apps failed `app_layer_too_large` on that plan before.
- A failed selection keeps the filtered layer; if the filtered layer cannot
  be re-read the deployment keeps every layer above the base
  (`nitro_output_reread`).
- Astro SSR stays over the Free cap: its server needs `astro` and its
  dependencies at runtime. Shipping only what the server loads needs file
  tracing (as Next.js does for its standalone output), a separate decision.
- The journey's `nuxt` case and the metal subtests `nuxt-free-output` and
  `nuxt-pro-full-app` cover the change.
