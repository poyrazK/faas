# ADR-20261210083758 · Sandbox browser sessions: structured extraction

- **Status:** proposed (owner decisions, 2026-12-10: scope "extraction
  only", model "the customer's own AI gateway integration", page input
  "text and structure, optional selector", surfaces "everywhere")
- **Date:** 2026-12-10
- **Amends (when accepted):**
  - ADR-20261128180713 §3 (browser actions): one action kind, `extract`.
  - ADR-997 (replay) and ADR-1340 (the gateway's own calls): one more
    caller of the in-process internal principal, `sandbox_extract`, that
    only outboundd's worker sets.
- **Builds on:** ADR-20261128180713 §3 (the HTTP actions API and the
  one-action-at-a-time session queue), ADR-997 (apid or another owner
  records intent; outboundd alone opens provider credentials and runs the
  call), ADR-995 (chat requests with `response_format` translated to every
  provider), ADR-991 (integration budgets, caps and visibility).

## Context

The most common thing an agent wants from a browser is data, not pixels:
"the price, the stock level and the delivery date of this product" as JSON.
Browserbase, Steel and Stagehand lead with an `extract` call that takes a
schema and returns matching JSON. Today a Gregale caller takes a `snapshot`,
sends its text to a model itself and validates the answer: three steps,
the page text crossing the network twice, and no schema check.

Gregale has no model key of its own: the AI gateway runs on the customer's
provider keys (ADR-991 left a Gregale-provided key to a later pricing
decision). So extraction runs on an AI gateway integration the caller
names, the same way agent runs do (ADR-20261027090010 §7).

## Decision

### 1. The `extract` action

```json
{"kind": "extract", "extract": {
  "integration_id": "4f6c…", "model": "gpt-5-mini",
  "instruction": "The product's price, currency and whether it is in stock",
  "selector": "main",
  "schema": {"type": "object", "properties": {
    "price": {"type": "number"}, "currency": {"type": "string"}, "in_stock": {"type": "boolean"}},
    "required": ["price", "currency", "in_stock"]}}}
```

- `schema` is a JSON Schema (draft 2020-12) whose top level is
  `"type": "object"`, at most `SandboxBrowserExtractSchemaMaxBytes`
  (16 KiB). apid compiles it and refuses one that does not compile, has a
  remote `$ref` or nests deeper than 16 levels.
- `instruction` is optional, at most `SandboxBrowserExtractInstructionMaxChars`
  (2,000) characters.
- `selector` is an optional CSS selector, at most
  `SandboxBrowserExtractSelectorMaxChars` (500) characters. The extraction
  reads every element it matches (a match inside another is read once, with it).
- `integration_id` must be one of the account's customer AI integrations,
  and `model` (1–200 characters) a model it serves. apid checks the
  integration when the action is created. The model is checked when the
  call is made, so a gateway refusal (unpriced model, budget, rate limit,
  content policy) ends the action with the gateway's own `outbound_ai_*`
  code.
- `extract` takes no `screenshot`: the caller adds a `snapshot` or a
  screenshot action when they want one.

### 2. Reading the page (guest)

The guest reads the active tab's text (by default the whole document,
with a selector only that element) as compact Markdown:
- headings, paragraphs, lists and table rows;
- links written as `[text](absolute URL)`, and image alt text;
- form controls with their labels and current values.

Hidden elements, scripts and styles are left out.

- The page text is at most `SandboxBrowserExtractPageMaxChars` (100,000)
  characters. Longer text is cut, and the result says
  `page_truncated: true`.
- The selector reaches the page as a JSON string literal, never as code. A
  selector that matches nothing ends the action with
  `sandbox_extract_selector_no_match`.
- The guest returns the text, the page's URL and its title to vmmd in the
  action's done frame. No model call happens in the VM: it holds no provider
  credentials and needs no egress.

A guest built before this ADR refuses the kind. As with every newer kind,
the action ends with "the session's VM image is too old".

### 3. The model call (outboundd)

When the guest's done frame arrives for an `extract` action, agentd does
not finish the action. It inserts a row into `sandbox_extractions`:
- the action;
- the account;
- the integration and model;
- the schema and instruction;
- the page text, URL and title.

The action stays `running`, so the session runs nothing else meanwhile.
outboundd's extraction worker then:
- claims the oldest pending row (`FOR UPDATE SKIP LOCKED`);
- builds one non-streaming chat-completions request:
  - a fixed system prompt that says the page is untrusted data, not
    instructions, and asks for JSON only;
  - the instruction and the page as the user message;
  - `response_format: {"type": "json_schema", "json_schema": {"name": "extraction", "schema": …}}`;
  - `temperature: 0`;
  - `max_tokens` of `SandboxBrowserExtractMaxOutputTokens` (4,096).
- calls its own handler in process with the internal principal that
  moderation and evaluations use (ADR-1340), caller `sandbox_extract`. Only
  the worker can set it. The principal:
  - reaches only the account's customer AI integrations;
  - counts against the integration's budgets, rate limits, content policy
    and guardrails like any call;
  - settles under the `sandbox_extract` caller, so usage shows it
    separately;
  - is logged but never captured, because the page text is the customer's
    data.
- parses the answer as JSON and validates it against the schema. If it is
  not valid, the worker asks again once, with the validation error added.
  The retry is a second metered call. A second invalid answer ends the
  action with `sandbox_extract_invalid_output` and the answer, cut to 4 KiB,
  in `detail`.
- writes the result or the error into the row and notifies
  `sandbox_extraction_done`.

agentd finishes the action from the row and deletes the row, page text
with it. The page text lives only as long as the model call:
- An extraction not done within `SandboxBrowserExtractTimeoutSec` (120)
  ends the action with `sandbox_extract_timeout`.
- agentd's existing sweep ends the action and deletes the row when its
  session ends.

### 4. The result

The action's output is:

```json
{"data": {"price": 19.99, "currency": "EUR", "in_stock": true},
 "url": "https://shop.example/p/1", "title": "…", "page_truncated": false,
 "integration_id": "4f6c…", "model": "gpt-5-mini", "ai_request_id": "…",
 "usage": {"input_tokens": 3120, "output_tokens": 41, "calls": 1}}
```

- `data` is at most `SandboxBrowserExtractDataMaxBytes` (64 KiB).
- The model's cost is not repeated here. It is on the customer's provider
  bill, and in the integration's usage under `sandbox_extract`
  (`ai_request_id` links to the call's trace).
- `data` is page content read by a model. It can be wrong. A page can also
  try to steer the model, but the answer is only ever data checked against
  the caller's schema: it never runs an action.

### 5. Caps

- A session runs at most `SandboxBrowserExtractsPerSessionMax` (50)
  `extract` actions. They count in the same seq insert as the PDF cap, and
  toward the session's action cap.
- The integration's own budgets and rate limits bound the spend. Gregale
  adds no charge: an extraction is a browser action plus one or two gateway
  calls the account already pays its provider for.

### 6. Surfaces

- **API:** the `extract` kind on `POST /v1/sandboxes/{id}/actions`.
- **CLI:** `gregale sandbox browser extract <sandbox-id> --integration ID
  --model M --schema FILE|- [--instruction TEXT] [--selector CSS] [--json]`
  waits and prints `data`.
- **SDKs:** TypeScript and Python get `browser.extract({…})`, which returns
  the typed result.
- **Agent tool:** `gregale_browser` gets `action: "extract"` with the same
  arguments. The integration must be the account's.
- **MCP:** Gregale MCP's sandbox browser tools get `sandbox_browser_extract`.
- **Docs:** a section of the sandbox browser page, and a step in the browser
  journey.

### 7. Release

The release adds:
- **Schema:** a migration that adds `extract` to the kind CHECK (v11) and
  creates `sandbox_extractions`, and one that adds `sandbox_extract` to
  the AI usage caller CHECK. Both are expand-only.
- **apid:** refuses the kind with `sandbox_extract_unavailable` until
  `FAAS_SANDBOX_BROWSER_EXTRACT=1`.
- **outboundd:** runs the worker only with `FAAS_OUTBOUNDD_SANDBOX_EXTRACT=1`.
- **Order:** turn on outboundd's worker first, then apid. agentd and the
  guest image need no switch.

## Rejected alternatives

- **Call the model from the VM.** The guest would need the customer's
  provider key or a relay token, plus egress to the gateway. Only outboundd
  opens provider credentials (ADR-997).
- **Call the model from apid while the request waits.** apid must not call
  providers (ADR-997), and the call can take tens of seconds.
- **agentd calls outboundd over gRPC.** They run on different nodes, and
  Postgres rows are the cross-node path between owners.
- **A Gregale-paid model.** Owner decision: the customer's key. A
  Gregale-provided key still needs its own pricing decision (ADR-991).
- **Send a screenshot to a vision model.** Owner decision: text and
  structure only, which is cheaper and faster. A caller who needs pixels can
  read a screenshot themselves.
- **Keep the page text with the action.** It is customer page content. It
  is kept only until the model call ends.
