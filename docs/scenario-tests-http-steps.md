# Write HTTP and gRPC scenario steps

Declare the requests and checks a scenario sends, call gRPC methods, and run the
same scenario once per row of a data file. The same steps work with the local
engine and in real-VM runs.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Native HTTP workflows

For common API tests, declare requests directly. `requests` run after the
lifecycle profile is prepared and before `wait_for`; `checks` run after
`wait_for`. Steps in each list run in order. An assertion `command` remains
optional for application-specific checks. A `trigger` command may also be used
alongside native requests; it runs first.

```yaml
version: 1
scenarios:
  customer-export:
    project: export-api
    source: ./gateway
    consumer_auth_mode: required
    consumers:
      - name: customer-a
      - name: customer-b
    requests:
      - name: submit
        as: customer-a
        method: POST
        path: /exports
        json: {format: csv, run: '${run.id}'}
        expect:
          status: 202
          content_type: application/json
          json: {'/owner': customer-a}
        capture: {export_id: '/id'}
    checks:
      - name: forbidden-read
        as: customer-b
        method: GET
        path: /exports/${steps.submit.export_id}
        expect: {status: 403}
```

`as` uses a short-lived Gregale consumer key declared under `consumers`.
Application-owned identity still needs the application's own headers or
fixtures. `expect.json` and `capture` use JSON Pointers such as `/result/id`;
the latter accepts string, number, and boolean values. Captures can be used
in later paths, headers, JSON bodies, and expectations. `${run.id}` supplies
the isolated run ID. Captured values in paths and queries are URL escaped.
The JSON report lists each request's name, method, path without query, status,
duration, and result; it does not include response bodies or credentials.
Native requests stay on the isolated app URL and do not follow redirects.
Header names must be unique ignoring case, and header values must be valid HTTP
field values after template expansion. Invalid literal values fail validation;
values supplied by captures or case data are checked before each request.
`expect.content_type` compares the media type and every explicitly declared
parameter; extra response parameters are allowed. Charset values are compared
case-insensitively. HEAD requests and responses expected to have status 204 or
304 can check status and content type but cannot use JSON assertions or captures
because they have no response body. Substituted path segments that resolve to
`.` or `..` are percent-encoded to preserve them as data.
Array indices in JSON Pointers use
`0` or a positive decimal integer without leading zeros; signed indices are invalid.
Request and inspected response JSON are limited to 1 MiB each. Inspected responses
must contain exactly one complete JSON value; trailing data or additional values
fail the step. Each request has a 30-second timeout within the scenario timeout.
Request bodies and JSON expectations must contain JSON-encodable values, including
finite numbers. Numeric assertions compare exact values, so `1`, `1.0`, and `1e0`
match without rounding large integers, decimal literals, or changing array order.
Omitting `json` sends no request body; an explicit `json: null` sends the JSON
value `null` with `Content-Type: application/json`. JSON bodies, including `null`,
are rejected on GET and HEAD requests.

An asynchronous request may capture an invocation ID under the name used by
`wait_for.invocations[].trigger_key`. The existing object, delivery, and queue
wait conditions then run before `checks`. Native request steps run with
`real-vm` or `local`. A `--engine simulated` run still needs its own
`simulation` command.

To create a small starting manifest from an OpenAPI document:

```sh
gregale test init --from openapi.yaml --project export-api --source ./gateway
gregale test --validate
```

The generator selects public GET routes with no path or required query
parameters, no required request body, and a declared 2xx response. GET request
bodies referenced through `$ref` are skipped because their requirements are not
resolved. It adds status and JSON content-type
checks where applicable, skips other operations, and never overwrites an
existing manifest. Review the generated requests, then add authentication,
fixtures, ownership, idempotency, and business assertions explicitly.
An empty security alternative makes authentication optional. The generator
uses the effective operation, path, or document server URL's path prefix while
targeting the selected test app. Server URLs with variables or conflicting path
prefixes must be resolved to an explicit choice before scaffolding. JSON content
types are checked even when the response has no schema or uses a local response
reference; unsupported response references stop scaffolding. Local path-item
references are resolved, including chains; external, cyclic, unresolved, or
ambiguous path-item references stop scaffolding rather than silently omitting
routes. Input must be a regular, non-symlink file of at most 5 MiB.

## gRPC steps

A request or check can call a gRPC method instead of sending HTTP. Give the
scenario the service's `.proto` files, or let the CLI ask the server through
gRPC reflection:

```yaml
scenarios:
  catalog-smoke:
    project: shop
    source: ./src/productcatalogservice
    grpc:
      protos: [protos/demo.proto]   # relative to this manifest
      import_paths: [protos]        # optional
      reflection: auto              # auto (default), always or never
    requests:
      - name: list-products
        grpc:
          method: hipstershop.ProductCatalogService/ListProducts
          message: {}
          metadata: {x-tenant: acme}
          timeout: 5s
        expect:
          code: OK
          json: {/products/0/id: OLJCESPC7Z}
          headers: {content-type: application/grpc}
          trailers: {x-trace: t1}
        capture: {first_product: /products/0/id}
      - name: get-product
        grpc:
          method: hipstershop.ProductCatalogService/GetProduct
          message: {id: "${steps.list-products.first_product}"}
        expect:
          json: {/name: Sunglasses}
```

- `method` is `package.Service/Method`. With `reflection: auto` the protos are
  used when they define the method and server reflection otherwise; `never`
  needs the protos, `always` ignores them. `gregale test --validate` compiles
  the protos and checks every method they should define, without a network
  call.
- Messages are protobuf JSON. Unary and server-streaming methods take
  `message`; client- and bidirectional-streaming methods take `messages`, sent
  in order. `${…}` templates work as in HTTP steps.
- `code` is a status name or number and defaults to `OK`; `message` matches the
  status message exactly. `headers` and `trailers` match response metadata.
- `json` pointers and `capture` read the response object, or, for server- and
  bidirectional-streaming methods, the array of responses (`/0/id`).
  `message_count` checks how many responses arrived.
- `as` sends the consumer's key as `authorization: Bearer …` metadata.
- `--engine local` dials the loopback app over plaintext HTTP/2;
  `real-vm` dials the deployed app over TLS. gRPC steps add no wake evidence,
  and load mode (`--load`) runs HTTP steps only.
- A step reads at most 1,000 response messages and 1 MiB of response JSON; a
  request message may be 1 MiB; the default timeout is 30 s, at most 5 minutes.

## Run the same scenario for JSON or CSV rows

`--data` applies to the local and real-VM engines. A JSON data file is an array
of objects with the same fields in every row:

```json
[
  {"format": "csv", "limit": 10, "include_archived": false},
  {"format": "json", "limit": 25, "include_archived": true}
]
```

Reference these fields in paths, queries, headers, JSON bodies, or expectations:

```yaml
requests:
  - name: submit
    method: POST
    path: /exports
    json:
      format: '${data.format}'
      limit: '${data.limit}'
      include_archived: '${data.include_archived}'
      run: '${run.id}'
    expect: {status: 202}
    capture: {export_id: '/id'}
checks:
  - name: read
    method: GET
    path: /exports/${steps.submit.export_id}?format=${data.format}
    expect:
      status: 200
      json: {'/format': '${data.format}', '/limit': '${data.limit}'}
```

An exact `${data.limit}` or `${data.include_archived}` JSON value preserves the
number or boolean type. `${data.limit.string}` forces a string even for a
numeric input. Embedded references such as `limit-${data.limit}`
produce text. CSV uses a header row and treats every value as a string:

```csv
format,label
csv,small-export
json,large-export
```

Data files are limited to 1 MiB, 1–100 rows, and 1–32 fields. Each row must fit
within 64 KiB after JSON encoding so it can be passed in the command environment;
this includes JSON escaping overhead. Oversized rows fail validation before any
scenario runs. Field names begin with a lowercase letter and contain lowercase
letters, digits, and underscores
(at most 64 characters). JSON fields accept strings, numbers, and booleans;
nested values and null are rejected. Unknown `${data.*}` references fail
manifest validation for the selected scenario. Add `--scenario NAME` when other
scenarios need a different data file. Validate before sending requests with:

```sh
gregale test --validate --engine local --data cases.json
```

On the real-VM engine, `gregale test` deploys once per profile and runs every
row on that deploy:

```sh
gregale test --scenario exports --profile warm --data cases.json --report rows.json
```

Each row runs the trigger, requests, waits, checks and `command` with a fresh
run ID (`${run.id}` and `GREGALE_TEST_RUN_ID`) and gets its own receipt;
`deploy_run_id` and `GREGALE_TEST_DEPLOY_RUN_ID` name the shared deploy.
Commands also receive `GREGALE_TEST_CASE` and `GREGALE_TEST_DATA_JSON`. Rows
share the app's state, including databases and buckets, so key data by run ID.
With `--profile cold` or `restored`, only the first row meets the cold or
restored VM; later rows reach a running app. Lifecycle evidence and cleanup
belong to the deploy, so a deploy failure fails every row. Rows always all run;
`--fail-fast` stops later profiles. The scenario `timeout` applies per row:
the shared deploy's budget, session lease and `--max-workload-minutes` estimate
grow with the number of rows. The phase timeline follows the first row; its
last phase fails when any row failed. Real-VM case data does not support staged
`steps`, scenario `chaos`, resilience campaigns, behavior comparison, load,
contained commands (`command_execution`), efficiency sampling or baselines,
and row receipts are not replayable.

Each row runs the whole scenario with a fresh run ID and capture map. Cases run
in file order; `--repeat N` repeats all rows N times. With a manually supplied
`--base-url`, rows share the running app, so use run IDs or fixture cleanup to
avoid shared state. With `local.command`, each row/attempt starts a fresh app.
An assertion failure is reported for its row; remaining rows continue, and the
command exits unsuccessfully if any row fails. Interruption stops new rows.
Commands receive `GREGALE_TEST_CASE` (`row-1`, `row-2`, etc.) and
`GREGALE_TEST_DATA_JSON`, plus the local URL, run ID, engine, profile, and scenario
name. Without a data file, there is one unnamed case with empty `{}` data.
The CLI strips its `GREGALE_TOKEN` and `FAAS_TOKEN` account credential from command environments.
Command output goes to stderr under `--json`.

JSON and JUnit reports identify the row and attempt, including request evidence
and cleanup failures. They omit data values and captures. JUnit names such as
`customer-export/local/row-1#2` distinguish the second run of the first row.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Test a local app with gregale test](scenario-tests-local.md)
- [Load test an app with gregale test](scenario-tests-load.md)
- [Run named suites in CI](scenario-tests-suites.md)
- [Beta notes](scenario-tests.md#beta-notes)
