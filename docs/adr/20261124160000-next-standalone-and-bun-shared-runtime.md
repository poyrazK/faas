# ADR-20261124160000: Next.js standalone builds and Bun on the shared runtime

Status: Accepted

Extends ADR-1500 (shared-runtime source apps) and ADR-20261029103512.

## Context

The Free plan caps the app layer, and with it the ephemeral disk, at 256 MB
(`AppLayerMaxMB`). On 2026-11-24 the Next.js and Bun deploy guides were
verified on prod and both needed Hobby:

- **Next.js 16** builds on the shared Node 24 runner base, so its layer is
  `/app` only, but `/app` holds the whole `node_modules`. A
  `create-next-app` app with a Linux install has 467 MB of `node_modules`:
  `next/dist` is 207 MB and `@next/swc-linux-x64-gnu` is 97 MB, and both
  are needed only by `next build`. After `npm prune --omit=dev`
  (Railpack's `RAILPACK_PRUNE_DEPS`), 338 MB are left, which is still too
  large. Next's own answer is `output: "standalone"`: `next build` traces
  the files the server needs into `.next/standalone`, which is 38 MB for
  the same app.
- **Bun** apps start with `bun run start`. The shared runtime refused any
  package-manager start other than npm (`package_manager_start`), so the
  layer kept the whole mise toolchain. Railpack installs Node next to Bun
  for any app with dependencies, so the layer held Bun (88 MB), Node and
  `node_modules`: about 420 MB.

A Free-plan full-rootfs override would not help. A full-rootfs layer is a
superset of the two-drive layer, and it is capped by the same plan limit.
Raising Free's cap would also raise its disk and storage cost for every
Free app.

## Decision

**Next.js standalone.** On a shared-runtime build, guest-init rewrites
Railpack's plan after `prepare` for an app that depends on `next` 16 or
later, builds with `next build`, and starts with a plain `next start`
through its package manager. The build step:

1. writes a build adapter to `/tmp` (outside every deploy input) whose
   `modifyConfig` sets `output: "standalone"` for the production build,
   unless the app's config chose an output itself, and then writes a flag
   file in `/tmp`;
2. runs Railpack's build command as `env NEXT_ADAPTER_PATH=<adapter> <pm>
   run build`. A step variable would reach the image's environment, where
   `next start` would look for an adapter that is not in the deployed app;
3. decides whether the app needs the standalone tree. This step runs only
   when the adapter's flag is set and a standalone server was written. It
   estimates the ext4 image the full `/app` needs the way imaged sizes an
   app layer (`rootfs.CheckCapForStaging`, amendment 1): the files'
   apparent bytes plus 10 % slack and 60 % more for the share of files under
   4 KiB, and at least 16 MiB of headroom. guest-init, which every app
   layer carries, counts as one more file of its real size (the helper
   reads its own executable). 4 MiB more covers the directories and small
   files above `/app`. The standalone tree and the build caches
   (`.next/cache` and `node_modules/.cache`, which are cache mounts and
   never deployed) are left out. The estimate is compared with the plan's
   app-layer cap, which the builder sends in the build manifest
   (`app_layer_max_mb`).
   - **Over the cap.** The step copies `.next/static` and `public` into the
     standalone tree, as Next's deployment docs do, and writes the marker
     `.next/standalone/.gregale-standalone` last.
   - **Otherwise.** The step removes `.next/standalone`, so the layer is
     the size it was before.

   The step prints its estimate and its choice to the build log. It never
   fails the build. If the copy fails, no marker is written.

The deploy inputs are unchanged. imaged ships only `/app/.next/standalone`
when three things hold: the marker is there, the start command is the plain
`next start`, and the deployment has no release command. The app then starts
with `node /app/.next/standalone/server.js`, and `HOSTNAME=0.0.0.0` is set
unless the app sets `HOSTNAME` itself. Commands other than the server, such
as `gregale run` tasks, see only the standalone tree. Only an app whose full
`/app` is over its plan's cap gets the marker, and such a deployment failed
with `app_layer_too_large` before, so nothing that worked loses its files.

An app whose full `/app` fits its plan ships it as before: the build removed
the standalone tree. A marked tree that imaged does not select stays next to
the full `/app`, which is over the cap, so the deployment fails as it did
before. This covers a release command, which may read sources, scripts or
`node_modules`.

An app that sets `output: "standalone"` itself, an older builder, the off
switch and a failed copy leave no marker, so imaged keeps the layer exactly
as it was built. A failed selection pass does too, or falls back to every
layer above the base (`next_standalone_reread`). The adapter only runs at
build time.
The standalone server ignores the `adapterPath` its embedded config
records, and verified 2026-11-24 that it serves with the file absent.

**Bun.** When any word of a shared-runtime Node app's start command runs
`bun` or `bunx` (including `NODE_ENV=production bun run start`), imaged's
`/app` filter also keeps `mise/installs/bun/**` and drops the rest of the
toolchain. Node comes from the runner base. The app starts with its own
command, with Bun's bin directory after `/app/node_modules/.bin` on PATH.

The check follows every package.json script the command reaches (flags such
as `bun run --bun start` are skipped), together with each script's pre/post
hooks. None of them may call npm, npx, yarn, pnpm, corepack or mise, which
came with mise's Node, or a script runner (`npm-run-all`, `run-p`, `run-s`,
`concurrently`) that calls npm. If one does, the layer keeps the toolchain
(`package_manager_start`).

The layer also keeps everything above the base, as before, in two more
cases:

- the artifact holds no bun executable (`bun_not_installed`);
- a start through npm, yarn or pnpm reaches a script that runs Bun
  (`bun_in_script`). Neither the package manager nor Bun is on the runner
  base, and before this ADR such an app started without Bun.

Builder nodes turn the Next.js rewrite off with `FAAS_NEXT_STANDALONE=0`.
`FAAS_SOURCE_APP_SHARED_RUNTIME=0` still turns off both changes, along
with the rest of the shared runtime.

## Consequences

- A small Next.js 16 app's layer drops from ~340 MB to ~40–45 MB on Free,
  where its full `/app` does not fit. A `create-next-app` app's full layer
  needs 545 MB, so it gets the standalone tree on Hobby too. On Pro and
  Scale it fits and ships all of `/app` as before. A small Bun app's layer drops from
  ~420 MB to ~95 MB on every plan. Both fit the Free plan with room for
  dependencies.
- A Next.js app that customizes its start (a custom server, `prestart`
  hooks) or pins Next 15.3 or older keeps its `node_modules` layer (Next
  15.4 and 15.5 qualify since amendment 3). Listen
  flags on `next start` qualify since amendment 2.
- Next.js apps whose Node version has no shared runtime (Node 22 is musl,
  others are undeclared) are unchanged; their layer still carries Node.
- Files the app reads at runtime that Next's file tracing misses are not in
  the standalone tree. This is the same contract as every standalone
  deployment. Such an app sets `outputFileTracingIncludes`, or sets its own
  `output` so the adapter leaves it alone.
- A Bun app that starts a Next.js server with `bun run start` still gets
  the standalone tree. A Bun app without it carries Bun (88 MB) plus its
  `node_modules`.

## Amendment 5 (2026-11-29): `next build` reached through another script

ixartz/Next-js-Boilerplate (13k stars) builds with `run-s db:migrate
build:next`, and its `build:next` script is `next build`. The stamp looked
for `next build` in the build script itself, so the app got no adapter and
shipped whole: Free refused it as too large. Chaining a script that runs by
name is common (`npm run gen && npm run build:app`, `npm-run-all -s lint
build`).

- The stamp also applies when one script the build script runs by name
  contains `next build`. It reads `npm run`/`npm run-script`, `pnpm [run]`,
  `yarn [run]`, `bun run`, `run-s`, `run-p` and `npm-run-all`, in every
  command of a `&&`, `||` or `;` chain. Options before the name are
  skipped (`npm run -s build:app`), quotes don't matter, and runners match
  by base name (`npx run-s`, `cross-env … npm run`). The names come from
  the same parser (`scriptsNamedIn`) that the Bun start walker uses.
- Only one hop. Globs (`run-s build:*`) don't count, since a glob may match
  scripts the build doesn't run. Other tools (`turbo`, `nx`) don't count either.
- A child script that runs `next build` in another directory (`cd web &&
  next build`) is stamped but changes nothing. The post-build step acts only
  on `.next/standalone/server.js` at the app root, so the app ships whole,
  as it did before this amendment.
- The build command is unchanged (`env NEXT_ADAPTER_PATH=… npm run build`).
  Every child process inherits the variable, so the `next build` that a
  child script runs reads the adapter. The other conditions still hold:
  Next 15.4 or later, `next start`, and no lifecycle hooks around the start.
- `TestStampNextStandaloneIndirectBuild` covers each runner and the cases
  that stay unstamped.

## Amendment 4 (2026-11-29): Next 16.3.0 to 16.3.4

Sizing real templates on 2026-11-29 found an app pinned to Next 16.3.4
(mickasmt/next-saas-stripe-starter) whose `next build` passes on its own and
fails under the builder with `ENOENT .next/next-server.js.nft.json`. A
minimal app reproduces it: on 16.3.0 to 16.3.4, `next build` fails whenever
an adapter's `modifyConfig` sets `output: "standalone"`; an app that sets
the same output in its own config builds, and so does an adapter that
changes nothing. Every other release from 15.4.0 to 16.4.6 builds (endpoints
of each minor and every 16.3 patch were checked); 16.3.5 fixed it upstream.
Since the stamp applies on every plan, those apps failed to build on
Gregale at all.

- The adapter reads the installed `next/package.json` (resolved from the
  build's working directory) and leaves the config alone on 16.3.0 to
  16.3.4, including their prereleases. The flag is not written, so the
  post-build step does nothing and the app builds and ships whole, as it
  did before this decision: it fits Hobby and above, and on Free it fails
  `app_layer_too_large` as before. Upgrading to 16.3.5 or later gets the
  standalone build.
- `TestNextAdapterSkipsBrokenNext` runs the adapter against fake installs of
  each version; real builds of 16.3.4 (whole) and 16.3.5 (standalone) with
  the builder's adapter pass on the EC2 box.

## Amendment 3 (2026-11-28): Next 15.4 and 15.5

Next 15.5 is about 16 % of Next.js downloads and needed Hobby. The build
hook the adapter uses is already there from 15.4.0: `next build` reads
`NEXT_ADAPTER_PATH` and calls `modifyConfig`. The decision required Next 16
only because the adapter acted on `ctx.phase === "phase-production-build"`,
and Next 15 calls `modifyConfig(config)` with no context, so the adapter did
nothing.

- The adapter now also acts when the call carries no phase. Next 15 calls
  it only for the production build and server, and `NEXT_ADAPTER_PATH` is
  set on the build command alone, so that call is the build. Next 16
  passes the phase and behaves as before.
- The stamp applies to Next 15 and later. An app that resolves 15.0 to
  15.3 builds as before: Next ignores the variable, the adapter never sets
  its flag, and the post-build step leaves the app whole.
- The standalone server of 15.4 and 15.5 returns its embedded config
  before the adapter would run, as Next 16 does, so the adapter path that
  config carries is never loaded at runtime.
- A local build of the journey's Next.js fixture on 15.5.29 gives a 58 MB
  standalone tree beside 317 MB of `node_modules`. The metal subtest
  `nextjs15-free-standalone` and the journey's `nextjs15` case deploy it on
  Free.

## Amendment 2 (2026-11-26): `next start` listen flags

Many apps start with `next start -p $PORT`, `-p 3000` or `-H 0.0.0.0`.
Those starts kept `node_modules`, so a small app needed Hobby. The
standalone server reads the same settings from its environment: `PORT`,
`HOSTNAME` and `KEEP_ALIVE_TIMEOUT`.

- A start script (or start command) of `next start` with `-p`/`--port`,
  `-H`/`--hostname` or `--keepAliveTimeout` now qualifies for the
  standalone build. imaged starts the server with
  `exec env NAME=value … node /app/.next/standalone/server.js`, so a flag
  still overrides the variable the platform sets, as it does in
  `next start`.
- A value must be one plain shell word: letters, digits and `_.:${}-`,
  optionally in double quotes. `$PORT` and `${PORT:-3000}` expand when the
  shell runs the start, as they did in the script.
- A project directory, any other option, a repeated option, arguments
  forwarded through the package manager (`npm run start -- -p 3000`) and
  lifecycle hooks still keep the app's own start and `node_modules`.

## Amendment 1 (2026-11-25): size checks found by the metal acceptance

`TestJSFrameworksFitFreeMetal` built both apps in real builder microVMs and
found three size checks that made the decision above unreachable:

- **builderd's artifact check.** builderd rejected any build artifact larger
  than the plan's app-layer cap. A shared-runtime artifact still holds the
  mise toolchain, which imaged drops, and a Next.js artifact holds the full
  `/app` beside the standalone tree. The Free Next.js build failed there at
  298 MB, before imaged chose the tree. builderd now skips that check for
  builds on a shared runner base. imaged checks the layer that ships against
  the same cap, with filesystem overhead, before anything boots. Builds on
  an app's own base keep builderd's check.
- **Filesystem overhead.** The build step first compared `du -sk` of `/app`
  with the cap. On Hobby a Next.js 16 app measured under 512 MB, so the
  build dropped the tree. imaged then sized the image of its many small
  `node_modules` files at 545 MB and refused it. The step now uses imaged's
  own estimate, as decision 3 describes.
- **guest-init.** The first estimate added a flat 24 MiB for guest-init
  after the padding. guest-init is 41.8 MB, and imaged pads it with the rest
  of the layer, so the step put a Hobby app at 506 MB where imaged needed
  545 MB. The step now counts guest-init's own size inside the estimate.
