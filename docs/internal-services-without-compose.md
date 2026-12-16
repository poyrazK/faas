# Call another app from an app without a Compose file

Apps in the same account call each other by name over Gregale's private
network, on every plan. A Compose project declares those calls with
`depends_on` (see [Call one Compose service from
another](compose-service-calls.md)). An app deployed on its own declares the
apps it calls in its settings instead.

## Call it by its slug

From any app in the account, another app answers at its slug:

```sh
curl http://billing.svc.gregale:10081/invoices
```

Port 10081 is Gregale's service proxy, which forwards the call to the app's
own port. There is no VPC, service registry or DNS record to set up. A call to
a parked app wakes it first; see [Call a service that has scaled to
zero](internal-services-parked-targets.md).

## Declare the apps it calls

Put the apps `public-api` calls in a JSON file:

```json
{
  "service_binding_targets": ["billing", "identity"],
  "service_binding_policy": "declared"
}
```

Preview the change, then apply it:

```sh
gregale app binding service configure public-api --file policy.json --dry-run
gregale app binding service configure public-api --file policy.json
```

The file is a partial patch: fields you leave out keep their current values.
`public-api` then gets `GREGALE_SERVICE_BILLING_URL` and
`GREGALE_SERVICE_IDENTITY_URL` in its environment, so your code reads the
address instead of hard-coding it. Declared services also answer at the
shorter `http://billing.internal:10081`.

The same fields work on `POST /v1/apps` and `PATCH /v1/apps/public-api`, and
`GET /v1/apps/public-api` reports the generated `service_bindings`. An app can
declare up to 100 targets.

## Choose a policy

| `service_binding_policy` | What `public-api` may call |
|---|---|
| `account` (the default) | Any app in the account. Listing targets only adds their URLs. |
| `declared` | Only the apps in `service_binding_targets`. Any other call is refused before the target wakes. |

Under `declared`, `gregale app binding public-api` reports the service
bindings as `enforced`; under `account` it reports them as `declared`.

Calls to an app outside your account are always refused. Declaring a binding
never makes a service public.

## When a change takes effect

A change to who may call what applies at the gateway immediately. New URL
variables appear when the caller next starts or redeploys; instances that are
already running keep their current environment. Restart the caller to pick
them up sooner (see [Restart an app](app-restart.md)).

A target may be named before it exists, but calls to it fail until it does.

## Undo it

- `"service_binding_targets": []` removes every binding. Under `declared`,
  that also refuses every internal call.
- `"service_binding_policy": "account"` lets the app call any app in the
  account again.

An app managed by a project, and a PR preview, refuse these fields on PATCH:
change the project's source instead.

## Related

- [Let only some apps call a service](internal-services-allowed-callers.md)
- [Set a timeout and retries on calls between services](internal-services-deadlines-retries.md)
- [Internal services](internal-services.md)
