# ADR-20261203140817 · Developer sessions for Compose projects, with a local Postgres login

- **Status:** proposed
- **Date:** 2026-12-03
- **Scope:** `cmd/gregale` (`dev --postgres`/`--bucket` and `dev --local` in a Compose directory), apid (`/v1/dev/sessions/{project}/postgres/local-logins`), `pkg/managedpostgres` (local logins), a migration
- **Related:** ADR-20261202123558 (`dev --local` runs a Compose project), ADR-20261107210000 (`dev --local` with developer-session resources), ADR-20261128195037 (`gregale env exec`), ADR-1370 (credential revocation)

## Context

`gregale dev --local` in a Compose directory (ADR-20261202123558) replaces
the project's Postgres with the developer session's database and gives every
service the session's buckets. A trial on production on 2026-12-03 found that
a Compose project can never have such a session:

- A developer session belongs to one directory: its workspace ID is derived
  from the developer and the source directory.
- `gregale dev --postgres` (or `--bucket`) creates the session and deploys
  the directory as the session's app. In a Compose directory there is no
  single app to deploy, so it stops with "no deployable source found".

Running it from a service's subdirectory makes a session for that
subdirectory, which `dev --local` in the Compose directory does not find.

A session with no deployed app would not help either. `dev --local` reads
the database URL by running `printenv DATABASE_URL` in a task of the
session's app, because the URL exists only as the app's sealed secret. apid
cannot open it: the runtime key is withheld from apid by design. Managed
Postgres has no login other than an app binding's; custom roles (ADR-20261116213000)
are group roles without LOGIN. Buckets differ: `dev --local` already asks
apid for a new S3 credential on the session app and revokes it on exit.

## Decision

1. **Data-only sessions.** In a directory where `dev --local` runs a Compose
   project, `gregale dev --postgres` and `gregale dev --bucket NAME` create or
   update the developer session for that directory (the same
   `PUT /v1/dev/sessions/{project}` with the Compose directory's workspace ID)
   and stop there: nothing is built or deployed. The session's app is
   reserved but has no deployment. The CLI prints the session and tells the
   developer to run `gregale dev --local`. `--stop` removes it as today.
   Other remote `gregale dev` modes stay refused in a Compose directory.
2. **Local logins for developer databases.** apid issues a short-lived login
   for the session's developer database, returned once, the way bucket
   credentials are issued:
   - `POST /v1/dev/sessions/{project}/postgres/local-logins` (body:
     `workspace_id`) creates two provider logins on the session's database,
     one `read_write` and one `migration`, and returns their connection URLs
     with `id` and `expires_at`. `dev --local` sets them as `DATABASE_URL`
     and `MIGRATION_DATABASE_URL`, the keys the session app gets
     (`devPostgresBindings`), so local migrations work as they do in the
     session.
   - `DELETE /v1/dev/sessions/{project}/postgres/local-logins/{id}` revokes
     both. `dev --local` calls it on exit, as it revokes its bucket
     credentials.
   - Only a developer database qualifies: the session's own database, class
     `development`, named after the session app. Any other database is
     refused, so this never becomes a way to read production credentials.
   - The routes use the same authentication, MFA and verified-email
     middleware and the same deploy-write scopes as `PUT /v1/dev/sessions`.
     The caller must be able to manage that session.
   - A login expires at the earlier of the session's lease end and
     `api.DevPostgresLocalLoginMaxTTL` (12 hours). A session holds at most
     `api.DevPostgresLocalLoginsPerSession` (4) open logins; a fifth request
     is refused with both numbers and a docs link. Issuing a login does not
     renew the session lease (a read of the session never does); the
     login ends with the lease, which `gregale dev --postgres` renews.
   - Passwords and URLs are never stored or logged. The new table
     `managed_postgres_local_logins` keeps the account, database, session
     app, workspace, the provider identity keys, access, actor, `expires_at`
     and `revoked_at`, with CHECKs. A reaper in apid revokes expired logins
     through `RevokeCredentials`, and destroying a session revokes its
     logins first.
   - Each issue and revoke is written to the audit log (`InsertAuditLog`)
     with the actor, database ID and expiry, never the URL.
   - A login is unbounded by connection reservations (`ConnectionLimit` 0),
     as developer bindings are.
3. **`dev --local` prefers the local login.** With a session database,
   `dev --local` (single app or Compose) asks for a local login first. If apid
   does not know the route (404 or 405), it falls back to today's app-task
   read, which still needs a deployed session app.

## Alternatives considered

- **Open the app secret through secretd, as `gregale env exec` does.** It
  needs the operator's `faas_env_exec_enabled`, a current authenticator code
  on every run, and it refuses production scopes, which is where a session
  app's binding lives. Relaxing that policy for developer apps would weaken
  a control built for real environments.
- **Deploy a helper image as the session app**, only so the app-task read
  works. It ships in one CLI change, but a placeholder app appears in the
  account and every read still starts a task VM.
- **Deploy the project's first build service as the session app.** It
  builds and runs that service remotely, where it may fail without its
  siblings, which is not what a local run asked for.

## Consequences

- A Compose project gets a developer session from its own directory, and
  `dev --local` uses its database and buckets without anything being
  deployed.
- A single-app `dev --local` no longer starts a task VM to read the URL
  once apid serves local logins.
- Release order: the migration (expand only), then apid, then a CLI that
  sends the request. An older apid makes the CLI fall back, and an older CLI
  never calls the routes.
- A crashed `dev --local` leaves its logins until they expire (at most 12
  hours, or the session lease); the reaper drops them.

## Slices

1. `pkg/managedpostgres`: local logins (issue, revoke, reap) on the existing
   provider, the store and its migration, with the limits in
   `pkg/api/limits.go`.
2. apid: the two routes, the reaper, revoke-on-destroy, audit entries,
   OpenAPI and SDK.
3. CLI: data-only sessions in a Compose directory, `dev --local` using local
   logins with the fallback, docs, and a journey in `tests/journeys`.
