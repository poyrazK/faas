# Check an app's bindings in CI

`gregale app binding check` turns an app's binding results into a pass or
fail that a CI job can act on. Run the probes first, then check the results:

```sh
gregale app binding verify public-api --all
gregale app binding check public-api --scope production --max-verification-age 10m --json
```

The check reads the app's binding list once. It exits with status 0 when the
policy passes, and 1 when something blocks it, an option is invalid, or a
read fails. It starts no tasks, calls no providers and restarts nothing.

## What has to pass

By default, the check requires:

- a complete binding list, with every managed binding ready;
- a passed result for each service, database and bucket, recorded against the
  same deployment and environment;
- results no older than ten minutes, unless you set `--max-verification-age`;
- no instances in that environment still running with configuration from
  before the latest change, and no replacement still starting;
- no credential rotation still in progress.

A missing, pending, failed, stale or contradictory result blocks the check.

## Choose the deployment

Without `--release`, the check uses the deployment that app tasks run in.
`--release v12` (or a deployment ID) selects an exact live deployment,
including a staged one with no traffic. `--scope` asserts which environment
that deployment must be in; leave it out to use the deployment's own.

Results are kept apart per deployment and environment, so a passing
production release cannot stand in for a candidate that was never probed.

## Wait for probes in flight

If probes or a restart are still running, wait for them instead of failing:

```sh
gregale app binding check public-api --wait --timeout 5m --poll-interval 1s
```

The wait starts nothing new and prints one final report. A failure stops it
at once. On timeout it prints the last report and exits with status 1;
Ctrl-C exits with 130.

## Bindings with no probe

Some bindings, such as outbound integrations without a configured probe,
cannot be probed. They block the check by default. `--allow-unsupported`
waives only that gap, and the report keeps `coverage: partial` so you can see
it. Disabled bindings are skipped. A binding type the CLI does not know
always blocks; update the CLI.

## Read the result

With `--json`, the result includes `passed`, the policy it applied, the
deployment and environment, the coverage of each binding, and blocker codes
such as:

| Code | Means |
|---|---|
| `verification_expired` | The result is older than the maximum age |
| `verification_scope_mismatch` | The result was recorded in another environment |
| `runtime_stale` | Instances are running with older configuration |
| `rotation_pending` | A credential rotation has not finished |
| `verification_unsupported` | The binding has no probe |

The result is a point-in-time check. It does not prove that your app is
ready or that it uses the current credentials.

## Give CI a narrow key

The check needs only read access: see [Use a least-privilege
key](service-bindings-inventory.md#use-a-least-privilege-key).

## Related

- [Test that an app can reach its bindings](service-bindings-verify-connection.md)
- [Verify bindings before a release takes traffic](service-bindings-before-promote.md)
- [Service bindings](service-bindings.md#check-bindings-in-ci)
