# customer-health-slack

Post to Slack when a customer's health score moves to another band: a message
with the old and new band, the score and the reason that cost the most points
when the customer is `at_risk` or `critical`, and a short one when it is `healthy` again. Events
carry the customer's tenant ID and reason codes, never names or emails. See
the customer behind an ID, and every reason, with
`gregale api tenant overview --id TENANT_ID`.

The customer health score is an internal preview. Until it is enabled for
your account, no `gregale.customers` events are published and this workflow
never starts.

## Setup

Create an outbound integration with origin `https://slack.com`, method `POST`
and path prefix `/api/chat.postMessage`. Set its credential to `Bearer` and
your Slack bot token (the bot needs `chat:write` and must be in the channel).
Bind the integration to one app of the account, replace both example
integration UUIDs in stored_workflow.yaml with its ID, and change `#customers`
to your channel in both steps.

Customers belong to the account, so publish this workflow on one app only:
each app that publishes it posts its own message for the same change.

Runtime requires managed workflow outbound execution to be enabled. Outbound
integrations are a preview capability; ask support to enable them for your
account. Credentials belong in the managed integration, never in these files.
Platform events start only the workflows of production apps, and an event is
kept only when something receives it, so publish this workflow before the
events you want to react to.

A customer publishes at most one band change per UTC day, and its first score
publishes none.

Slack answers `200` with `"ok": false` when it refuses a message (for
example an unknown channel), so check a real run's step output after
publishing.

## Variants

**Only critical customers.** Use this one step instead of `moved` and
`recovered`. It posts no recovery:

```yaml
steps:
  - name: moved
    when: {ref: input.data.band, op: eq, value: critical}
    outbound:
      integration_id: 00000000-0000-0000-0000-000000000001
      method: POST
      path: /api/chat.postMessage
    input:
      channel: "#customers"
      text: "Customer {{input.data.tenant_id}} moved from {{input.data.previous_band}} to critical, score {{input.data.score}}. Main reason: {{input.data.reasons.0}}."
```

Then make the checks match: set `band` to `critical` in sample-input.json, and
in scenarios.yaml delete the `customer-recovers` scenario and the `recovered`
line of `band-drops`.

**Sharp falls, inside a band too.** Create a second starter directory and
replace its stored_workflow.yaml with this. The `customer.health_dropped`
event has `from_score` and no bands, so the step has no condition:

```yaml
name: customer-health-drop-slack
trigger:
  type: event
  source: gregale.customers
  event_type: customer.health_dropped
steps:
  - name: moved
    outbound:
      integration_id: 00000000-0000-0000-0000-000000000001
      method: POST
      path: /api/chat.postMessage
    input:
      channel: "#customers"
      text: "Customer {{input.data.tenant_id}} fell from {{input.data.from_score}} to {{input.data.score}}. Main reason: {{input.data.reasons.0}}."
```

Then make the checks match: in sample-input.json set `type` to
`customer.health_dropped` and replace `band` and `previous_band` with
`"from_score": 90`, and in scenarios.yaml make the same two deletions as above.
Publish it with `--name customer-health-drop-slack`. A fall that also changes
the band posts from both workflows.

## Preview

Complete the integration setup above first: server validation checks real app
bindings even when provider responses are mocked. From this directory, replace
APP_SLUG with your app:

```sh
gregale workflow stored validate --app APP_SLUG --file stored_workflow.yaml
gregale workflow stored check --app APP_SLUG --scenarios scenarios.yaml
```

The scenarios simulate a customer that falls to `at_risk` and one that
recovers, with mocked provider responses. They do not call the provider or
prove that your integration's credential and route policy are ready.

## Publish

Save a draft with `gregale workflow stored apply --app APP_SLUG --file stored_workflow.yaml --expected-version 0`,
then publish with `gregale workflow stored publish --app APP_SLUG --name customer-health-slack --expected-version VERSION --scenarios scenarios.yaml`,
using the version returned by apply. Publishing enables automatic starts from
the platform event.

Docs: `docs/platform-tenants.md`, section "Spot customers in trouble with a health score".
