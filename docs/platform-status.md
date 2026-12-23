# Check Gregale's platform status

[gregale.dev/status](https://gregale.dev/status) shows whether Gregale itself
is up or having an outage: each part of the platform, three service indicators, incidents in
progress, planned maintenance, and incidents resolved in the last 90 days. It
reports on the platform, not on your apps; to watch your own app, use
[alerts](alerts.md).

## What the page shows

The platform is split into five components:

| Component | Covers |
|---|---|
| API & Console | the API, the CLI and the dashboard |
| Deployments | builds and image handling |
| App execution | scheduling, starting and running apps |
| Networking | routing requests to apps |
| Observability | logs, metrics and usage data |

Each component is `operational`, `maintenance`, `degraded`, `partial_outage`,
`major_outage` or `unknown`, with its uptime over the last 30 days and one
mark per UTC day. A day with too little monitoring data shows as `unknown`
rather than as up.

The three indicators and their targets:

| Indicator | Target |
|---|---|
| API availability | 99.9% or more |
| Platform wake p95 | 350 ms or less ([what it covers](cold-wake.md)) |
| Deployment success | 99% or more |

An indicator with too few samples shows no value instead of a guess.

## Incidents and maintenance

An incident moves through `investigating`, `identified`, `monitoring` and
`resolved`, with a dated update at each step. Planned maintenance is listed up
to 30 days ahead and moves from `scheduled` to `in_progress`, then
`completed` or `cancelled`. Each incident has its own page with every update.

## From the CLI

```sh
gregale status --platform
```

It prints API availability, platform wake p95 and deployment success with
their targets, and when they were measured. It doesn't list incidents; read
those on the page or from the API.

## Over the API

| Route | What it returns |
|---|---|
| `GET https://api.gregale.dev/v1/status` | the overall status, components, indicators, active incidents, upcoming maintenance and resolved incidents |
| `GET https://api.gregale.dev/v1/status/incidents/{id}` | one incident or maintenance window with all its updates |

Both are public and need no API key. Responses are cached for 15 seconds.
`overall_status` uses the same states as the components, and `data_status`
says whether the numbers are `fresh`, `stale` or `unavailable`.

## Get notified

The status page doesn't send email or webhooks. To be told about an incident,
have your monitoring poll `/v1/status` and alert when `overall_status` isn't
`operational`.

## Related

- [Troubleshooting](troubleshooting.md)
- [Errors](errors.md)
- [How scaling to zero works](cold-wake.md)
