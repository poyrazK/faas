# Test edge rules safely and roll them back

A wrong edge rule can lock out real users. Gregale lets you see what a rule
would do before it acts, and restore an earlier set of rules in one command.

## Try a request before you change anything

`gregale edge rule trace` shows which rules a request would match and what
each would do, without sending the request:

```sh
gregale edge rule trace --app my-api --path /admin/users --client-ip 198.51.100.7 --country DE
```

It also previews a change: pass a rule to add with `--add-rule` or one to
remove with `--remove-rule`, and the trace compares the outcomes. See
[Reusable edge-rule trace scenarios](edge-rule-trace.md) to keep traces as
tests.

## Start in log mode

A rule in log mode is matched and counted but never acts:

```sh
gregale edge rule create --app my-api --kind ip \
  --match-host @app --match-path '/admin/**' --ip-allow 203.0.113.0/24 --mode log
```

Check what it would have done, then enforce it:

```sh
gregale edge rule events --app my-api --outcome logged --since 7d
gregale edge rule update <rule-id> --mode enforce
```

`gregale edge rule review --app my-api` lists the log-mode rules that look
ready to enforce, with the command for each. Recipes always start in log
mode unless you pass `--enforce`.

## Watch rules after you enforce them

```sh
gregale edge rule stats --app my-api --window 24h     # matches per rule
gregale edge rule summary --app my-api --range 1h     # what the edge refused, by reason
gregale edge rule events --app my-api --request-id <request-id>
```

Events are sampled: up to 10 per rule per minute, kept for your plan's event
window (24 hours on Free, 72 hours on Hobby, 7 days on Pro and Scale). Every
refusal uses the [problem format](errors.md), and its request ID finds the
rule behind it.

## Roll back

Every change records a version of the app's whole rule set:

```sh
gregale edge rule history --app my-api                # versions
gregale edge rule history --app my-api --version 12   # the rules in version 12
gregale edge rule rollback --app my-api --to 12
```

The rollback is recorded as a new version, so you can roll it back too. A
version is refused if one of its rules can no longer be created: a kind your
plan no longer includes, a list that was deleted, or a route to an app that
is now internal.

## How a change goes live

A change returns once the gateways serving your app have it. For a second or
two some requests run under the old rules and some under the new; each
request runs under one set from start to finish. If the gateways cannot be
reached, the change is refused with 503 and nothing changes.

To stop two people overwriting each other's edits, send the `ETag` from
`GET /v1/apps/{slug}/edge-rules` as `If-Match`. A change made in between
answers 412.

## Related

- [Reusable edge-rule trace scenarios](edge-rule-trace.md)
- [Edge rules](edge-rules.md#testing-and-observing)
