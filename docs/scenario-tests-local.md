# Test a local app with gregale test

Run a scenario's native requests and checks against an app on your machine, let
the test start and stop the app, and turn a Postman collection into a native
scenario. None of this needs a platform login.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Local HTTP tests and case data

Start your application with its normal local development command, then run the
same native requests and checks against it:

```sh
gregale test --scenario api-smoke --engine local --base-url http://localhost:3000
gregale test --scenario customer-export --engine local --base-url http://localhost:3000 \
  --data cases.json --repeat 2 --report results.json --junit results.xml
```

The `local` engine sends real HTTP requests to a local app. It can start the app
from the manifest, or use an already running app with `--base-url`.
It requires no platform login and provisions no Gregale resources. `--base-url`
must be an HTTP origin on `localhost` or a loopback IP address, with no path,
credentials, query, or fragment. Redirects are not followed. Execution order is
`setup`, `trigger`, `requests`, `checks`, assertion `command`, then `cleanup`.
Cleanup runs after failures and interruption. The scenario's `source` directory
is the working directory for commands; it need not contain a deployable app.

Local runs do not deploy `services`, create PostgreSQL databases or buckets,
apply `secrets` or consumer authentication policy, or create consumers. Configure
your local app and its dependencies beforehand, or use `setup` and `cleanup`
commands. For a step with `as: customer-a`, provide the existing local test key
in `GREGALE_TEST_CONSUMER_CUSTOMER_A_KEY`; an optional
`GREGALE_TEST_CONSUMER_CUSTOMER_A_ID` is also passed to commands. Missing keys
fail before setup. These keys remain owned by your local fixtures.

Platform `wait_for` conditions are rejected by the local engine. Use `real-vm`
for queue, invocation, delivery, object, and lifecycle evidence. `--profile`,
`--preflight`, and `--max-workload-minutes` apply only to real-VM tests. Reports
label local runs with `engine: local` and `profile: local` and contain no VM wake
evidence. A local HTTP test and a simulated test do not establish that an app
behaves correctly after being parked and restored.

## Start and stop the app with the test

Declare the foreground app command in `local` to run everything with one command:

```yaml
version: 1
scenarios:
  api-smoke:
    project: my-api
    source: .
    local:
      command: [node, server.js]
      readiness:
        path: /health
        status: 200
        timeout: 30s
      shutdown_timeout: 5s
    checks:
      - name: health
        method: GET
        path: /health
        expect: {status: 200}
```

```sh
gregale test --scenario api-smoke --engine local
gregale test --scenario api-smoke --engine local --load --vus 5 --duration 30s \
  --progress --report results.json --junit results.xml
```

Gregale chooses an available loopback port. The app and fixture commands receive
`HOST`, `PORT`, `GREGALE_TEST_HOST`, `GREGALE_TEST_PORT`, and `GREGALE_TEST_URL`,
along with the usual run identity and case data. Inherited `HOST` and `PORT` are
replaced for this run. Configure your app to bind these values; for example,
Node's HTTP server can use `server.listen(Number(process.env.PORT), process.env.HOST)`.
Commands run in `source` and do not implicitly use a shell. An executable can also
take `${local.host}`, `${local.port}`, or `${local.url}` in its argument list:

```yaml
local:
  command: [python3, -m, http.server, '${local.port}', --bind, '${local.host}']
```

When `local.command` is declared, `--base-url http://localhost:3000` selects port
3000 for the managed app. An occupied port fails before startup; Gregale does not
attach to or stop the existing server. `localhost` resolves to `127.0.0.1` in this
mode. The port reservation is released immediately before launching the command,
so the app must bind it itself. Without `local.command`, `--base-url` continues to
target an app you started separately.

Execution is `startup` and readiness, `setup`, `trigger`, `requests`, `checks`,
assertion `command`, `cleanup`, then `shutdown`. With `--load`, the concurrent
journeys replace the individual requests and checks. Each data row and repeat
starts a fresh app process. Cleanup can still call the app after failed checks,
Ctrl-C, or SIGTERM. An app that exits before shutdown fails the run, even with exit
code zero. The command must stay in the foreground; it must not detach or daemonize.

Readiness sends unauthenticated GET requests every 100 ms without redirects or
proxies. Defaults are `/`, status `200`, and `30s`; timeout is limited to `1s..5m`
and also respects the overall scenario timeout. The path cannot contain a query,
fragment, or template. Setup does not run until readiness succeeds. Put any setup
needed to start the server in the app command itself.

Shutdown sends SIGTERM to the app's process group, waits up to
`shutdown_timeout` (`1s..30s`, default `5s`), and uses SIGKILL for remaining
processes when necessary. Forced shutdown is recorded and does not by itself
fail the test. JSON and JUnit include `local_app` readiness and shutdown evidence
and the `startup` and `shutdown` phases. App output is held in a bounded 64 KiB
tail and printed to stderr only after a failed run; it is omitted from reports
and JSON stdout. Managed startup is supported on Unix platforms, including Linux
and macOS. The `local` block is used only by `--engine local`.

## Import a Postman collection

Create a native scenario from a local [Postman Collection v2.1 JSON
export](https://schema.postman.com/json/collection/v2.1.0/docs/index.html):

```sh
gregale test import --from collection.json --project export-api
```

The command creates `gregale-test.yaml` with an `api-collection` scenario. Use
`--source`, `--scenario`, and `--output` to change those defaults. Import is local
and never sends collection requests, downloads a runner, or requires a platform
login. The new manifest has private file permissions and cannot overwrite an
existing file.

This is a request scaffold. Review its expected statuses and add native
`expect.json`, `capture`, `checks`, or assertion commands for business behavior.
A request with one distinct saved response status uses that code. Requests with
no saved status default to `200`; `--status CODE` changes the fallback. Multiple
distinct saved codes require an explicit `--status CODE`. Saved examples supply
draft expectations; they do not establish what the original test asserted.

### Supported conversion

- Requests keep their order through nested folders; duplicate names get unique
  native step names.
- Enabled structured headers and query parameters are copied. Disabled entries
  are omitted, repeated query parameters are preserved, and literal structured
  query values are URL encoded.
- Raw JSON bodies are converted to native `json` bodies. Quoted `{{count}}`
  references become `${data.count.string}` to keep their string type; unquoted
  references become `${data.count}` and use the case input's JSON type. Literal
  numbers are preserved or the import fails with a request for a case input.
- `noauth` and bearer authentication follow collection, folder, and request
  inheritance. A bearer token must be a complete named variable such as
  `{{token}}`. Literal bearer tokens and literal `Authorization`, `Cookie`, and
  `X-Api-Key` credentials are rejected.
- URL strings and structured URL objects are supported. Declared `:id` path
  parameters become case inputs.

All requests must share one origin. The original host is removed so execution
targets the local app or isolated Gregale app. A leading origin variable such
as `{{baseUrl}}` is removed too. If its exported value includes a path prefix
such as `https://api.example/v1`, `/v1` is retained in the native paths. An
undefined origin variable is assumed to represent an origin with no path prefix.
Review that prefix if an environment supplied a different URL. A collection that
calls multiple external services must be split into separate scenarios.

Other `{{variable}}` references become runtime `${data.field}` inputs.
Camel case names are converted to lowercase with underscores, so `customerId`
becomes `customer_id`. Import prints the required variable-to-field mappings;
colliding names are rejected. Exported values for these inputs are omitted.
Supply fresh test values in the existing JSON/CSV case file:

```json
[{"customer_id": "customer-a", "count": 10, "token": "local-test-token"}]
```

```sh
gregale test --validate --scenario api-collection --engine local --data cases.json
gregale test --scenario api-collection --engine local \
  --base-url http://localhost:3000 --data cases.json --junit results.xml
```

The importer does not read Postman environment files or reproduce variable
default values and scope changes. Supply those values as case inputs or explicit
native fixtures. Imported scenarios that use `${data.*}` currently run with the
local engine; real-VM case data is not supported yet. Import says so when the
collection had variables. The local engine also ignores a scenario's secrets,
services, PostgreSQL and buckets, and prints a warning when they are declared.

### Scripts and unsupported features

An enabled collection, folder, or request script stops import by default.
To deliberately generate only the requests:

```sh
gregale test import --from collection.json --project export-api --requests-only
```

The import summary reports how many scripts were omitted. Port their assertions,
response captures, setup, and execution order changes into native steps before
using the scenario as a replacement for the collection's tests. Scripts are
never executed, even with `--requests-only`. That option does not allow other
unsupported request features.

Form data, files, binary and GraphQL bodies, variables in JSON object keys,
dynamic and vault variables, authentication types other than bearer/noauth,
custom proxies and certificates, and protocol profile options are rejected.
Native requests do not reproduce Postman's cookie jar or automatic redirects.
Collections are limited to 5 MiB, 100 requests, 16 folder levels, and 32 required
case fields. Import errors leave no partial manifest. To import the requests
that can be converted, pass `--skip-unsupported`: each skipped request is listed
with its reason. `gregale --json test import` returns request counts, fallback
status counts, omitted script counts, skipped requests, and input field mappings
without copying variable values or script contents.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Write HTTP and gRPC scenario steps](scenario-tests-http-steps.md)
- [Load test an app with gregale test](scenario-tests-load.md)
- [Run named suites in CI](scenario-tests-suites.md)
- [Beta notes](scenario-tests.md#beta-notes)
