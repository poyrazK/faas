# Run summaries

A run summary says what one run used and how it ended. Hosted agent runs,
sandboxes, sandbox jobs and traces of agents hosted elsewhere each have one, in
the same words, so you can look at all of them together.

```bash
gregale agent summaries --result failed
gregale agent summaries --kind sandbox_job --reason out_of_memory
gregale agent summaries --json
```

The same list is at `GET /v1/run-summaries`, with the filters `kind`, `name`,
`result`, `failure_reason`, `limit` and `before`.

A summary appears a few minutes after the run ends. It is kept as long as your
plan keeps logs: 1 day on Free, 7 on Hobby, 30 on Pro and 90 on Scale.

## What it holds

- When the run started and ended, and its memory size and peak.
- How long it was measured and how long it was paused.
- Model calls, tool calls, tokens and what model calls through Gregale cost, where known.
- The hosts a sandbox or job reached: the first 100 names and the count of all.
- The result and, for a failed run, the reason.

It holds no prompts, commands, output or error text. A number that was not
measured is missing. Gregale does not see the machine of an agent hosted
elsewhere, so its summary has no memory and no hosts.

## Results and reasons

| Result | Meaning |
|---|---|
| `succeeded` | The run did what it was asked. |
| `failed` | It did not; `failure_reason` says why. |
| `stopped` | Someone cancelled it, or a limit of the account ended it. |
| `unknown` | A sandbox was closed. Only you know whether it did its work. |

| Reason | Meaning |
|---|---|
| `timeout` | It ran out of time. |
| `out_of_memory` | It used all its memory. |
| `missing_dependency` | A package or command was not installed. |
| `command` | The command or agent ended with an error. |
| `setup` | The checkout, image or workspace could not be prepared. |
| `check` | A check, test gate or result format failed. |
| `limit` | It reached a limit set for the run, such as its AI budget. |
| `platform` | Gregale ended it. |
| `other` | None of these. |
