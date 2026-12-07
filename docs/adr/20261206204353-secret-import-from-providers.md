# ADR-20261206204353: Import secrets from other secret managers

- Status: Accepted (owner decisions 2026-12-06)
- Date: 2026-12-06
- Related: ADR-020 (customer secrets), ADR-1139 (project environment
  secrets), ADR-20261128195037 (one variable model), ADR-20261130214124
  (secret groups), ADR-20261205144951 (secret rotation hygiene)

## Context

A team moving to Gregale keeps its secrets in Doppler, 1Password, AWS
Secrets Manager or HashiCorp Vault. Today it copies them by hand, or exports
a `.env` file to disk and runs `gregale env push`. The file is a plaintext
copy of every credential, left in a working directory, and the copy goes
stale as soon as the source changes. This is the step most likely to stop a
migration, and the step most likely to leak a credential.

Every Gregale target already has a sealed write path: app secrets
(`env set`/`env push`), project environment secrets (`environment env set`)
and secret groups (`secret-group set`). What is missing is reading the
source.

## Decision

### 1. The CLI reads the source with the user's own login

`gregale env import <source>` runs the provider's own CLI on the user's
machine (`doppler`, `op`, `aws`, `vault`) with the login or token the user
already has, reads its JSON output into memory and writes each pair through
the existing sealed write path. Gregale never receives, stores or forwards a
provider credential, and no server code calls a third-party API. Provider
access policy, MFA and audit stay where the customer set them.

The provider CLI inherits the user's terminal for stdin and stderr, so an
interactive sign-in (1Password biometric unlock, `aws sso login` prompts)
works. Its stdout is read into memory, capped at 8 MiB, and never echoed.
No plaintext file is written.

Missing CLI: the command names the binary, how to install it, and the docs
page. Nothing is written.

### 2. Sources

One positional argument names the source, in the provider's own address
style where it has one:

| Source | Runs | Pairs |
| --- | --- | --- |
| `doppler:<project>/<config>`, or `doppler:` for the directory's `doppler setup` | `doppler secrets download --no-file --format json [--project P --config C]` | every key except Doppler's own `DOPPLER_PROJECT`, `DOPPLER_CONFIG`, `DOPPLER_ENVIRONMENT` |
| `op://<vault>/<item>` | `op item get <item> --vault <vault> --format json` | each field with a label and a value; the notes field is skipped |
| `aws-sm:<secret-id-or-arn>` | `aws secretsmanager get-secret-value --secret-id <id> --output json` | the keys of a JSON-object `SecretString`; `--key NAME` stores the whole string under one key instead, and any other secret needs it; binary secrets are refused |
| `vault:<path>` | `vault kv get -format=json <path>` | `data.data` (KV v2) or `data` (KV v1); numbers and booleans become strings; nested values are refused |

Region, profile, address and token come from each CLI's normal
configuration (`AWS_PROFILE`, `VAULT_ADDR`, `doppler setup`, …). A source
argument that starts with `-` is refused, so it can never be read as a
provider CLI flag. Arguments go to the provider CLI directly, never through a
shell.

### 3. Targets

The same three targets as the existing writes, one per command:

- `--app <slug> [--scope <scope>]` (default: the linked app and environment):
  sealed app secrets, like `env push`.
- `--project-env <project>/<environment>`: sealed project environment
  secrets, like `environment env set`; a plain copy of an imported key is
  removed, as there.
- `--secret-group <name> [--org <org>]`: values of an existing secret group,
  like `secret-group set`.

Imported values are always sealed. There is no `--plain`: a value that lives
in a secret manager is a secret.

### 4. Existing keys are skipped unless `--overwrite`

Before writing, the command lists the target's existing keys (both kinds for
apps and project environments). An imported key that already exists is
skipped and named in the receipt. `--overwrite` replaces it; the previous
value stays in the target's version history (ADR-20261128195037,
ADR-20261130214124), so `rotate --undo` restores it, and a plain key becomes
sealed with the usual kind-change notice.

### 5. Everything is checked before the first write

The command reads the whole source, then checks before writing anything:

- every key is a valid Gregale key (`--prefix` is applied first; `--skip-invalid`
  drops invalid keys instead of stopping);
- `--only KEY,...` keeps just the named keys;
- empty values are skipped with a warning, as in `env push`;
- every value to write fits the owner plan's per-secret value limit
  (`SecretValueMaxBytes`);
- the keys to create fit the target's plan limit (`SecretCountMax`,
  `ProjectSecretCountMax`, `SecretGroupKeyCountMax`). An overwritten plain key
  counts as a new sealed key, since sealing it adds one. A limit error names
  the limit, the observed count and the docs page.

A Doppler project is always named with its config: without `--config`
Doppler falls back to the directory's `doppler setup`, which may be another
environment than the one meant. `doppler:` alone uses that setup on purpose.

`--dry-run` stops here and prints which keys would be created, skipped or
overwritten, never values. A plan over the limit is still shown, with the limit
as a warning, so the keys for `--only` can be picked. A write that fails
part-way reports the keys already written, like `env push`; the plain copies
of the keys it already sealed are still removed, so no key is left as both
kinds, and nothing is restarted.

### 6. Applying

App and group imports take `--restart` with the same meaning as `env push
--restart` and `secret-group set --restart`. Otherwise values apply at the
next boot. `--json` prints a receipt: source, target, created, overwritten,
skipped (existing, invalid, empty) keys. No values.

## Consequences

- No new server surface, migration or stored credential; release N-1 apid
  serves it.
- The CLI depends on third-party CLIs' JSON shapes. Each parser is a pure
  function with table tests against recorded output; a shape change fails
  with "could not read <provider> output", never a partial write.
- One-shot copy: later changes in the source are not followed. Ongoing sync
  is a separate decision.
- No black-box journey: the journey runner holds no third-party provider
  accounts. CLI tests drive the command through a fake provider runner.
