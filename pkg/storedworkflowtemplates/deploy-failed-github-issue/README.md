# deploy-failed-github-issue

Open a GitHub issue, labelled `deploy-failed`, for each failed production
deployment.

## Setup

Create an outbound integration with origin `https://api.github.com`, method
`POST` and path prefix `/repos/OWNER/REPO/issues` for your repository. Set its
credential to `Bearer` and a fine-grained token limited to that repository with
Issues read and write. Bind the integration to the app, replace the example
integration UUID in stored_workflow.yaml with its ID, and replace `OWNER/REPO`
in the step path.

Runtime requires managed workflow outbound execution to be enabled. Outbound
integrations are a preview capability; ask support to enable them for your
account. Credentials belong in the managed integration, never in these files.
Platform events start only the workflows of production apps, and an event is
kept only when something receives it, so publish this workflow before the
events you want to react to.

Creating an issue is not idempotent, so the step makes one attempt: a
provider error fails the run instead of opening duplicate issues.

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
then publish with `gregale workflow stored publish --app APP_SLUG --name deploy-failed-github-issue --expected-version VERSION --scenarios scenarios.yaml`,
using the version returned by apply. Publishing enables automatic starts from
the platform event.

Docs: https://gregale.dev/docs/events#platform-events
