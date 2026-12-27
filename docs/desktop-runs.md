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

Gregale opens a desktop for the run and closes it when the run ends. Files the
run leaves there are deleted with it, unless you use `--profile`, which saves
the desktop's home. To collect files, run on
[a desktop you already have](#run-on-a-desktop-you-already-have). These flags shape that desktop:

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

## Run on a desktop you already have

To keep the desktop, or give it several goals, create a session with preset
`desktop` and name it:

```sh
gregale sandbox desktop run <sandbox-id> --goal "..." \
  --integration <integration-id> --model claude-sonnet-5-5
```

From the API that is `POST /v1/sandboxes/<sandbox-id>/runs`. The session stays
open when the run ends.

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

While a run is active, the session refuses other desktop actions.

## Limits

| Limit | Pro | Scale |
|---|---:|---:|
| Active runs per account, across its desktops | 5 | 20 |
| Active runs per session | 1 | 1 |
| Runs per session | 20 | 20 |

A run waiting for a person counts as active. One run over the account's limit
answers 429 `agent_limit` with the limit; wait for a run to end, or cancel one.

The screen shows web pages and files the model opened, and a page can try to
steer it. Give the desktop only the logins the goal needs.
