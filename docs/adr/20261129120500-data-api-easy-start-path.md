# ADR-20261129120500: Data API easy start path

- Status: Accepted
- Date: 2026-11-29
- Related: ADR-650 (schema-generated Data API), ADR-20261018170742 (access
  modes, single-app projects), ADR-1190 (application Auth, dark),
  ADR-20261027123814 (Data API capability tree), ADR-1109 (coordinated
  refresh), ADR-20261026140223 (RLS required)

## Context

The Data API is complete and well hardened, but the path from nothing to a
secure, typed API is long. A 2026-11-29 review found:

- `data-api create` always needs an external identity provider's issuer,
  JWKS URL and audience, although Gregale ships its own Auth app.
- The default model is two apps: the API and a separate migration app. A
  table created by a migration answers `404 not_found` until a manual
  `data-api refresh`. The single-app model, where migrations run as the API
  app's release task and new instances load the new schema, exists but is
  opt-in (`--migrations`).
- The quickstart starts from checksum-verified CLI/SDK bundles even though
  `@gregale/data` is published on npm.
- Customers write every row-level security policy by hand.
- `gregale data-api` has 31 subcommands; release qualification and recovery
  tools sit next to everyday verbs.

## Decision

Owner decisions (2026-11-29), all for the first improvement batch:

1. **Gregale Auth is the default verifier.** With application Auth turned
   on (`FAAS_APPLICATION_AUTH_ENABLED`, ADR-1190) and none of `--auth`,
   `--issuer`, `--jwks-url` or `--audience` given, `data-api create` picks
   the Auth app whose tokens the API verifies. An Auth app is an app holding
   a live (`ready` or `provisioning`) managed PostgreSQL binding with access
   `auth`. The Auth app on the API's own database wins; otherwise the account
   must have exactly one. No Auth app, or several, is an error that lists the
   candidates and the flags that choose; the CLI never guesses. Partial
   issuer flags remain a usage error, and `--resume` keeps requiring the
   original settings. While Auth is dark, nothing changes for customers.

2. **Single-app is the default model.** `data-api create` attaches the
   release-only `migration` credential (`MIGRATION_DATABASE_URL`) to the API
   app unless `--separate-migrations` (two-app; required for coordinated
   refresh, ADR-1109) or `--read-only` (public schema owned elsewhere) is
   given. `--migrations` defaults to `./migrations` when that directory
   exists; without it the runtime alone is deployed and the CLI prints the
   next step. `--resume` keeps the model the API was created with: only an
   explicit `--migrations` adds the credential to an existing API.
   `data-api deploy NAME`, run from a directory holding `migrations/`, ships
   them when the app holds the migration credential in that scope;
   `--runtime-only` opts out. Two-app APIs keep deploying the runtime alone.
   Every single-app deployment applies migrations before its new instances
   load the schema, so no refresh step is needed. The starter's
   `data-api.json` migrate command uses `data-api deploy`.

3. **npm is the default SDK source.** `data-api onboard` and `integrate`
   install the exact published `@gregale/data` version that matches the CLI
   when neither `--bundle` nor `--sdk-version` is given. Bundles remain for
   offline and regulated installs.

4. **Starter RLS policies.** `gregale data-api policy add SCHEMA.TABLE`
   writes the next numbered SQL migration enabling RLS with one of a fixed set
   of policy shapes (`--owner-column`, `--tenant-column`, `--public-read`),
   using the JWT claims the runtime already exposes. It only writes a file;
   the customer reviews and deploys it.

5. **A smaller everyday CLI.** Help for `gregale data-api` lists 18
   everyday verbs (create, deploy, delete, configure, status, health,
   diagnostics, usage, types, sync, policy, server-key, live, storage,
   hooks, dev, onboard, integrate) and `advanced`. Qualification, recovery,
   rehearsal and packaging tools (connect, write-readiness, write-check,
   rotation, transaction, verify, explain, fixture, migration, install,
   check, diff, refresh, replay) move under `gregale data-api advanced …`.
   Their earlier top-level names keep dispatching, without help entries, so
   scripts and CI do not break.

## Consequences

- A customer with a Gregale Auth app and a database runs
  `gregale data-api create NAME --database DB` and gets a deployed, RLS-gated
  API whose schema follows its migrations on every deploy.
- Single-app APIs hold the migration credential in the app's release task.
  The serving process still uses the restricted `data_api` login; the
  credential is delivered only to release tasks (managed migration
  credentials safety boundary).
- Two-app projects and coordinated refresh are unchanged and stay available.
- Automatic schema reload for two-app APIs (PostgREST `NOTIFY pgrst`, plus
  the gateway's relation cache) is not part of this batch.
