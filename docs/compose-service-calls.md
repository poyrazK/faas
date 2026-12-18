# Call one Compose service from another

Services in the same project call each other by name over Gregale's private
network. A call wakes a parked service when needed. Docker's own addresses,
such as `http://billing:8080`, do not resolve on Gregale, so this guide shows
what to use instead.

## The address of a service

```sh
curl http://billing.internal:10081/invoices
```

`http://billing.svc.gregale:10081` reaches the same service. The port is
always 10081, Gregale's service proxy, which forwards to the service's own
port.

A name is written in its DNS form: lower case, with `_` and `.` turned into
`-`. A Compose service `billing_api` is `http://billing-api.internal:10081`.
The plan warns when a name cannot be called this way, or when two services
end up with the same name.

## Read the injected URL

Declare the dependency, and Gregale gives the caller an environment variable
with the address:

```yaml
services:
  web:
    build: ./web
    depends_on: [billing]   # web gets GREGALE_SERVICE_BILLING_URL
```

For `billing_api`, the variable is `GREGALE_SERVICE_BILLING_API_URL`. Reading
the variable keeps your code free of hard-coded addresses.

## Docker addresses in `environment:`

A Compose value that calls another service by its Docker name is rewritten to
the Gregale address on reviewed deploys (`gregale deploy`, the dashboard),
with no opt-in needed:

| In Compose | Imported as |
|---|---|
| `BILLING_URL: http://billing:8080/v1` | `http://billing.svc.gregale:10081/v1` |
| `PRODUCT_CATALOG_SERVICE_ADDR: productcatalogservice:3550` | `productcatalogservice.svc.gregale:10081` |
| `CACHE_URL: redis://cache:6379` | Not rewritten |

The path is kept and the Docker port is dropped. A bare `host:port`, the form
gRPC clients take, is rewritten when it names a web service; the proxy speaks
HTTP/2 without TLS, so a plaintext gRPC channel reaches it. A value for a
datastore, a raw TCP service, or a second listener of a service needs its
address set by hand. A GitHub push imports only these sibling addresses,
which a service added by the push needs to reach the others.

## Calls stay in one environment

Production reaches the production deployment of `billing`. A service with no
deployment in the caller's environment refuses the call with 403 rather than
sending it to production.

## Limit which services a service may call

By default a service may call every service in its project. To allow only the
services it lists in `depends_on`:

```yaml
x-gregale-service-policy: declared   # every service in this file
services:
  admin:
    build: ./admin
    x-gregale-service-policy: declared   # or just this one
```

Caller allowlists and per-route scopes on the receiving side have [their own
guide](internal-services-allowed-callers.md), and so do [deadlines and
retries](internal-services-deadlines-retries.md).

## gRPC services

A service that serves gRPC says so, and Gregale reaches it over HTTP/2 from
the internet and from its siblings:

```yaml
services:
  orders:
    build: ./orders
    x-gregale-app-protocol: grpc   # http1 (default), http2 or grpc
```

Each production deploy sets the declared protocol. A service that declares
none keeps the protocol set with `gregale app update <app> --app-protocol`.
gRPC needs Hobby or above. A streaming RPC between services ends after about
15 minutes, like any streamed response, so clients should reconnect and
resume.

## Streaming and wake-ahead

```yaml
services:
  events:
    build: ./events
    x-gregale-streaming: true    # as gregale app <app> --streaming-enabled
    x-gregale-wake-ahead: false  # as gregale app wake-ahead <app> off
```

Production deploys apply both, and a service that declares neither keeps its
current settings. Streaming needs Hobby or above; gRPC does not need it.

**Wake-ahead** starts restoring the services an app usually calls while the
app itself is still waking, so a chain of parked services does not wake one
after another. It is on by default for production project services: the
first wake restores the services an app lists in `depends_on`, and Gregale
then learns which ones it really calls. Most projects set it only to turn it
off. See [wake-ahead](service-wake-ahead.md).

## Related

- [Public and internal services in a project](compose-public-internal.md)
- [Internal services](internal-services.md)
- [Networking](networking.md)
- [Deploy a multi-service app](multi-service-apps.md#call-another-service)
