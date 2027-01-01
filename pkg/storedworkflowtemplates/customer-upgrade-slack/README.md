# customer-upgrade-slack

Post to Slack when a customer keeps reaching what its plan includes: a locked
feature, its request budget, its plan's AI limit or its spend cap. The
message has the number of refusals in the last 7 days, the limit it reached
most and the self-serve plan that would help, or says that none would. Events
carry the customer's tenant ID, codes and a plan ID, never names or emails.
See the customer behind an ID, and the plan's name, with
`gregale api tenant overview --id TENANT_ID`.

Upgrade signals are an internal preview. Until they are enabled for your
account, no `customer.upgrade_signal` events are published and this workflow
never starts.

## Setup

Create an outbound integration with origin `https://slack.com`, method `POST`
and path prefix `/api/chat.postMessage`. Set its credential to `Bearer` and
your Slack bot token (the bot needs `chat:write` and must be in the channel).
Bind the integration to one app of the account, replace both example
integration UUIDs in stored_workflow.yaml with its ID, and change `#sales` to
your channel in both steps.

Customers belong to the account, so publish this workflow on one app only:
each app that publishes it posts its own message for the same signal.

Runtime requires managed workflow outbound execution to be enabled. Outbound
integrations are a preview capability; ask support to enable them for your
account. Credentials belong in the managed integration, never in these files.
Platform events start only the workflows of production apps, and an event is
kept only when something receives it, so publish this workflow before the
events you want to react to.

A customer publishes at most one signal per UTC day, and only when it was
refused again since the last one.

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

The scenarios simulate a customer that a bigger plan would help and one that
no plan would, with mocked provider responses. They do not call the provider
or prove that your integration's credential and route policy are ready.

## Publish

Save a draft with `gregale workflow stored apply --app APP_SLUG --file stored_workflow.yaml --expected-version 0`,
then publish with `gregale workflow stored publish --app APP_SLUG --name customer-upgrade-slack --expected-version VERSION --scenarios scenarios.yaml`,
using the version returned by apply. Publishing enables automatic starts from
the platform event.

Docs: `docs/platform-tenants.md`, section "Find customers who want a bigger plan".
