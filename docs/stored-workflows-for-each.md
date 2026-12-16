# Run a stored workflow action for each item in a list

A `for_each` step applies one action to every item of a JSON array, one at a
time or several at once, and collects the results in order.

## Add the step

```json
{
  "name": "send",
  "for_each": {
    "items": "input.recipients",
    "max_parallel": 4,
    "on_item_failure": "continue",
    "action": {
      "run": "send_receipt",
      "input": {
        "recipient": "{{input.item}}",
        "position": "{{input.index}}",
        "invoice_id": "{{input.input.invoice_id}}"
      },
      "timeout": "30s",
      "retry": { "max_attempts": 3, "backoff": "exponential" },
      "when": { "ref": "input.item.active", "op": "eq", "value": true }
    }
  }
}
```

- **`items`** is a reference without braces, such as `input.recipients` or
  `steps.lookup.output.recipients`; a referenced step must be in the step's
  `depends_on`. A missing or non-array source fails before any item runs.
- **`action`** takes one `run` or `path` target, plus optional input, method,
  timeout, retry and a `when` condition. Without an `input`, the handler
  receives the item itself.
- **Mappings** read `input.item`, the zero-based `input.index`, `input.input`
  for the run's input, and the outputs of the step's direct dependencies.
- **`when`** is checked per item. A false condition skips the item without a
  call and leaves `null` at its position.
- **`max_parallel`** runs 1 to 16 items at once; leave it out or set `0` to run
  them one by one.

The [batch example](../examples/foreach/gregale.yaml) has a full manifest.
Nested loops, per-item dependencies, waits, joins and exception routes are not
supported inside a `for_each`.

## Use the results

Later steps depend on `send` and read `{{steps.send.output}}`, an array in the
original item order. An empty list succeeds with `[]`. A non-JSON response
becomes a JSON string and an empty one becomes null.

## When an item fails

By default the first failure stops the batch: completed items are kept and the
rest are skipped. Items already running with `max_parallel` above 1 finish
first.

With `on_item_failure: continue`, every item is attempted. The output has
`null` for skipped and failed positions, and the step is marked failed (or dead)
once all items finish if any failed. Steps that need the batch do not run
after a failure. Resuming the run retries the failed items and keeps the
completed ones.

## Make item calls safe to repeat

Each item sends a stable `Idempotency-Key` across retries and recovery, and an
interrupted request can run again, so your handler must deduplicate on it.

## Limits

A batch takes 128 items. The source array, the prepared inputs and the
collected output each allow 1 MiB. Step names allow 64 bytes, and the
`_foreach.` prefix is reserved.

## Inspect a batch

The run's steps endpoint shows `for_each_count` on the step, and
`for_each_parent`, `for_each_index`, input, output, status and attempts on each
item. Use an item's name with the attempts endpoint to see its retries.

## Related

- [Run stored workflow steps only when a condition matches](stored-workflows-conditions.md)
- [Process a list](stored-workflow-authoring.md#process-a-list)
