# Verify bindings before a release takes traffic

Stage a release with no traffic, check that it can reach its services,
databases and buckets, and let the promotion go through only if those checks
still pass at that moment.

## Verify, check, then promote

With `v12` staged at 0% and `v11` serving (see [Dark
deployments](rollouts.md#dark-deployments)):

```sh
gregale app binding verify public-api --release v12 --all
gregale app binding check public-api --release v12 --max-verification-age 10m --json
gregale release traffic promote --app public-api --release v12 --if-serving v11 --require-bindings --max-verification-age 10m
```

`verify` probes each binding from inside `v12`, `check` reports whether the
results pass, and `promote` moves traffic.

## What `--require-bindings` does

With `--require-bindings`, the server repeats the same check for `v12` in the
same step that changes traffic. If anything blocks it, if the results changed,
or if they expired while the command waited, traffic stays where it was and
the error lists the blockers.

- The promotion receipt includes `bindings_check`, with the policy applied.
- The default maximum age is ten minutes; `--max-verification-age` changes it.
- `--allow-unsupported` waives bindings that have no probe. Like
  `--max-verification-age`, it needs `--require-bindings`.
- The promotion starts no probes and restarts nothing: run `verify` first.

The check covers the moment of promotion. Changes and outages after that
still need monitoring.

## Make it the rule for an environment

To require checked bindings for every traffic change in an environment, save
a release policy:

```sh
gregale app binding release-policy get public-api --scope production
gregale app binding release-policy set public-api --scope production \
  --require-verification --max-age 10m --expected-revision 0
```

Use the revision that `get` prints for later updates. Saving the policy does
not change traffic or run probes. From then on, the server enforces it on
traffic changes, promotions and canary steps, and flags on a request cannot
relax it.

Under the policy:

- Stage each release at 0% traffic, verify it, then promote it.
- A canary must start at 0%. The built-in ladders start with some traffic,
  so they are refused; use a custom ladder whose first stage is 0% (see
  [Canary ladders](rollouts.md#canary-ladders)).
- A rollback has to be checked too:
  `gregale rollback public-api --to v11 --expected-current v12 --reason "restore v11" --wait`
  keeps `v12` serving while `v11` is checked. If its bindings block, verify
  `v11` and wait on the operation again.

## In an incident

A plain rollback that would move traffic without a check is refused while
the policy is on. To use one, turn the policy off with a reason, recover,
then turn it back on:

```sh
gregale app binding release-policy set public-api --scope production \
  --mode off --expected-revision 1 --reason 'Restore stable deployment during incident'
```

Every policy change is kept in its history, and turning it off does not need
any binding or provider to be reachable.

## Related

- [Check an app's bindings in CI](service-bindings-ci-check.md)
- [Progressive rollouts](rollouts.md)
- [Service bindings](service-bindings.md#stored-binding-release-enforcement)
