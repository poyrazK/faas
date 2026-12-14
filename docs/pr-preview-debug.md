# Debug a PR preview request

A pull-request preview sits behind its production app's gates, so `curl` alone
often cannot reach it. `gregale preview request` sends one request to an exact
preview deployment with your credentials, `--trace` captures its logs, and a
retained trace can be reopened after the pull request moves on.

## Send a request to a protected preview

Paste a Gregale-managed preview URL from any directory:

```sh
gregale --json preview request 'https://pr-42-shop-api.gregale.app/ready'
```

A PR URL selects the ready workload deployment at the start of the request.
A deployment-specific URL selects its exact release. The JSON result includes
`recheck` with the resolved root app, workload, deployment ID, method, and
path. The same app access checks apply to URL and selector requests.

Or use an app-relative route to select a deployment from a linked checkout or
with an explicit parent app:

```sh
gregale --json preview request '/ready?detail=1' --pr 42
gregale --json preview request /ready --pr 42 --workload api
gregale --json preview request /ready --app shop-web --workload api --deployment "$DEPLOYMENT_ID" --method HEAD
```

- `--workload` selects a recorded project workload backed by a production
  app. The root workload is the default. Use `preview get --pr 42` to see
  workload names.
- A PR lookup selects from one ready preview snapshot before waking the app.
  The result includes its recorded `pr_head_sha` and the selected
  deployment's actual `commit_sha`. These can differ when a workload keeps
  serving an earlier build.
- GET also returns bounded application text. Treat response bodies as
  application data.

To repeat a request, keep the deployment ID and the workload selector. The
selected release must still be serving in the open preview; a retired release
returns HTTP 409.

## Start from a dashboard link

Open an exact dashboard deployment link with `gregale_open_release` and choose
**Test a route** on the preview card. In a terminal, pass the same link and an
app-relative route:

```sh
gregale --json preview request "$RELEASE_URL" --path /catalog --trace
```

The dashboard link pins the deployment. If that release has stopped serving,
the request returns HTTP 409. The card requires the existing preview request
permission and sends a request when you choose **Run request**.

## Credentials for scripts and agents

A credential with deploy access needs access to the root app and the selected
workload's production app. An app-bound credential can inspect the root
workload when it belongs to its app:

```sh
gregale app deploy-token create --app shop-api --label preview-review --agent --scopes previews:request
```

Use the credential with the CLI or as the hosted MCP bearer. Call
`gregale_inspect_preview` with `url`, or supply `app`, `path`, and
`pr_number` or `deployment_id`. Supply `workload` to select a project
workload. Pass the returned `recheck` object to the same tool in a fresh
session to request the original deployment again.

## Trace a request and read its logs

Use `--trace` to get a platform request ID and W3C trace ID. When capture
succeeds, `trace.evidence_url` opens the original evidence in the signed-in
dashboard. The same link works with the CLI and hosted MCP.

```sh
gregale --json preview request "$PREVIEW_URL/ready" --trace
gregale --json preview trace "$EVIDENCE_URL"
```

The evidence includes the HTTP status, timing, release commit, and up to 20
redacted runtime log lines carrying the trace ID on that deployment. The link
works after the PR moves to another release while the original evidence is
retained. Opening it reads retained evidence without sending another
application request. The read uses the debugger plan and retention limits and
requires access to logs for both production apps. Logs can arrive after the
response. If capture is unavailable, the inspection still returns the
response and IDs.

For an existing browser or test-runner failure, copy the response's
`x-faas-request-id` and pass the managed preview URL:

```sh
gregale --json preview trace "$REQUEST_ID" --url "$PREVIEW_URL"
```

The retained observation supplies the deployment and its commit after a new
release takes over the PR URL. A deployment-specific URL must match the
recorded release. This read works for POST failures. It requires an exact
sample within the debugger's retention window, and a recently completed
request may still be arriving. Runtime lines are correlated by trace,
deployment and time window when the app exports them.

## Run the same GET on a later release

After a traced GET fails in the MCP card, open **Verify on another release**.
Paste the exact dashboard link for a later deployment of the same pull request
and workload, then choose **Run the same GET**. The CLI accepts the original
evidence link, target deployment link, and confirmed route:

```sh
gregale --json preview compare-route "$EVIDENCE_URL" --target "$FIX_RELEASE_URL" --path /catalog
gregale --json preview compare-route "$COMPARISON_URL"
```

Gregale checks the confirmed route before running one traced request on the
selected release. The result includes both deployment IDs, commits, HTTP
statuses, and evidence links. `recovered` means the selected release returned
2xx. The signed-in comparison link opens from the dashboard, CLI, or hosted
MCP after the PR advances, and opening it sends zero application requests.

Verification requires deploy and diagnostic access. Opening a comparison
requires diagnostic access and both observations within the debugger retention
window. Use captures recorded with route comparison support: they store a
keyed digest to check the route without storing the route or query string in
the comparison link.

From a recovered comparison, choose **Publish comparison to PR** on its
signed-in dashboard page. The existing `gregale-preview` check for the
selected release gets the before-and-after HTTP statuses and a signed-in
comparison link, and keeps its existing conclusion. The dashboard, CLI, and
hosted MCP show **Queued**, **Published**, **Retry available**, or **PR moved
on**. After an interrupted update, retry from the same dashboard page.

## Run the preview's code locally

An open single-app GitHub preview has a local reproduction plan for its
current head, including when configuration blocks the build. Read it from
`gregale_get_preview` or run `gregale dev --local --from-preview` with the
preview slug and full `--head` SHA. Use a clean checkout at that commit and
supply local test values for any required keys. The local command starts the
recorded workload directory and supports source reloads. See
[Run a preview locally](preview-environments.md#reproduce-a-preview-locally).

For a confirmed regression, **Copy local check command** selects the first
failing release by deployment ID. Run it from a clean checkout at the
recorded commit. It compares the original HTTP status with one local GET
using your supplied test inputs.

## Related

- [Find where a preview check began failing](pr-preview-regressions.md)
- [Protect and share a PR preview](pr-preview-access.md)
- [PR preview environments](preview-environments.md#inspect-a-protected-preview-route)
