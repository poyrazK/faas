# See how your releases are doing

`gregale release report` shows how often you release to production, how many
releases had to be taken back, and how long that took. It compares the period
with the one before it.

```bash
gregale release report                          # every app, last 30 days
gregale release report --app my-api --days 14
```

The report for every app covers the apps you can see in `gregale app list`.

The same report is at `GET /v1/release-report?app=my-api&days=14`. A period is
1 to 90 days.

| Number | Meaning |
|---|---|
| Releases | Releases that took production traffic for the first time in the period, including canaries that only some customers got. |
| Per week | Releases ÷ days × 7. |
| Failed | Releases that were rolled back, by a person or automatically, and releases aborted after they started taking traffic. |
| Time to recover | The median time from a failed release's first traffic until it was taken back. |

## What is not counted

- Builds and deploys that failed before they took any traffic. No customer saw
  them.
- A canary that a newer release replaced. It did not finish, but nothing was
  wrong with it.
- Going back to an earlier release. It marks the release you left as failed and
  is not a release of its own. Undoing that rollback marks nothing as failed.
- Previews, other environments and deleted apps.

An error or alert after a release does not make it a failed release unless it
was rolled back. A release counts in the period in which it first took traffic,
even when it was rolled back later.

A report reads the newest 10,000 releases and says when there
were more.

Agents on the [MCP server](mcp.md) read the report with
`gregale_get_release_report` from the `release` toolset.

## Related

- [Roll back to an earlier revision](rollback-to-revision.md)
- [How the default canary decides](rollouts-automatic-canary.md)
- [Follow one release](releases-diff.md#follow-one-release)
