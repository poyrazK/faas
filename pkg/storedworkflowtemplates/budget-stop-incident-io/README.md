# budget-stop-incident-io

Page through incident.io when a financial budget stops work. The policy,
period and policy revision form the deduplication key, so a stop after you
change the budget pages again. Gregale does not resolve the alert: resolve it
in incident.io once work has resumed.

## Setup

In incident.io, create an HTTP alert source and note its config ID and token.
Create an outbound integration with origin `https://api.incident.io`, method
`POST` and path prefix `/v2/alert_events/http` (no trailing slash). Set its
credential to `Bearer` and the alert source token. Bind the integration to one app of the account,
replace the example integration UUID in stored_workflow.yaml with its ID, and
replace `ALERT_SOURCE_CONFIG_ID` in the step path.

Runtime requires managed workflow outbound execution to be enabled. Outbound
integrations are a preview capability; ask support to enable them for your
account. Credentials belong in the managed integration, never in these files.
Platform events start only the workflows of production apps, and an event is
kept only when something receives it, so publish this workflow before the
events you want to react to.

Budgets belong to the account, so publish this workflow on one app only:
each app that publishes it starts its own run for the same stop.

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
then publish with `gregale workflow stored publish --app APP_SLUG --name budget-stop-incident-io --expected-version VERSION --scenarios scenarios.yaml`,
using the version returned by apply. Publishing enables automatic starts from
the platform event.

Docs: https://gregale.dev/docs/events#platform-events
