# ADR-20261206162856 · Starters that need no setup deploy from the console

- **Status:** accepted
- **Date:** 2026-12-06
- **Scope:** `cmd/gregale/templates` (one-click list, `WriteTarGz`), `apid`
  (`GET /v1/templates` deploy hints, `GET /v1/templates/{name}/archive`),
  the console's new-app wizard
- **Amends:** the console's starter catalog. It ended every starter in
  `gregale init --template NAME`, on purpose: "no fake one-click deploy".
- **Checked against:** ADR-116 (the dashboard catalog is cookie-session
  only), ADR-20261126164847 (public repository deploys), spec §11

## Context

1. User feedback (2026-12-06): every starter in the console ends in a
   terminal command. Someone trying Gregale from the browser has to install
   the CLI before anything runs.
2. The starters exist only as the CLI's embedded templates. apid already
   imports that package to list the catalog (`GET /v1/templates`), so it
   holds the same bytes `gregale deploy --template` uploads.
3. The console can already deploy an archive. The wizard's function source
   and the app page's tarball deploy both use resumable uploads
   (`POST /v1/uploads` → `PATCH` → `commit`), with the same size caps,
   secret scan and builder VM as the CLI.
4. Most starters need nothing set up first. Some do, and the CLI handles each
   case itself: required secrets, a managed database binding, a bucket,
   `mcp server deploy` for MCP access, and `--no-require-authn` for webhook
   receivers.

## Decision

1. **`templates.OneClickDeploy(name)` lists the starters that start with
   nothing configured.** These are the three `hello-*` starters and the
   five function runtimes. A function starter carries the runtime and handler
   the CLI forces on `deploy --template`. `TestOneClickStartersNeedNoSetup`
   in `cmd/gregale` checks every entry against the CLI's requirement tables
   and function defaults, so a starter that gains a requirement fails CI, not
   a customer's first deploy.
2. **`GET /v1/templates` adds `deploy` to a one-click starter's row:**
   `{type: app}` or `{type: function, runtime, handler}`.
3. **`GET /v1/templates/{name}/archive` serves the starter's tar.gz**, the
   bytes `templates.WriteTarGz` writes and the CLI uploads. It has the same
   cookie-session gate as the catalog, and only one-click starters released
   to the account are served. Anything else answers 404 `not_found`, so the
   route does not reveal which starters exist or that the flag is off.
4. **The console deploys through the existing upload path.** When the app is
   created, the wizard fetches the archive and uploads it, setting runtime
   and handler for a function starter. It then shows build progress, as it
   does for a git source. A starter without a `deploy` hint keeps the CLI
   step.
5. **The `one_click_starters` platform flag releases both**, decided by
   account and plan. Off, the catalog has no hints and the archive route
   answers 404.

## Consequences

- A starter goes from the catalog to a running app without the CLI. The
  scaffold's files are still available through `gregale init --template`
  for anyone who wants to edit them locally.
- Nothing is duplicated. The archive comes from the embedded template, so
  the console and the CLI cannot drift.
- Starters that need setup stay CLI-first until the console can collect
  their secrets, bindings or buckets. Adding one to the list means its setup
  is handled first, and the guard test enforces that.
