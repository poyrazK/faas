# Get reminded when a secret is due for rotation

A rotation policy says how often a key should get a new value. Gregale marks
keys that are due or overdue and can fail a CI job over them. A policy never
rotates or blocks anything by itself.

## Set a policy

Set one per key, or an owner default for every key without its own:

```bash
gregale secrets rotation set STRIPE_KEY --every 90d --app api
gregale secrets rotation set WEBHOOK_SECRET --every 30d --group stripe-live
gregale secrets rotation set --default --every 1y
```

Intervals run from 1 day to 10 years (`30d`, `12w`, `1y`). `env set` and
`secret-group set` take `--rotate-every 90d` to set the policy for the keys
they write in the same command. Add `--org ORG` for an organization's groups
and default; an app key needs no `--org`.

## See and clear policies

```bash
gregale secrets rotation list
gregale secrets rotation clear STRIPE_KEY --app api
```

An owner keeps at most 5,000 policies.

## How a due key shows up

Every sealed key records when its value last changed. A key is due soon in the
last 7 days before its interval ends, and overdue after that.

- `env list` and `secret-group list` mark overdue keys.
- `gregale deploy` prints one line naming the overdue keys the app reads.
- Owners can get a weekly digest email.

Restoring an earlier value (an undo, a rollback or setting the old value
again) keeps the age that value first had, so it does not count as a
rotation.

## Fail a CI job on an overdue key

```bash
gregale env audit --fail-on-stale
```

It covers every app on the account and exits non-zero when any key is past
its interval. Run it as its own scheduled job, so one stale key elsewhere does
not block every build. The token needs `apps:read`.

## Related

- [Rotate a secret and undo a bad rotation](secrets-rotate.md)
- [Fail CI when a required secret is missing](secrets-ci-check.md)
- [Secrets](secrets.md#rotation)
