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
publishes none. To be told only about the worst cases, change the `moved`
step's condition to `{ref: input.data.band, op: eq, value: critical}`. To
follow sharp falls inside a band too, make a second workflow with `event_type`
`customer.health_dropped`; that event carries `from_score` instead of the
bands.

Slack answers `200` with `"ok": false` when it refuses a message (for
example an unknown channel), so check a real run's step output after
publishing.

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
