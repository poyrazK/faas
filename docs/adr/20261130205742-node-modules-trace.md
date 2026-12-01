# ADR-20261130205742: Ship only the node_modules files a Node app loads

Status: Accepted

Extends ADR-1500 (shared-runtime source apps), ADR-20261124160000 (Next.js
standalone output) and ADR-20261129100000 (Nitro output).

## Context

A Node app built from source on the shared Node runner base ships `/app`,
and for most server apps `/app` is mostly `node_modules`. Railpack installs
every dependency, including build tools (TypeScript, bundlers, Prisma's
CLI for other databases, test tools, type packages), and keeps them all.
Next.js and Nuxt apps already ship less: Next traces its server into
`.next/standalone`, and Nitro bundles into `.output`. Every other framework
(React Router, Astro, Express, Fastify, Hono, NestJS) ships its whole
`node_modules`, which keeps real apps off the Free plan (256 MB app layer)
and often off Hobby (512 MB): epic-stack's app layer is about 1,236 MB.

Prisma-only trimming was measured first and rejected: at most about 80 MB of
epic-stack, which then still fits no plan (2026-11-30).

### Prototype (2026-11-30)

`@vercel/nft` 0.29.4 (the tracer Next.js uses) traced each app's server
entry, then a copy of the app was started in `node:22` with:

- every file outside `node_modules` (sources, build output, `prisma/`,
  `public/`, templates);
- the `node_modules` files the trace found;
- a second pass adding every entry point a traced package declares (`main`,
  `module`, and each non-wildcard `exports` target under any condition).
  Without it React Router failed to start: Node 22 picks
  `@react-router/express`'s `module-sync` condition, which the tracer does
  not know;
- for epic-stack, the files `prisma migrate deploy` loads, traced from the
  Prisma CLI's entry.

| App | node_modules installed | Traced | Result |
| --- | --- | --- | --- |
| epic-stack (React Router 7, Prisma 6, Sentry) | 860 MB | 188 MB | `migrate deploy` ran; 12 routes served as on the full app, no errors |
| Astro 5, `@astrojs/node` | 177 MB | 21 MB | serves |
| React Router 7 starter | 88 MB | 12 MB | serves |
| SvelteKit 2, `adapter-node` | 43 MB | 0 MB | serves (already bundled) |

Keeping every package the trace touched whole was also tried: safe but
coarse (epic-stack 546 MB).

## Decision

### Where it applies

Every Railpack Node container build on the shared Node runner base, on every
plan: not only apps over their plan's cap (owner's decision, 2026-11-30;
smaller layers also mean smaller snapshots and faster cold boots). Not
traced, because they already ship a traced or bundled tree or cannot run
traced:

- apps that ship a Next.js standalone tree or a Nitro output tree;
- Bun starts, and Yarn Plug'n'Play installs (resolution goes through yarn's
  loader);
- functions and watch-mode developer images.

### Entry points

The builder derives the trace's entry files from the commands the app runs,
in the build VM after the build:

- the start command Railpack planned, and the release command
  (`gregale.yaml` `release.command`, or a Procfile `release:`);
- `node <file>` (with any Node flags), a package manager's `start` or
  `run <script>` resolved through `package.json` one level as
  ADR-20261124160000 amendment 5 does, `npx <bin>` and a bare
  `node_modules/.bin` name. A bin resolves to the file its symlink points
  at; every argument that names an existing file under `/app` is an entry
  too (`react-router-serve ./build/server/index.js`);
- `.ts`, `.mts` and `.cts` entries are read through Node's
  `module.stripTypeScriptTypes`, as Node runs them.

If any command does not resolve to entry files, the build does not trace and
the app ships whole, with the reason in the build log.

### What ships

All of `/app` outside `node_modules`, and inside it: the traced files, the
second-pass entry points and their traces, every traced package's
`package.json`, `node_modules/.bin`, every symlink (pnpm's package links)
and every whiteout. A traced package's installed `optionalDependencies`
that declare `os` or `cpu` are kept whole: they are the platform's native
packages, which packages load by a name built at runtime
(`@esbuild/linux-x64`, `@img/sharp-linux-x64`); one whose `libc` excludes
glibc is left out, since the runner base is Debian. Every Linux native file
(ELF) inside a traced package is kept too, for the same reason: Prisma
picks its schema engine and query engine by a file name built from the
platform. The build step writes
the list to `/app/.gregale-node-trace.json` (the commands it traced and the
kept paths, relative to `/app`) through a temp file renamed last, so a list
exists only when the trace finished. The step never fails a build.

imaged keeps only the listed `node_modules` paths when:

- the list is there and parses;
- the build traced exactly the deployment's start and release commands. A
  start or release set at deploy time that the build did not see ships
  whole. The release command's text is part of the app layer reuse key.

A release command that calls npm or `npx` (except an installed `npx <bin>`,
amendment 1) keeps every layer above the runner base, toolchain included
(ADR-1500): imaged reads those layers once for the
list and copies them again without the unlisted `node_modules` entries. A
hardlink to a dropped file, or any error while selecting, ships the layer as
it would have shipped before.

The plan cap check, layer reuse and the size breakdown (ADR-20261130120000)
run on the trimmed layer.

### Tracer delivery

`@vercel/nft` and its dependencies are bundled with esbuild into one
CommonJS file (`pkg/sharedruntime/nodetrace/trace.cjs`, about 870 KiB). The
bundle is checked in with its pinned `package-lock.json`, and `make
node-trace-bundle` rebuilds it; its first line records the SHA-256 of the
lockfile, `trace.js` and `build.mjs`, which a Go test checks, so CI needs no
Node. The bundle runs in the build with no `node_modules` of its own, so
everything nft loads is inside it; a second test runs it alone where Node is
installed. builderd sends the script in the build manifest (`node_trace_script`), not
in guest-init, which every app layer and snapshot carries. guest-init
writes it into the Railpack plan as an asset of the build step, the way the
Next.js adapter is written; the plan limit is 8 MB.

### Switches

- Per app: `trace_dependencies: false` in `gregale.yaml` (top level; `build:`
  means a Dockerfile build) ships the whole `node_modules`. The builder
  reads it from the source and writes no list, so nothing else changes.
- Per builder node: `FAAS_NODE_TRACE=0` turns tracing off.

### Diagnosis

The build log says what was traced, for example `Node dependency trace: the
app loads 204 MB of its 727 MB of node_modules (9682 paths), traced from
"npm run start" and "npx prisma migrate deploy"`, or why it was not. When an
app exits on start with Node's `Cannot find module` or `Cannot find
package`, `gregale deploy` names the module and gives the opt-out, beside
the startup crash's last output.

## Consequences

- epic-stack's `/app` goes from 888 MB to 215 MB of files (its app layer was
  about 1,236 MB): it fits Hobby; whether it fits Free is measured in
  rollout step 2, with the release command's Prisma CLI (about 85 MB of the
  trace) the deciding part. Astro and React Router apps drop by 85–90 %.
- Every traced Node app's layer and snapshot shrink, including apps that
  fit today. A file the trace misses breaks an app that deployed before;
  the opt-out and the diagnosis above are the remedy, and the prototype
  apps and the metal suite cover the common frameworks.
- Files a package reads at runtime by a computed path, and packages loaded
  by a name built at runtime (plugin systems), can be missed. nft handles
  the common patterns (`__dirname` joins, Prisma engines, sharp's native
  packages).
- Ad-hoc commands (`gregale app exec …`) run on the trimmed app
  and can need packages the server never loads; such apps opt out.
- The checked-in bundle is third-party code in the build path: it is pinned
  by lockfile, rebuilt reproducibly, and reviewed like a dependency bump.
- The size step for Next.js (ADR-20261124160000) and the Nitro selection
  (ADR-20261129100000) are unchanged.

## Rollout

1. Builder: the bundle, entry derivation and the trace step.
2. imaged: the keep list on both paths; the opt-out; the CLI hint; the
   metal subtest `node-trace-free` (a dependency kept, an unused one
   dropped, the opt-out); `docs/build.md`.
3. After release: a journey case on prod, and metal or journey cases for an
   app with dependencies and a Prisma release command.

## Amendment 1 (2026-12-02): `npx <bin>` releases drop the toolchain

Measured on metal (2026-12-01): epic-stack on Node 24 traced to a 638 MB app
layer (Pro), of which about 250 MB is mise's Node and npm. They ship only
because the release command is `npx prisma migrate deploy` (ADR-1500 keeps
the toolchain for any release that calls a package manager). `npx <bin>`
with the binary installed runs `node_modules/.bin/<bin>`; it needs npm only
to download a package that is not installed.

Decision: when npx is the only package manager a Node release command calls
and every use names a bare binary (`npx prisma …`, `npx -y drizzle-kit …`;
not `npx pkg@1`, `npx @scope/cli`, `npx -p …`), and `/app/node_modules/.bin`
holds each of those binaries, imaged drops the toolchain as for any other
release and adds a last layer holding a shell `npx` at `/usr/local/bin/npx`
(`sharedruntime.NpxShim`). It skips npx's no-op flags (`-y`, `--yes`,
`--no-install`, …) and runs the nearest `node_modules/.bin/<bin>` at or above
the working directory, as npx does; anything else exits 127 with a message
that the app ships without npm. A missing binary keeps the toolchain as
before, with the dependency trace still applied. The trace already resolves
`npx <bin>` to the bin's file, and the keep list always keeps
`node_modules/.bin`.

Consequences: epic-stack's layer is expected to drop to about 390 MB (Hobby).
Ad-hoc `gregale app exec npx <bin>` on such an app runs installed binaries
only. The shim is part of imaged's app layer code, so it ships with the
imaged that decides to drop npm; the layer reuse key already names the
imaged version and the release command.
