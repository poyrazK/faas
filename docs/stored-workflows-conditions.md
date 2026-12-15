# Run stored workflow steps only when a condition matches

Add `when` to a step to run it only when the workflow's data matches, and a
`join` to bring the branches back together afterwards.

## Add a condition

```json
{
  "name": "remind-overdue-customer",
  "steps": [
    { "name": "lookup", "run": "lookup_customer" },
    {
      "name": "remind",
      "run": "send_reminder",
      "depends_on": ["lookup"],
      "when": { "ref": "steps.lookup.output.overdue", "op": "eq", "value": true }
    },
    {
      "name": "receipt",
      "run": "send_receipt",
      "depends_on": ["lookup"],
      "when": { "not": { "ref": "steps.lookup.output.overdue", "op": "eq", "value": true } }
    }
  ]
}
```

- `ref` reads `input.field` or `steps.NAME.output.field`, without `{{ }}`. A
  managed integration's response is under `steps.NAME.output.body.field`, and
  array items use indexes such as `input.items.0.amount`. The referenced step
  must be in `depends_on`.
- `eq` and `ne` compare with a string, number, boolean or null; `gt`, `gte`,
  `lt` and `lte` need a number. Types count: `"1"` is not `1`.
- `{"ref":"input.email","op":"exists","value":false}` tests that a field is
  absent. A missing field fails every comparison, `ne` included, while null is
  a present value.
- Combine predicates with `all` (AND) or `any` (OR), or negate one with `not`.

## What a false condition does

The first decision sticks across retries and recovery. A false condition skips
the step before any call, timer, callback wait or checker starts, and uses no
attempts. Steps that depend on a skipped step are skipped too. Conditions
cannot go on failure or timeout handlers, or on joins.

`GET /v1/workflows/runs/{id}/steps` shows `when_matched` and
`when_evaluated_at` for a step with a condition, and `skip_reason` for a
skipped step.

## Join the branches again

A `join` waits for its branches and passes one branch's output on. Add these
steps after `remind` and `receipt` above:

```json
[
  {
    "name": "merge",
    "depends_on": ["remind", "receipt"],
    "join": { "output_from": ["receipt", "remind"] }
  },
  {
    "name": "update-crm",
    "run": "update_crm",
    "depends_on": ["merge"],
    "input": {
      "branch": "{{steps.merge.output.source}}",
      "result": "{{steps.merge.output.value}}"
    }
  }
]
```

The join accepts branches that succeeded or were skipped by a false condition.
If several succeed, it takes the first one listed in `output_from`, whatever
order they finished in. Every direct dependency must appear exactly once in
`output_from`, and a join takes 2 to 128 dependencies. The
[branch join example](../examples/branch-joins/gregale.yaml) has a full
manifest.

Its output is `{"source":"receipt","value":<receipt output>}`; read fields
with templates such as `{{steps.merge.output.value.customer_id}}`. Read a
skipped branch through the join, not directly.

If every branch was skipped, the join and what follows it are skipped. A
failed or cancelled branch never lets the continuation run. Joins use no
attempts and take no conditions, input mappings, retries or exception routes;
put those on action steps.

## Limits

A condition allows 32 predicate nodes, eight levels and 16 KiB. Compared
numbers allow 4096 bytes and an exponent of magnitude 4096. A definition over
the limits fails validation.

## Related

- [Run a stored workflow action for each item in a list](stored-workflows-for-each.md)
- [Conditional actions](stored-workflow-authoring.md#conditional-actions)
- [Shared branch continuations](stored-workflow-authoring.md#shared-branch-continuations)
