# ADR-20261226110000 · Sandbox browsers: batches and schedules of runs

- **Status:** proposed (owner decision, 2026-12-26: "both, own API")
- **Date:** 2026-12-26
- **Builds on:** ADR-20261223230500 §6 (a browser run in one call),
  ADR-20261226090000 (recipes), ADR-20261209153953 and ADR-20261213183141 (a
  key's budget and session caps).

## Context

`POST /v1/browser-runs` starts one run, or refuses it when the account has its
most active runs. A customer with a list of 200 products writes a queue around
it, and one who wants a price every morning needs a machine that is awake.

## Decision

### 1. Batches

`POST /v1/browser-run-batches` takes a run and a list of inputs, and starts one
run for each:

```json
{"run": {"goal": "Find the price of {{product}}", "start_url": "https://shop.example/?q={{product:query}}", "integration_id": "…", "model": "…"},
 "inputs": [{"product": "blue mug"}, {"product": "red cup"}]}
```

- `run` is a `POST /v1/browser-runs` body. With a `recipe`, the inputs are the
  recipe's. Without one they fill the placeholders of `goal` and `start_url`:
  `{{name}}` as it is, `{{name:query}}` and `{{name:path}}` encoded for that
  part of a URL. Inputs and placeholders must match exactly.
- The first run is checked in full before anything is stored, so a wrong model
  or recipe is refused at once and not 200 times.
- `GET …/{id}` has the counts and a page of items in order, each with its run's
  state, answer, data or error. `POST …/{id}/cancel` starts no more and cancels
  the active ones. A batch is kept for 30 days; its runs stay on their sessions.

### 2. Schedules

`PUT /v1/browser-run-schedules/{name}` saves a cron, a timezone and a run. Each
due time records a batch of one, so its history is
`GET /v1/browser-run-batches?schedule=name` and one worker starts both kinds.

- A due time while the schedule's last run waits or is active records nothing,
  with `last_error: previous_run_active`.
- After an outage a due time up to an hour old still runs, once. An older one is
  `missed`.
- `paused: true` keeps a schedule without running it.

### 3. How runs start

apid leases a batch and starts its items in order until the account has its
most active runs, then looks again 10 seconds later. The item is tied to its
run in the transaction that creates the session and the run: a worker that dies
starts none twice, and a cancelled item cannot start.

A refusal that passes (active runs, the key's open sessions, a browser profile
in use, a 5xx) waits, for a day at most. Any other fails that item, and the
batch goes on.

A run starts for the API key that asked, read again at that time. Its budget,
session caps and project limit hold as if it had sent the request, and the
session records it as creator. When the key was revoked, expired or lost its
scope, a batch's waiting items fail and a schedule pauses. A run started from a
sign-in is the account's. A token that ends by itself (a run's callback, a
keyless CI token) cannot start runs for later, or it would outlive its limits.

### 4. What is stored

The run's body and the inputs, as a run's goal already is. No secret's value:
the run's `credentials` must name a secret group's value (`secret`), which is
read again as each run starts, and one given as `value` is refused.

### 5. Limits

| | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| `SandboxBrowserRunSchedulesMax` | 0 | 2 | 20 | 100 |
| `SandboxBrowserRunItemsWaitingMax` | 0 | 50 | 500 | 2000 |

The second counts an account's waiting items over all its batches, which also
bounds one batch. A schedule runs at most 12 times an hour. How many run at once
stays `SandboxBrowserRunsActiveMax`.

### 6. Rollout

`FAAS_SANDBOX_BROWSER_BATCHES` on apid, off by default, needs
`FAAS_SANDBOX_BROWSER_RUNS`. Off, the routes refuse and no worker starts runs:
stored batches wait and schedules count what passed as missed.

## Rejected alternatives

- **Platform crons or jobs that call the API.** The customer would deploy an
  app and hold a key in it to look at one page a day.
- **Creating all runs at once in a queued state.** Every queued run holds a
  session row and a place in admission, and one plan cap would stop counting
  what is live.
- **Running as the account instead of the key.** An agent at its monthly budget
  could go on by posting a batch before.
- **Letting runs of a schedule overlap.** A site that got slow would collect
  runs until the plan's cap, and they would share a browser profile.

## Consequences

- Batches of one account share its active runs with runs started directly.
- The order of starts within a batch is kept; the order of ends is not.
