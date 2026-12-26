# Environment variables

Reference for an app's variables: plain and sealed values, files and stdin,
shared project configuration, history and rollback, running locally, and the
config guard. Start with the [secrets guide](secrets.md), which covers where
values live and the common tasks; changes apply at the next cold wake unless
you pass `--restart`.

```bash
gregale env pull --app my-api
printf 'LOG_LEVEL=info\n' | gregale env push --app my-api --from-stdin
printf 'LOG_LEVEL=debug\n' | gregale env push --app my-api --from-stdin --restart
gregale env diff --app my-api
```

Keys begin with a letter and contain letters, digits and underscores
(`^[A-Za-z][A-Za-z0-9_]*$`). Case is kept, so mixed-case names such as
`DOTNET_gcServer` reach the app as written. Values are bounded by the plan. `gregale env pull` and `gregale env push` support
local workflows; pull never returns sealed secret values.

Files and stdin (`env push -f`, `--from-stdin`, `env set --file`,
`deploy --secrets-file`, `gregale dev`) are read the way dotenv and Docker
Compose read them: an optional `export ` prefix, `#` comment lines, and a value
wrapped in double quotes loses them and has `\n`, `\"` and `\\` unescaped,
while one in single quotes loses them and stays literal. `env push` skips a
key with an empty value (`KEY=`) with a warning before saving anything; remove
a value with `gregale env unset`. `KEY=VALUE` arguments are used as your shell passes
them.

## Sealed and plain

A key is either sealed (the default: encrypted, never shown again) or plain
(`--plain`: readable, shown by `env list` and `env diff`). Use plain for
settings such as `LOG_LEVEL`; `env set --plain` refuses a value that looks
like a credential. A key holds one kind per scope: setting it in the other
kind changes it, and the CLI says so (`LOG_LEVEL was sealed; it is now
plain`). Through the API the write answers 409 `env_key_kind_conflict` until
you repeat it with `?replace_kind=true`.

```bash
gregale env set --app my-api --plain LOG_LEVEL=info
printf 'LOG_LEVEL=info\nREGION=us\n' | gregale env push --app my-api --from-stdin --plain
gregale env unset --app my-api --plain LOG_LEVEL
```

When a key is set in more than one place, the value closest to the app wins;
the order is in [Where a key's value comes from](secrets.md#where-a-keys-value-comes-from).
Changes invalidate cached snapshots so old configuration cannot return through
restore.
A running process keeps its current environment unless `--restart` requests a
fresh cold boot.

## Preview and pull missing secret keys

```bash
gregale env pull --app my-api --env production --dry-run
gregale env pull --app my-api --env production --dry-run --json
gregale env pull --app my-api --env production -o .env.production
```

Pull reads sealed-secret **names**, never their values. `--dry-run` lists `add`
for a missing empty assignment, `preserve` for a remote key already present
locally, and `local_only` for a local key absent from the selected remote scope.
Local-only keys are kept. Preview needs read access to the app's secret metadata;
it creates neither the output file nor temporary output files.

Preview and apply use the same planner. Existing comments, assignments and
values remain byte-for-byte intact, including `export` lines and CRLF endings.
Missing keys are appended in sorted order as empty assignments, using CRLF when
the original uses it. A pull with no missing keys leaves an existing file
unchanged, including its timestamp and permissions. A missing output is created
even when the selected scope has no keys, preserving the empty-skeleton behavior.

New and replacement files have mode `0600`. Apply writes and syncs a temporary
file in the destination directory before publishing the complete file. Symlink
and non-regular destinations are refused before the API read. Immediately before
publication, the command rechecks the original file's identity, metadata and
contents; edits detected since planning stop the write with a retry message.
This check does not lock other editors. A new output is published without
replacing a file another process just created. A failed or cancelled staged
write leaves the original untouched.

The JSON receipt keeps `app_slug`, `scope`, `output_path`, key counts and
`key_only`, and adds `dry_run`, `write_required`, `written` and sorted `changes`
with `key`/`action` pairs. Neither receipts nor previews include local values,
remote hashes or secret values.

## Shared project configuration

[Project environments](project-environments.md) explains how to create one.

Every service of a project environment inherits the variables in that
environment's configuration, so values the services share are set once:

```bash
cat > production.json <<'EOF'
{"LOG_LEVEL": "info", "ORDERS_URL": "http://orders.svc.gregale", "WORKERS": 4}
EOF
gregale environment config set shop production --file production.json --yes
```

`config set` replaces the whole document, so include every key you want to
keep. A top-level key becomes an environment variable when it is an
uppercase variable name (`^[A-Z][A-Z0-9_]*$`) and its value is a string,
number or boolean; numbers keep their JSON text and booleans become `true` or
`false`. Lowercase and mixed-case keys such as `region` stay in the document
only; set a mixed-case variable on each service with `gregale env set`.
Objects, arrays and nulls also stay in the document without reaching the
services. Secret-shaped names such as `*_TOKEN` or `*_PASSWORD`
are rejected; keep credentials in [sealed secrets](secrets.md).

A service's own variable with the same key wins, so any service can override a
shared value with `gregale env push`. Deployments without an environment read
`production`. Apps outside a project inherit nothing. Scheduled Jobs managed
from Git run exactly the variables in their reviewed definition.

A change that alters the delivered variables invalidates the cached snapshots
of every service in that environment, so each one's next wake boots with the
new values. A change to `production` also refreshes deployments without an
environment. Changing only document-only keys refreshes nothing.

Project configuration keeps its own versions. A change to it is not
recorded in an app's config history, and no config guard watches it.

### Key by key: `gregale environment env`

`gregale environment env` gives a project environment the same verbs as
`gregale env`, without rewriting the whole document:

```bash
gregale environment env set shop staging STRIPE_KEY=sk_test_123
gregale environment env set shop staging LOG_LEVEL=debug --plain
gregale environment env push shop staging --file .env.staging
gregale environment env list shop staging
gregale environment env unset shop staging LOG_LEVEL --plain
```

Values are sealed unless you pass `--plain`: sealed ones become the
environment's shared secrets, plain ones are written into the configuration
document. Plain keys must be upper case, and a value that looks like a
credential is refused as plain. A key is one kind: setting it as the other
kind replaces it, and the CLI says so. A plain write only changes the keys
you name; if someone else changes the document at the same moment, the CLI
reads it again and retries, so no change is lost.

## Config history

Every change to an app's variables or secrets records a config revision of
the scope: who changed what, and when. `gregale env history` lists the newest
revisions with the config guard's verdict. The newest 100 per scope are
kept.

```bash
gregale env history --app my-api
gregale env rollback 12 --app my-api
```

`gregale env rollback <revision>` sets and deletes variables until the scope
matches that revision, as one change. Revisions never hold secret values, but
Gregale keeps each replaced or removed secret value sealed for 30 days (at
most the last 10 per key), so a rollback restores a secret to its value at the
revision while that value is retained. It lists the secrets it restored, and
every secret it could not restore (expired, purged, or added after the
revision) with a command to fix it.

```bash
gregale env rotate --undo STRIPE_SECRET_KEY --app my-api
gregale env version purge LEAKED_TOKEN --app my-api
```

`gregale env rotate --undo KEY` restores the key's previous value the same way;
add `--restart` to restart the app so running instances read it now.
Retained values are never shown or returned. After a leak, rotate the key,
then `gregale env version purge KEY` destroys its earlier values and keeps the
current one; `gregale environment env version purge PROJECT ENV KEY` does the
same for a sealed variable a project environment shares. To remove the key as well, `gregale env unset KEY --purge-history`
deletes it with its earlier values.

A project environment's configuration document keeps every version.
`gregale environment env history` lists them newest first, with the keys each
version added, changed or removed (`--json` includes the plain values before
and after). Sealed variables are not part of the document and are not listed.

```bash
gregale environment env history shop staging --limit 5
```

## Run locally with an environment

```bash
gregale env exec --env development -- npm run dev
gregale env exec --app api --env staging -- python manage.py shell
```

`gregale env exec` runs a command on your machine with the environment's
variables, sealed values included, set over your shell's own. The values exist
only in memory and in the command's environment; nothing is written to disk,
so there is no `.env` file to copy around or leak.

- Production, the default scope and protected environments are always
  refused. Their values never leave the platform.
- Only owners and admins can use it, signed in with `gregale login`. Every run
  asks for a current code from your authenticator app (set one up with
  `gregale account mfa enroll`); pass `--mfa-code` when there is no terminal.
  Deploy tokens, agent connections and keys limited to an app or project are
  refused.
- Each run is recorded as `secrets.exec_opened` in the account's security log,
  with the key names (never the values). A person can open values 30 times an
  hour.
- The command's exit code is `env exec`'s exit code.
- It sets what the app sees at runtime from its own configuration: the
  project environment's configuration, then the app's default-scope plain
  variables, then the environment's own variables and sealed values over
  them. Sealed default-scope values (they are production's) and a project
  environment's shared secrets are not opened; set them yourself if the
  command needs them.

## Config guard

A config change to a scope with a live deployment opens a config guard. The
guard compares the first traffic served with the new config against the same
app's traffic in the hour before the change. Several keys changed together,
as `gregale env push` does, are judged and restored together.

If the new config fails, the guard restores the previous config and restarts
the app, so instances still running the failed config are replaced. Failing
means at least 5 server errors that are at least half of the new-config
requests, or, on larger samples, the 5xx regression rule a canary rollout
aborts on. A change that fixes an already failing app is never reverted to
the failing config. The guard judges for 10 minutes from the first request
served with the new config, and gives up after 24 hours without traffic.

- Replaced secret values are kept, sealed, only while their guard is open, so
  the guard can restore them.
- A deleted or rotated secret is never restored automatically. If the app
  fails after such a change, the guard records the regression and leaves the
  config as it is.
- A release deployed while a guard is open is judged by its own rollout, not
  blamed on the config.

`gregale env set` and `gregale env push` say when a guard is watching.
Pass `--no-guard` to change config without one, for example while you fix a
deliberately broken staging app.

Hosted Task binding checks let owners qualify managed PostgreSQL bindings. Agents receive metadata only. See [hosted Task bindings](mcp.md#owner-qualified-hosted-task-bindings).
