# Start a stored workflow from a template

`gregale workflow stored init` writes a starter stored workflow to a local
directory, with sample data and mock outcomes to simulate it. It needs no
login, and saves and publishes nothing.

## Create the starter

```sh
gregale workflow stored init --list
gregale workflow stored init --template scheduled-report --path daily-report
```

The destination must be a new directory whose parent exists. The command
creates private files: `stored_workflow.yaml`, `sample-input.json`,
`mock-outputs.json`, `mock-attempts.json`, `scenarios.yaml` and `README.md`.

## Pick a starter

| Template | Behavior | Required setup |
| --- | --- | --- |
| `webhook-enrichment` | Enrich an incoming order with customer details | Deploy lookup/record handlers and configure a verified webhook binding |
| `scheduled-report` | Collect and deliver a weekday report | Deploy report handlers, choose a timezone, and explicitly enable the initially disabled schedule |
| `contact-sync` | Read a provider contact and synchronize it into the app | Replace the placeholder integration UUID with a real app-bound integration and deploy the sync handler |
| `approval-flow` | Request approval, fulfill an approved order, or expire the request | Deploy handlers and deliver approval events from an authorized service |

`--list` also prints starters that react to platform events and call a
provider through an [outbound integration](outbound-integrations.md), which is
a preview capability.

## Simulate it against your app

Follow the generated README's setup first. Validation and simulation use your
configured account and app, and contact sync needs valid integration bindings
even though provider responses are mocked. From the generated directory:

```sh
gregale workflow stored validate --app APP_SLUG --file stored_workflow.yaml
gregale workflow stored simulate --app APP_SLUG --file stored_workflow.yaml \
  --input-file sample-input.json --mock-outputs-file mock-outputs.json \
  --mock-attempts-file mock-attempts.json --require-complete
```

Simulation checks the sample's control flow and mappings without running
handlers. The approval starter also has `mock-approval-outputs.json` and
`mock-approval-attempts.json`; use them instead of the default mocks to preview
the approved branch, which needs an `approved_by` field in the approval event.
Check live event delivery and authorization separately.

## Publish it

After reviewing the trace, follow the README to save and publish, or see
[Write and publish stored workflows with the CLI](stored-workflows-cli.md).

## Related

- [Build a stored workflow in the dashboard](stored-workflows-dashboard.md)
- [Test stored workflows](stored-workflow-testing.md)
- [Start from a template](stored-workflow-authoring.md#start-from-a-template)
