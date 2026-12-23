# ADR-20261213190000 · Railpack app images without the mise binary

- **Status:** accepted
- **Date:** 2026-12-13

## Context

Railpack builds install each app's language tools with mise and copy mise
itself into the deployed image: `/usr/local/bin/mise`, mise's state
directory, and `/mise/shims`, whose shims are links back to the mise binary.
The image needs mise only because the shims run through it.

The Railpack 0.46.1 bump (#8713) moved mise from 2026.8.13 to 2026.12.3, and
the mise binary grew from 120 MB to 205 MB. With the runtime base growing
16 MB in the same bump, a Node 22 app with no dependencies went from a
392 MB to a 533 MB padded app layer and is refused by the Hobby cap (512 MB,
`pkg/api/limits.go`). After this bump mise is the largest single item in
every Railpack app layer (about 290 MB once padded), and none of it is app
content. The caps come from the financial model, so the fix belongs in the
image, not the caps.

## Decision

1. After `railpack prepare`, guest-init rewrites the plan (the same seam as
   the public build URL, Next.js standalone and Node trace rewrites):
   - It adds a deploy-only step, `packages:mise:runtime`, taken from
     `packages:mise`. Its one command points each shim in `MISE_SHIMS_DIR`
     at the tool it stands for (`mise bin-paths`; the first directory that
     holds a name wins, as on PATH). A name whose resolved target is an ELF
     binary gets a link; anything else gets a two-line exec wrapper, because
     mise's node `bin/npm` resolves its own path with `readlink` when reached
     through a link and the runtime base has no `readlink`.
   - The deploy input that copied from `packages:mise` copies from the new
     step instead, without `/usr/local/bin/mise` and
     `/root/.local/state/mise`. The shims, `/mise/installs` and
     `/etc/mise/config.toml` stay.
2. Build steps are unchanged: they still read `packages:mise`, with mise's
   shims and the environment mise gives the tools it runs.
3. A shim the command cannot resolve (a link mise does not list, or a
   file-mode shim script that calls mise) keeps working through a copy of
   mise placed beside the shims, so an image pays for the binary only when
   such a tool is present. Each step of the command is best effort and the
   command always exits 0: it never fails a build.
4. The plan is left as Railpack wrote it, and the image keeps mise, when the
   plan is not the shape this expects: no `packages:mise` step, no shims
   directory, no `mise install`, no copy of the binary, another deploy input
   that copies the shims from a later step (corepack plans), or a plan start
   command, app start command or release command that runs `mise`, quoted or
   not. Any rewrite failure also leaves the plan unchanged.
5. Existing app layers change on their next build.
6. The shared-runtime classifier (`pkg/sharedruntime`, ADR-1500 amendment 2)
   reads the rewritten plan, so it treats `packages:mise:runtime` as a
   toolchain step like `packages:mise`. An app that qualified for the
   /app-only layer still does.

## Consequences

- Railpack app layers shrink by the mise binary (205 MB raw), bringing the
  Node fixture back well under the Hobby cap.
- At run time, a tool that relies on environment mise sets when it runs a
  shim (not on files in its install directory) loses that environment. Apps
  that need it can set the variables themselves or start through `mise`,
  which keeps the binary (4).
- Commands set outside the build (app tasks, cron, `exec`) cannot call
  `mise` in an image built without it; they run the tools by name instead.
- The plan's hash changes once, so dependency caches keyed on it rebuild once.
