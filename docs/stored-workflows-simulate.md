# Simulate a stored workflow with sample data and mocks

Simulate a stored workflow definition with sample input and mocked step
outcomes before you save or publish it. The trace shows how inputs map, which
branches run, how retries and failure handlers behave, and which steps stay
unresolved. Simulation never invokes your app, calls integrations, creates
runs or publishes events.

## Simulate from the CLI

Put the definition, the sample input and the mocks in separate files:

```sh
gregale workflow stored simulate --app billing --file paid-invoice.yaml \
  --input-file sample-input.json --mock-outputs-file mock-outputs.json \
  --mock-attempts-file attempt-mocks.json
```

- `sample-input.json` holds one JSON value.
- `mock-outputs.json` maps action step names to their simulated JSON results.
  For a loop, `--mock-item-outputs-file` maps `for_each` step names to arrays.
- `--mock-attempts-file` maps action or wait names to ordered outcomes, to
  test retries and failure handlers.

The human trace shows mapped input and output values, attempt summaries,
branch decisions, blocked steps and warnings; `--json` returns the complete
trace. Add `--require-complete` in CI to fail when the mocks leave steps
unresolved. Without it, partial traces are still useful while you write the
workflow.

## Mock retries and failures

```json
{
  "charge": [
    { "outcome": "failure", "http_status": 503 },
    { "outcome": "success", "output": { "charged": true } }
  ]
}
```

An outcome is `success` with any JSON `output`, `failure` with an `error`
message or a non-2xx `http_status`, or `timeout`. Ordinary actions retry server
and transport errors up to their configured maximum (three attempts by
default). Managed integrations retry selected temporary statuses, and only
when the request is safe to repeat. If another retry is due but no outcome is
supplied, the trace says `would_retry` and dependent or handler steps stay
unresolved.

A final failure triggers `on_failure` and makes `{{failure}}` available to the
handler, with the source step, status, attempt count and mocked message. HTTP
failure messages contain only the status code, since mocks have no response
body.

For a wait step with an `on_timeout` route, give one timeout outcome, such as
`{ "payment_event": [{ "outcome": "timeout" }] }`. It resolves the wait with
`{"timeout":true}` and runs its timeout handler; action timeouts also need
`on_timeout`. Outcomes after a success, a timeout, a non-retryable failure or
the last allowed retry are rejected. `--mock-outputs-file` stays a shorthand
for one successful result and can't be combined with attempt mocks for the
same step.

## Mock events and callbacks

Event and callback waits take exactly one successful outcome, with the
received payload in `output` (an explicit JSON null works too):

```json
{
  "approval": [
    { "outcome": "success", "output": { "approved_by": "reviewer-42" } }
  ]
}
```

The payload becomes the wait's output for later mappings and guards. The trace
shows `mocked` with reason `event_received_mocked` or
`callback_received_mocked`, and the timeout route is skipped. Waits reject
several outcomes, failure outcomes and `{"timeout":true}` as a success.
Duration and condition waits only accept timeout mocks: simulation doesn't
advance a clock or evaluate a live condition. A wait without a mock stays
`would_wait`. Mocks don't exercise event routing, callback tokens,
authorization, expiry races or delivery deduplication.

## Mock individual loop items

Use `--mock-item-attempts-file item-attempts.json`, or
`mock_item_attempts_file` in a scenario, to give each loop item its own
outcomes, keyed by loop name and zero-based item index:

```json
{
  "sync": {
    "0": [
      {"outcome": "failure", "http_status": 503},
      {"outcome": "success", "output": {"updated": true}}
    ],
    "1": [{"outcome": "timeout"}, {"outcome": "success", "output": null}]
  }
}
```

Each item takes 1–25 outcomes in the same shapes as root attempt mocks.
Indexes must fall within the collection (at most 128 items) and may skip
items; a reached item without a mock stays unresolved. Don't combine item
output mocks and item attempt mocks for the same loop. Item timeouts need a
configured action timeout and count as errors under the action's retry
policy; they don't create a timeout result or an `on_timeout` route.

With the default stop policy, a final item failure skips later items and the
loop's output is the successful items before it. With
`on_item_failure: continue`, later items run and failed or skipped items
become `null` in their positions. Either way the loop itself ends failed or
dead, so ordinary dependent steps are skipped. Simulation follows data flow,
not the timing of parallel items, and never echoes mocked error text.

## Preview managed integration requests

Outbound steps can build their path and query from run input and earlier step
outputs. This step looks up one contact through an integration bound to the
app:

```yaml
name: lookup-contact
trigger:
  type: manual
steps:
  - name: lookup
    outbound:
      integration_id: 00000000-0000-0000-0000-000000000001
      method: GET
      path: "/v1/contacts/{{input.contact_id}}"
      query:
        email: "{{input.email}}"
        source: stored workflow
```

Replace the UUID with your managed integration ID. A path template must fill a
whole segment, query keys are fixed, and values can use templates.
`steps.<name>.output` references need that step in `depends_on`. Loop actions
can use `input.item`, `input.index` and `input.input` (the original run
input). GET and HEAD carry no body.

Simulate with `--input-file`: with
`{"contact_id":"contact 42","email":"a+b@example.com"}`, the CLI shows
`GET /v1/contacts/contact%2042?email=a%2Bb%40example.com&source=stored workflow`.
API and SDK traces expose the resolved `path` and encoded `raw_query`. An
invalid or missing value produces `outbound_target_resolution_failed` and an
incomplete trace, which `--require-complete` rejects.

Dynamic path values can't contain `/`, `\\`, `%` or dot segments. Requests
allow 32 query parameters, 2 KiB per query value, 4 KiB of encoded query and
512 bytes per dynamic path value. Route policies are checked at publication
and again against the resolved request at run time, and Gregale keeps the
origin and credentials. Simulation only shows sample URLs.

## Simulate through the API

Send a definition and sample input to
`POST /v1/apps/{slug}/workflows/stored:simulate`. It needs read scope, but no
live deployment or enabled workflow runtime, and doesn't save a draft. It
reads managed integration bindings without opening credentials.

```json
{
  "definition": {
    "name": "receipt",
    "steps": [
      { "name": "lookup", "run": "lookup_invoice", "input": { "id": "{{input.invoice_id}}" } },
      {
        "name": "send", "run": "send_receipt", "depends_on": ["lookup"],
        "when": { "ref": "steps.lookup.output.paid", "op": "eq", "value": true },
        "input": { "email": "{{steps.lookup.output.email}}" }
      }
    ]
  },
  "input": { "invoice_id": "inv-1" },
  "mock_outputs": { "lookup": { "paid": true, "email": "customer@example.com" } }
}
```

The trace shows `lookup` as `mocked` with its resolved input, and `send` as
`would_execute` with `when_matched: true` and the mapped email. With
`paid: false`, `send` is skipped with `when_false`; without the lookup mock,
`send` is blocked with `dependency_output_missing`. An explicit null is a
successful result, and an omitted mock is an unknown one. Mock values keep
their JSON types.

For loops, `mock_item_outputs: { "batch": [<first result>, <second result>] }`
supplies results in order: the next item would run, later items wait, and the
loop stays `expanded` until every result is supplied. An empty loop resolves
to `[]`. Finished loops and joins are `resolved`. Unused mocks produce
warnings; unknown step names or mocks for control steps return 400. Handlers
stay blocked until their source outcome is known, and are skipped with
`route_not_taken` when it doesn't apply.

`definition_valid` reports structural, plan and binding validation separately
from sample data issues; an invalid definition returns 200 with issues and an
empty trace. `complete` means every root step reached a known final outcome
under your mocks; a fully modeled failure can be complete.
`definition_hash` is the SHA-256 of the submitted definition.

| Limit | Value |
| --- | --- |
| Request | 3 MiB |
| Definition, and each input or mock value | 1 MiB |
| Root steps | 128 |
| Trace entries | 1,024 |
| Response | 4 MiB |
| Loop items | 128, with 1 MiB of item inputs and 1 MiB of output |

Oversized requests return 413 with the limit. The trace includes resolved
values, so use sample data that isn't secret. Go `Client.SimulateStoredWorkflow`,
Node `WorkflowsService.simulateStoredWorkflow` and Python
`workflows.simulate_stored_workflow` call this API.

## Related

- [Check stored workflow scenarios from the CLI](stored-workflows-scenarios.md)
- [Find and require scenario coverage](stored-workflows-coverage.md)
- [Save and run stored workflow test cases](stored-workflows-test-cases.md)
- [Test stored workflows](stored-workflow-testing.md)
