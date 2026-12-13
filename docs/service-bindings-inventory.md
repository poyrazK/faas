# See every binding an app has

One command lists everything an app is connected to: the services it calls,
its databases, buckets, queues and outbound integrations, with the state of
each.

```sh
gregale app binding public-api
```

The command only reads metadata. It does not call your app or any provider.
The same list is available from `GET /v1/apps/public-api/bindings` and the
SDKs.

## One environment only

```sh
gregale app binding public-api --env staging
```

`--env` filters database, bucket and environment queue bindings to that
environment. Service and outbound bindings apply to the whole app, so they
stay in the list. The filter only narrows what you see; it creates nothing
for that environment.

## Read the states

A binding's state describes its configuration, not whether the app can
actually reach it:

| Binding | State | Means |
|---|---|---|
| Service | `declared` or `enforced` | The call is declared; `enforced` when the caller may call only what it declares |
| Database | `ready` | The binding is provisioned |
| Bucket | `active` | Its credential is active |

Whether the app can reach a binding is a separate field,
`verification_status`: `passed`, `failed`, `unknown` or `stale`. It comes from
the last `gregale app binding verify` run for that binding. See [Test that an
app can reach its bindings](service-bindings-verify-connection.md).

## Check that instances picked up a change

After you change an environment variable or a secret, instances that started
earlier still hold the old values. The list counts each deployment's
instances as `current` (started after the change), `stale` (started before
it) or `unknown`, and the CLI warns when serving instances predate the
change. [Restart the app](app-restart.md) to replace stale instances.

These counts come from start times. They do not prove that your code is using
a new credential.

## When part of the list cannot be read

If one section cannot be read, you still get the rest, with a warning. The
JSON response then has `complete: false` and lists the problems in `issues`.
The CLI exits with status 1 when any issue is an error, such as a missing
permission.

To fail on any incomplete list, including warnings:

```sh
gregale app binding public-api --require-complete
```

`complete: true` means every read succeeded, not that every dependency is
healthy.

## Use a least-privilege key

The list needs read access to the app. Database details also need
`managed-postgres:read`, and bucket details need `storage:read` or
`storage:manage`. No credential is ever returned, so a narrow CI key can read
the list. A key without one of those permissions gets the list without that
section, and the CLI exits with status 1.

## Related

- [Check an app's bindings in CI](service-bindings-ci-check.md)
- [Service bindings](service-bindings.md#the-binding-inventory)
