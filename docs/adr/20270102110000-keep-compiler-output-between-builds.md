# ADR-20270102110000 · Keep an app's compiler output between its builds

- **Status:** accepted for build (owner, 2027-01-02); off
- **Date:** 2027-01-02
- **Builds on:** ADR-190 and ADR-20261029171525 (the per-app dependency cache
  and its deferred export). ADR-003 is unchanged: builds run only inside
  builder microVMs.
- **Switch:** builderd `FAAS_BUILD_COMPILER_CACHE`, default off.

## Context

A deploy restores the app's dependency layers but compiles all of its code
again. Railpack does mount compiler caches (Go's build cache, Cargo's `target`,
`.next/cache`), but as BuildKit cache mounts. Those live in the builder VM,
which is deleted, and BuildKit's cache export leaves them out.

The shared build cache (ADR-20270101141700) does not help here. It needs an API
key inside the build, and its clients are tools the app would have to use.

We measured a one-line edit in 2 vCPU and 2 GB, as a builder VM has, on a
shared test host (two runs each; compile only):

| App | Without | With the last output | Kept, unpacked |
|---|---|---|---|
| PocketBase example (Go) | 108 s, 97 s | 8.5 s, 3.3 s | 319 MB |
| ripgrep (Rust) | 113 s, 120 s | 23 s, 26 s | 153 MB |
| Next.js 16 with MUI and Recharts | 28 s, 30 s | 21 s, 19 s | 38 MB |

The whole flow, with real Railpack and BuildKit and an import of the dependency
cache, took a small axum app (Rust) from 77 s to 38 s: its compile step went
from 43 s to 7 s and unpacking took 2 s. Packing took 4 s.

## Decision

1. **Keep the cache mounts in one archive** beside the app's dependency cache
   on the node. It is published, linked, limited to 48 hours and counted
   against the 16 GiB budget with that cache, so nothing new has to be cleaned
   up. It is at most 1 GiB compressed.
2. **Small solves copy it in and out.** After `railpack prepare`, guest-init
   runs a two-line Dockerfile that unpacks the archive into the cache mounts.
   After a dependency cache export, a second one packs them. With the deferred
   export on, as in production, that happens in the second VM, after the
   deploy has its image.
3. **It is refreshed when the dependency cache is.** A build that changes only
   source code reuses the archive and packs nothing. Its dependencies are
   still the same, and they are most of what a compiler produces.
4. **Same app only.** A new app may start from the dependency cache of another
   app in its account; the archive is left out then. Previews have no
   dependency cache and so no archive.
5. **Only what checks itself.** Go and the Node bundlers key their entries by
   file contents. Left out are results that could outlive what they depend on:
   Turborepo's and Nx's task results, and the data and images Next.js fetched
   during the last build.
6. **Cargo's sources are re-dated.** Cargo tells an edited file by its date,
   and the archives the CLI uploads give every file the same old one. With
   kept output Cargo would ship the previous binary. So the app's files are
   touched before the compile: the app's own crates always compile, and only
   its dependencies are reused.
7. **Another plan starts from nothing.** The archive's name holds a digest of
   Railpack's plan. Compilers do not notice a changed system library, and the
   plan names the image, the tool versions and the system packages.
8. **A build never depends on it.** If unpacking fails, the mounts are emptied
   and the build compiles everything. If packing fails, an empty archive keeps
   later builds from exporting their cache again only to retry.

Rust apps deploy with a Dockerfile today: source detection accepts Node, Python,
Go and Dockerfile projects only. So the Rust rows above show the mechanism, not
a gain a customer gets, and decision 6 protects the one Cargo case that can
arrive here, a `Cargo.toml` next to another language's files.

Dockerfile builds keep nothing: their cache mounts have names and contents only
the customer knows.

## Consequences

- A build that restores an archive spends a few seconds unpacking it.
- An app that builds on another node than last time compiles everything, as it
  already installs everything.
- The first build after the switch is turned on, or after the plan changes,
  exports its dependency cache once more.

## Rollout

1. Release the guest and builderd everywhere; nothing changes.
2. Turn it on for one node's builderd with a drop-in and compare a Go
   and a Next.js app on both nodes, as for ADR-20261029171525.
3. Then set `builderd_compiler_cache` in `perf_switches.yml`.
