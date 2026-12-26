# Build stored workflows in Gregale

A stored workflow runs steps against an app, with a manual, scheduled, or event start.
The app must have a live default deployment. Stored workflows use the existing durable
workflow executor, with retries, dependencies, waits, and run history.

Create and manage definitions through the stored workflow authoring API or generated
SDKs. Save a draft with a trigger and steps, including input mapping, event filters,
waits, and failure handlers as needed. Validate reports errors without executing
or saving steps; publishing makes the saved draft available to future runs.
The app dashboard also offers starter forms and an advanced JSON editor, described below.

## Guides

- [Build a stored workflow in the dashboard](stored-workflows-dashboard.md)
- [Start a stored workflow from a template](stored-workflows-templates.md)
- [Write and publish stored workflows with the CLI](stored-workflows-cli.md)
- [Schedule a stored workflow and preview its runs](stored-workflows-schedules.md)
- [Start a stored workflow from a webhook or an event](stored-workflows-webhooks.md)
- [Run stored workflow steps only when a condition matches](stored-workflows-conditions.md)
- [Run a stored workflow action for each item in a list](stored-workflows-for-each.md)
- [Review and restore stored workflow revisions](stored-workflows-revisions.md)

## Start from the app dashboard

Open **Build and manage stored workflows** in the app's Workflows section, or visit
`/dashboard/apps/APP_SLUG/workflows/stored`. Choose one of the same four starters
available through `gregale workflow stored init`, then name it, simulate it
against sample input and mock outcomes, save the draft and its test data, and
choose **Check and publish**. **Run published stored workflow** starts a real
run with the sample's `input`. Scheduled starters remain disabled after
publication until **Enable automatic starts** is selected. The page also shows
recent health, run states and step attempts. See [Build a stored workflow in
the dashboard](stored-workflows-dashboard.md).

The `stored-workflows` capability controls access to this authoring surface. Turning
it off does not pause published schedules, accepted events, or existing runs.
The separate `workflows` capability holds all workflow execution for the
account, including workflows declared in a deployment manifest.

### Configure and preview a scheduled report

The **scheduled-report** starter has form fields for the schedule, an IANA
timezone, the collect and deliver paths, overlap, and missed-start recovery
(default 1h, allowed 1m–24h). **Preview edited schedule** shows the next five
start times without saving or starting anything, and the **Setup checklist**
reports runtime availability, prerequisites, publication and enabled state.
See [Schedule a stored workflow and preview its
runs](stored-workflows-schedules.md).

### Configure a verified webhook stored workflow

The **webhook-enrichment** starter configures a platform event source and type,
an event filter and handler paths. After publishing, **Connect a verified
webhook** binds an existing Stripe or generic signed inbound endpoint on the
same app with **Save webhook binding**, and **Remove webhook binding** restores
ordinary delivery. A **Provider event ID** shows a delivery's receipt. See
[Start a stored workflow from a webhook or an
event](stored-workflows-webhooks.md).

## Start from a template

Create a local starter without logging in:

```sh
gregale workflow stored init --list
gregale workflow stored init --template scheduled-report --path daily-report
```

The command creates `stored_workflow.yaml`, `sample-input.json`,
`mock-outputs.json`, `mock-attempts.json`, `scenarios.yaml` and `README.md` in a
new directory, and saves or publishes nothing. See [Start a stored workflow
from a template](stored-workflows-templates.md).

| Template | Behavior | Required setup |
| --- | --- | --- |
| `webhook-enrichment` | Enrich an incoming order with customer details | Deploy lookup/record handlers and configure a verified webhook binding |
| `scheduled-report` | Collect and deliver a weekday report | Deploy report handlers, choose a timezone, and explicitly enable the initially disabled schedule |
| `contact-sync` | Read a provider contact and synchronize it into the app | Replace the placeholder integration UUID with a real app-bound integration and deploy the sync handler |
| `approval-flow` | Request approval, fulfill an approved order, or expire the request | Deploy handlers and deliver approval events from an authorized service |
| `deploy-failed-slack` | Post to Slack when a production deployment fails | Create a Slack integration, replace its placeholder UUID, and set the channel |
| `deploy-failed-github-issue` | Open a GitHub issue when a production deployment fails | Create a GitHub integration for one repository, replace its placeholder UUID, and set `OWNER/REPO` |
| `alert-incident-io` | Fire an incident.io alert when an alert rule opens, and resolve it when it recovers | Create an incident.io integration, replace its placeholder UUID, and set the alert source config ID |
| `budget-stop-incident-io` | Page through incident.io when a financial budget stops work | Create an incident.io integration, replace its placeholder UUID, set the alert source config ID, and publish on one app |
| `customer-lifecycle-slack` | Post Product Control customer changes to Slack | Create a Slack integration, replace its placeholder UUID, and set the channel |
| `issue-resolved-notify-customers` | Mail the owners and admins of each customer organization linked to an issue when it is resolved | Make an Auth admin key with `--scopes members:notify`, create an integration for your Auth app with it, replace its placeholder UUID, and set the title and body |
| `customer-health-slack` | Post to Slack when a customer's [health score](platform-tenants.md#spot-customers-in-trouble-with-a-health-score) changes band (internal preview) | Create a Slack integration, replace its placeholder UUIDs, set the channel, and publish on one app |
| `customer-upgrade-slack` | Post to Slack when a customer [keeps reaching what its plan includes](platform-tenants.md#find-customers-who-want-a-bigger-plan) (internal preview) | Create a Slack integration, replace its placeholder UUIDs, set the channel, and publish on one app |

`--list` prints each starter with its trigger. The last eight react to
[platform events](events.md#platform-events) and need no handler code: each
step calls the provider through an
[outbound integration](outbound-integrations.md), which is a preview
capability. `alert-incident-io` also ships `sample-resolved.json` and
`mock-resolved-outputs.json` for its second scenario.

## Author stored workflows with the CLI

The CLI accepts the same definition as YAML or JSON. Validate it before saving a
draft, then pass the version returned by each write to the next command:

```sh
gregale workflow stored validate --app billing --file paid-invoice.yaml
gregale workflow stored apply --app billing --file paid-invoice.yaml --expected-version 0
gregale workflow stored publish --app billing --name paid-invoice --expected-version VERSION
```

`VERSION` is the `version` returned by the previous write. Versions come from
one counter shared by every stored workflow in the app, so publish with the
version that `apply` returned, not `1`. `list`, `get`, `health`, `pause`,
`resume` and `delete` (with `--yes`, and `--restore-manifest` for a name taken
over from the YAML manifest) work the same way. See [Write and publish stored
workflows with the CLI](stored-workflows-cli.md).

## Stored workflows in a stage

A project's stage keeps stored workflows of its own. Pass `--environment` to
the authoring commands; without it they work on production:

```sh
gregale workflow stored apply --app billing --env staging --file nightly-report.yaml --expected-version 0
gregale workflow stored publish --app billing --env staging --name nightly-report --expected-version VERSION
gregale workflow stored list --app billing --env staging
gregale workflow run nightly-report --app billing --env staging
gregale workflow stored revisions list --app billing --env staging --name nightly-report
gregale workflow stored delete --app billing --env staging --name nightly-report --expected-version VERSION --yes
```

- A stage runs its manual and schedule workflows on the stage's own live
  deployment. Publishing one enables it, as in production; start a manual
  run with `gregale workflow run --env`. Schedules tick only while
  the stage has a live deployment.
- Event and webhook workflows can be authored in a stage but stay disabled
  there, and `resume` refuses them. Tests, live verification, health,
  failure policies and restoring a revision are not available in a stage
  yet.
- Production's schedules, events, webhooks and manual starts never see a
  stage's workflows, and a stage's runs never see production's. Revision
  history stays with its environment, and an idempotency key used in one
  environment never replays a run from another.
- The plan's workflows-per-app limit counts the workflows of every
  environment together.
- A workflow is reached only through its own environment. Until a later
  release, a name is unique across the app: a stage cannot use a name
  production uses, or the other way round.
- Deleting the stage deletes its workflows.
- Creating or changing a stage's workflow waits until operators turn on
  stage stored workflows; until then those commands answer 501.

## Conditional actions

Add `when` to a step to run it only when workflow data matches a predicate, such
as `{ "ref": "steps.lookup.output.overdue", "op": "eq", "value": true }`.
References use `input.field` or `steps.NAME.output.field` without `{{ }}`, and
predicates combine with `all`, `any` and `not`. A false decision is durable,
skips the step before any call and consumes zero attempts; steps that depend
on it are skipped too. See [Run stored workflow steps only when a condition
matches](stored-workflows-conditions.md).

## Shared branch continuations

A native `join` brings conditional branches back into one shared continuation:
`"join": { "output_from": ["receipt", "remind"] }` selects the first listed
branch that succeeded, and its output is `{"source":"receipt","value":<receipt output>}`.
The [branch join example](../examples/branch-joins/gregale.yaml) contains a full
manifest. See [Run stored workflow steps only when a condition
matches](stored-workflows-conditions.md#join-the-branches-again).

## Process a list

Use `for_each` to apply one action to every item in a JSON array, with
`max_parallel` up to 16 and `on_item_failure` set to stop (the default) or
`continue`. Results keep the input order, each item has a stable
Idempotency-Key, and a batch permits 128 items. The
[batch example](../examples/foreach/gregale.yaml) contains a full manifest.
See [Run a stored workflow action for each item in a
list](stored-workflows-for-each.md).

## External service actions

An `outbound` step calls an existing managed integration bound to the stored workflow's
app. Use its canonical UUID and a relative path within the integration's allowed
route. A whole path segment can reference run input or an earlier step output;
the resolved value is URL-escaped as one segment. Static query keys can have
templated scalar values, which Gregale URL-encodes. For example:

```json
{
  "name": "update-crm",
  "outbound": {
    "integration_id": "00000000-0000-0000-0000-000000000001",
    "method": "POST",
    "path": "/v1/contacts/{{input.contact_id}}",
    "query": { "source": "{{input.source}}" },
    "idempotency_supported": true
  },
  "input": { "email": "{{input.data.customer.email}}" },
  "retry": { "max_attempts": 3, "backoff": "exponential" }
}
```

Replace the example UUID with your bound integration. Set
`idempotency_supported` only when that provider operation deduplicates the
Idempotency-Key header. Mutations without it have one attempt; an uncertain
result after a crash is terminal. GET/HEAD may retry and send no request body.
Workflow input and declared dependency outputs can be used in path segments and
query values. Gregale escapes every value and checks the resolved path against
the integration and app binding permissions at execution time. Permissions and
revocation apply on every call. Customer definitions still cannot select an
arbitrary URL, origin, or authentication header.

Successful output is `{ "status": 200, "body": { ... } }`. Later steps can use
`{{steps.update-crm.output.body.id}}`. Failures expose HTTP status and a bounded
error without saving the provider error body. Read runs, steps, and attempts
through the existing workflow inspection APIs.


## Start from a Stripe webhook

Create a signed Stripe inbound endpoint, publish a stored workflow on its app,
and bind the endpoint to that published name with
`PUT /v1/apps/{slug}/inbound-webhooks/{endpoint}/workflow-binding`. The
workflow input is a CloudEvents envelope whose `data` is the complete Stripe
event, so the Stripe object ID maps with `{{input.data.data.object.id}}`. An
envelope over 1 MiB receives HTTP 413 with code `event_envelope_too_large`.
Paused or unpublished targets get an `ignored` receipt, filter mismatches report
`routing_status: filtered`, and provider retries reuse the original receipt.
Inspect `GET /v1/apps/billing/inbound-webhooks/ENDPOINT_ID/workflow-receipts/STRIPE_EVENT_ID`
for the receipt and its `run_id`. See [Start a stored workflow from a webhook
or an event](stored-workflows-webhooks.md).

## Start from a generic signed webhook

For other senders, create an inbound endpoint with `provider: "generic"` and a
secret of at least 32 bytes, and bind it the same way. Each request carries
`X-Gregale-Event-ID`, `X-Gregale-Event-Type`, `X-Gregale-Timestamp` and an
`X-Gregale-Signature` HMAC-SHA256 over the timestamp, ID, type and raw body,
within five minutes of Gregale's clock. See [Start a stored workflow from a
webhook or an event](stored-workflows-webhooks.md#bind-a-generic-signed-endpoint).

Apply migration `20261006062359228_generic_inbound_webhook.sql` before creating
generic endpoints. The down migration is forward-only; remove generic endpoints
before rolling back application binaries.

## Start on an event

An `event` trigger starts a run for each matching event. `source` and
`event_type` accept a `*` wildcard at either edge, and `filter` matches the
event body:

```json
{ "type": "event", "source": "gregale.storage", "event_type": "object.created" }
```

Sources under `gregale.` are platform events, such as bucket notifications,
and work on every plan that allows workflows. Any other source, including a
wildcard such as `*`, matches your own custom events, which need custom events
enabled for your account. Without them, publishing or enabling the stored
workflow is refused with `stored_workflow_events_unavailable` instead of
accepting a workflow that would never start. Use a `gregale.` source, a
schedule, a manual start or an inbound webhook binding instead.


## Preview scheduled fire times

Inspect a deployed schedule before relying on its cadence or catch-up behavior:

```sh
gregale workflow schedule simulate --app billing --workflow nightly
gregale --json workflows schedules preview --app billing --workflow nightly --count 8
```

`--at` and `--since` simulate an evaluation time and the one before it, to show
how missed fires are handled. The preview changes no cursor and starts no
workflow. The account route is
`GET /v1/apps/{slug}/workflows/schedules/{name}/preview`; tenant-bound callers
use `GET /v1/platform-tenant-self/apps/{slug}/workflows/schedules/{name}/preview`.
See [Schedule a stored workflow and preview its
runs](stored-workflows-schedules.md).

## Review and restore published revisions

Every successful publish appends an immutable revision with its definition and
`definition_hash`. `gregale workflow stored revisions list` and `revisions show`
read them, and `gregale workflow stored restore` (or
`POST /v1/apps/{slug}/workflows/stored/{name}/revisions/{version}/restore`)
saves one as a new draft without publishing it. Go, Node, and Python clients
expose list, get, and restore methods. Export the history before rolling its
migration back; its down migration removes the retained revisions. See [Review
and restore stored workflow revisions](stored-workflows-revisions.md).

## Next steps

- [Test stored workflows](stored-workflow-testing.md): test cases, verification suites, scenarios, simulation and publishing checks.
- [Run and monitor stored workflows](stored-workflow-operations.md): find and cancel runs, health, and alerts.
- [Recover stored workflow runs](stored-workflow-recovery.md): resume failed runs, recover missed and paused work, and recovery policies.

## Moved sections

Testing, monitoring and recovery now have their own pages:
[Test stored workflows](stored-workflow-testing.md),
[Run and monitor stored workflows](stored-workflow-operations.md) and
[Recover stored workflow runs](stored-workflow-recovery.md). The two
headings below stay because errors from earlier CLI and API releases link to
them.

### Promote and use a named baseline

Moved to [Test stored workflows](stored-workflow-testing.md#promote-and-use-a-named-baseline).

### Retire an unused baseline

Moved to [Test stored workflows](stored-workflow-testing.md#retire-an-unused-baseline).
