# Check API changes before a release

> Preview. Available on every plan for accounts with the preview.

Removing a route, or asking for a new field, breaks clients that were written
for the release before. The API change check compares the OpenAPI document in
your source with the one of the release that is serving. It lists what breaks
clients, and the customers who called it lately.

## Add your OpenAPI document

Keep one OpenAPI 3.0 or 3.1 file in the source you deploy. Gregale looks for
`openapi.json`, `openapi.yaml` or `openapi.yml` in the app's root, then in
`api`, `docs`, `doc`, `spec`, `specs`, `openapi`, `public`, `static` and
`schema`. The nearest one is used. It may be at most 2 MB and must list every path
itself, not in other files.

When your framework generates the document, write it to a file before you deploy.
For FastAPI:

```sh
python -c 'import json, main; print(json.dumps(main.app.openapi()))' > openapi.json
gregale deploy
```

The first deploy with a document has nothing to compare with. Every deploy after
it does.

## What you see

`gregale deploy` prints breaking changes right after it sends the source:

```text
2 API change(s) in this release break clients
  GET /orders/{id}/legacy removed
    412 call(s) since Dec 18, 3 without a customer key
    Acme: 380, last Dec 31 10:04 UTC
    Globex: 29, last Dec 24 08:12 UTC
  POST /orders now requires /properties/color
    no calls seen since Dec 18
```

Read the check of any release later, also in CI:

```sh
gregale release api-changes v42 --app my-api
gregale release api-changes v42 --app my-api --check   # exit 1 on breaking changes
```

The API has the same at `GET /v1/deployments/{id}/api-changes`, and agents on the
[MCP server](mcp.md) read it with `gregale_get_api_changes` from the `release`
toolset.

A deploy of a pull request preview is compared with production, so you see the
changes before you merge.

## What counts as breaking

- a removed route, method or response
- a new required parameter, field or request body, or a narrower type or limit
- a response field that is gone, or has another type
- a route that now needs a login

Additions are fine. `gregale release diff` lists those too. Parts of a document
that cannot be compared are counted as not judged, and the status is then
`incomplete` when nothing else was found. That is not a pass: look at them
yourself.

## Who calls a route

Calls come from your app's request history of the last 14 days, or of the days
your plan keeps when that is less. The Free plan keeps none. Customers are
known when they use their own key for your API; other calls are counted as
"without a customer key".

A route without calls can still be in use: by a client that runs once a month,
or because requests were not recorded.

## Refuse breaking changes

By default the check only warns. To refuse such a deploy before it is built:

```sh
gregale app update my-api --api-change-check block
```

A refused deploy answers `422 api_changes_found` with the changes. To deploy it
once anyway:

```sh
gregale deploy --accept-api-changes
```

In the API this is `accept_api_changes` on the source deploy. Retries and
rebuilds of an earlier release, and previews, are never refused. When the check
itself fails, the deploy goes on and the status is `unavailable`.

## Make the change safely

Add the new route or field first and keep the old one. Mark the old one
`deprecated` in the document, tell the customers listed, and remove it in a
release after they have moved. [Route lifecycles](route-lifecycle.md) can
announce the date to clients.

## Related

- [See what a release changes](releases-diff.md)
- [Check SQL migrations before a release](migration-check.md)
