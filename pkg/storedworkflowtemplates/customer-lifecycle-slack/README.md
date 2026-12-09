# customer-lifecycle-slack

Post your Product Control customers' lifecycle to Slack: new customers, plan
changes, trial results, payment methods, suspensions and overdue blocks. Each
message carries the event type and the customer's tenant ID; platform events
carry IDs, never names or emails.

## Setup

Create an outbound integration with origin `https://slack.com`, method `POST`
and path prefix `/api/chat.postMessage`. Set its credential to `Bearer` and
your Slack bot token (the bot needs `chat:write` and must be in the channel).
Bind the integration to the Product Control app, replace the example
integration UUID in stored_workflow.yaml with its ID, and change `#customers`
to your channel. To react to only some changes, narrow `event_type`, for
example `product.customer.overdue_*`.

Runtime requires managed workflow outbound execution to be enabled. Outbound
integrations are a preview capability; ask support to enable them for your
account. Credentials belong in the managed integration, never in these files.
Platform events start only the workflows of production apps, and an event is
kept only when something receives it, so publish this workflow before the
events you want to react to.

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

The scenarios simulate sample events with mocked provider responses. They do
not call the provider or prove that your integration's credential and route
policy are ready.

## Publish

Save a draft with `gregale workflow stored apply --app APP_SLUG --file stored_workflow.yaml --expected-version 0`,
then publish with `gregale workflow stored publish --app APP_SLUG --name customer-lifecycle-slack --expected-version VERSION --scenarios scenarios.yaml`,
using the version returned by apply. Publishing enables automatic starts from
the platform event.

Docs: https://gregale.dev/docs/events#platform-events
