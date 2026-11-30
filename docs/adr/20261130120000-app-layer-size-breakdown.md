# ADR-20261130120000: Name what fills an app layer that is too large

Status: Accepted

Extends spec §4.6 (app layer cap) and ADR-20261029103512 amendment 1 (typed
layer refusals on the deployment).

## Context

A deployment whose app layer is over the plan's app filesystem fails with
`app_layer_too_large`. The refusal names the cap and the size the build
needed. Its fix text is generic: install production dependencies only, or
move to a larger plan. It doesn't say what fills the layer or which plan
would hold it.

Sizing ten real open-source templates on 2026-11-29 showed how much a
breakdown helps. epic-stack (React Router 7) needs about 1.2 GB, mostly
`@prisma/*` (112 MB), `node-sql-parser` (88 MB), the `prisma` CLI (67 MB)
and `@sentry/*` (52 MB). Two of those are build tools. A customer reading
only "1236 MB over 256 MB" has no idea where to start, and can't tell
whether Hobby would do or whether they need Pro.

## Decision

1. When rootfs refuses a fully staged layer, it walks the staged tree
   once more and groups file bytes into parts. That covers the staged-tree
   size check, the mkfs size limits, and a full-rootfs image over its
   plan's `MaxFullRootfsLayerBytes`. The ceiling refusal reports the
   image's file bytes against that ceiling ("the hobby plan allows 256 MB
   of files in a full-rootfs image"), because the image's filesystem would
   have fit. The groups are:
   - A file belongs to the package after the last `node_modules`,
     `site-packages` or `dist-packages` directory in its path. That is
     `@scope/name` for scoped packages, the innermost package for nested
     and pnpm installs, and the project for a `*.dist-info` directory.
   - Any other file belongs to its first two path components (`app/.next`,
     `usr/lib`).
   - The walk runs only on refusal, so builds that fit pay nothing.
2. The refusal also names the smallest plan, in plan order, whose app
   filesystem holds the size the check computed. A full-rootfs layer must
   also fit that plan's `MaxFullRootfsLayerBytes`. If no plan holds it,
   the refusal says so.
3. The breakdown travels on the error as `rootfs.LayerTooLargeError`, which
   unwraps to the same `*api.Problem`. The code, detail, limit and observed
   value are unchanged, and so is every caller that branches on them.
   imaged passes the breakdown to whycopy as the observed value. whycopy
   writes `why` as the size needed, the cap, and the five largest parts
   (names over 60 characters are shortened, which keeps `why` under the
   CLI's 512-byte limit, and are cut on a character boundary). Image
   paths may be any bytes, so names are made valid UTF-8, since the copy is
   stored in a Postgres text column. It writes `fix` as runtime-neutral trim
   advice plus `gregale billing plan <plan>` for the smallest plan that
   fits. A Python package's `*.dist-info` and `*.libs` directories count
   with the package. The
   deployment's `hint`/`why`/`fix` columns and the CLI renderer are the
   existing ones; no API field is added.

## Consequences

- Each refusal says what to cut or which plan to buy.
- Sizes are the files' apparent bytes. They add up to less than the
  required size, which also counts filesystem overhead and headroom.
- A hard-linked file counts under each of its names, as the size check
  counts it.
- The function tarball cap and the per-layer extraction budget fail while
  the tree is still being written, so they don't get a breakdown. Both are
  rare next to the staged-tree check, which every built image passes
  through.
