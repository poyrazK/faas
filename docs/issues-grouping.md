# Control how errors group into issues

[Gregale Issues](issues.md) files every occurrence of a failure under one
issue. This page covers how that grouping works, how to tune it with error
codes and grouping strategies, and how to merge issues that are one failure or
split out part of an issue that isn't.

## How occurrences group by default

Reported exceptions group by exception type and the application stack frames.
Line numbers, build paths, dependency frames and request or trace IDs are
ignored, so the same failure stays one issue when its line moves or a new
deploy ships. A deploy never splits an issue.

Automatic HTTP 5xx issues group by status and error class across all routes,
because one failing database or handler usually breaks many routes at once.
Runtime failures (out of memory, failed boot, restarts) get one issue per app
for each kind of failure.

To see why an occurrence joined its issue, open **Why this occurrence is
grouped here** on it in the dashboard. It shows the frames, error code or
message that decided the group.

## Choose a grouping strategy

Pick the strategy on the reporter:

| Strategy | Groups by | Use when |
|---|---|---|
| `legacy` (default for Go, REST and OpenTelemetry) | every application frame | stacks are stable |
| `failure-site-v1` | the frame nearest the failure, plus an error code or message | different callers hit the same failure |
| `cause-chain-v1` (default for Node and Python) | the deepest reported cause | you wrap errors (`Error.cause`, `raise … from`, `%w`) |

```ts
const issues = createIssueReporter({
  baseURL: process.env.GREGALE_API_URL!,
  app: 'exports',
  groupingStrategy: 'failure-site-v1',
});
issues.captureException(error, { error_code: 'INVALID_DATE' });
```

In Python pass `grouping_strategy="failure-site-v1"` to `IssueReporter`, and in
Go set `GroupingStrategy` in `IssueReporterOptions`. REST events take
`"grouping_strategy"` in the body.

Keep one strategy per app and environment. Switching opens new issues and
leaves the old ones, with their history, assignments and resolutions, where
they are. Nothing is migrated or merged for you.

The Node and Python SDKs before 0.1.13 default to `legacy`. When you upgrade, an
error that already has an issue opens a new one the next time it happens,
including errors you had resolved or ignored. The old issue keeps its history
and gets no new occurrences. To keep the old grouping, set the strategy to
`legacy` before you upgrade.

### Group by error code

With `failure-site-v1` and `cause-chain-v1`, a stable `error_code` replaces the
message in the group. Two failures with different messages but the same code
and failing frame share one issue; the same frame with different codes makes
separate issues. Use stable, low-cardinality codes such as `INVALID_DATE`, never
customer IDs. Without a code, numbers and UUIDs in the message are masked before
grouping.

### Group wrapped errors by their cause

`cause-chain-v1` follows `Error.cause` in Node, `__cause__` (or `__context__`)
in Python and `Unwrap()` in Go, and groups by the deepest cause. Different
wrappers around the same database error then share one issue. The dashboard
shows the outer exception and the cause chain, up to eight causes. Plain Go
errors carry no stack, so Go cause grouping falls back to the route and status.

### Force a group

When nothing else is stable, set `fingerprint_override` (Go:
`FingerprintOverride`). It decides the group within the same exception type.

## Merge issues that are one failure

```sh
gregale debug issue merge SOURCE_ISSUE_ID --app exports --target DESTINATION_ISSUE_ID
```

The merged issue takes the destination's owner and state, and later
assignments and resolutions apply to every merged member. Each original keeps
its own history and counts. A group holds at most 32 original issues.

Undo a merge by splitting a member back out:

```sh
gregale debug issue split CANONICAL_ISSUE_ID --app exports --member ORIGINAL_ISSUE_ID
```

The split-out issue reopens with its current owner, and future matching
occurrences follow it again. In the dashboard, use **Merge or split issue
groups**.

## Split part of an issue into its own issue

A split rule moves matching occurrences, such as one route of an HTTP 5xx
issue, into a new issue, and routes future matches there too:

1. On the issue, choose **Preview splitting matching occurrences** and pick
   what to match: exception type, error code, route or source kind. The preview
   counts the matching and other retained occurrences and changes nothing.
2. Choose **Apply split rule**. Gregale creates the new issue, moves the
   matching retained occurrences and routes future ones to it.

Over the API, preview with `POST /v1/apps/{slug}/issues/{issue_id}/split-preview`
and apply with `POST /v1/apps/{slug}/issues/{issue_id}/split-rules`. Both take
the same body:

```json
{"route": "/checkout", "error_code": "PAYMENT_DECLINED"}
```

Every field you fill in must match exactly. An issue can have up to eight split
rules, and each new issue counts toward your plan's issue limit.

To stop routing, choose **Disable future routing** (or `PATCH` the rule with
`{"enabled": false}`). To undo a split completely, choose **Review undo**, then
**Disable rule and merge branch**, which turns the rule off and merges the new
issue back.

## Related

- [Report exceptions](issues-report-exceptions.md): set up the reporter.
- [Source maps for Node stack traces](issues-source-maps.md): group bundled
  apps by their original source.
- [Route issues to owners](issues-ownership.md).
- [Issues reference](issues-reference.md#opt-in-failure-site-grouping): every
  grouping option.
