# ADR-20261211201414 · Sandbox browser sessions: form and page actions

- **Status:** proposed (owner decisions, 2026-12-11: actions "select and
  check, hover and double/right click, upload, drag and wait", upload
  source "/workspace only", targeting "snapshot ref plus a CSS selector",
  surfaces "everywhere")
- **Date:** 2026-12-11
- **Amends (when accepted):** ADR-20261128180713 §3 (browser actions):
  two kinds, `drag` and `check`; click's button and click count; two wait
  conditions, `selector` and `network_idle`; a CSS `selector` beside `ref`
  on every element action; and the actions API from the CLI and the
  Python SDK.
- **Builds on:** ADR-20261128180713 §3 (the HTTP actions API, the
  snapshot-and-ref model, the one-action-at-a-time queue, values after
  `--` as single argv entries), ADR-20261202083459 §4 (Playwright MCP
  tools as `mcp` actions), ADR-20261210083758 §1 (a CSS selector checked
  in apid and vmmd and passed to the guest base64).

## Context

ADR-20261128180713 §3 gave browser sessions `select`, `hover`, `wait`,
`upload` and tabs beside navigate, click, type, press, scroll and back.
Agents and scripts driving real sites still stall on five things:

1. **Double and right click.** Editors open a cell on a double click;
   file managers and grids open a menu on a right click. `click` sends one
   left click.
2. **Drag.** Sortable lists, kanban boards, sliders and upload drop zones
   move only under a drag. Nothing sends one.
3. **Checkboxes.** `click` toggles, so a caller that wants a box ticked
   must read its state first and a retry may untick it. Custom checkboxes
   (`role=checkbox`, `aria-checked`) are common.
4. **Waiting for a page that loads in parts.** `wait` takes text, a URL
   fragment, a ref disappearing, the load event or a fixed time. A
   single-page app that renders a result list after an XHR has no load
   event and often no text the caller knows in advance.
5. **Elements the snapshot did not number.** A snapshot numbers at most
   150 visible interactive elements. On a long page, or for an element
   that appears only after a hover, there is no ref, and a script author
   who knows the page's markup cannot say `#checkout`.

The CLI has no way to run a browser action except the special ones
(screenshot, pdf, extract, state), and the Python SDK has helpers for
those but no general action call. TypeScript (`browserAction`), the HTTP
API, MCP and the agent tool already take every kind.

## Decision

### 1. Targets: a ref or a CSS selector

Every action that acts on an element (`click`, `hover`, `type`, `select`,
`upload`, and the new `drag` and `check`) takes either `ref` (from the
last snapshot, as today) or `selector`, never both. A selector is 1 to
`SandboxBrowserSelectorMaxChars` (500) printable characters, checked in
apid, the store and vmmd, and sent to the guest base64 after a flag, so
no caller text reaches a shell or a page script as code.

The guest runs `querySelectorAll` in the active tab and takes the first
match that is rendered (a non-empty box, not `visibility: hidden`); it
scrolls that element into view like a ref. An invalid selector, or one
with no rendered match, fails the action with a message saying which. The
guest marks the match with its own attribute, so a selector never
renumbers the snapshot's refs.

### 2. Click: button and click count

`click` takes `button` (`left`, the default, `middle` or `right`) and
`click_count` (1, the default, to 3). A double click sends the press and
release pairs with click counts 1 then 2, as a person's does, so both
`click` and `dblclick` listeners fire. A right click lets the page's
`contextmenu` handler run; Chromium's own context menu is not drawn in a
headless session.

### 3. `drag`

`drag` takes a source (`ref` or `selector`) and a target (`to_ref` or
`to_selector`). The guest presses the mouse on the source's centre, moves
in steps to the target's centre and releases. HTML5 drag and drop
(`draggable` elements, drop zones) does not start from synthetic mouse
events in Chromium, so the guest also turns on CDP's drag interception
for the action: when the page starts a native drag, it replays it with
`Input.dispatchDragEvent` (enter, over, drop) at the target, as
Playwright's Chromium driver does. Pointer-event libraries (sortables,
sliders) see the mouse moves.

### 4. `check`

`check` takes a target and `checked` (true or false). The guest reads the
element's state: an `<input type=checkbox>` or `radio`, or an element
with `role` `checkbox`, `radio`, `switch` or `menuitemcheckbox` and an
`aria-checked`. Already in the asked state, the action does nothing.
Otherwise it clicks the element's centre (a `<label>` wrapping a hidden
input is clicked as the page's user would) and reads the state again; if
it did not change, the action fails. Unticking a radio button is refused:
another option is chosen instead. An element that is none of these fails
the action.

### 5. Two wait conditions

`wait` gains `wait_for: selector` (until an element matching `selector`
is rendered) and `wait_for: network_idle` (until the tab has had no
request in flight for 500 ms; requests the tab started before the action
began are not seen, so an action that begins mid-load waits for the load
event too). Both end within the action's timeout like the other
conditions and report `wait_met`.

### 6. MCP and the agent tool

`browser_drag` joins the Playwright MCP tools an `mcp` action may call,
with the pinned `@playwright/mcp` version's arguments (start and end
element descriptions and targets). `browser_click` already takes
`doubleClick` and `button`. The `gregale_browser` agent tool gains
`drag` and `check`, `selector`, `button`, `click_count`, `to_ref`,
`to_selector`, `checked` and the two wait conditions; it still has no
`upload` (an agent thread has no workspace).

### 7. CLI and Python SDK

`gregale sandbox browser action run <session> <kind>` posts any browser action
kind with flags for its fields (`--ref`, `--selector`, `--url`, `--text`,
`--value` repeated, `--path` repeated, `--button`, `--clicks`, `--to-ref`,
`--to-selector`, `--checked`/`--unchecked`, `--wait-for`, `--wait-ms`,
`--tab`, `--screenshot FILE`), waits for it to end and prints its result
(`--json` for the action as JSON). The Python SDK's `Sandbox` gains
`browser_act(kind, **fields)`, which runs an action to its end and returns
its result, raising on a failed action. The TypeScript SDK's
`browserAction` takes the new kinds and fields.

### 8. Storage and versions

`drag` and `check` are new `sandbox_actions` kinds (kind CHECK v13,
`NOT VALID` then validated). The new fields are in the action's `args`
JSON and on the schedd and vmmd stream messages as new proto fields;
`button` reuses the args field desktop clicks already have.

Older components refuse what they do not know, except one: an older vmmd
would ignore `selector`, `button` and `click_count`, and click with no ref
or click once. So apid admits every part of this ADR only behind
`FAAS_SANDBOX_BROWSER_FORM_ACTIONS=1`, turned on after vmmd and the agent
base image carrying the new `gregale-browser` are released. Off, apid
refuses them with `sandbox_browser_form_actions_unavailable`, the agent
tool does not offer them, and MCP refuses `browser_drag`.

## Consequences

- One action per drag, double click or checkbox, and no snapshot needed
  for an element a selector names. Actions still count against the
  session's action cap, still wait while a person holds control, and are
  still recorded on the session's timeline.
- A selector is page markup the caller chose; a page can change its
  markup. Refs remain the model's default; selectors are for scripts.
- Native drag and drop replays the page's own drag data at the target; a
  page that checks pointer coordinates during `dragover` sees the
  target's centre only.

## Alternatives considered

- **A `dblclick` and a `right_click` kind.** Two more kinds for what is a
  field of a click, unlike Playwright and CDP.
- **Selectors with Playwright's engines (`text=`, `role=`).** The guest
  drives Chromium over raw CDP, not Playwright, for the non-MCP actions;
  CSS is what `querySelectorAll` takes. Text matching stays the job of a
  snapshot and its refs.
- **Making `check` a `click` with a `checked` field.** A click that may
  not click reads badly in logs and timelines.

## Rollout

1. Ship vmmd and the agent base image (`gregale-browser`), then
   `FAAS_SANDBOX_BROWSER_FORM_ACTIONS=1` on apid.
2. Metal check before the switch: a double click, a right click, a drag
   of a draggable element onto a drop zone and of a pointer-based list
   item, a checkbox ticked and an `aria-checked` switch unticked, a
   selector-targeted type, and both wait conditions on a page that renders
   after an XHR.
