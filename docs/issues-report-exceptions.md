# Report exceptions to Gregale Issues

Send your app's exceptions to [Gregale Issues](issues.md) from the Node, Python
or Go SDK, the REST API or an OpenTelemetry exporter. Reported exceptions carry
stack traces, so they group more precisely than the HTTP 5xx and runtime
failures Gregale records on its own.

Node and Python apps can also have their unhandled errors
[captured automatically](issues-automatic-capture.md), with no code.

Issues is available on Hobby, Pro and Scale.

## Report from code running on Gregale

Code running on Gregale needs no token. The reporter authenticates with the
instance's own identity, which names the deployment it runs, so every event is
filed under the right release after each deploy and rollback.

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

Go (`go get github.com/gregale-dev/gregale-go@latest`; the reporter is in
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

For Go worker panics,
`defer issues.RecoverAndRepanic(preview.IssueContext{SourceKind: "worker", InvocationID: invocationID})`
records the panic and re-panics with the original value.

### Pass the request ID

Pass the request ID, and the trace ID if you have one, with each capture. It
links the occurrence to the request in `gregale debug request`, lets Gregale
count the customer it affected, and stops one failure from being counted twice
when the same request also returned a 5xx.

### Add tags and breadcrumbs

Tags and breadcrumbs add context to an occurrence without changing how it
groups. In Node, create one collector per request or job:

```ts
import { createIssueContext } from '@gregale/sdk-node/preview';

const context = createIssueContext();
context.setTag('component', 'payments');
context.addBreadcrumb({ category: 'workflow', message: 'starting charge' });
issues.captureException(error, context.snapshot());
```

The collector keeps the latest 16 breadcrumbs, each message at most 256 bytes.
Tag keys are limited to `component`, `operation`, `feature_flag`,
`feature_variant`, `dependency`, `region`, `job_type`, `workflow`, `state`,
`error_class`, `release_channel` and `runtime`; other keys are dropped. Filter
the inbox by a tag with `gregale debug issue list --app exports --tag component=payments`.

### What the reporter does with events

Reporters send in the background from a bounded in-memory queue. They retry
`429` and `5xx` responses with stable event IDs, so a retry never counts twice.
A process crash can lose queued events. `close()` returns `false` (Go:
`preview.ErrIssueReporterDropped`) if any event was dropped, and `stats()` in
Node and Python reports queued, accepted and dropped counts.

## Report from outside Gregale

CI jobs and code on other hosts use a reporting token bound to one deployment:

```sh
gregale debug issue token create --app exports --release DEPLOYMENT_ID --name ci --expires-in 24h
gregale debug issue token list --app exports
gregale debug issue token revoke TOKEN_ID --app exports
```

The token starts with `g_issue_` and is shown once. Store it as a secret and
pass it as the reporter's `token`, or set `GREGALE_ISSUE_TOKEN`. A token
expires after at most 90 days. Because it names one deployment, create a new
token with each deployment and revoke the old one.

## Send events with the REST API

Post an event to `POST /v1/apps/{slug}/issue-events` with the token as a bearer
credential:

```sh
curl -X POST "https://api.gregale.dev/v1/apps/exports/issue-events" \
  -H "Authorization: Bearer $GREGALE_ISSUE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "event_id": "6f1c2a4e-8d3b-4c5a-9e7f-0a1b2c3d4e5f",
    "occurred_at": "2026-12-17T13:40:40Z",
    "exception_type": "TypeError",
    "message": "Cannot read properties of undefined",
    "frames": [{"file": "/app/src/exports/build.js", "function": "buildRow", "line": 10, "in_app": true}],
    "route": "/exports",
    "http_status": 500
  }'
```

An event needs a UUID `event_id`, an RFC 3339 `occurred_at` and an
`exception_type`. Everything else is optional: message, stack trace or frames,
request and trace IDs, route, HTTP status, `source_kind`, tags and breadcrumbs.
The response is `202` with the `issue_id` the event joined and whether it was a
`duplicate` or a `regressed` issue.

Reuse the exact payload when retrying. A reused event ID with a different
payload returns `409`. The token decides the app, deployment and environment;
the event can't override them.

## Export exceptions with OpenTelemetry

Point an OTLP/HTTP exporter at the Issues endpoint with the same bearer token.
For example, with the standard exporter variables:

```sh
OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=https://api.gregale.dev/v1/apps/exports/issue-events/otlp/logs
OTEL_EXPORTER_OTLP_LOGS_HEADERS="Authorization=Bearer g_issue_..."
```

Traces go to `/otlp/traces` instead. Protobuf and JSON are both accepted.
Gregale keeps `exception` span events and log records that carry
`exception.type` or `exception.message`, and ignores everything else. Add a tag
with a string attribute named `gregale.issue.tag.<key>`, for example
`gregale.issue.tag.component`.

Trace sampling can drop the spans that carry exceptions. When you sample
traces, export exceptions as logs or use an SDK reporter. An export is capped at
4 MiB and 512 exception records; records over the cap are reported as rejected
in the OTLP `partialSuccess` response, so lower the exporter's batch size if you
see that.

## Limits

An event is at most 64 KiB, with 32 frames, a 2 KiB message and a 16 KiB stack
trace. Its timestamp must be inside your plan's retention and at most five
minutes ahead. Over the events-per-minute limit, ingestion returns `429` with
`Retry-After: 60`; the SDK reporters wait and retry. The per-plan numbers are in
[Issues limits](issues.md#limits).

Reporters never capture local variables, request bodies, headers, cookies or
environment variables. Gregale redacts known secret patterns before storing an
event, but keep secrets and personal data out of exception messages.

## Related

- [Gregale Issues](issues.md): triage, regressions and customer impact.
- [Control how errors group](issues-grouping.md): grouping strategies, error
  codes, merging and splitting.
- [Source maps for Node stack traces](issues-source-maps.md).
- [Issues reference](issues-reference.md#connect-exception-reporting): every
  field and endpoint.
