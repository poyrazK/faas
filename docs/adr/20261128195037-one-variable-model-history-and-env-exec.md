# ADR-20261128195037: One variable model, sealed version history, and `env exec`

- Status: Accepted (owner decisions 2026-11-28)
- Date: 2026-11-28
- Amends: ADR-020 (customer secrets: key shape), ADR-045 (mutable app env),
  ADR-1136 (project environment config), ADR-1139 (project environment
  secrets), ADR-1451 (config history and guard: secrets become restorable)
- Related: ADR-089 (rotation), ADR-339 (runtime secret revocation),
  ADR-20261019120021 (envelope rotation and key retirement),
  ADR-20261110210000 (customer secrets open only on the control plane),
  PR #8225 (`env push` seals scanner hits instead of dropping them)

## Context

An app's configuration lives in two stores that the CLI presents under one
command, `gregale env`:

| | sealed secrets (`app_secrets`) | plain variables (`app_envs`) |
|---|---|---|
| written by | `env set`, `env push`, `env rotate` | `env set --plain` only |
| key shape | `^[A-Z][A-Z0-9_]*$` | `^[A-Za-z][A-Za-z0-9_]*$` |
| readable | never | yes |
| history | revision records the value hash; rollback cannot restore | revision records the value; rollback restores |

At project scope there are two more: `environment config set` (a whole JSON
document, replaced on every write, plain, refuses secret-shaped names, outside
config history and the guard) and `environment secrets set` (sealed).

The result, seen in support and agent evals:

1. `docs/env.md` presents `env push` as the tool for non-secret settings such
   as `LOG_LEVEL`, but push seals everything, so those values can never be read
   back or diffed.
2. A mixed-case key (`DOTNET_gcServer`, `next_public_x`) works with `--plain`
   and fails with the default `env set` and with `env push`.
3. The same key can exist in both stores; the sealed one silently wins.
4. `env rollback` restores variables but only lists the secrets that differ.
   The config guard keeps replaced ciphertext (`app_config_guard_secrets`) only
   while it is open, so a bad rotation found an hour later cannot be undone.
5. Sealed values are write-only. A developer who wants to run the app locally
   against the `development` environment must keep a separate copy of every
   value; `env pull` writes empty `KEY=` lines.

## Decision

### 1. One variable model

Every configuration value is a **variable** with a kind: `sealed` or `plain`.

1. **Default sealed.** `env set`, `env push`, `environment env set` and
   `environment env push` seal unless `--plain` is given. `--plain` is the only
   way to write a readable value. (Owner decision: sealed unless `--plain`.)
2. **One key shape** for both kinds: `^[A-Za-z][A-Za-z0-9_]*$`, ≤ 128 bytes.
   `api.SecretKeyPattern` and every database CHECK that pins the uppercase form
   (`app_secrets`, `project_environment_secrets`, `app_config_guard_secrets`,
   `app_environment_secret_refs`, `app_secret_revocations`, and the three SQL
   function that filters workload variables) move to the mixed-case form.
   Existing keys are unaffected; nothing is renamed. (Owner decision: mixed
   case for both.) One exception: a project environment configuration
   document keeps ADR-1136's uppercase rule for which keys become variables,
   because lowercase keys such as `region` already mean "document only" in
   existing documents; widening it would start delivering them to every
   service.
3. **One kind per key per scope.** Writing a key in the other kind replaces it.
   The API refuses an implicit change with `409 env_key_kind_conflict` unless
   the request has `?replace_kind=true`; then the new value is saved (its own
   config revision, guard and history as any write) and the other kind's row
   is removed right after, as its own revision. If that removal fails the
   request answers 503 naming the command that removes it; until then the key
   is in both stores, which is today's behaviour (the sealed value wins). The
   CLI retries with `replace_kind` and says `LOG_LEVEL was sealed; it is now
   plain` on stderr. Keys bound to managed resources (Postgres, object
   storage) are not a conflict here; they keep their own rules. A migration
   resolves existing duplicates by keeping the sealed row (today's effective
   value) and deleting the shadowed plain one. No instance's environment
   changes, but each changed scope gets a config revision without the deleted
   keys (amendment, review round 5). `env unset --plain` removes plain keys.
   Since keys may be lower-case, `env unset` reads a leading all-lower-case
   slug followed by more words as the app.
4. **`--plain` refuses credentials.** With `--plain`, a value the secret
   scanner matches is refused for that key with a hint to drop `--plain`.
   Without `--plain` scanner hits are only notes, because the value is sealed
   (PR #8225).
5. **One listing.** `env list` shows both kinds: the sealed keys with their
   delivery status, then the plain keys with their values. `--json` keeps
   every existing field and adds `plain_variables` (the plain rows), when no
   sealed-only filter (`--class`, `--delivery-status`, `--older-than`) is
   given. A source column (app, project environment, binding) is left for
   later.
6. **Project environments use the same verbs.** `gregale environment env
   set|push|unset|list <project> <environment>` write key by key, sealed by
   default, `--plain` into the configuration document. `environment config set`
   keeps its whole-document form for JSON-only keys. Project configuration
   changes are recorded in the project environment's config versions and listed
   by `environment env history`.

   **Amendment (slice 3c, 2026-11-29):** as built, a plain write reads the
   document and writes it back with `expected_version`, a new optional field
   of `PUT …/config`; the server checks it under the row lock it already takes
   and answers `409 project_environment_config_changed` when another version
   was stored since, and the CLI re-reads and retries (3 attempts). Plain keys
   follow ADR-1136 (upper case) and the document's existing refusal of
   secret-shaped names. Switching a key's kind is done by the CLI: it writes
   the new kind, then removes the other. `environment env history` lists
   the stored config versions newest first (`GET
   .../environments/{environment}/config/versions?limit=N`, 1–100, default
   20), each with the keys it added, changed or removed against the version
   before it (2026-12-03).

### 2. Sealed version history

1. **Table `app_secret_versions`** (and `project_environment_secret_versions`):
   `(account_id, app_id | project_id+environment_slug, scope, key, version,
   ciphertext, kid, value_hash, secret_class, replaced_at, replaced_revision)`.
   Each set, rotate, unset, kind change or guard restore that replaces or
   removes a sealed value writes the outgoing ciphertext here in the same
   transaction. No plaintext is ever opened to do this.
2. **Retention:** the last 10 previous versions of each key, and none older
   than 30 days, whichever limit is hit first. A sweeper in apid's maintenance
   loop deletes expired rows hourly. (Owner decision: 10 versions / 30 days.)
3. **Rollback restores secrets.** `env rollback <revision>` looks up, for every
   sealed key that differs, the version whose `value_hash` matches the target
   revision and writes that ciphertext back, re-creating a removed key. Keys
   whose version has expired, and keys added after the revision, are listed as
   today with a command to fix them (removing a key stays manual because
   platform-managed keys cannot be removed). Restored values go through
   the normal delivery fence, snapshot invalidation and the guard.
4. **`env rotate --undo KEY`** restores the newest retained version of one key.
5. **Purging is explicit.** Every `env unset` is a runtime revocation
   (ADR-339), so revocation alone does not purge: an accidental unset must stay
   undoable. `env unset --purge-history` (`DELETE …?purge_history=true`)
   deletes every retained version of the key, so a leaked value cannot be
   restored and does not stay stored for 30 days. App and account removal
   delete the versions with them.
6. **Key retirement.** A re-seal (same value hash, new `kid`) is not a
   version. Retained versions under an old `kid` count as short-lived runtime
   copies in the domain migration check, like an open guard's secrets: they
   clear within 30 days, or an operator purges them before retiring the key.
7. Platform-managed credentials (rows carrying a managed Postgres or object
   storage binding) are not versioned: their source of truth is the binding
   generation.
8. The guard keeps its own `app_config_guard_secrets`.

   **Amendment (2026-11-29, owner decision):** slice 4 is dropped. Moving guard
   restore onto version history would only save a second copy of ciphertext
   that lives while a guard is open, and it would make automatic rollback
   depend on retention: a key rotated more than 10 times inside one guard
   window would lose the version the guard needs. The guard's own copy stays
   the source for guard restore; version history serves `env rollback` and
   `env rotate --undo`.

### 3. `gregale env exec`

```bash
gregale env exec --env development -- npm run dev
gregale env exec --app api --env staging -- python manage.py shell
```

1. The CLI asks apid for the effective environment of the app (or linked
   project service) in that scope, then runs the command with that environment
   merged over its own (runtime precedence: manifest, project configuration,
   app plain variables, sealed values). Values exist only in the CLI's memory
   and the child's environment; no file is written and nothing is cached.
2. **Production is refused**, by apid and again by secretd: the default
   scope, `production` (`state.IsProductionScope`), and any project environment
   with `protected = true`. `403 env_exec_production_refused`. (Owner decision:
   non-production only.)
3. **Caller:** a human session with MFA verified in the last 15 minutes and the
   `secrets:read_values` permission, which owners and admins hold and members
   get only when granted. API keys, deploy tokens, agent connections and
   support grants are refused.
4. **Route:** `POST /v1/apps/{slug}/env/exec` with `{scope}` returns
   `{variables: {KEY: value}, kinds, expires_at}` with `Cache-Control:
   no-store`. apid obtains sealed values from secretd through a new
   `OpenAppSecretsForDeveloper` RPC that re-checks scope protection against
   the database, so the open stays on the control plane
   (ADR-20261110210000). The plain values are the project environment's
   configuration (ADR-1136), the app's default-scope plain variables
   (ADR-090 D4) and the scope's own variables over them, as at runtime; a PR
   preview inherits no project configuration. Default-scope sealed values
   are production's and stay closed. Project shared secrets (ADR-1139) are not
   opened: they are a separate grant, out of scope here.
5. **Audit:** `secrets.exec_opened` with the app, scope, key names (never
   values), session and client IP; the account's security log shows it.
6. **Rate limit:** 30 opens per user per hour.

**Amendment (slice 5, 2026-11-29):** as built,

- *Caller.* The CLI holds a `gregale login` key, not a browser session, so
  "a human session with MFA in the last 15 minutes" has two forms: a browser
  session stepped up in the last 15 minutes (`requireStepUpStrict`), or the
  person's own full-access key (admin scope; not limited to an app, project,
  tenant or hosting site) with a current authenticator code in
  the `Gregale-MFA-Code` header. The code goes through the same attempt limit
  and replay guard as `/v1/account/mfa/verify`, so each code opens once. An
  account without an enrolled authenticator cannot use `env exec`.
- *Permission.* `org.read_app_secret_values`, held by owners and admins.
  Per-member grants are not built; a member is refused.
- *Response.* `{app, scope, variables, sealed_keys}`; plain values merge under
  sealed ones. No `expires_at`: nothing is cached on either side.
- *Rate limit and audit.* secretd counts opens per user in
  `secret_developer_open_audit` and refuses the 31st in an hour
  (`env_exec_rate_limited`), recording each open before returning values.
  apid emits `secrets.exec_opened`.
- *Rollout.* apid enables the route only when its developer-exec leaf
  (`apid-developer-exec.faas`) is installed, which the operator turns on with
  `faas_env_exec_enabled`; otherwise it answers `503 env_exec_unavailable`.

`env pull` keeps writing names only.

## Consequences

- One mental model: a variable is sealed unless you said `--plain`, and every
  command takes the same keys.
- A bad rotation or config push is undoable for 30 days.
- Local development against a shared development environment needs no copied
  `.env` file, and production values never leave the platform.
- Revocation and app deletion must purge version history, or leaked values
  stay stored; slice 2 ships both together.
- `env exec` adds a plaintext-returning API. It is limited to non-production
  scopes, human MFA sessions and a dedicated permission, and is audited.

## Slices

1. Key shape: `SecretKeyPattern`, CHECK constraints and SQL functions move to
   mixed case; CLI validators follow.
2. Version history: tables, writes on replace/remove, sweeper, revocation and
   app purge, envelope rotation; `env rollback` restores secrets; `env rotate
   --undo`.
3. One model: kind conflict rule and migration, `--plain` credential refusal,
   `env unset --plain`.
3b. `env push --plain`, plain variables in `env list --json`.
3c. `environment env` verbs.
4. ~~Guard restore uses version history; `app_config_guard_secrets` retired.~~
   Dropped (amendment to §2.8).
5. `env exec`: permission, route, secretd RPC, CLI, docs.

## Amendment (2026-11-29, review round 3)

- Writes that remove or restore sealed values through plain-variable routes
  take the secret-write gate (MFA, a secrets-write scope and
  `org.manage_app_secrets`): `PUT /env/{key}?replace_kind=true` over a sealed
  key, and a config rollback whose plan restores or removes sealed values.
  An env-only key gets 403 and changes nothing.
- `POST /env/batch` cannot change a key's kind: a batch that sets a sealed
  key answers 409 `env_key_kind_conflict` and writes nothing.
- A rollback to a revision that held a key in both kinds keeps the sealed
  value (what ran then) and does not re-create the plain copy.
- Re-creating removed sealed keys by rollback or undo counts against the
  plan's `SecretCountMax`.
- History limits (`SecretVersionRetentionDays`, `SecretVersionsPerKey`) and
  `EnvExecOpensPerHour` live in `pkg/api/limits.go`; a test pins the SQL
  literals to them.
- Project deploy secrets refuse a key held as a plain variable in the scope
  (409 `env_key_kind_conflict`); project env import already skips keys set
  in either kind.
- A rollback that removes a sealed value (the revision held the key plain)
  removes its PR preview copies and Data API access like any removal, and
  reports the key under `secrets_removed`.
- Deleting a project environment, or cleaning up a cloned environment's
  configuration, purges that environment's retained sealed values in the
  same transaction.

## Amendment (2026-11-29, review round 5)

- Release N-1 runtime units refuse an envelope whose key has lower-case
  letters, so apid refuses lower-case letters in new sealed keys until an
  operator turns on the hot runtime flag `mixed_case_secret_keys_enabled`,
  once every compute node runs this release. Plain variables are not gated.
  Only a write that creates a key is refused (review round 6): an existing
  lower-case key can still be rotated, undone or removed with the flag off,
  so turning it back off never locks customers out of the cleanup.
- The duplicate-key migration writes a config revision (source `env.batch`,
  actor `migration:one-kind-per-key`) for each scope it changes, so the
  latest revision matches the live configuration and guarded writes keep
  working.
- A rollback to a revision that held a key in both kinds never revokes the
  key's current sealed value for the old plain one: it restores the old
  sealed value when retained, or keeps the current one and reports the old
  one as not restored. Only a key with no sealed value now and none
  retained gets its plain value back (review round 6).
- `env unset <word> KEY...` without `--app` in a checkout linked to an app
  reads the leading word as the app only when it names the linked app.

## Amendment (2026-12-07, history-only purge)

- §2.5 offered only `env unset --purge-history`, which deletes the key
  itself, so destroying a leaked value meant removing the key the app still
  reads (a cold wake that references it then fails closed). A purge now
  stands alone: `DELETE /v1/apps/{slug}/secrets/{key}/versions?scope=`
  (`gregale env version purge KEY...`) and `DELETE …/secret-groups/{name}/values/{key}/versions`
  (`gregale secret-group version purge NAME KEY...`, personal and
  organization groups, ADR-20261130214124) delete every retained earlier
  value and keep the current one. The leak path is: rotate, then purge.
- It changes no configuration: no config revision, no guard, no delivery
  fence, no environment approval. It needs the same scope and organization
  action as other secret writes (`secrets:write`, `manage_app_secrets` /
  `manage_secret_groups`), is audited as `secret.history_purged` /
  `secret_group.history_purged` with the count, and answers the count
  destroyed (zero when nothing was retained). The CLI asks for confirmation
  unless `--yes`.
- The app purge resolves `production` to the scope serving it, as the other
  secret writes do, so it reaches the values they retained.
- Project environment shared secrets keep only the whole-environment purge
  (deleting or cleaning the environment); a per-key purge there is not built.
  When the app's project environment also shares the key, the response names
  it (`project_environment`) and the CLI warns that those values stay.
- `env rotate --undo KEY --restart` now restarts the app fresh after the
  restore; it used to accept `--restart` and ignore it. A restart reaches only
  production, so `--restart` with another environment is refused.

## Amendment (2026-12-08, environment-scoped restarts and revision scope)

- `--restart` after a secret write (`env set`, `env unset`, `env rotate`,
  `env rotate --undo`, `env import`, interactive `env set`) restarts only the
  deployment serving the scope written: the CLI sends
  `POST /v1/apps/{slug}/restart?fresh=true&scope=<env>`, apid resolves the
  scope as the write did (`production` → the scope serving it) and queues
  schedd's scoped runtime-config refresh (`{"scope":…}`), so a staging change
  leaves production running. Before, every live deployment restarted. The
  default lane, and any scope schedd does not select as a project
  environment, still refresh every live deployment.
- A scoped restart stamps and invalidates only its scope's snapshots
  (`InvalidateAppSnapshotsInScope`); production keeps its snapshots when
  staging restarts. MCP env operations with restart pass their scope too.
- When nothing of the named environment is running, apid queues nothing and
  answers `200 AppRestartNotRunningResponse {"not_running":true}` (the 202
  `AppRestartResponse` keeps its required `wake_id`); the CLI reports it as
  it reports a parked app (the next wake boots with the change). A scoped
  refresh with nothing resident did no work, so a `--wait` caller waited for
  a wake id no instance would carry. The check reads live instances only.
- apid still takes the app-wide restart claim (active → evicted_cold) for
  single-flight. If the scope's last instance stops between that check and
  schedd's refresh, schedd's early "nothing resident in scope" return now
  sets the app back to active when any other instance is still resident;
  before, the app stayed parked and the reaper would stop production.
- The 2026-12-07 refusal of `env rotate --undo --restart` outside production
  is lifted: the restart now reaches that environment.
- Config revision routes (revision list and get, guard, rollback, batch
  apply and receipts, `secrets/{key}/undo`) resolve `production` to the
  scope serving it, as the writes that record those revisions do. On an app
  served from the legacy default lane, `env rotate --undo KEY --env production`
  found no revision. `env exec` keeps the requested name: it reads the
  project environment by that name. History follows the serving lane: after
  an app moves from the default lane to a `production` deployment, revisions
  recorded under `default` are read with `--env default`, not merged into
  `production`, because those values no longer serve production and a
  restore there would change nothing production reads.

## Amendment (2026-12-15, per-key purge of project environment secrets)

- The 2026-12-07 amendment left project environment shared secrets with only
  the whole-environment purge. A shared key now purges on its own:
  `DELETE /v1/projects/{slug}/environments/{environment}/secrets/{key}/versions`
  (`gregale environment env version purge PROJECT ENV KEY...`) deletes every
  retained earlier value of the key in `project_environment_secret_versions`
  and keeps the current value. A key already unset still purges: its retained
  values outlive it.
- Like the app and group purges it changes no configuration (no revision,
  guard, approval or restart), needs `secrets:write` and the organization
  action `manage_project_secrets`, is audited as
  `project.secret.history_purged` with the count, and answers
  `SecretHistoryPurgeResponse` with `project` and `environment` set. The CLI
  asks for confirmation unless `--yes`.
- The app purge's `project_environment` warning now names this command
  instead of saying no purge exists.
