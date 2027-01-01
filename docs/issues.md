# Gregale Issues

Gregale Issues turns your app's failures into a short list of problems to fix.
Each issue groups every occurrence of one failure across deployments, shows
which release introduced it, how many customers it hit and which routes fail,
and tells you when a fixed issue comes back.

Issues is available on Hobby, Pro and Scale. For company-owned apps, Issues uses
the company's current plan and status.

This page covers the everyday tasks. Step-by-step guides:

- [Capture unhandled errors automatically](issues-automatic-capture.md) in Node
  and Python apps, with no code.
- [Report exceptions](issues-report-exceptions.md) from Node, Python, Go, the
  REST API or OpenTelemetry.
- [Show original source in Node stack traces](issues-source-maps.md) with
  source maps.
- [Control how errors group](issues-grouping.md), and merge or split issues.
- [Get alerted on new issues, regressions and spikes](issues-alerts.md).
- [Route issues to owners and share triage views](issues-ownership.md).

Every option, API field and integration is in the
[Issues reference](issues-reference.md).

## What Issues records

Issues has these sources:

- **Unhandled errors in Node and Python apps**, captured with no code changes. New
  apps start with this on. See
  [Capture unhandled errors automatically](issues-automatic-capture.md).
- **Exceptions your code reports** through the Node, Python or Go SDK, or
  the REST API. Use these for errors you handle, for Go, and to add tags.
- **Exceptions exported over OpenTelemetry**, if your app already uses an
  OpenTelemetry SDK.
- **HTTP 5xx responses from your app**, recorded automatically by Gregale with no
  code changes. See [Automatic HTTP errors](#automatic-http-errors).
- **Runtime failures**: your app ran out of memory, failed to boot, stopped
  answering or was stopped after restarting in a loop. Gregale records these
  without any SDK. See [Runtime failures](#runtime-failures).

Every occurrence is filed under the deployment that served it, so each issue
knows its first and latest release.

## Connect exception reporting

Code running on Gregale needs no token: the SDK reporter authenticates with
the instance's own identity, which names the deployment it runs. Events are
filed under the right release after every deploy and rollback, and there is
nothing to store, rotate or renew.

Go (`go get github.com/gregale-dev/gregale-go@v0.1.1` or later; the reporter is in
package `github.com/gregale-dev/gregale-go/preview`):

```go
issues, err := preview.NewIssueReporter(preview.IssueReporterOptions{
	BaseURL: os.Getenv("GREGALE_API_URL"),
	App:     "exports",
})
if err != nil {
	return err
}
defer func() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = issues.Close(ctx)
}()

if err := generateExport(); err != nil {
	issues.CaptureException(err, preview.IssueContext{RequestID: requestID, Route: "/exports"})
	return err
}
```

For Go worker panics, `defer issues.RecoverAndRepanic(preview.IssueContext{SourceKind: "worker", InvocationID: invocationID})`
records the panic and re-panics with the original value.

Node (`npm install @gregale/sdk-node`, 0.1.2 or later):

```ts
import { createIssueReporter } from '@gregale/sdk-node/preview';

const issues = createIssueReporter({
  baseURL: process.env.GREGALE_API_URL!,
  app: 'exports',
});
try {
  await generateExport();
} catch (error) {
  issues.captureException(error, { request_id: requestID, trace_id: traceID });
  throw error;
}
// During graceful shutdown:
await issues.close();
```

Python (`pip install gregale-sdk`, 0.1.2 or later):

```python
from gregale.preview import IssueReporter

issues = IssueReporter(api_url, "exports")
try:
    generate_export()
except Exception as error:
    issues.capture_exception(error, request_id=request_id, trace_id=trace_id)
    raise
issues.close()
```

Pass the request ID (and trace ID, if you have one) with each capture. It links
the occurrence to the request in `gregale debug request`, lets Gregale count the
customer it affected, and keeps one failure from being counted twice when the
same request also returned a 5xx.

Reporters send in the background from a bounded in-memory queue and retry rate
limits and server errors with stable event IDs, so a retry never double-counts.
A process crash can lose queued events; `stats()` (Node, Python) and the
`Close`/`close` result report anything dropped.

### Report from outside Gregale

CI jobs and code on other hosts use a reporting token bound to one deployment:

```sh
gregale debug issue token create --app exports --release DEPLOYMENT_ID --name ci --expires-in 24h
```

Store the returned `g_issue_…` token as a secret and pass it as `token` or set
`GREGALE_ISSUE_TOKEN`. It is shown once, expires after at most 90 days, and is
revoked with `gregale debug issue token revoke TOKEN_ID --app exports`.

### REST API

`POST /v1/apps/{slug}/issue-events` with the token as a bearer credential. An
event needs a UUID `event_id`, an RFC 3339 `occurred_at` and an
`exception_type`; message, stack trace or frames, request and trace IDs, route
and HTTP status are optional. Reuse the exact payload when retrying: a reused
event ID with a different payload returns 409. See the
[reference](issues-reference.md#connect-exception-reporting) and the OpenAPI
description for every field.

## Report exceptions over OTLP

Point an OTLP/HTTP exporter at
`https://api.gregale.dev/v1/apps/{slug}/issue-events/otlp/traces` (or
`/otlp/logs`) with the same bearer token. Protobuf and JSON are both accepted.
Gregale extracts `exception` span events and log records carrying
`exception.type` or `exception.message`, and ignores everything else.

Exports are capped at 4 MiB and 512 exception records; lower your exporter's
batch size if records are reported as rejected. Trace sampling can drop the
spans that carry exceptions, so export exceptions as logs, or use an SDK
reporter, when you sample traces. Details are in
[OpenTelemetry](issues-reference.md#opentelemetry).

## Automatic HTTP errors

Gregale records every 5xx response your app returns, without any SDK. They
group by status and error class across all routes, because one failing database
or handler usually breaks many routes at once:

| Your app returned | Issue title |
|---|---|
| 500 (or another 5xx) | `HTTP 500 Internal Server Error from the app` |
| 502 or 503 | `HTTP 502 Bad Gateway from the app (a service it calls failed)` |
| 504 | `HTTP 504 Gateway Timeout (the app, or a service it calls, did not answer in time)` |

A 502, 503 or 504 that your app itself sent means your app's proxy or client
could not reach something it depends on (class `upstream_5xx`); it is not a
Gregale fault. A request your app never started to answer (for example, it did
not boot) is a platform error and opens no issue.

Each HTTP issue lists its busiest routes with their counts:

```sh
gregale debug issue get ISSUE_ID --app exports
```

If one route fails for a different reason, separate it with a split rule on
`route` (see [Merge and split issues](#merge-and-split-issues)).

When your code also reported an exception for the same request ID, the 5xx joins
the exception's issue instead of opening a second one. Gregale waits up to ten
seconds for the SDK report, which the reporters send immediately.

Counts are exact even under heavy traffic: repeated failures are stored as one
record carrying the number of failures it represents.

## Runtime failures

Gregale opens an issue when your app fails while it runs, with no SDK or code
change. There is one issue per app for each kind of failure, across releases, so
a failure that returns after you fixed it shows as a regression:

| What happened | Issue title |
|---|---|
| The app used more memory than its plan allows and was stopped | `Out of memory: the app used 530 MB of its 512 MB plan` |
| A release failed to boot | `The release failed to boot` |
| The app stopped answering health checks and was restarted | `The app stopped answering and was restarted` |
| The app restarted three times in five minutes and Gregale stopped it | `The app restarted 3 times in 5 minutes and was stopped` |

A server process that crashes shows up as the app no longer answering. The
occurrence is filed under the release and instance that failed.

Gregale leaves out failures caused by the platform: a boot or health-check
failure counts only when the same server ran other apps normally around that
time. An out-of-memory kill always counts.

Each occurrence shows the instance's last 20 log lines from the five minutes
before the failure, redacted like exception messages. Lines arrive a few
minutes after the failure, once they are archived; if none were archived
within 15 minutes, the occurrence says so. Log lines appear only in the
dashboard, the API and the CLI, never in webhooks, Slack, email or tracker
tickets:

```sh
gregale debug issue get ISSUE_ID --app exports
```

Runtime failures count toward the events-per-minute limit like any other
occurrence. They are available on Hobby, Pro and Scale.

## How issues are grouped

Issues group by exception type and the application stack frames, ignoring line
numbers, build paths, dependency frames and request or trace IDs. A deploy does
not split an issue. To see why an occurrence joined its issue, open **Why this
occurrence is grouped here** in the dashboard.

You can choose a grouping strategy on the reporter. Keep one strategy per app and
environment; changing it starts new issues without moving old history.

| Strategy | Groups by | Use when |
|---|---|---|
| `legacy` (default for Go, REST and OpenTelemetry) | every application frame | stacks are stable |
| `failure-site-v1` | the frame nearest the failure, plus an error code or message | callers vary but the failure is the same |
| `cause-chain-v1` (default for Node and Python) | the deepest reported cause | you wrap errors (`Error.cause`, `raise … from`, `%w`) |

The Node and Python SDKs before 0.1.13 default to `legacy`. When you upgrade, an
error that already has an issue opens a new one the next time it happens,
including errors you had resolved or ignored. The old issue keeps its history
and gets no new occurrences. To keep the old grouping, set the strategy to
`legacy` before you upgrade.

```ts
const issues = createIssueReporter({
  baseURL: apiURL, app: 'exports',
  groupingStrategy: 'failure-site-v1',
});
issues.captureException(error, { error_code: 'INVALID_DATE' });
```

Use stable, low-cardinality `error_code` values, never customer IDs. A
`fingerprint_override` forces a group when nothing else is stable.

Bundled Node apps can map minified frames back to source with source maps,
either in the reporter or published to Gregale at build or deploy time.
Source maps need `failure-site-v1` or `cause-chain-v1`; with `legacy` the
reporter refuses source-map options at startup. See
[Deployment-local Node source maps](issues-reference.md#deployment-local-node-source-maps)
and [Publish source maps from Node builds](issues-reference.md#publish-source-maps-from-node-builds).

## Triage

Open the app's **Issues** page in the dashboard, or use the CLI:

```sh
gregale debug issue list --app exports                     # open issues, most recent first
gregale debug issue list --app exports --sort impact       # most customers affected first
gregale debug issue list --app exports --assignee me
gregale debug issue get ISSUE_ID --app exports --since 7d
gregale debug issue assign ISSUE_ID --app exports --assignee me
gregale debug issue resolve ISSUE_ID --app exports --release FIXED_DEPLOYMENT_ID
gregale debug issue ignore ISSUE_ID --app exports --until 7d
gregale debug issue reopen ISSUE_ID --app exports
```

**Resolve against the deployment that contains the fix.** If the failure happens
again in that release or a newer one, the issue reopens as a regression. An
older release still draining traffic beside the fix does not reopen it; a
rollback to a release without the fix does.

Ignoring hides an issue and its alerts until the date you choose (at most 90
days); occurrences keep counting. `delete` removes an issue and all its stored
occurrences.

Select several issues in the dashboard, or use `gregale debug issue bulk`, to
assign, resolve, ignore or reopen them together.

### Route issues to owners

Assign new issues automatically by exception type, source (`exception`, `http`,
`worker`), route prefix, source path or tag:

```json
{
  "rules": [
    {"source_kind": "worker", "assignee_account_id": "ACCOUNT_UUID"},
    {"route_prefix": "/exports", "assignee_team_id": "TEAM_UUID"}
  ]
}
```

```sh
gregale debug issue ownership-rule set --app exports --rules-file issue-routing.json
```

The first matching rule assigns each new issue; existing and manually assigned
issues are left alone. Create teams with `gregale debug issue teams save`, or
import a `CODEOWNERS` file with `gregale debug issue codeowners apply`. See
[Route issues to owners](issues-ownership.md).

### Merge and split issues

Merge two issues that are really one failure:

```sh
gregale debug issue merge SOURCE_ISSUE_ID --app exports --target DESTINATION_ISSUE_ID
```

Merges keep every original issue's history and can be undone with
`gregale debug issue split`. To pull part of an issue out, such as one route of
an HTTP issue, use **Preview splitting matching occurrences** in the dashboard
and then **Apply split rule**; future matching occurrences follow the new issue.
See [Merge and split issues](issues-grouping.md#merge-issues-that-are-one-failure).

### Compare two releases

```sh
gregale debug issue releases compare --app exports --baseline BASELINE_UUID --candidate CANDIDATE_UUID
```

This compares the 5xx rate, new and regressed issues and affected customers
over the last 24 hours.

## Customer impact

Customer counts (`--sort impact`, `--min-customers`, impact alerts) count only
*verified* customers: requests that Gregale itself authenticated, through a
Gregale API consumer key (`gregale api consumer`) or a platform tenant credential,
matched to the occurrence by request ID or trace ID.

If your app authenticates its own users (sessions, its own API keys, an external
identity provider), it has no verified customers: every occurrence is
unattributed, the CLI shows `unavailable` instead of `0`, and customer
thresholds never fire. Use event-count alerts instead.

Counts cover the occurrences Gregale received and still retains. Failures your
code never reported, or that have expired, are not counted.

When a JWT edge rule verifies a customer, impact also reports
`identified_users`: the distinct end users (the token's `sub`) behind those
occurrences. Gregale never stores a `sub`, only a digest private to your
account. A user is counted when the occurrence's request was kept by exact
request collection or as an exact debugger sample of its trace; requests
folded into a telemetry summary name no user, so the number is a lower bound.

## Alerts

Every alert can go to an app webhook. Slack delivery is a preview (see below).

| Alert | Fires when | Set up with |
|---|---|---|
| New issue, regression, resolved, reopened, assigned, ignored | the issue changes state | webhook filters `issue.created`, `issue.regressed`, … |
| Event frequency | an issue records N events within a window | `gregale debug issue frequency set` |
| Customer impact | verified customers in 24 hours cross a threshold | `gregale debug issue impact-alert --min-customers 5` |
| Compound | events **and** verified customers cross thresholds in one window | `gregale debug issue compound-alert set` |

For example, alert when an issue records 50 events in five minutes in
production, at most every 30 minutes:

```json
{
  "expected_revision": 0,
  "rules": [{"key": "production-burst", "enabled": true, "environment": "production",
             "minimum_events": 50, "window_seconds": 300, "cooldown_seconds": 1800}]
}
```

```sh
gregale debug issue frequency set --app exports --rules-file frequency.json
```

Webhook deliveries are signed and retried at least once; deduplicate them by
delivery ID.

**Slack (preview).** Slack alerts are a preview (`issue-slack`) and
appear only for accounts in it. Choose **Connect Slack** on the Issues page, pick a channel per team,
and select which alerts to send. Slack messages carry the alert and a link to
the issue, never stack traces or titles. Responders can acknowledge or snooze an
issue from Slack; unacknowledged issues can send reminders and escalate to a
backup team. See [Slack alerts](issues-reference.md#slack-alerts).

## GitHub and Linear

> **Preview.** The GitHub and Linear integrations are a preview
> (`issue-trackers`) and appear only for accounts in it. App webhooks carry
> every Issues alert.

Link an issue to an existing GitHub or Linear ticket, create one from Gregale,
and optionally keep their open/resolved state in sync:

```sh
gregale debug issue links save --app exports --issue ISSUE_ID --url https://github.com/owner/repo/issues/42
gregale debug issue tickets create --app exports --issue ISSUE_ID --provider github \
  --target owner/repo --title 'Fix export failures' --request-id REQUEST_UUID --native
```

`--native` uses the app's connected GitHub App or Linear connection instead of a
token on your machine. Automatic sync is opt-in per ticket and never resolves a
Gregale issue without a fixing deployment. See
[GitHub and Linear tracker links](issues-reference.md#github-and-linear-tracker-links).

## Limits

| Plan | Issues/app | Retained events/app | Events/minute/app | Retention | Active tokens/app |
|---|---:|---:|---:|---:|---:|
| Hobby | 200 | 10,000 | 120 | 7 days | 20 |
| Pro | 1,000 | 50,000 | 600 | 30 days | 100 |
| Scale | 5,000 | 200,000 | 2,400 | 90 days | 200 |

- Over the events-per-minute limit, ingestion returns `429` with
  `Retry-After: 60`. The SDK reporters wait and retry; events already accepted
  are kept.
- A full event store never refuses new failures: the app's oldest stored events
  are removed to make room, so a noisy issue cannot hide a new one. Issue counts
  keep growing.
- Open issues, and issues that still have stored events, count toward the issue
  limit. Resolved issues whose events have expired stop counting but are kept,
  so a recurrence still shows as a regression.
- An event is at most 64 KiB, with 32 frames, a 2 KiB message and a 16 KiB stack
  trace. Timestamps must be within retention and at most five minutes ahead.

Limit errors include the limit, the attempted value and a link to this section.
More in [Limits](issues-reference.md#limits).

## Privacy

Reporters never capture local variables, request bodies, headers, cookies or
environment variables. Gregale redacts known secret patterns (API keys, tokens,
passwords in URLs) before storing an event and records which redactions it
applied, but pattern matching cannot catch everything: keep secrets and personal
data out of exception messages and log lines. Slack messages and tracker tickets contain IDs
and counts only unless you add text yourself.

## Investigate with an agent

An agent connected through the [Gregale MCP server](mcp.md#investigate-an-issue)
can list your issues and read one in full: the latest stack trace, crash logs,
the first release that recorded it and the release before. Connect it with
"Diagnose and recover" and allow diagnostics for the app. It gets read-only
access to issues, and no customer IDs.

## Next steps

- [Report exceptions](issues-report-exceptions.md), [source maps](issues-source-maps.md),
  [grouping](issues-grouping.md), [alerts](issues-alerts.md) and
  [owners and views](issues-ownership.md): step-by-step guides.
- [Issues reference](issues-reference.md): every option, endpoint and integration.
- `gregale debug request REQUEST_ID`: inspect the request behind an occurrence.
- [Alerts](alerts.md): app-wide alerting beyond Issues.
