# ADR-20270101112736 · A good agent run becomes a script that repeats it

- **Status:** proposed (owner decisions D1–D3, 2027-01-01). Slice 1 of §9 is
  built, off.
- **Date:** 2027-01-01
- **Builds on:** ADR-20261222121500 amendment 1 (recorded content),
  ADR-20261223120000 §5 and §10 (test policy, replay), ADR-20261224190100
  (checked results), ADR-20261223080000 (continue a run)
- **Related:** ADR-20261226090000 (browser recipes, the same idea for browser
  runs), ADR-20261223090000 (an agent run that writes for Gregale)

## Context

Many agents do one task many times: triage an issue, build a report, pull an
order. Every run pays for the model to find the same steps again, and waits
for it. Browser recipes fixed this for hosted browser runs. An agent run also
runs shell commands, edits files and calls tools, and has nothing like it.

Browser recipes play the recorded calls back. That does not carry over. A
recorded shell command or edit holds the paths, IDs and file contents of its
own run. What is recorded is also redacted, cut at 32 KiB a side and deleted
after 7 days. It is good material to write a program from, and a bad program.

## Owner decisions

- **D1.** A script lives in both places: saved in Gregale, and in the
  customer's repository next to `gregale.yaml`.
- **D2.** What happens when a script cannot finish is a setting of the script.
- **D3.** The customer's own model integration pays for writing and testing it.

Assumed, to be confirmed: the setting's default is `stop`.

## Decision

### 1. What a script is

One Python file. `python3` is already in the agent base image, and the file
needs no package. It imports `gregale_run`, a helper that agentd puts beside it
on the input drive, so no image changes:

| Call | Does |
|---|---|
| `inputs` | the run's inputs |
| `tool(step, name, args)` | calls a tool through the capability gateway |
| `sh(step, command)` | runs a command in the VM; a non-zero exit stops the script |
| `ask(step, prompt, schema)` | one model call, answered as JSON of that schema |
| `expect(condition, why)` | stops the script when the world is not as it was |
| `finish(result)` | writes `result.json` |

`step` is a name, unique in a run (`refund-{order}` in a loop). Model calls
only happen in `ask`, so a reader sees where judgement is left. A script with
no `ask` costs no model call.

### 2. Writing one

`POST /v1/agents/{agent}/scripts` with `{name, run_id, inputs, on_failure}`.

- The run must have succeeded, with `record_content`, and be less than 7 days
  old. It is refused when content was dropped or a part was cut, when it
  continued another run, was a turn of a conversation, or had a context.
- `inputs` names the input keys that change from run to run. All others are
  fixed text in the script.
- **The writer is an agent run**, as for explaining an issue: the agent's own
  preset and integration (D3), a fixed prompt, its own spend cap, no tools, no
  deliveries. The recording is a file, never part of the prompt, and the run is
  marked `input_untrusted`. An agent with an image of its own has no preset, so
  it cannot have scripts in the first version.
- apid checks the answer: it parses, calls only tools in the agent's policy,
  holds no redaction mark and no value of a changing input.

A draft never runs for real. A person reads it and accepts it
(`draft → tested → active`). This is the safeguard against text in a web page
or an issue that the good run had read.

### 3. Testing before it is accepted

The draft runs as a replay of the good run and of up to 4 more succeeded runs
with the same input keys. `result.json` is compared value by value, with the
test policy, so calls that act are refused.

A script that acts therefore cannot be tested to its end. The test stops at the
first such call and reports `tested up to step X`; accepting it then needs
`accept_untested: true`. Nothing is called tested that did not run.

### 4. Running one

A run request, a trigger and a workflow `agent` step take `script: <name>`.
It is an ordinary agent run of the current version: same VM, queue, budget,
tool policy, approvals, taint, timeline, outcome checks and deliveries. Only
the command differs. The script is copied onto the run, so changing or deleting
it changes no run that started. Fan-out does not apply.

### 5. When it cannot finish

A script stops when a call fails, `expect` is false, it raises, it writes no
result, or the result does not match `result_schema`. An agent with scripts
must have a `result_schema`: without one a wrong answer looks like a right one.

| `on_failure` | Then |
|---|---|
| `stop` (default) | The run fails with `script_stopped`, the step and the reason |
| `agent` | The agent goes on in the same VM, with the same files and what is left of the time and budget |
| `ask` | As `stop`, and the run waits in the approval inbox; a person lets the agent continue it |

- `agent` is a second command in the guest, like the repair turn of checked
  results. Its prompt is the agent's own, plus the step that stopped, the
  reason and a list of the steps done.
- `ask` holds no VM. Continuing is `continue_from`, so it needs
  `keep_workspace`. A script leaves no conversation, so the agent gets its
  prompt template and the same list.
- A run stopped by its budget, timeout, cancel or a denied approval never goes
  on to the agent.

The run shows `script: {name, revision, state, stopped_at_step, reason}`, with
`state` one of `running`, `completed`, `agent_took_over`, `stopped`.

### 6. Nothing is done twice

Takeover is where a second refund could happen. A prompt is not enough, so the
gateway enforces it. For runs with a script, and runs that continue one:

- `agent_run_script_calls` keeps, for each call of a tool that is not read-only,
  the step, tool, a digest of the arguments and `started`, `succeeded` or
  `failed`. The row is written before the call leaves. If it cannot be
  written, the call is refused.
- The script repeating a step that succeeded gets the stored answer.
- The agent making a call with the same tool and arguments as one that
  succeeded is refused with `already_done` and the step's name.
- A call that `started` and never ended may have happened. The same call then
  waits for approval, and is refused where nobody can approve.

This matches equal arguments only. An agent that words the same email
differently is not caught; the list in its prompt is the only guard there.
Customers should set `limits` or `approve` on such tools. Shell commands are
not covered: a run's VM has no network today. A run that gets one (planned) needs
this decided again first.

### 7. Two homes, one source (D1)

- `gregale agent script export <agent> <name>` writes
  `agents/<agent>/<name>.py` and the `scripts` entry in `gregale.yaml`:

  ```yaml
  agents:
    - name: order-report
      scripts:
        - { name: daily, file: agents/order-report/daily.py, on_failure: agent }
  ```

- A deploy makes the declared file the active one. Merging it is the
  acceptance, so there is no second one.
- While `gregale.yaml` declares a script, the API refuses to accept another
  under that name (`script_managed_in_repository`). New drafts are still
  allowed, to be exported. So the two never disagree about what runs.

### 8. Limits (proposed, `pkg/api/limits.go`)

| Limit | Free / Hobby / Pro / Scale |
|---|---|
| `AgentScriptsMax`, per account | 0 / 10 / 50 / 200 |
| `AgentScriptDraftsPerDay` | 0 / 5 / 20 / 50 |
| `AgentScriptMaxBytes` | 64 KiB |
| `AgentScriptStepsMax`, per run | 500 |
| `AgentScriptTestRunsMax` | 5 |

### 9. Rollout

Platform flag `agent_run_scripts`, off. Turn it on only after every agentd
knows scripts: an older one ignores the script and has the agent do the work.
Slice 1 needs nothing of schedd, vmmd or the guest: the script and its helper
are input files, and its command takes the place of the harness's, as a
fan-out's test command does. `on_failure: agent` (slice 4) adds a request field
and gets a switch of its own.

Build order, each slice off:

1. `gregale_run`, scripts stored and run, `on_failure: stop`, CLI. A
   hand-written script works, which proves running before writing.
2. The writer, its checks, tests and acceptance.
3. `gregale.yaml`, export.
4. The call ledger (§6), then `agent` and `ask`. Never before the ledger.
5. SDK, MCP, docs, production journey.

**As built in slice 1.**

- `PUT`, `GET` and `DELETE /v1/agents/{agent}/scripts/{name}`, a list, and
  `script` on a run request. `gregale agent script` and
  `gregale agent run start --script`.
- A script is stored as written and runs at once. Drafts and acceptance come
  with the writer: a script someone uploads needs no second look by Gregale.
- There is no `on_failure` yet; every script stops. A stopped run names the step
  in `script.stopped_at_step` and the reason in its outcome. Both come from the
  end of the script's log, which the guest writes, so they only label. The
  helper runs the script as a process of its own and passes on at most 7 MiB of
  its output, so that line always fits. A run that its spend cap or its loop
  limit stopped is reported as that, with the step.
- A call waits for as long as the run lives: an approval moves the run's
  deadline, which the script cannot see.
- `script` cannot be combined with `prompt`, `continue_from` or `fanout`, and a
  version's own fan-out does not apply. Memory and checkpoints are off for the
  run. A kept workspace can be continued, by an agent that starts afresh.
- A stopped script counts as the seller's failure and is billed like one.
- A run that followed a script says nothing about its version, however it
  ended. It does not count in rollouts, scoring, memory, prompt-fix replays or
  the memory booked for the version's next run. `agent stats` counts it in
  `runs` and the spend, not in `succeeded` or `failed`.
- Deleting an agent deletes its scripts and the source its runs kept.
- `ask` takes the model's name and checks the common part of JSON Schema. An
  answer is at most 8,000 tokens with the model's thinking, unless the script
  sets `max_tokens`.
- Triggers and workflow steps cannot name a script yet.

## Rejected

- **Playing recorded calls back.** See Context.
- **A stored workflow.** Its steps call apps and services; it has no VM with
  the files of the steps before. A workflow can run a script as its `agent`
  step.
- **Saving by itself after a success.** As for recipes: old steps would run
  when the caller expected the model to look.
- **TypeScript.** Agents written in TypeScript (PR #9731) are programs already.
- **Trusting the prompt alone to avoid repeats.** See §6.

## Consequences

- Scripts suit repeated work with a checkable result. Open-ended coding tasks
  gain little.
- A page or API that changes stops the script instead of being worked around,
  unless the customer chose `agent`.
- A wrong result that matches the schema and passes the outcome checks is not
  noticed. Tests against past runs lower that risk and do not remove it.
- A script made from a recording can hold personal data that redaction missed.
  The person who accepts it sees it, and it is deleted with the agent.
