# Read your account's audit log

The audit log records what happened in your account: sign-ins and API keys,
apps and deployments, secrets, domains, crons, members and billing. Each event
has a time, the actor that recorded it, a kind such as `app.updated` or
`api_key.created`, and the app, key or other object it happened to. The log is
read-only, kept for 90 days, and available on every plan.

## List recent events

```sh
gregale audit list
gregale audit list --since 24h
gregale audit list --app my-api --kind-prefix secret.
```

Events come newest first, one per line: ID, time, actor, kind and subject.
`--json` prints one JSON object per line, with each event's data.

| Flag | What it does |
|---|---|
| `--since` | only events after a time: a duration such as `1h` or `72h`, or an RFC 3339 time |
| `--kind-prefix` | only kinds that start with this, such as `auth.`, `api_key.`, `secret.` or `app.` |
| `--app` or `--app-id` | only events for one app, including its deployments, builds and instances |
| `--limit` | how many events to show: 50 by default, at most 100 |
| `--include-anonymous` | also show events with no subject that belong to your apps, deployments, builds or instances |

A list shows at most 100 events and has no next page. To reach older events,
narrow it with `--kind-prefix` or `--app`.

## Read one event

```sh
gregale audit get 1383771
```

`get` prints the event's time, actor, kind, subject and full data. It looks
through your 200 most recent events; for an older one, find it with
`gregale audit list --json` and a narrower filter.

## Who can read it

Signing in to the dashboard or the CLI, or using an `admin` API key, shows
every event. An [API key](api-keys.md) with only `apps:read` sees events for
apps and never sees `auth.*` events, so a read-only key can't read the
account's sign-in history.

## In the dashboard

The **Audit events** page at `/dashboard/audit-events` lists the newest events
with their severity, and filters them by kind prefix and app. It's linked from
an app's **Recent advisories** card.

## Over the API

| Route | What it returns |
|---|---|
| `GET /v1/audit-events` | `events`, newest first, and the `limit` used |
| `GET /v1/audit-events/{id}` | one event |

The list takes the same filters as the CLI: `since` (RFC 3339),
`kind_prefix`, `app_id`, `limit` (1 to 100, default 50) and
`include_anonymous`. Each event has `id` (a string), `at`, `actor`, `kind`,
`subject` and `severity` when set, and `data`.

## Related

- [Secure your Gregale sign-in](account-sign-in-security.md)
- [Change roles, remove members and add owners](account-member-roles.md)
- [Create, scope and rotate API keys](api-keys.md)
- [Security](security.md)
