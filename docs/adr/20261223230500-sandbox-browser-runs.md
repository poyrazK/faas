# ADR-20261223230500 · Sandbox browsers: hosted runs

- **Status:** proposed (owner decisions, 2026-12-24: page view "caller
  chooses", session "both an open session and one call", sign-in "saved
  profiles, then a person", risky steps "ask by default, the caller may turn
  it off; card entry always stays with a person")
- **Date:** 2026-12-24
- **Amends (when accepted):**
  - ADR-20261215080439 (desktop runs): a browser session takes runs too, on
    the same routes, table and workers.
  - ADR-20261202083459 amendment 1 (a browser agent asks for help): a run
    learns when the person handed back.
- **Builds on:** ADR-20261117065818 and ADR-20261128180713 (browser actions,
  live view, profiles), ADR-20261211201414 (form actions),
  ADR-20261128180713 §4 (card details stay with a person).

## Context

A desktop session takes a goal and Gregale runs the model loop. A browser
session does not: a customer writes the loop over the actions API or an MCP
client, or deploys an agent that calls `gregale_browser`. Most hosted tasks
are web tasks, and a browser gives a model more than a screen does: the page
as text, with a reference for each control.

## Decision

### 1. A run on a browser session

`POST /v1/sandboxes/{id}/runs` takes a browser session. The body is a desktop
run's (`goal`, `integration_id`, `model`, `schema`, `max_steps`) with two
fields that only a browser session takes:

| Field | Values | Default |
|---|---|---|
| `view` | `text`, `screenshots` | `text` |
| `confirm` | `ask`, `never` | `ask` |

States, the long poll, the trace, cancel, one active run per session, the
schema retry and the error codes are ADR-20261215080439's. The codes keep
their `sandbox_desktop_run_` names: they are public, and a client that handles
a desktop run handles this one.

### 2. What the model sees

- **`text`.** The model gets Gregale's own function tools: `navigate`,
  `click`, `type`, `select`, `check`, `hover`, `press`, `scroll`, `back`,
  `wait_for_text`, `wait`, `tab_open`, `tab_switch`, `tab_close`, `snapshot`,
  `screenshot`, `answer_dialog` and `request_help`. `click` says what to do
  with a confirm or prompt dialog it opens, which the session otherwise
  dismisses. Each page tool answers the page after it:
  URL, title, controls with refs, tabs and text. Any tool-calling model of an
  Anthropic or OpenAI integration works. Every tool's fields are all required,
  as OpenAI's strict function tools need.
- **`screenshots`.** The model gets the computer tools a desktop run gives
  it, on the browser's viewport. A screenshot shows only the page, so it has
  `navigate`, `back`, `tab_switch`, `tab_close`, `answer_dialog` and
  `request_help` beside them, and `click_dialog`, which clicks a point and
  answers the dialog that opens. Every answer names the page's URL and title,
  and its tabs, downloads and dialogs when it has any; `screenshot`, `zoom`
  and Gregale's own tools bring the viewport as an image. The options of a
  drop-down list are not in a screenshot, so the prompt says to choose one
  with the keyboard.

  agentd records each computer action as the `desktop_` action it is on a
  desktop, so no new kind is stored. vmmd runs it on a browser session as
  `gregale-browser act click_at`, `move_to`, `drag_to`, `mouse_down`,
  `mouse_up`, `scroll_at`, `type_text` or `keys`. The actions API still takes
  no `desktop_` action on a browser session. Text and keys are refused when
  the focus is in a payment provider's frame or card field, as `type` is;
  only Tab and Escape, which leave the field, pass.

A ref is good until the next action: each one numbers the page's controls
again. The request asks both providers for one tool call a turn, and agentd
refuses a call that uses a ref when it is not the turn's first. After a failed
call the turn's later calls are not run, as on a desktop.

### 3. Signing in, and risky steps

- A run uses the session's own profile (`browser_profile` at create), and the
  typed credentials the caller put on the session (`use: "type"`,
  ADR-20261202083459 amendment 2). `POST /v1/browser-runs` takes them as
  `credentials` and no other kind. The model gets each one's name and sites
  and `type_secret`, never a value: by ref in `text`, and into the focused
  field (the selector `:focus`) in `screenshots`, where it clicks the field
  first. vmmd and the guest apply every rule of the action, so a credential
  goes only into pages of its own sites. Without `FAAS_SANDBOX_BROWSER_TYPE_SECRET`
  a run gets none.
- At any other sign-in, a code, a CAPTCHA or card details the model calls
  `request_help`; the run goes to `waiting_for_person` and the account holder
  is notified as ADR-20261202083459 amendment 1 does. Its reasons add
  `payment`. A run waits for each request to be answered, so every request
  notifies; only one about a CAPTCHA whose own alert went out in the last
  `SandboxBrowserRunCaptchaAlertSec` does not. When the person already has
  control, the run waits for their hand-back.
- With `confirm: ask` the prompt tells the model to call `request_help` with
  `confirmation` before it orders, pays, sends, publishes or deletes. With
  `confirm: never` it may go ahead when the goal calls for it. This is
  guidance to a model, not a control; the docs say so. Card entry is not
  affected: agents cannot type into payment frames.

### 4. Knowing that the person is done

The live view already records who holds control. The guest gains
`gregale-browser act help_status [--arm]`:

- `--arm` starts a request: it writes `help.json` and removes the last end.
- A hand-back while a request is open writes `help-ended.json`
  (`handed_back`) and removes `help.json`.
- It prints what the desktop's prints: `pending`, `controlled`, `ended`.

A new action kind `browser_help_status` runs it. Only agentd sends it, the
actions API refuses it, and it counts against no action cap. agentd arms
before it asks, then checks every `SandboxDesktopRunHelpPollSec`. After
`SandboxDesktopHelpHoldSec` the run fails with
`sandbox_desktop_run_help_expired`. On a guest without the command, asking
answers the model an error, and the run goes on.

### 5. One driver at a time

While a run is active the actions API refuses page actions on the session
with `sandbox_desktop_run_active`. Reads of the capture stay open.

### 6. One call (slice 3)

`POST /v1/browser-runs` takes a run's body, a required `start_url` and the
session fields a run needs, named as on `POST /v1/sandboxes`:
`browser_profile`, `network` (mode `web`), `device`, `locale`, `timezone`,
`request_rules`, `block_resource_types`, `record`, `lifetime_s`, `labels` and
`credentials` (§3).
apid creates the session and the run in one transaction, so a run past the
plan's cap leaves no session. The model is told to start at `start_url`.

The session closes when the run ends, whatever its outcome: agentd asks for
the close within about a second (outcome `run_ended`), and its sweep covers
sessions no replica holds. The call answers the run, which names its session;
the run is read and cancelled on that session's routes, also after the
session closed. An `Idempotency-Key` replays the answer, and with another
body is refused. The route is behind the `agents` capability, like creating a
session, and the `browser-runs` capability owns it, so each account's flag
and the plans it is offered on do not follow desktop runs'. The CLI
(`gregale sandbox browser run`), the MCP tool
(`gregale_start_sandbox_browser_run`) and the SDK (`client.browserRuns`) start
it.

### 7. Limits

`SandboxBrowserRunsActiveMax` is 0/2/5/20 (Free/Hobby/Pro/Scale). It is
checked against the account's active runs on browsers and desktops together,
so a second kind of session adds no concurrency. A run's other limits are a
desktop run's. Page text per action is `SandboxBrowserSnapshotDefaultChars`,
and `snapshot` may ask for up to `SandboxBrowseMaxChars`.

### 8. Storage

`sandbox_desktop_runs` gains `view` and `confirm` (NULL on a desktop) and its
help reason takes `payment`. `sandbox_actions` takes `browser_help_status`
(kind CHECK v20). A one-call run sets `start_url` and `closes_session`. The
table keeps its name.

### 9. Rollout

- `FAAS_AGENTD_SANDBOX_BROWSER_RUNS` and `FAAS_OUTBOUNDD_SANDBOX_DESKTOP_RUNS`
  first, then `FAAS_SANDBOX_BROWSER_RUNS` on apid, off by default.
- apid's goes on once every agentd, outboundd and vmmd runs this release and
  the agent-base image with `help_status` is staged. An older outboundd would
  give the run a desktop's tools, and an older agentd would leave it acting.
- Slices: (1) `text` on an open session, (2) `screenshots`, (3) one call.

## Rejected alternatives

- **A table, routes and worker of its own.** The states, claims, sweeps and
  account cap would exist twice, and the cap has to count both.
- **Browser action kinds of their own for points and keys.** They would
  repeat the desktop kinds' fields and checks, and need a new kind CHECK.
- **One `browser` tool with an action field.** Most fields would be optional,
  which strict function tools do not take, and models fill them in wrongly.
- **Refusing risky steps in the guest.** A click does not say what it does.
  Request rules already let a caller block hosts or methods for real.
- **Seeing the hand-back by retrying an action until it is not refused.** A
  person who takes over and hands back between two checks would be missed.

## Amendment 2026-12-31: the text view can drag

**Context.** In a test of 20 longer errands on practice sites, the text view asked a person for help with the one that needs a drag. It had no tool for it, and the two boxes are not controls, so they have no refs either. The screenshots view did the errand in two steps.

- The text view gets `drag` (`x`, `y`, `to_x`, `to_y`), in pixels of its latest screenshot. agentd runs it as the screenshots view's `left_click_drag`: the same `desktop_drag` action on the viewport, with the same scaling and bounds check. Its answer is the page's text, as for the view's other tools. No new action kind, image or switch.
- Points instead of refs, because most things a page lets a person drag are not controls. The cost is a screenshot, which the view already has.
- A recipe (ADR-20261226090000) does not keep a drag: a point says nothing about what is there on another day. Saving a run that dragged is refused, as for the screenshots view.
- An older agentd refuses the call as an unknown tool, and the model goes on without it.
