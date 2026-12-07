# ADR-20261206152828 · Sandbox browser sessions: JavaScript dialogs

- **Status:** proposed (owner decisions, 2026-12-06: default "auto-answer + report", override "session policy + per-action", live view "show to the human", surfaces "API + CLI, SDKs, agent tool + MCP")
- **Date:** 2026-12-06
- **Amends (when accepted):**
  - ADR-20261116182615 §1 (`browser` create options): `dialogs`.
  - ADR-20261128180713 §3 (browser actions): a `dialog` field on page
    actions and a `dialogs` / `dialog_open` report in their result.
  - ADR-20261128180713 §1 (live view): the person in control answers
    dialogs.
- **Builds on:** ADR-20261206083500 (network and console capture: the
  `start` process's watch of every page, its unix socket and the console
  log), ADR-20261204171327 §3 (settings travel in the start command's
  environment).

## Context

A page may open a JavaScript dialog: `alert`, `confirm`, `prompt`, or the
"Leave site?" prompt a `beforeunload` handler asks for. Chromium blocks the
page's script until the dialog is answered, and a headless browser has
nobody to answer it. Nothing in the sandbox browser answered one, so a
click that opened a `confirm` never returned: the action ran to its
timeout, and every later action on that tab hung too, because reading the
page runs script. Agents hit this on real sites (delete buttons, unsaved
form warnings, legacy alerts).

## Decision

### 1. The browser answers dialogs itself (`auto`)

`gregale-browser start` already attaches to every page, in every context,
for capture (ADR-20261206083500 §1). It now also listens for
`Page.javascriptDialogOpening` there and answers by the session's policy,
at once:

| dialog | `auto` (default) |
|---|---|
| `alert` | OK |
| `confirm` | Cancel |
| `prompt` | Cancel |
| `beforeunload` | Leave (the navigation goes ahead) |

Cancel is the safe answer for questions: it never confirms "Delete
account?". OK on an alert and Leave on `beforeunload` lose nothing the
caller asked for.

In a context a client created over CDP (Playwright's `newContext`), the
client may answer its own dialogs, and Playwright always does. There
`start` waits `SandboxBrowserDialogClientGraceMs` (10 s) before applying
the policy, so a client's handler is never beaten to it; a dialog nobody
answered in that time still gets one.

### 2. Session policy: `dialogs`

`POST /v1/sandboxes` takes `dialogs` on a browser session (not desktop):

- unset is `auto` (§1);
- `accept`: OK on every dialog, and a prompt gets its default text;
- `dismiss`: Cancel on every dialog (an alert closes; `beforeunload` stays
  on the page);
- `leave`: `start` answers nothing. A dialog stays open until an action
  answers it (§3), a person in the live view does (§5), or a CDP client
  does.

It is stored as `sandbox_sessions.browser_dialogs` (NULL is `auto`), shown
on reads, copied by forks and kept across resume. vmmd passes it to the
guest as `GREGALE_BROWSER_DIALOGS`.

### 3. Per-action answer: `dialog`

Every page action kind (all but the capture reads) takes an optional
`dialog: {accept: bool, text?: string}`:

- If a dialog is open on the action's tab when the action starts, the
  action answers it first and then does its work.
- Otherwise it answers the first dialog the action's tab opens while the
  action runs. Later dialogs in the same action get the session policy.
- `text` goes with `accept` and answers a `prompt`, at most
  `SandboxBrowserDialogTextMaxChars` (1000) characters.
- When the action opens a page (a `target=_blank` link, `window.open`) and
  moves to it, the opened tab is the action's tab from then on: an answer
  not yet used moves with it, and the blocked-tab check below watches it.

The action tells `start` over the capture socket, which arms the answer
for that tab until the action ends. So the one place that answers dialogs
is `start`, and an action and the policy never race.

### 4. Every dialog is reported

- **Action result:** `dialogs` lists the dialogs that opened or were
  answered during the action, on any tab: `type`, `message` (cut to
  `SandboxBrowserCaptureTextMaxChars`), `url`, `default_prompt` for a
  prompt, `answer` (`accepted`, `dismissed` or `open`) and `by` (`policy`,
  `action`, `person`, `client`). A prompt's answer text is not echoed.
- **Blocked tab:** when the action's tab still has a dialog open at the
  end (`leave`, or a person is answering), the page can't run script. The
  action returns `dialog_open` (the dialog) with the tab's URL and title,
  instead of a snapshot. Under `leave`, a later action on the tab without
  `dialog` returns the same thing at once, instead of hanging. A
  `snapshot` with `dialog` answers it. The dialog in `dialog_open` is not
  listed again in `dialogs`.
- **Several at once:** a page and its out-of-process iframes may each have
  a dialog open on one tab. `start` keeps each until it is answered or
  closes, and answers or reports the oldest first.
- **Console capture:** each dialog is a console entry, `source: "dialog"`,
  level `info`, for example `confirm "Delete this item?" → dismissed
  (policy)`.
- **Recording:** the session recording's timeline gets a `dialog` event.

### 5. A person in control answers in the live view

While a person holds control in the live view (ADR-20261128180713 §1),
`start` answers nothing. The live view shows the active tab's open
dialog to the person in control: its message, OK and Cancel, and an input
box for a prompt. Viewers who only watch see a note that a dialog is
open. When the person hands back control, or their reload grace runs
out, any dialog still open gets the session policy (`leave` keeps it
open). Actions are refused while a person holds control, as before.

### 6. Surfaces

- API: `dialogs` on create; `dialog` on actions; `dialogs` and
  `dialog_open` in results.
- CLI: `gregale sandbox session create --dialogs`; `gregale sandbox
  browser respond <id> accept|dismiss [--text]` answers the open dialog
  (a snapshot action carrying `dialog`).
- SDKs: agents-sandbox (TS) `dialogs` and an action `dialog` option;
  Python e2b shim `dialogs=` and `browser_answer_dialog(accept, text)`.
- `gregale_browser` agent tool: `dialogs` on `open`, `dialog` on actions.
- Hosted MCP: `dialogs` on `gregale_create_sandbox`, and
  `gregale_sandbox_browser_handle_dialog` (as Playwright MCP's
  `browser_handle_dialog`).

### 7. Limits

In `pkg/api/limits.go`: `SandboxBrowserDialogTextMaxChars` (1000),
`SandboxBrowserDialogClientGraceMs` (10 000), `SandboxBrowserDialogLogMax`
(100 dialogs kept for reports). Dialogs add no billing.

## Consequences

- Agents no longer hang on dialogs, and they see what was asked and how
  it was answered.
- A CDP client that answers its own dialogs in the session's own context
  races `start`, and its answer may fail with "no dialog is showing". It
  should create the session with `dialogs: leave`. Clients in contexts
  they created are not affected (§1).
- **Version skew:** units release independently.
  - An older guest refuses an action's `--dialog` flag and ignores
    `GREGALE_BROWSER_DIALOGS`.
  - An older vmmd, schedd or agentd drops the new proto fields, so the
    session gets `auto` and an action's `dialog` is not applied until the
    node is updated.
  - An older apid never sends them.
- **Rollout:** migration → apid → agentd/schedd/vmmd → agent-base image →
  CLI/SDKs. There is no feature switch.

## Alternatives

- **Accept everything:** gets further on sites, but confirms destructive
  questions on the agent's behalf.
- **Leave every dialog to the caller:** the most control, but every caller
  has to handle it, and one that doesn't hangs as before. It remains as
  the `leave` policy.
- **Answer in each action's process:** the policy would not cover dialogs
  that open between actions or from a CDP client, and it would race
  `start`.
