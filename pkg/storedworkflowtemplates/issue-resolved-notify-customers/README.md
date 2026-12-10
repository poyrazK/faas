# issue-resolved-notify-customers

When an issue is resolved, email the owners and admins of every customer
organization linked to it that it hurt. Link customers to an issue with
`gregale debug issue customers link`; the `issue.resolved` event lists each
linked customer's tenant ID and, when the customer is an organization in your
Auth app, its Auth app and organization IDs. Platform events carry IDs, never
names or emails: the Auth app looks up the recipients when it sends.

Each linked customer with an Auth organization gets one call to the Auth app's
`POST /admin/v1/orgs/{id}/notify`, which mails that organization's owners and
admins the `customer_update` email through your Auth app's email provider.
Customers without an Auth organization are skipped. One failed call does not
stop the others.

## Setup

1. Make an Auth admin key that can only send these updates:
   `gregale auth admin-key create AUTH_APP --scopes members:notify`.
2. Create an outbound integration with your Auth app's origin (for example
   `https://shop-auth.gregale.app`), method `POST` and
   path prefix `/admin/v1/orgs`. Set its credential to `Bearer` and the key
   from step 1.
3. Bind the integration to the app whose issues you link, replace the example
   integration UUID in stored_workflow.yaml with its ID, and change the title
   and body to your words. The email's wording around them is your Auth app's
   `customer_update` template (`gregale auth emails set`).

If your customers sign in to more than one Auth app, add a condition on
`input.item.auth_app_id` to the action's `when` so each integration only
receives its own organizations.

Runtime requires managed workflow outbound execution to be enabled. Outbound
integrations are a preview capability; ask support to enable them for your
account. Credentials belong in the managed integration, never in these files.
Platform events start only the workflows of production apps, and an event is
kept only when something receives it, so publish this workflow before the
events you want to react to.

The workflow passes the event ID and tenant ID as the request's
`idempotency_key`, so a retried step sends each email with the same provider
key and providers that honour idempotency keys send nothing twice.

## Preview

Complete the integration setup above first: server validation checks real app
bindings even when provider responses are mocked. From this directory, replace
APP_SLUG with your app:

```sh
gregale workflow stored validate --app APP_SLUG --file stored_workflow.yaml
gregale workflow stored check --app APP_SLUG --scenarios scenarios.yaml
```

The scenario simulates a sample event with one customer that has an Auth
organization and one that has none, with a mocked Auth app response. It does
not call your Auth app or prove that the integration's key and route policy
are ready.

## Publish

Save a draft with `gregale workflow stored apply --app APP_SLUG --file stored_workflow.yaml --expected-version 0`,
then publish with `gregale workflow stored publish --app APP_SLUG --name issue-resolved-notify-customers --expected-version VERSION --scenarios scenarios.yaml`,
using the version returned by apply. Publishing enables automatic starts from
the platform event.

Docs: https://gregale.dev/docs/platform-tenants#link-an-issue-to-the-customers-it-hurt
