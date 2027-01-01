# Give a desktop a goal

A desktop run hands a sandbox desktop a goal in words. Gregale takes the
screenshots, asks a computer-use model what to do next and does it, until the
model has an answer. You do not write the agent loop.

Desktop runs are in beta on Pro and Scale, for accounts with sandbox access.
You need an Anthropic or OpenAI [AI gateway](ai-gateway.md) integration. The
provider bills the model calls to your key.

## Start a run

```sh
gregale sandbox desktop run \
  --goal "Open crm.example.com and tell me how many leads are open" \
  --integration <integration-id> --model claude-sonnet-5-5
```

The command waits and prints the answer. `--no-wait` prints the queued run and
returns. `--schema @answer.json` asks for JSON that matches a JSON Schema, and
`--max-steps` caps the model turns (1 to 100, default 40).

Gregale opens a desktop for the run and closes it when the run ends. The files
the model saved for you are [kept](#get-files-from-a-run). These flags shape
that desktop:

| Flag | What it does |
|---|---|
| `--resolution 1280x800` | The screen (default 1024x768) |
| `--network none` | No internet (default `web`) |
| `--profile work` | Start from a saved [desktop profile](sandbox-migration.md#desktops-and-computer-use), and save its home back at the end |
| `--type-credential crm=crm/PASSWORD@crm.example.com` | A login the run may type and never sees |
| `--record` | Keep a recording |
| `--lifetime 30m` | End the run and its desktop after this long |

From the API, a run is queued at once, and its `sandbox_id` names the desktop:

```sh
curl -X POST https://api.gregale.dev/v1/desktop-runs \
  -H "Authorization: Bearer $GREGALE_API_KEY" \
  -H "Idempotency-Key: leads-2026-12" \
  -H "Content-Type: application/json" \
  -d '{"goal": "Count the open leads", "integration_id": "<integration-id>", "model": "claude-sonnet-5-5"}'
```

A retry with the same key returns the same run.

## Give a run files

`--file` puts a file or a directory from your computer in the desktop's
`/workspace`, and tells the model where it is:

```sh
gregale sandbox desktop run --file ./orders.csv \
  --goal "Enter each order of orders.csv in crm.example.com" \
  --integration <integration-id> --model claude-sonnet-5-5
```

Repeat it for more, up to 50; a directory counts as one. Each keeps its own
name. Links inside a directory are left out.

From the API, upload a `tar.gz` with `POST /v1/sandbox-snapshots/source` and
give its ID as `snapshot_id`. `files` names the ones to tell the model of, such
as `["orders.csv"]`. In TypeScript, pass `files: { 'orders.csv': data }`.

The upload counts toward your snapshot storage. It is kept 30 days on Pro and
90 on Scale after the last run that used it, or after the next run of a schedule
that uses it. The same files are not uploaded twice meanwhile.

If your upload has an `outputs` folder, the run does not see it: the desktop
starts with that folder empty, for the files the run leaves.

## Get files from a run

A run that opens its own desktop has an output folder, `/workspace/outputs`.
Ask for the file in the goal, and the model saves it there; pages the browser
downloads land there too. When the run ends, `--output-dir` saves the files on
your computer:

```sh
gregale sandbox desktop run --output-dir ./leads \
  --goal "Export last month's leads from crm.example.com as CSV" \
  --integration <integration-id> --model claude-sonnet-5-5
```

You can also fetch them later:

```sh
gregale sandbox desktop runs download <sandbox-id> <run-id> --output-dir ./leads
```

If a download breaks off, run the same command again: files already saved are
kept, and the rest are fetched. A different file of the same name is never
replaced.

From the API, the ended run lists its `files`, each with a `name`, `size`,
`sha256` and the `url` to download it from with your API key. A failed run
lists the files it had saved by then. `files_left_out` counts files that did
not fit, and `files_error` says why none could be saved; the answer is there
either way. A run you cancel, or whose desktop reaches its lifetime, keeps no
files.

| Limit | Pro | Scale |
|---|---:|---:|
| Files per run | 50 | 50 |
| Size of a run's files together | 100 MB | 250 MB |
| Days the files are kept | 7 | 7 |

With `--profile`, the browser keeps downloading to the profile's own Downloads
folder, and the model moves what you asked for into the output folder.

Files, in both directions, are being rolled out. Until then a run with `--file`
answers `sandbox_desktop_run_unavailable`, and no run lists `files`. Use a
desktop you already have instead.

## Run a list

A batch starts one run for each object of `--inputs`. The values fill
`{{name}}` in the goal:

```sh
gregale sandbox desktop batches create --file ./invoices \
  --goal "Enter invoices/{{file}} in crm.example.com" \
  --inputs '[{"file":"a.pdf"},{"file":"b.pdf"}]' \
  --integration <integration-id> --model claude-sonnet-5-5
gregale sandbox desktop batches get <batch-id>
gregale sandbox desktop batches download <batch-id> --output-dir ./done
```

Each run opens its own desktop, and all of them start with the same files, so
have the goal name the one a run is about. `--inputs` also takes `@FILE`.
`download` saves what each ended run left in a folder named after its number.

`batches get` also counts the succeeded runs that did not reach their goal, as
`goal_not_reached`.

Runs over your plan's active-run limit wait for a place, up to a day. `batches
cancel` ends the waiting and the active ones. A finished batch is kept for 30
days.

## Run at set times

```sh
gregale sandbox desktop schedules set morning-leads \
  --goal "Export yesterday's leads from crm.example.com as CSV" \
  --cron "0 9 * * 1-5" --timezone Europe/Istanbul \
  --integration <integration-id> --model claude-sonnet-5-5
gregale sandbox desktop batches list --schedule morning-leads
```

A schedule runs at most 12 times an hour. It skips a time while its last run is
still active. `schedules list` shows the next run and why the last due one did
not start. `schedules set` with `--paused` stops it without deleting it.

Batches and schedules are stored, so their logins come from a secret group with
`--type-credential`. They need an API key or your own sign-in, and stop when
that key is revoked. Your browser and desktop schedules share their names and
their limits.

From the API, these are `/v1/desktop-run-batches` and
`/v1/desktop-run-schedules`. In TypeScript, use `client.desktopRuns.batches` and
`.schedules`. They are being rolled out, and creating
one answers `desktop_run_batches_unavailable` until then.

## Run on a desktop you already have

To keep the desktop, or give it several goals, create a session with preset
`desktop` and name it:

```sh
gregale sandbox desktop run <sandbox-id> --goal "..." \
  --integration <integration-id> --model claude-sonnet-5-5
```

From the API that is `POST /v1/sandboxes/<sandbox-id>/runs`. The session stays
open when the run ends, and so do its files: read them with the
[files API](sandbox-migration.md#desktops-and-computer-use).

## Follow a run

```sh
gregale sandbox desktop runs list <sandbox-id>
gregale sandbox desktop runs get <sandbox-id> <run-id>
gregale sandbox desktop runs cancel <sandbox-id> <run-id>
```

An active run is `queued`, `thinking`, `acting` or `waiting_for_person`. It
ends `succeeded`, `failed` or `cancelled`. A run that needs a person, for
example to sign in, waits with the reason and how to open the desktop. It goes
on once they hand the desktop back, and fails after 30 minutes without help.

`succeeded` means the run ended with an answer. Whether it did what you asked
is `goal_reached`: `true`, `false` with the reason in `goal_problem`, or absent
when the model did not say. It is the model's own judgement, so check results
that matter. The CLI exits 1 when a run fails or did not reach its goal.

While a run is active, the session refuses other desktop actions.

## Limits

| Limit | Pro | Scale |
|---|---:|---:|
| Active runs per account, across its desktops | 5 | 20 |
| Active runs per session | 1 | 1 |
| Runs per session | 20 | 20 |
| Schedules, with browser runs' | 20 | 100 |
| Runs of batches waiting for a place, with browser runs' | 500 | 2,000 |

A run waiting for a person counts as active. One run over the account's limit
answers 429 `agent_limit` with the limit; wait for a run to end, or cancel one.

The screen shows web pages and files the model opened, and a page can try to
steer it. Give the desktop only the logins the goal needs.
