# ADR-20261205144951: Secret rotation hygiene

- Status: Accepted (owner decisions 2026-12-05)
- Date: 2026-12-05
- Amends: ADR-20261128195037 (one variable model: listings gain the value's
  age), ADR-20261130214124 (secret groups: values carry a rotation policy)
- Related: ADR-020 (customer secrets), ADR-089 (per-secret rotation and
  reseal), ADR-1139 (project environment secrets), ADR-20261019120021
  (envelope reseal and key retirement)

## Context

A customer cannot tell how old a sealed value is. `gregale secrets audit
--older-than 90d` exists, but it reads `app_secrets.updated_at`, which moves
when the same value is set again and covers only app secrets: secret-group
values and project environment secrets are not scanned. Nothing reminds
anyone that a key is due, so a credential that should be rotated every 90
days is rotated when someone remembers.

Re-sealing a value under a new platform key (ADR-089, ADR-20261019120021)
rewrites `ciphertext` and `kid` but not the value, so it must not count as a
rotation either.

## Decision

### 1. A value's age is when its value last changed

`app_secrets`, `secret_group_values` and `project_environment_secrets` gain
`value_changed_at timestamptz`. A `BEFORE INSERT OR UPDATE` trigger
owns it, so every writer (apid, secretd, the clone worker, the PR-preview
sync, the rekey job) keeps it right without knowing about it:

- insert: `now()`;
- update: `now()` when `value_hash` differs from the old row's; otherwise the
  old value. A row whose `value_hash` is NULL on either side (app secrets
  sealed before ADR-117 PR-C) counts a change when `ciphertext` changes and
  `kid` does not, so a reseal under a new key is never a rotation.

The migration adds the column nullable and installs the trigger. It does
not backfill: an `UPDATE` of every row would fire the triggers that advance
each app's runtime generation and refuse changes to secrets pinned by a
release. Readers use `COALESCE(value_changed_at, updated_at)`, the best
estimate for a value last written before this release. Release N-1 writers
keep working because the trigger fills the column, and because it only
changes the column when the value changes, the existing update triggers see
no new difference.

Managed credentials (managed Postgres bindings, object storage credentials,
`managed_credential_ref`) are rotated by the platform. They carry the column
but are left out of policies, reports and reminders.

Every listing that returns these rows (app secrets, scoped secrets, the
account secrets page, secret-group values, project environment secrets) adds
`value_changed_at` (`omitempty`). The CLI shows it as an age: `rotated 12d
ago`.

### 2. A rotation policy is set per key, with an account default

A policy says "rotate this key every N days". It is set on:

- an app secret (app, scope, key);
- a secret-group value (group, key);
- a project environment secret (project, environment, key);
- the owner (personal account or organization) as a default for every
  sealed key without its own policy.

A key's own policy wins over the default; without either the key has no
policy. Policies are off unless set. N is whole days in
`[SecretRotationEveryMinDays, SecretRotationEveryMaxDays]` = [1, 3650]; a
policy row per owner is capped by `SecretRotationPolicyCountMax` (5,000),
both in `pkg/api/limits.go`.

Policies live in one table, `secret_rotation_policies`, keyed by owner,
target kind (`app`, `group`, `project_environment`, `default`), target id,
scope or environment, and key. A policy outlives `env unset` and a re-set of
the value, so setting the key again keeps its schedule; `rotation clear`
removes it. Deleting the app, group or project removes its policies.

Policies use the secret groups' owner resolution and permissions: the
personal routes act on the caller's own account, and
`/v1/orgs/{organization}/secret-rotation-policies` needs the
`manage secret groups` organization action, for keys and the default alike
(read needs project read). A policy is only a reminder, so it does not need a
stricter gate than the shared secrets it reports on.

An app key's policy is also set and cleared at
`PUT|DELETE /v1/apps/{slug}/secrets/{key}/rotation?scope=`, behind the app's
own organization check (`manage app secrets`; the app report takes `read
app`). A company app's rows stay under its creator's account, so the owner
routes found no such app for its other members; the CLI sends every app key
without `--org` to the app route, which is what `env set --rotate-every`
uses. Deleting an environment also removes the policies of its keys and of
its project's app keys in that scope.

CLI:

```
gregale secrets rotation set KEY --every 90d --app api [--scope staging]
gregale secrets rotation set KEY --every 90d --group stripe-live
gregale secrets rotation set KEY --every 90d --project shop --env production
gregale secrets rotation set --default --every 180d
gregale secrets rotation clear ...      # same target flags
gregale secrets rotation list           # every policy of the owner
```

`env set` and `secret-group set` take `--rotate-every 90d` to set the
keys' policy in the same command. `environment env set` does not: it names a
project by slug without its owner, so an organization project's policy is
set with `secrets rotation set KEY --project P --env E --org O`.

### 3. Overdue and due soon

A key with a policy is due at `value_changed_at + N days`. It is **overdue**
after that and **due soon** within `SecretRotationDueSoonDays` (7) of it.

`GET /v1/secrets/rotation` returns every key with a policy, owner-wide:
kind, target (app and scope, group, project and environment), key,
`value_changed_at`, policy days, policy source (`key` or `default`), `due_at`
and status (`ok`, `due_soon`, `overdue`), filterable by status. Never a value
or value hash.

`gregale secrets audit` without `--older-than` reports from it and
`--fail-on-stale` exits non-zero when a key is overdue (for CI). With
`--older-than` it keeps today's meaning (app secrets), now on
`value_changed_at`.

`env list` and `secret-group get` end with a line naming their overdue and
due-soon keys. `environment env list` does not (no owner, as above); `secrets
audit` covers project environment keys.

### 4. Deploys warn and never block

`deploy` and `release` print one line when the app being deployed reads an
overdue key (its own secrets, its linked groups, its project environment's
secrets): `2 secrets are overdue for rotation: STRIPE_KEY (group
stripe-live, 34 days over), DB_PASSWORD. See gregale secrets audit.` (at
most 5 named). The CLI reads it after a successful deploy from
`GET /v1/apps/{slug}/secrets/rotation?scope=`, which narrows the owner's
report to the keys that app reads in that scope; deploys have many server
paths, and one read-only endpoint keeps the deploy path itself unchanged.
The narrowing ignores a release's explicit secret selection, so it may name a
project key the release does not inherit; it only warns. Any error prints
nothing. A deploy is never refused.

### 5. A weekly digest email

On Mondays, an owner with at least one overdue or due-soon key gets one
email listing them (at most `SecretRotationDigestItemsMax` = 20, then a
count and the `secrets audit` command). A personal account's email goes to
the account; an organization's to its owners. At most one per owner per
ISO week; an owner with nothing due gets nothing. It is a platform mail
outbox kind, `secret_rotation_due`, built like `quota_warning`, behind the
hot runtime flag `secret_rotation_digest_enabled` (default off until
verified on production).

As built (slice 4): like every platform mail kind, the template also has its
own unit gate, `FAAS_INTERNAL_MAIL_SECRET_ROTATION_DUE_OUTBOX_ENABLED`, on
apid and maild; the runtime flag turns the sweep on, the unit gate lets it
queue mail. apid sweeps hourly from Monday 00:00 UTC, so a digest missed on
Monday (apid down, flag turned on mid-week) goes out later that week, still
at most once: `secret_rotation_digest_notices` records each owner, recipient
and ISO week in the transaction that queues the email. "An organization's
owners" are its members with the owner role, not removed. The digest is
modeled on `managed_postgres_awake` (one sealed snapshot per email), not
`quota_warning`.

## Consequences

- Age means "value changed", so re-entering the same value or a platform
  reseal does not reset a schedule.
- A value last written before this release reports `updated_at`, which may
  be younger than the value; reports can only under-count those keys until
  they are next set.
- No enforcement: a team that wants a gate runs `secrets audit
  --fail-on-stale` in CI.

## Slices

1. `value_changed_at` (migration + trigger), listings, CLI ages, `secrets
   audit --older-than` on it across all three kinds.
2. Policies: table, API, `secrets rotation set|clear|list`,
   `--rotate-every`, overdue markers in listings.
3. `GET /v1/secrets/rotation`, `secrets audit` policy mode, deploy warning.
4. Digest email (`secret_rotation_due`), flag, production verification.

Each slice has unit tests; the journey `TestSecretRotation` (set a policy,
see the age and status, audit) lands with slice 3.

## Amendment 1 (2026-12-10): the digest goes through the platform mailer

§5 queued the weekly digest in the internal mail producer outbox, which only
maild delivers. Production sends Gregale's own mail through the platform
mailer (`FAAS_MAIL_TRANSPORT=resend`) and runs no maild, so a digest queued
there would never be delivered, and with the outbox gate off nothing was
queued at all.

When the outbox is off apid now mails the digest itself: it claims the
owner, recipient and week in `secret_rotation_digest_notices`, sends through
the platform mailer with a stable idempotency key, and deletes the claim if
the send fails so the next hourly pass retries it. The claim keeps the
once-per-week guarantee across passes and across apid replicas. The same
accounts are skipped as before (not active, past due or suspended, or being
deleted). With `FAAS_INTERNAL_MAIL_SECRET_ROTATION_DUE_OUTBOX_ENABLED=1` the
outbox path is unchanged. The `secret_rotation_digest_enabled` runtime flag
still turns the sweep on and off.
