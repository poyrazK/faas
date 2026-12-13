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
   - It appends one command to the `packages:mise` step, after
     `mise install`, that points each shim in `MISE_SHIMS_DIR` at the tool
     binary it stands for (`mise bin-paths`).
   - It removes `/usr/local/bin/mise` and `/root/.local/state/mise` from what
     the deployed image copies from that step. The shims, `/mise/installs`
     and `/etc/mise/config.toml` stay.
2. A shim that does not resolve to an installed binary keeps working through
   a copy of mise placed beside the shims, so a tool mise only runs indirectly
   costs the image the binary only when such a tool is present.
3. The plan is left as Railpack wrote it, and the image keeps mise, when the
   plan is not the shape this expects: no `packages:mise` step, no shims
   directory, no `mise install`, no copy of the binary, or a start command
   that runs `mise`. Any rewrite failure also leaves the plan unchanged; the
   rewrite never fails a build.
4. Build steps still run with mise from the Railpack builder image. Only the
   deployed image changes. Existing app layers change on their next build.

## Consequences

- Railpack app layers shrink by the mise binary (205 MB raw), bringing the
  Node fixture back well under the Hobby cap.
- A tool that relies on environment that mise sets when it runs a shim (not
  through files in its install directory) loses that environment at run time.
  Apps that need it can set the variables themselves or start through `mise`,
  which keeps the binary (3).
- The plan's hash changes once, so dependency caches keyed on it rebuild once.
