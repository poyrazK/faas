# Export sandbox telemetry

Send your sandboxes' CPU, memory, disk and network use, and their lifecycle
events, to your own OpenTelemetry endpoint.

This feature is built but not switched on yet. Until it is, the commands below
answer that telemetry export is not available.

It is on Hobby and up: 1 destination on Hobby, 3 on Pro, 10 on Scale.

## Add a destination

Put your endpoint's credentials in a file, one header per line:

```text
Authorization: Basic <token>
```

Then add the endpoint:

```sh
gregale sandbox telemetry create grafana \
  --endpoint https://otlp-gateway.example.com/otlp \
  --headers-file headers.txt
```

Give the base URL. Gregale adds `/v1/metrics` and `/v1/logs`. It sends OTLP over
HTTP with protobuf, compressed with gzip. The endpoint must use `https` and have a
public address.

Headers are sealed when they are stored, and no command or API call shows their
values again.

To send only one kind of data, add `--signal metrics` or `--signal logs`.

Check the first delivery, which comes within a minute:

```sh
gregale sandbox telemetry list
```

## Metrics

Each running sandbox reports about once a minute. Every point carries
`sandbox_id`, `sandbox_kind`, `sandbox_preset` and the session's labels as
`label.<key>`.

| Metric | Unit | Type |
|---|---|---|
| `gregale.sandbox.cpu.used` | % | gauge, average since the last point |
| `gregale.sandbox.cpu.peak` | % | gauge, highest 5 seconds since the last point |
| `gregale.sandbox.cpu.total` | vCPUs | gauge |
| `gregale.sandbox.ram.used` | bytes | gauge |
| `gregale.sandbox.ram.total` | bytes | gauge |
| `gregale.sandbox.disk.used` | bytes | gauge |
| `gregale.sandbox.disk.total` | bytes | gauge |
| `gregale.sandbox.network.received` | bytes | counter since the last start or resume |
| `gregale.sandbox.network.sent` | bytes | counter since the last start or resume |
| `gregale.sandbox.running` | sandboxes | gauge for the whole account |
| `gregale.sandbox.started` | sandboxes | counter for the whole account since you added the destination |

A paused sandbox reports nothing. A sandbox that ends before its first minute
appears in the events and in `gregale.sandbox.started`, but has no points of its
own.

## Events

Lifecycle events, such as `sandbox.ready`, `sandbox.paused`, `sandbox.resumed`
and `sandbox.ended`, arrive as log records. The event name is the record's body and its
`event.name` attribute. The event's data are attributes. See
[React to sandbox events](sandbox-migration.md#react-to-sandbox-events) for the
fields.

Commands' output is not sent.

## When an endpoint fails

Gregale tries again every minute, then every 5 minutes once the endpoint has
failed for 10 minutes. Data waits up to an hour. After that it is dropped and
counted in `dropped_total`.

Metrics and events are sent separately. If your endpoint takes only one of them,
that one keeps arriving, and the list shows the other's error.

Data the endpoint refuses with 400 or 422 is dropped at once, because sending it
again cannot work. After a 413, Gregale sends smaller requests and drops only a
record that is too large by itself.

`gregale sandbox telemetry list` shows the last error and the dropped count. A
delivery whose answer is lost is sent again, so your endpoint can get a record
twice.

## Change or remove a destination

```sh
gregale sandbox telemetry update grafana --headers-file headers.txt
gregale sandbox telemetry update grafana --disable
gregale sandbox telemetry delete grafana
```

`--headers-file` replaces all headers. If you change `--endpoint`, give the
headers again too. `--disable` drops what is waiting; `--enable` starts sending
again.

## API

| Call | What it does | API key scope |
|---|---|---|
| `GET /v1/sandbox-telemetry` | list destinations | `sandboxes:read` |
| `POST /v1/sandbox-telemetry` | add one: `name`, `endpoint`, `headers`, `signals` | `sandboxes:write` |
| `PATCH /v1/sandbox-telemetry/{name}` | change `endpoint`, `headers`, `signals` or `enabled` | `sandboxes:write` |
| `DELETE /v1/sandbox-telemetry/{name}` | delete one | `sandboxes:write` |
