# Test that an app can reach its bindings

`gregale app binding verify` starts a short task inside the app's live
deployment and checks a binding from there, the way the app itself would
reach it. Each check reports its stages separately, so a failure points at
the step that broke.

## A service the app calls

```sh
gregale app binding verify public-api billing
```

The probe resolves `billing.internal`, checks the service proxy's
certificate, and goes through the same authorization as a real call. It
stops at the routing check: it does not wake `billing` or call its code.

## A database

Pass the environment variable that holds the database URL:

```sh
gregale app binding verify public-api --postgres DATABASE_URL
```

The task reads the URL inside the app's environment, connects, and runs
`SELECT 1`. The report shows the environment, configuration, connection and
query stages. It never includes the URL, host, user name or password.

A pass means the app can connect and run a query. It does not check your
schema.

## A bucket

Pass the prefix of the bucket's injected variables:

```sh
gregale app binding verify public-api --object-storage GREGALE_S3_ASSETS
```

The task checks the injected S3 variables and lists at most one object. An
empty bucket passes. It never writes, so a pass proves the app can list the
bucket, not that it can write to it.

## Everything at once

```sh
gregale app binding verify public-api --all
```

This checks every declared service, database and bucket in the deployment's
environment, plus outbound integrations that have a probe configured. It
reports each one and exits with a nonzero status if any check fails. Bindings it has no probe for are listed with the reason, and bindings
in other environments are skipped.

With `--json`, the result counts `checked`, `passed`, `failed`,
`unsupported` and `skipped`, and gives the `coverage`: `complete`, `partial`
or `none`.

## A release that has no traffic yet

`--release` checks a specific deployment, such as a release you staged at 0%
traffic:

```sh
gregale app binding verify public-api --release v12 --all
```

See [Verify bindings before a release takes
traffic](service-bindings-before-promote.md).

## How long a result counts

A result is recorded against the binding, and becomes `stale` when any of
these change:

- the app's deployment;
- the binding itself, or its credentials;
- the app's runtime configuration;
- for a service, the target or who may call it.

A result shows what a fresh task could reach at that moment. It does not
prove that instances that were already running have picked up new
credentials.

## What it costs

Each check runs a short task that uses compute, and database and bucket
checks open a connection or make a request to the provider. Service checks
never wake the service being called.

## Related

- [See every binding an app has](service-bindings-inventory.md)
- [Check an app's bindings in CI](service-bindings-ci-check.md)
- [Service bindings](service-bindings.md#verify-a-binding-with-a-canary)
