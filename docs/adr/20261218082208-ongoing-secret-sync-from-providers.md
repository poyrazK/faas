# ADR-20261218082208: Ongoing secret sync from Doppler and 1Password

- Status: Accepted (owner decisions 2026-12-18; §8 limits taken as proposed when the owner said to start building)
- Date: 2026-12-18
- Related: ADR-20261206204353 (import secrets from other secret managers),
  ADR-20261128195037 (one variable model), ADR-1139 (project environment
  secrets), ADR-20261130214124 (secret groups), ADR-20261205144951 (secret
  rotation hygiene), ADR-20261207230000 (platform events on the bus)

## Context

`gregale env import` (ADR-20261206204353) copies a Doppler config or a
1Password item into Gregale once. It runs the provider CLI on the user's
machine, so Gregale never holds a provider credential. That ADR left ongoing
sync as a separate decision: after an import, a value changed in Doppler stays
stale in Gregale until someone imports again with `--overwrite`, and a key
removed in Doppler is never removed from Gregale.

Teams that keep Doppler or 1Password as the system of record want Gregale to
follow it without a laptop or a CI job in the loop. Without a sync, the two
copies drift, and the stale copy becomes the one that runs.

## Decision

### 1. Gregale pulls on the server with a narrow provider token (owner decision)

A sync is a stored object owned by the target's owner (account or org). It
holds one provider token, sealed at rest the way issue-tracker and Slack
tokens are (`token_sealed`, never returned by any API, never logged). apid
pulls the source on a schedule and writes changes through the existing
sealed write paths. This is the one difference from one-shot import: Gregale
now stores a third-party credential. The ADR keeps that credential as narrow
as each provider allows:

| Provider | Source | Token | Read |
| --- | --- | --- | --- |
| Doppler | `doppler:<project>/<config>` | a Doppler **service token** (`dp.st.`), bound to that one config; the docs and CLI ask for read access | `GET https://api.doppler.com/v3/configs/config/secrets/download?format=json` |
| 1Password | `op://<vault>/<item>` | a 1Password **service account** token limited to read on the named vault | the 1Password Go SDK (service-account auth), item fields as in import |

Pairs are read exactly as `env import` reads them (Doppler's own
`DOPPLER_*` keys skipped; 1Password fields with a label and a value, notes
skipped), through the same pure parsers and their recorded-output tests.

Creating a sync checks the token before saving it: one read must succeed,
and a Doppler personal (`dp.pt.`) or CLI (`dp.ct.`) token, which reaches
every project its user can, is refused with a hint to make a service token.
Doppler does not report whether a service token was made with read or
read/write access, so the sync cannot refuse a read/write one. It only ever
calls the download endpoint, and the docs ask for read access. Only the two fixed provider hosts are ever
called. There is no customer-supplied URL, so no 1Password Connect server in
v1 and no SSRF surface. Calls go through apid's existing outbound client
(timeouts, response cap 8 MiB, no redirects off-host).

AWS Secrets Manager and Vault stay import-only in v1. Each needs either
cross-account IAM trust or a customer-hosted address, which is a separate
decision.

### 2. Schedule, plus a Doppler webhook

Each sync runs every `SecretSyncInterval` (default 5 minutes, hot config
per §8), on a background loop that takes a row lease, so on a multi-apid
control plane each sync runs on one instance at a time. Loops start
staggered (`pkg/apid/background`).

Doppler can call a webhook when a config changes. Creating a Doppler sync
returns a per-sync webhook URL and signing secret. The request must carry a
valid `X-Doppler-Signature` HMAC, and a valid request only marks the sync
due. The body is never trusted for values: the next loop tick reads the
source through the API like any scheduled run. 1Password has no change
webhook for service accounts, so a 1Password sync follows the schedule only.
`gregale env sync run <id>` marks a sync due by hand.

A pull compares a keyed digest of the source pairs with the last applied
digest and writes nothing when they match. A pull that changes nothing writes
no secret version, no event and no audit row.

### 3. The source is mirrored, including removals (owner decision)

A sync owns the keys it writes. Ownership is recorded per key
(`secret_sync_keys(sync_id, key)`). On each pull, for the keys in scope
(after `--only` and `--prefix`, as in import):

- a key new in the source is created;
- a key whose value changed is updated, and the previous value stays in
  version history (actor `sync:<id>`), so `rotate --undo` and `env version
  purge` behave as for any other change;
- a key the sync owns that is gone from the source is removed from the
  target. Its history is kept and purgeable as usual.

Only keys in `secret_sync_keys` are ever removed. A key the sync did not
create is never touched by removal.

Guard against a bad read: a pull that would remove every owned key, or more
than half of them when the sync owns more than 4, is not applied. The sync
goes to `paused_large_removal` and names the count. `gregale env sync run
<id> --confirm-removals` applies it once. A provider error, an empty or
unparsable response, or a parse that drops keys never counts as removal; it
fails the run (§6).

### 4. Source wins: synced keys can't be edited in Gregale (owner decision)

A key in `secret_sync_keys` belongs to the provider. `env set`, `env unset`,
`env push`, `env import`, `rotate`, `environment env set|unset` and
`secret-group set|unset` refuse it with `409 secret_key_synced`. The problem
detail names the sync, its source, and two ways out: change the value in the
provider, or detach the key (`gregale env sync detach <id> --key K`). This
stops the sync from managing that key, and it becomes an ordinary Gregale
secret. Deleting a sync detaches every key; values stay.

Read paths are unchanged. `env list` marks a synced key `synced from
doppler:shop/prd`, and the JSON carries `synced_by`.

Creating a sync over a target that already has some of the source's keys
does not take them silently. Like import, an existing key is skipped and
named, unless the sync is created with `--adopt`. Adopting replaces the value
(history kept) and takes ownership, and `--dry-run` shows the plan first.

### 5. Changes apply on the next cold wake (owner decision)

A changed value takes effect the way `env set` without `--restart` does.
Running instances keep their environment and the next boot reads the new
value. A sync can opt in with `--restart-on-change`. A run that changed at
least one value then requests the same **scoped** fresh restart as `env set
--restart` (only the target scope's workloads; a parked app or scope needs
none). Project-environment and group targets restart each attached app's
matching scope, as their own `--restart` does.

### 6. Failures and visibility

Sync status is one of `active`, `failing`, `paused_large_removal` and
`disabled`, with the last run time, the last success time, the last error
code (`provider_auth_failed`, `provider_not_found`, `provider_rate_limited`,
`provider_unavailable`, `source_invalid`, `target_limit`) and the keys
changed in the last run, names only. A failing run writes nothing and
retries with backoff, capped at 1 hour. After 24 hours failing, the owner gets
one notice through the secret-rotation-hygiene mail path
(ADR-20261205144951). A sync whose token was revoked (`401` repeatedly) goes
to `disabled` until a new token is set.

Each applied run emits `secret.sync.applied` on the platform bus
(ADR-20261207230000) with the sync id, target and changed key names. A failed
run emits `secret.sync.failed` with the error code. Neither carries values.
Both are written to the account audit log.

The plan checks in import §5 run before every applied run: value size, and
target key count, where creates minus removals must fit. A run over the limit
fails with `target_limit` and writes nothing.

### 7. Surface

CLI (`gregale env sync …`; target flags as `env import`):

```
env sync create <source> [--app A [--scope S] | --project-env P/E | --secret-group G] \
    [--only K,...] [--prefix P] [--adopt] [--restart-on-change] [--dry-run]   # token read from stdin
env sync list | get <id> | run <id> [--confirm-removals]
env sync set-token <id>      # stdin
env sync detach <id> --key K
env sync delete <id>
```

API under `/v1/secret-syncs` with the same shape, plus `POST
/v1/secret-syncs/{id}/webhook` (Doppler, signature-checked, unauthenticated
otherwise). MCP tools mirror list/get/run; create and set-token stay CLI and
API only, so a token is never pasted into an agent transcript.

### 8. Limits and plans

New entries in `pkg/api/limits.go`, never inline:

- `SecretSyncCountMax` per owner: Free 0 · Hobby 2 · Pro 10 · Scale 50.
- `SecretSyncMinInterval`: 5 minutes on every plan. The interval is hot
  config (apid settings) between that floor and 1 hour, so operators can slow
  syncs during a provider incident without a release.

Behind capability `secret_sync` (preview, off), then beta on Hobby/Pro/Scale
after the journey in §9.

### 9. Ownership, storage, release order

- apid stays the only writer of secret rows. The sync loop and webhook live
  in a new `pkg/apid/secretsync` package (ADR-982). No other component
  changes.
- Tables (expand-only migrations, `SET LOCAL lock_timeout`):
  `secret_syncs` (provider CHECK, status CHECK, target kind CHECK with one
  target column set, `token_sealed`, `webhook_secret_sealed`, interval,
  lease, last-run fields, applied digest) and `secret_sync_keys`.
- Release N-1 apid ignores the new tables, but would not refuse writes to
  synced keys. The capability stays off until every apid runs the release
  that enforces §4.
- Journey `TestSecretSync` (`tests/journeys`) uses a Doppler test project
  owned by Gregale. The journey runner gets one read-access service token as a
  CI secret, which is a change from the import ADR (the runner held no
  provider accounts). It covers create → change in Doppler → value updated →
  remove in Doppler → key removed → `env set` refused → detach.

## Consequences

- Gregale stores third-party credentials for secrets, not only for issue
  trackers. They are as narrow as the providers allow (one Doppler config,
  read access asked for; one 1Password vault, read), sealed, never returned, and
  revocable at the provider.
- The provider is the source of truth for synced keys. A Gregale-side
  emergency change needs a detach first, which is deliberate and audited.
- A provider outage or a revoked token leaves the last good values in place.
  It never empties a target.
- Control-plane egress gains two fixed hosts (`api.doppler.com`, 1Password's
  service-account endpoints).

## Alternatives considered

- **Provider pushes values to Gregale.** Doppler's native integrations push,
  but 1Password service accounts can't. Pushed bodies would have to be
  trusted for values, so this was rejected in favor of pull plus a
  signature-checked "go read now" hook.
- **The user's CI runs `env import --sync`.** No stored credential, but not
  continuous and not something every team has. Rejected (owner).
- **Keep removed keys and warn.** Leaves credentials the source revoked
  running in Gregale. Rejected (owner).
- **Allow edits in Gregale and overwrite on the next sync.** The edit
  silently reverts within minutes. Rejected for an explicit refusal plus
  detach (owner).

## Amendment 1 (2026-12-21): how the 1Password read is built

The 1Password Go SDK (v0.5.0, `pkg/secretsync/opsdk`) runs 1Password's
WebAssembly core under wazero and makes its own HTTPS calls, so §1's "through
apid's outbound client" holds for Doppler only. For 1Password:

- The SDK allows only 1Password's own hosts (`*.1password.com`, `.ca`,
  `.eu`, and 1Password's internal test domains), fixed in the SDK; the source
  names a vault and item, never an address. There is still no
  customer-supplied URL and no Connect server.
- Each read is bounded by the same 30 s timeout through its context. The
  SDK's response size can't be capped from outside; the item it returns is
  capped at import's 8 MiB before parsing.
- Every read checks that the service account sees exactly one vault, the
  one named, and refuses the token otherwise (`provider_auth_failed`), so a
  sync never holds more than it reads — the 1Password form of refusing
  Doppler personal tokens.
- The SDK sits in its own package so only apid links the core (about 13 MB);
  `pkg/secretsync` and its tests see a small interface and a fake.

## Amendment 2 (2026-12-22): MCP tools act for the connection's owner

`gregale_list_secret_syncs`, `gregale_get_secret_sync` and
`gregale_run_secret_sync` call the organization routes when the connection
acts in an organization (an OAuth grant for one, or an API key bound to one),
and the personal routes otherwise. They take no organization argument: a
connection reaches only the owner it was approved for, and the tools stay
limited to syncs of the app they name.

Running a sync needs `secrets:write`, which hosted agent keys and OAuth
connections are never given. They can read syncs; `gregale_run_secret_sync` is
listed only by a local `gregale mcp serve --allow-writes`. Creating a sync,
setting its token and confirming a large removal stay out of MCP.
