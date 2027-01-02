# ADR-20261215080439 · Sandbox desktops: hosted computer-use runs

- **Status:** proposed (owner decisions, 2026-12-15: model "the customer's
  own AI gateway integration, Anthropic's computer use first", loop "both: a
  platform worker any caller drives with a goal, and a desktop tool for
  workflow agents", stuck "ask, then wait", output "text, or JSON checked
  against an optional schema, with a step trace and the recording")
- **Date:** 2026-12-15
- **Amends (when accepted):**
  - ADR-20261124075005 (sandbox desktops): a desktop session takes runs;
    while one is active the session refuses other actions (§6).
  - ADR-997 (replay) and ADR-1340 (the gateway's own calls): one more
    caller of the in-process internal principal, `sandbox_desktop_run`,
    that only outboundd's worker sets.
- **Builds on:** ADR-20261210083758 (browser extraction: apid records
  intent, outboundd alone calls the model on the customer's integration,
  agentd alone acts on the session), ADR-20261124075005 amendments 16–27
  (scaled screenshots, zoom, steps, request_help), ADR-20261128180713 §3
  (the actions API and its one-action-at-a-time session queue).

## Context

A Gregale desktop takes actions one at a time from whoever drives it: an
MCP client, the stateless agents' `gregale_desktop`, or the actions API.
Every caller who wants an agent on a desktop writes the same loop: take a
screenshot, send it to a model with a computer-use tool, run what the model
asks, send the screen back, until the model answers. E2B Desktop, Scrapybara
and Browserbase's operator mode host that loop; Gregale does not.

Anthropic's computer use is now a GA toolset, `computer_toolset_20260801`,
the only form Claude Opus 5.5, Sonnet 5.5 and Haiku 5.5 take on the Claude
API: one `tools` entry with no name and no display size; calls come back as
`tool_use` blocks named after a member (`screenshot`, `left_click`, `type`,
`zoom`, …), several per turn, each answered by a `tool_result` that echoes
`toolset_name: "computer"`. Screenshots must already fit the model's image
limits (2,576 px long edge, 4,784 visual tokens); the API does not
downscale them.

Gregale has no model key of its own (ADR-991), so a run uses an AI gateway
integration the caller names, as extraction does.

## Decision

### 1. A run

```http
POST /v1/sandboxes/{id}/runs
{"goal": "Sign in to the CRM and export last month's leads as CSV to ~/Downloads",
 "integration_id": "4f6c…", "model": "claude-sonnet-5-5",
 "schema": {"type": "object", "properties": {"file": {"type": "string"}, "rows": {"type": "integer"}},
            "required": ["file", "rows"]},
 "max_steps": 40}
```

- `goal`: 1 to `SandboxDesktopRunGoalMaxChars` (8,000) characters.
- `integration_id`: an AI gateway integration of the account whose provider
  is Anthropic (§3). `model` is required: the run's tools and prompt are
  written for the models that take the computer toolset, and an
  integration's default model may be one that does not.
- `schema` (optional): a JSON Schema, checked as extraction's is
  (`SandboxBrowserExtractSchemaMaxBytes`, the same keyword subset). Without
  one the answer is text.
- `max_steps` (optional): the model turns the run may take, 1 to
  `SandboxDesktopRunMaxSteps` (100), default `SandboxDesktopRunDefaultSteps`
  (40).
- Only a `desktop` session takes runs. A session takes one active run at a
  time (409 `sandbox_desktop_run_active`), and at most
  `SandboxDesktopRunsPerSessionMax` (20) in its life.
- The answer is 202 with the run (`id`, `state: "queued"`, `result_url`).
  `Idempotency-Key` makes a retried POST return the same run.
- `GET /v1/sandboxes/{id}/runs/{run_id}` reads it, long-polling with
  `?wait=` (up to 60 s) until its state changes. `GET …/runs` lists them.
  `POST …/runs/{run_id}/cancel` ends an active run (`cancelled`).

### 2. States

`queued` → `thinking` ⇄ `acting` → `succeeded` | `failed` | `cancelled`,
and `acting` → `waiting_for_person` → `acting` (§5). Each state has one
writer:

| State | Written by | What happens |
|---|---|---|
| `queued` | apid | the run is recorded |
| `thinking` | outboundd (claims `queued` and `thinking` runs) | one model call |
| `acting` | outboundd sets it, agentd works it | agentd runs the turn's tool calls on the session |
| `waiting_for_person` | agentd | a person has been asked to help |
| `succeeded`, `failed` | outboundd (the answer, or a model or limit failure), agentd (the session ended, help expired) | |
| `cancelled` | apid | outboundd and agentd stop at their next write, which checks the state |

No component calls another: the run row and `pg_notify`
(`sandbox_desktop_run_changed`) carry every hand-off, as extraction's row
does. outboundd never touches the session; agentd never opens a provider
credential; apid never runs either.

### 3. The model call (outboundd)

- **Gate.** The worker builds an internal principal with caller
  `sandbox_desktop_run` (a new outbound AI usage caller, CHECK migration),
  so the call meets the integration's budgets, caps, guardrails and
  visibility like any other gateway call and is billed to the customer's
  provider, never by Gregale.
- **Request.** A native Anthropic Messages request on `/v1/messages`, sent
  through `internalCall` with no translator (the gateway already replays
  native bodies on integrations of the same provider):
  ```json
  {"model": "claude-sonnet-5-5", "max_tokens": 16000,
   "system": [{"type": "text", "text": "<the run prompt>"}],
   "tools": [{"type": "computer_toolset_20260801",
              "configs": {"cursor_position": {"enabled": false}, "hold_key": {"enabled": false}}},
             {"name": "request_help", "description": "…", "strict": true,
              "input_schema": {"type": "object", "additionalProperties": false, "required": ["reason"],
                               "properties": {"reason": {"enum": ["sign_in", "verification_code", "captcha", "confirmation", "other"]}}}},
             {"name": "type_secret", "description": "…", "strict": true, "input_schema": "{name}"}],
   "cache_control": {"type": "ephemeral"},
   "messages": "<goal, then every turn so far>"}
  ```
  `type_secret` is listed only when the session has typed credentials, with
  their names, sites and TOTP flags in the prompt (ADR-20261124075005
  amendment 27 §2.5). Thinking is left at the model's default (adaptive),
  and effort is not set. Top-level `cache_control` caches each turn's
  prefix, and the history is append-only: no screenshot is ever dropped,
  because dropping one would invalidate the thinking blocks after it on the
  models that preserve thinking. Screenshots stay within 1280x800 (§4), so
  100 turns stay within the per-image limit that applies past 20 images and
  the request size limit.
- **The prompt** is fixed text: the goal comes as the first user message,
  never in `system`. It tells the model to end each group of actions with a
  screenshot, to use the keyboard for menus and dropdowns, to call
  `request_help` for sign-ins, codes, CAPTCHAs and confirmations rather than
  guess, never to type a password it was not given through `type_secret`,
  and to answer only when the goal is done or cannot be done.
- **The answer.** A response with no `tool_use` block ends the run. Without
  a schema its text is the answer. With one, the first user message asks
  for the answer as JSON that matches it (structured outputs are not used:
  `output_config.format` would constrain every turn, tool turns included),
  and the text is checked against the schema (`sandboxextract.Check`); a failure is sent back once, as for
  extraction, and a second failure fails the run with
  `sandbox_desktop_run_invalid_output`. `stop_reason: "refusal"` fails the
  run with `sandbox_desktop_run_refused` and the refusal's category;
  `max_tokens` fails it with `sandbox_desktop_run_failed`.
- **A turn with tool calls** is stored as the run's next step (§7) with the
  model's whole content (thinking blocks included, passed back unchanged on
  the next call), and the run goes to `acting`.
- **Failures.** A gateway refusal keeps its own `outbound_ai_*` code; a
  provider error fails the run with `sandbox_desktop_run_failed` and the
  status. The step cap fails the run with `sandbox_desktop_run_step_limit`
  after the last step's tool results are in (the model is not asked again).
- **Providers.** Anthropic integrations only in this ADR: the gateway does
  not translate tool-use conversations, and the computer toolset is
  Anthropic's. An OpenAI computer-use adapter is a later amendment. Amazon
  Bedrock integrations are refused for now (Bedrock takes the toolset, but
  the gateway's Bedrock path is Converse, not native Messages).

### 4. The tool calls (agentd)

agentd, which holds the session, takes the `acting` runs of its sessions,
runs the step's `tool_use` blocks in order and stores one `tool_result` per
block, each with `toolset_name: "computer"` for a toolset member. They run
as ordinary session actions, recorded in `sandbox_actions` with
`Idempotency-Key` `run:<run_id>:<step>:<n>`, so they appear in the actions
API, the recording and the action caps (`SandboxBrowserActionsMax`), and a
retried hand-off acts once.

| Member | Action |
|---|---|
| `screenshot` | `desktop_screenshot`, scaled to fit 1280x800 (amendment 16), JPEG |
| `zoom` | a fresh `desktop_screenshot`; agentd cuts the region from the screen-pixel original and scales it to fit 1280x800, as amendment 19's crop endpoint does |
| `left_click`, `right_click`, `middle_click`, `double_click`, `triple_click` | `desktop_click` with `button`, `double`, `triple` |
| `left_click_drag` | `desktop_drag` |
| `mouse_move` | `desktop_move` |
| `left_mouse_down`, `left_mouse_up` | `desktop_mouse_down`, `desktop_mouse_up` |
| `scroll` | `desktop_scroll` (`scroll_amount` capped at `SandboxDesktopScrollMax`) |
| `type` | `desktop_type` |
| `key` | `desktop_key`, `repeat` as repeated keys within `SandboxDesktopActionKeysMax` |
| `wait` | no guest action: agentd waits, at most `SandboxDesktopRunWaitMaxSec` (30) |
| `request_help` | `desktop_request_help` (§5) |
| `type_secret` | `desktop_type_secret` |

- **One action per member.** Each member runs as its own action, which
  settles the screen before the next. Grouping consecutive members into one
  `desktop_steps` action (amendment 23) saves round trips and is a later
  change; it alters no API.
- **Coordinates.** The model's points are in the pixels of the screenshots
  it was sent, which are scaled; agentd scales them to the screen with the
  last screenshot's scale (amendment 16), as the act tool does.
- **Failures.** The first block that fails gets `is_error: true` and why
  (amendment 24's error); every block after it gets exactly `Not executed:
  an earlier computer action in this turn failed.` and does not run, as the
  toolset requires.
- **Not supported.** A click's or scroll's modifier keys (`text`) are
  answered with an error saying so (no desktop action holds modifiers
  across a click yet); `cursor_position` and `hold_key` are switched off in
  `configs`.
- When every block has its result, agentd stores them on the step and sets
  the run back to `thinking`.

### 5. Asking a person, then waiting

1. `request_help` runs `desktop_request_help` with the model's reason, which
   notifies the account holder as amendment 27 §1.3 does. The run goes to
   `waiting_for_person`; the call has no result yet.
2. agentd checks the guest every `SandboxDesktopRunHelpPollSec` (15) with a
   new read-only action kind, `desktop_help_status` (`gregale-desktop act --
   help-status`: `pending`, `controlled`, and once the request is over,
   `ended: "handed_back" | "expired"`). Only agentd sends it (the actions
   API refuses it), and it is exempt from the action caps.
3. On `handed_back` agentd takes a screenshot and answers the call: "The
   person handed the desktop back." with the screen. The run goes to
   `thinking`.
4. On `expired` (the guest's `SandboxDesktopHelpHoldSec`, 1800 s, amendment
   27 §1.5) the run fails with `sandbox_desktop_run_help_expired`.
5. The guest's hand-back watch writes `/tmp/gregale-desktop/help-ended.json`
   (`{"ended": "handed_back"}`) when it removes `help.json`; `request-help`
   clears it. A `help.json` older than the hold, or gone with no hand-back,
   is `expired`. A guest without `help-status` (an older image) fails the
   action, and the run fails as expired once the hold has passed.
6. While a run waits, `GET` shows `waiting_for_person` with the reason and
   how to open the live view (`gregale sandbox session watch <id>`).

### 6. One driver at a time

While a session has an active run, the actions API refuses desktop actions
on it with 409 `sandbox_desktop_run_active`, naming the run (the only
desktop actions it takes are `request_help` and `type_secret`; the others
go through exec and the screenshot endpoint, which stay open so a caller
can watch). `gregale_desktop` drives sessions an agent thread owns, and a
run refuses such a session, so the two never share one. A person in the live view is the exception that §5 and
amendment 27 already handle.

### 7. The trace and the answer

- `sandbox_desktop_run_steps` keeps one row per model turn: `n`, the
  model's content (the run's conversation), the tool results, and per tool
  call the action `seq` it ran as. A screenshot result holds the JPEG while
  the run is active, as outboundd has no artifact store; the bytes are
  cleared when the run ends, leaving the action's kept screenshot
  (`GET /v1/sandboxes/{id}/actions/{seq}/screenshot`) as the trace's image.
- `GET …/runs/{run_id}` answers `state`, `answer` (text) or `data` (the
  schema's JSON), `error` (`code`, `detail`), `steps` (count),
  `usage` (`calls`, `input_tokens`, `output_tokens`, `cache_read_tokens`),
  `ai_request_ids`, and with `?steps=1` the trace: per step the model's
  note (its text and progress-update thinking summaries, cut to
  `SandboxDesktopRunNoteMaxChars`), each action (`member`, its input, `seq`,
  `screenshot_url`, `error`), never the raw thinking blocks.
- The session's recording (amendment 7), when on, already covers the run.
- Run rows, steps included, are deleted with their session
  (`ON DELETE CASCADE`), as its actions are; the trace's screenshots last as
  long as the actions' kept screenshots (`SandboxScreenshotRetentionSec`).

### 8. Surfaces

- **API:** §1.
- **CLI:** `gregale sandbox run create SESSION --goal … --integration …
  [--model] [--schema FILE] [--max-steps] [--wait]`, `gregale sandbox run
  get|list|cancel`, `--steps` for the trace.
- **SDKs:** `desktop.runs.create({goal, integrationId, …})` and
  `run.wait()`.
- **MCP:** `gregale_run_sandbox_desktop` (create, optionally wait up to the
  MCP call time) and `gregale_get_sandbox_desktop_run`.
- **Workflows (slice 2):** a desktop tool adapter for `wf.agent`
  (ADR-20261211080000), so a workflow agent's loop drives a desktop with the
  same member mapping (§4) through the actions API. It waits for that ADR's
  loop to land; this ADR's §4 table is the shared contract.

### 9. Limits (`pkg/api/limits.go`)

| Limit | Value |
|---|---:|
| `SandboxDesktopRunGoalMaxChars` | 8,000 |
| `SandboxDesktopRunDefaultSteps` / `MaxSteps` | 40 / 100 |
| `SandboxDesktopRunsPerSessionMax` | 20 |
| `SandboxDesktopRunMaxOutputTokens` | 16,000 |
| `SandboxDesktopRunCallTimeoutSec` | 180 |
| `SandboxDesktopRunWaitMaxSec` | 30 |
| `SandboxDesktopRunHelpPollSec` | 15 |
| `SandboxDesktopRunNoteMaxChars` | 2,000 |

Every plan that has desktops has runs; the step and action caps bound a
run's size, and the customer's own integration budget bounds its spend.

### 10. Rollout

- Migrations: `sandbox_desktop_runs` and `sandbox_desktop_run_steps`
  (state CHECKs, a partial unique index for one active run per session),
  the outbound AI usage caller CHECK (`sandbox_desktop_run`), and the action
  kind CHECK (`desktop_help_status`), NOT VALID then validated; both tables
  in the clone registry.
- Switches: apid serves runs with `FAAS_SANDBOX_DESKTOP_RUNS=1`; outboundd
  works them with `FAAS_OUTBOUNDD_SANDBOX_DESKTOP_RUNS=1`; agentd acts on
  them with `FAAS_AGENTD_SANDBOX_DESKTOP_RUNS=1`. apid's goes on last, once
  agentd, outboundd and vmmd run this release and the desktop image with
  `help-status` is staged: without a worker a run would wait in `queued`
  until its session ends.
- Metrics: `sandbox_desktop_runs_total{outcome}`,
  `sandbox_desktop_run_steps` (histogram), `sandbox_desktop_run_model_seconds`,
  on the agent-runs dashboard.
- Eval: `scripts/agent-eval` gains a `run` variant that sends each desktop
  task as a run, to compare with the MCP and hosted-tool variants on the
  same tasks before the switch goes on.

## Rejected alternatives

- **The loop in agentd.** agentd would then open provider credentials,
  which only outboundd does (ADR-997).
- **The loop in apid.** apid records intent and answers requests; a run
  lasts minutes and needs a worker that survives an apid restart.
- **outboundd creating the actions.** It would be a third writer of
  `sandbox_actions` and would act on sessions it does not hold.
- **Dropping old screenshots to save tokens.** It invalidates later thinking
  blocks on the models that preserve thinking; scaled screenshots keep 100
  turns affordable instead.
- **A Gregale-paid model.** No pricing decision exists for one (ADR-991).
- **A free-text help message from the model.** As in amendment 27: it would
  reach a person's inbox from Gregale's address.

## Amendment 1 (2026-12-19): a turn's actions in one call

Owner decision, 2026-12-19: fewer round trips and fewer model turns per run,
in three parts, each measured against the run without them (eval below).

1. **Grouping (agentd).** §4's later change. A turn's consecutive toolset
   members that change the screen (the clicks, `left_click_drag`,
   `mouse_move`, `left_mouse_down`/`up`, `scroll`, `type`, `key`) run as one
   `desktop_steps` action (ADR-20261124075005 amendment 23), at most
   `SandboxDesktopActionStepsMax` steps typing at most
   `SandboxDesktopActionTypeMaxChars` together; a longer chain is cut into
   several. A `screenshot` or `zoom` right after the chain is folded in: the
   action keeps its screenshot (taken after the last step settles, amendment
   14), and that block answers with it. The steps settle between them (`act
   --wait`), so a menu a click opens is drawn before the next step. A member
   that agentd refuses (a point off the screenshot, a modifier key) ends the
   chain before it and answers as today. The action's `Idempotency-Key` is
   `run:<run_id>:<step>:g<n>`, `n` its first block, so a retried hand-off acts
   once; the `g` keeps it apart from a replica without grouping, which keys
   block `n` alone. Screenshots (screenshot, zoom, the screen after help) key
   `…:shot`, as they now ask vmmd for the screen and older replicas recorded
   them without. Each block still gets its own `tool_result`: the steps done answer
   `OK`, the failed step its error (amendment 24), the rest `Not executed`,
   as §4 requires. A single member followed by a screenshot is one action
   with its screenshot, no steps.
2. **The screen after the turn (agentd).** A turn whose last block changes
   the screen gets the screen after it: that action (or the steps) keeps its
   screenshot and the block's `tool_result` carries it, scaled as a
   screenshot's is. The model needs no turn, and no block, to look.
3. **The prompt (outboundd).** The system prompt asks the model to send, in
   one turn, every action it can plan from one screenshot (a field, its text,
   tab, the next field, enter), and says the screen comes back after the
   turn's last action, so it calls `screenshot` only to look without acting.

Switches, both off by default (part 3 and its switch removed by amendment 2): agentd `FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS`
(parts 1 and 2), outboundd `FAAS_OUTBOUNDD_SANDBOX_DESKTOP_RUN_STEPS` (part
3). Turn agentd's on first: a prompt promising the screen with agentd not
sending it costs the model a `screenshot` turn, nothing worse. No API, row or
billing changes: `desktop_steps` rows count against the session's action cap
as one action each.

## Amendment 2 (2026-12-20): the batch prompt is removed

Amendment 1's eval ran on the EC2 test host (7 tasks of
`desktop_tasks.json`, `claude-sonnet-5-5`, one run each):

| Arm | Success | Model calls | Actions | Cost | Agent time |
|---|---|---|---|---|---|
| neither part | 6/7 | 10.3 | 26.9 | $0.026 | 39 s |
| parts 1–2 (grouping) | 7/7 | 9.1 | 16.1 | $0.020 | 34 s |
| parts 1–3 (grouping + prompt) | 7/7 | 9.0 | 15.6 | $0.021 | 34 s |

Grouping cut the platform actions per task by about 28% (most of the model
calls, cost and time gap is the one task that failed without it). The prompt
of part 3 changed nothing over grouping alone, so it is removed with its
outboundd switch `FAAS_OUTBOUNDD_SANDBOX_DESKTOP_RUN_STEPS` (never set in a
deployment) and the eval's `run-batch` variant. The prompt stays §3's, and
agentd still returns the screen after a turn's last action (part 2). Parts 1
and 2 stay behind agentd's `FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS`.

## Amendment 3 (2026-12-21): OpenAI computer use

Owner decision, 2026-12-21: a run may name one of the account's OpenAI
integrations as well as an Anthropic one. outboundd calls OpenAI's Responses
API with its native computer tool; the run's own tools stay. Everything after
the model call is unchanged: agentd acts, the same switches gate it, and the
gateway meters and caps the calls under the `sandbox_desktop_run` caller.

1. **Request.** `POST /v1/responses` through the integration with `tools`
   `[{"type":"computer"}]` plus `request_help` (and `type_secret`) as strict
   function tools, §3's prompt as `instructions`, the goal as the first user
   message, `max_output_tokens` as §3's. The call is stateless: `store` false,
   `include` `reasoning.encrypted_content`, and every step's output items go
   back unchanged with their results, as §3 keeps the Messages history. No
   response is kept at OpenAI under the customer's key, and no
   `previous_response_id` ties the run to it.
2. **A turn.** The step's content is the response's output items (reasoning,
   messages, `computer_call`, `function_call`). agentd reads a
   `computer_call`'s `actions` as toolset members: `click` (left, right,
   wheel), `double_click`, `move`, `type`, `keypress` (key names mapped to the
   desktop's), `scroll` (pixels as wheel clicks, 100 a click, one member per
   axis), `drag` (two points `left_click_drag`, more points press, move
   through them, release), `wait` (2 s), `screenshot`. Back/forward buttons
   and held modifier keys are refused as §4 refuses them. Each call ends with
   a screenshot (its own last `screenshot` action, or one added) that runs
   even after a failed action, because the call is answered with the screen. Block IDs are `<call_id>#<n>`, `#shot` for that
   screenshot, so §4's idempotency keys and amendment 1's grouping apply as
   they are; a failed group leaves the screenshot to run on its own.
3. **Results.** Each `computer_call` gets a `computer_call_output` with its
   screenshot (`detail` `original`, the scaled screenshot of §4 whose points
   agentd maps back); each function call a `function_call_output` with its
   text. What failed or did not run, and a screen a function call brought
   back (help), follow in one user message. A screen that could not be
   captured is sent as a blank image with a note to take a screenshot.
4. **Safety checks.** A `computer_call` with `pending_safety_checks` runs
   none of its actions: it becomes `request_help` (reason `confirmation`)
   and the screenshot. After the person hands the desktop back, its output
   acknowledges the checks and tells the model its actions did not run.
5. **Answer.** A response with no calls ends the run with its output text,
   checked against the schema as §3 checks it. A refusal content part fails
   the run as `sandbox_desktop_run_refused`; `incomplete` for
   `max_output_tokens` fails it as cut off.

The model is the caller's, as §3 has it: any OpenAI model that takes the
computer tool. Open until checked with a key (the owner has none yet): that
stateless resend with encrypted reasoning is accepted, that function tools sit
beside the computer tool, and the acknowledgement field's name. A scripted
metal check covers agentd and the request built from real results. The model
eval (desktop_tasks.json against amendment 2's Anthropic numbers, on the test
host) and a production run on the owner account follow once a key exists.
Runs stay behind the owner-only `agents` capability flag, so no new switch.

## Amendment 4 (2026-12-21): a beta capability, with active runs capped per account

Runs leave the owner-only `agents` flag for a capability of their own, so
they can open as a beta without opening the rest of `agents`.

1. **Capability.** `desktop-runs` in `pkg/productcap/catalog.json`: a child
   of `agents` (released only while `agents` is), maturity beta, Pro and
   Scale (the plans with desktops, `SandboxDesktopEnabled`). It owns starting
   and listing runs (`/v1/sandboxes/{id}/runs`), the CLI's
   `sandbox-desktop run` and the MCP tool
   `gregale_start_sandbox_desktop_run`. While apid's
   `FAAS_SANDBOX_DESKTOP_RUNS` switch is off, `GET /v1/capabilities` lists it
   as unavailable and in `hidden_capabilities`, so the CLI and the MCP server
   drop the command and the tool the route would refuse with
   `sandbox_desktop_run_unavailable`.
2. **Active runs per account.** §9 bounds a run and a session, but not an
   account: each session takes one active run, and an account may have many
   desktops. `SandboxDesktopRunsActiveMax` (`pkg/api/limits.go`: Free 0,
   Hobby 0, Pro 5, Scale 20) caps the runs in `queued`, `thinking`, `acting`
   or `waiting_for_person` across the account's sessions. apid counts them and
   inserts the run in one transaction under the account's agent lock
   (`LockAccountAgents`), so two creates cannot both take the last slot. A
   create over the cap answers 429 `agent_limit` with the limit, the active
   count + 1 and the plans docs URL. A retried create whose idempotency key
   already has a run returns that run, even at the cap. A session that takes
   no run (one is active, it ended, it had its 20) answers its own error
   before the cap, and a run whose session ended holds no slot.
3. **Runs in progress when the flag goes off.** They go on until they end:
   outboundd and agentd do not read the flag. Reading and cancelling one run
   (`/v1/sandboxes/{id}/runs/{run_id}` and `/cancel`, the CLI's
   `sandbox-desktop runs`, and the MCP get and cancel tools) belong to
   `agents`, so the customer can still stop a run that calls the model on
   their key; the 409 on other desktop actions names the run.

The generated `desktop_runs` flag is on by default, as every beta's is, so an
account has runs exactly when it has `agents` and apid's
`FAAS_SANDBOX_DESKTOP_RUNS` is on: accounts that use runs today keep them. The
flag withdraws runs from one account, or from all, without touching the rest
of `agents`. Amendment 3's open checks on OpenAI integrations stay open.

## Amendment 5 (2026-12-23): a wait is a step of the group

On production (rc.420) `claude-sonnet-5-5` put a `wait` between its actions
unprompted: click, wait, type, wait, screenshot. Amendment 1 lets a `wait` end
the chain, so that turn ran as three actions instead of one.

1. **The step.** A `wait` after a chain's first action joins the
   `desktop_steps` action as a `desktop_wait` step with `wait_ms`, clamped as
   §4 clamps a `wait`. The step runs no command: vmmd pauses for the full
   time. The settle wait between steps does not replace it, because a program
   may show its window after the screen was already quiet. As the last step it
   comes before the action's screenshot, so a turn ending in click, wait now
   answers with the screen after the wait (amendment 1 §2).
2. **What stays alone.** A `wait` with no action before it in the chain, and
   one with neither a step nor a `screenshot` or `zoom` nor the turn's end
   after it, is paused by agentd as before.
3. **Bounds.** A wait counts toward `SandboxDesktopActionStepsMax`, and an
   action's waits pause at most `SandboxDesktopStepsWaitMaxMS` (30 s)
   together, within `SandboxDesktopStepsTimeoutSec`; past either the chain is
   cut there.
4. **Not an agent's step.** `desktop_wait` is no action kind and not one of
   `SandboxDesktopStepKinds`: `gregale_desktop` and the MCP act tool do not
   offer it.
5. **Rollout.** The relay needs no change: the kind passes through schedd and
   the pause travels in the step's `settle_ms`. A vmmd from before refuses the
   kind, and with it the whole action, so agentd's
   `FAAS_AGENTD_SANDBOX_DESKTOP_RUN_WAIT_STEPS` is off by default and goes on
   after every agent-run node has the release.

## Amendment 6 (2026-12-24): a run notifies each time it asks

1. **Each request notifies.** While a run is `acting`, `desktop_request_help`
   notifies the account holder every time. Amendment 27 §1.3's limit of one
   notification per `SandboxBrowserChallengeNotifyIntervalSec` left a run's
   second request within 15 minutes waiting for a person nobody had told. A
   run cannot flood them: it parks until the desktop is handed back, and its
   turns are capped. The limit stays for an agent that drives the desktop
   itself. agentd records the request before it finishes the action, so the
   run cannot park first and fall under the limit.
2. **A request can open a turn.** A turn whose only call is `request_help`
   parks with an empty result list. It was stored as JSON `null`, which the
   column refuses, so the run never reached `waiting_for_person`.

## Amendment 7 (2026-12-27): a run that opens its own desktop

`POST /v1/desktop-runs` takes a goal and what shapes a desktop, and answers
the queued run. It is ADR-20261223230500 §6 for desktops.

1. **One transaction.** The session is admitted as `POST /v1/sandboxes` with
   preset `desktop` admits it, with the same plan checks, and its run is
   queued with it: past `SandboxDesktopRunsActiveMax` neither exists. The model's
   first turn is asked for while the desktop starts, and its actions wait for
   the session to be ready, so a desktop that fails to start can cost one
   model call.
2. **The session ends with the run**, whether it succeeds, fails or is
   cancelled: agentd closes it with outcome `run_ended`. It lives as long as
   the plan allows unless `lifetime_s` says less, and otherwise closes when
   idle as `gregale_desktop`'s does.
3. **The live views stay exposed.** A browser session's live view is served
   without a preview port; a desktop's is ports 6080 and 6081, and a run that
   asks for help needs a person to open one. They are private, as on every
   desktop.
4. **Session fields.** `resolution`, `desktop_profile`, `network` (as a
   session's, `web` by default), `locale`, `timezone`, `ram_mb`, `record`,
   `lifetime_s`, `labels` and typed `credentials`. Brokered credentials are
   refused, as a run cannot use one. So are the browser run's `view`,
   `confirm`, `recipe`, `inputs` and `skip_answer`.
5. **Switches and plans.** The `desktop-runs` capability and
   `FAAS_SANDBOX_DESKTOP_RUNS` govern both ways to start a run. Reading and
   cancelling use the session's run routes.
6. **Clients.** `gregale sandbox desktop run` without a sandbox ID,
   `gregale_start_sandbox_desktop_run` without `sandbox_id`, and
   `client.desktopRuns` in the agents SDK.

## Amendment 8 (2026-12-27): files a one-call run leaves

A one-call run (amendment 7) could export a report and lose it: its desktop,
and every file on it, is deleted when the run ends.

1. **An output folder.** Before the run's first action agentd has vmmd make
   `/workspace/outputs`, and link the desktop's `~/Downloads` to it so the
   browser downloads there. A desktop with a saved profile keeps its own
   Downloads folder: the link would be saved in the profile and point nowhere
   on its next desktop. The system prompt names the folder and says that only
   its files outlive the desktop. Runs on a caller's own session are
   unchanged, prompt included: their files stay on the session. If the link
   cannot be made after three tries, the run's next prompts say that downloads
   stay in `~/Downloads`, as with a saved profile.
2. **The run ends with its files.** When the model is done, outboundd stores
   how the run ends in `ending` and hands it back `acting`. agentd has vmmd
   store the folder, then ends the run with the files. So a caller that waits
   for the end, and the `sandbox.run.finished` event, never see an ended run
   whose files are still to come, and the desktop cannot close first. A run
   that took no step has no files and ends at once.
3. **An answer is never lost to a file.** If the folder cannot be stored, the
   run ends as it was to, with `files_error`. If the desktop ends meanwhile,
   the sweep of ended sessions does the same. A run agentd fails itself (the
   session's action cap, nobody answering a request for help) is held the same
   way, so it keeps its files too. A run that is cancelled, or whose desktop
   reaches its lifetime, keeps none; what a collect had already stored for it
   is deleted by agentd's sweep an hour later.
4. **What is kept.** At most `SandboxDesktopRunFilesMax` regular files, of
   `SandboxDesktopRunFilesMaxMB` together, in the order of their paths. Links,
   empty files, unfinished downloads and names with control characters are
   left out and counted in `files_left_out`. The guest chooses the names, so
   the storage keys are numbers and the names live only in the run's row; the
   size and SHA-256 are the host's own count.
5. **Reading them.** The run lists `files`, and
   `GET /v1/sandboxes/{id}/runs/{run_id}/files/{name}` serves one, always as
   an attachment. agentd deletes the contents
   `SandboxDesktopRunFilesRetentionDays` after the run ends; the run still
   lists them.
6. **The action.** `desktop_run_files` runs in vmmd, so the desktop image does
   not change. It is not one of `SandboxDesktopActionKinds`: only agentd sends
   it. It does not count toward the session's actions.
7. **Rollout.** apid's `FAAS_SANDBOX_DESKTOP_RUN_FILES` decides as a run is
   recorded, and is off by default. It goes on after agentd, outboundd and
   every agent-run node's vmmd have the release. An older vmmd refuses the
   action, and the run ends with `files_error`. A held run that an older
   agentd sends back to the model is not claimed again, so it costs no call;
   the sweep ends it.

Agent artifacts (ADR-20261214153100) were not reused: they belong to an agent
thread and are at most 8 MiB each. A workspace snapshot was not either: it is
one archive for starting a session, not files to download.

## Amendment 9 (2026-12-29): files a one-call run starts with

A one-call run (amendment 7) could not be about a file: its desktop starts
empty, and a caller can only add files to a session they opened themselves.

1. **A workspace snapshot.** `POST /v1/desktop-runs` takes `snapshot_id`, a
   snapshot the desktop starts with in `/workspace`. A client uploads the
   files as one archive with the existing `POST /v1/sandbox-snapshots/source`,
   which already checks the archive, counts it toward the account's quota and
   answers the same snapshot for the same files. There is no new storage.
2. **Which files.** `files` names at most `SandboxDesktopRunInputFilesMax`
   files or folders of it. They are kept on the run (`input_files`) and named
   in the goal's message with their full path, as a file dialog wants it.
   Without `files` the message says only that the files are in `/workspace`.
   A name in `outputs/` is refused: that folder is what the run leaves. A
   snapshot that has the folder loses it on the desktop before the run starts,
   so an earlier run's files are not taken for this one's.
3. **Kept while used.** A snapshot expires `SandboxSnapshotRetentionDays`
   after its upload. Each run, batch or schedule that takes one moves that to
   the same time from now. A schedule moves it to that long after its next
   time, whenever it is saved or due, so a monthly or yearly one keeps its
   files between runs.
4. **Clients.** `gregale sandbox desktop run --file PATH` takes files and
   directories; links inside a directory are left out, as they can point
   anywhere on the caller's computer. The MCP tool takes `files` with their
   contents, at most `SandboxDesktopRunInlineFilesMaxBytes` together, or a
   `snapshot_id`. The agents SDK takes `files` or `snapshot`.
5. **Rollout.** `FAAS_SANDBOX_DESKTOP_RUN_FILES` (amendment 8) governs both
   directions. Off, a request with `snapshot_id` is refused; it is not run
   without its files.

The upload needs an account-wide key, as it does today. A narrower key can
start runs from a snapshot it is given.

## Amendment 10 (2026-12-29): batches and schedules of desktop runs

ADR-20261226110000 starts browser runs for a list of inputs and at set times.
The same work comes up on a desktop: enter each of these invoices, export this
report every morning.

1. **The same machinery.** `/v1/desktop-run-batches` and
   `/v1/desktop-run-schedules` take a one-call desktop run in `run` and answer
   as the browser routes do. Their rows are in the same tables with
   `kind = 'desktop'`, and one worker starts both. A row's own route is the
   only one that reads, cancels or deletes it.
2. **Inputs.** `{{name}}` is filled in the goal. Every run of a batch starts
   with the same files, so an input names the one a run is about:
   `Enter invoices/{{file}}`.
3. **Shared limits.** Browser and desktop share
   `SandboxBrowserRunSchedulesMax`, `SandboxBrowserRunItemsWaitingMax` and an
   account's schedule names. A schedule whose name the other kind has is
   refused with `run_schedule_name_taken`. The active-run limits stay apart.
4. **Files left.** Each run keeps its own (amendment 8).
   `gregale sandbox desktop batches download` saves them under the run's
   number.
5. **Rollout.** `FAAS_SANDBOX_DESKTOP_BATCHES` on apid, off by default, needs
   `FAAS_SANDBOX_DESKTOP_RUNS`. It goes on only when every apid has the
   release: an older one does not know `kind` and would start a desktop row as
   a browser run, which fails. Switched off again, apid starts nothing more,
   but stored batches and schedules can still be read, cancelled and deleted.
   Waiting desktop runs then take none of the places browser runs share, and
   end after a day.

## Amendment 11 (2026-12-31): a wait before the screenshot ends when the screen is quiet

On production (rc.425), 20 real tasks with `claude-sonnet-5-6` spent 491 s of
their 1,397 s in the waits the model asks for. The recorded actions of the 19
that passed were replayed without a model and the screen was sampled
through each wait: of 207 waits, 169 changed nothing on the screen, and 154
(379 s of 481 s) were the last step before a screenshot.

1. **The rule.** With the switch on, a `desktop_wait` that is the last step
   of its group ends once the screen has not changed for 0.4 s, after 0.8 s
   at least and `wait_ms` at most. Every change counts, however small: a
   loading page's spinner changes every 0.04 s or so and holds the wait, a
   blinking text cursor every 0.4 to 0.5 s does not.
2. **What it costs.** In the replay it saved 244 s of the 379 s, about a sixth
   of the runs' time, and 17 screenshots would have differed from the ones
   after the full wait: by the clock, the text cursor or Chromium's fading
   "Sign in" label, never by anything of the task. A program that starts
   slowly and shows nothing meanwhile can still be missed. The model then
   sees the unchanged screen and waits again; a `wait` that opens a turn is
   no step of a group and keeps its whole time. Replayed with `wait-quiet`
   itself, 133 such waits took 124 s instead of 358 s, and every task ended
   as it did with the full waits.
3. **Only the last wait.** A wait between two steps keeps its time. The step
   after it would act on a screen nobody has looked at, and those waits are
   a fifth of the time.
4. **Who measures.** The guest does, with `gregale-desktop wait-quiet
   --max-ms N`: reading the screen from vmmd would be a call per sample. The
   processor's load was tried as a second signal and dropped, because late
   changes came while it was idle.
5. **Rollout.** The step carries `until_quiet`. An older schedd or vmmd drops
   the field, and an older desktop image refuses the command, and each then
   waits the whole time, so there is no order to keep.
   `FAAS_AGENTD_SANDBOX_DESKTOP_RUN_QUIET_WAITS` on agentd is off by default
   until the same tasks have been run with it.

## Amendment 12 (2027-01-01): a run says whether it reached its goal

A run is `succeeded` when the model ends it with an answer, also when the
answer is "I could not sign in". A caller had to read the text to notice.

1. **Who says it.** The model does, in the first line of its final answer:
   `GOAL: reached`, or `GOAL: not reached - ` with the reason. outboundd takes
   the line out and stores `goal_reached` and `goal_problem` (at most
   `SandboxDesktopRunGoalProblemMaxChars`). It is the model's own judgement,
   not a check. A tool for it would cost a model call per run, and a field in
   the answer would change the customer's schema.
2. **The state stays.** `succeeded` still means the run ended with an answer,
   so a caller that reads the state sees no change. An answer without the line
   is kept as it is, and `goal_reached` is absent. So is it for a recipe
   repeated with `skip_answer`, which has no model call, and for a run that
   ended without an answer.
3. **With a schema** the line comes before the JSON. When the model answers
   again because the JSON did not match, a second answer without the line keeps
   what the first one said. A run that then fails with
   `sandbox_desktop_run_invalid_output` has it too.
4. **Where it shows.** On the run, on each item of a batch, as the batch's count
   `goal_not_reached` (those runs also count as succeeded) and in
   `sandbox.run.finished` (ADR-20261210083328 amendment 3). A run with
   `goal_reached` false does not save as a recipe.
5. **The CLI exits 1** for such a run, after printing its answer, because a
   script reads the exit code. This changes what `run` and `runs get` return
   today. Reading a batch still exits 0.
6. **Rollout.** No switch. The columns come first. An outboundd or agentd from
   before the amendment leaves them empty.

## Amendment 13 (2027-01-01): one list of an account's runs

Runs could be listed for one session only, so a client that showed recent runs
had to read every session first.

1. **Route.** `GET /v1/desktop-runs` lists the account's desktop and browser
   runs, newest first, with `kind` (`browser` or `desktop`), `state`, `limit`
   (50, at most 100) and `before`. A run is a browser run when it has a view.
   There is no browser list of its own: an account with `desktop-runs` can start
   a run on its browser session without having `browser-runs`, and would not see
   that run.
2. **What is left out.** The list omits a run's answer, data and schema;
   `result_url` reads them. Runs of Gregale's own repair sessions do not show,
   and runs of a session linked to an app show only to a caller who can read
   apps.
3. **Access.** The route needs sandboxes read scope. It keeps working with runs
   switched off, like the other reads of a run.
