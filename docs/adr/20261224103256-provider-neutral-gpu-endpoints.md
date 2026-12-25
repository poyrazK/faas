# ADR-20261224103256: Provider-neutral GPU endpoints

Date: 2026-12-24
Status: Accepted (owner decisions 2026-12-24 and 2026-12-25). Built and off. The
Runpod adapter has run only against a simulated API, not a real account.

## Context

Gregale runs no GPU work. Its hosts have no GPUs, Firecracker has no GPU
passthrough, and earlier ADRs put GPUs on a separate pool
(ADR-20261027090014 §5). Customers who serve their own model need a place for
that container next to their apps.

Owner decisions, 2026-12-24:

1. The first product is **GPU endpoints**: a customer container behind an HTTP
   endpoint that scales to zero. Jobs, hosted models and GPU sandboxes are not
   part of it.
2. Capacity is **rented first, then owned**, behind one interface.
3. **No provider is chosen.** The foundation stays neutral and the choice comes
   later.
4. The price is the **provider's price plus 5%**, with a required hard spend
   cap, on Pro and Scale at first.

## Decision

### 1. Gregale owns the endpoint; a provider only runs it

`pkg/gpuendpoints` holds the endpoint record, its lifecycle, usage, price and
cap. `Provider` has five calls: `Capabilities`, `Apply`, `Delete`, `Usage` and
`Target`. A Gregale-owned pool will implement the same five.

`Apply` both creates and changes. It is keyed by the endpoint's ID and must
converge on one resource when repeated, so a lost answer cannot pay for two.

The specification uses no provider terms. A GPU class promises memory
(`gpu-16gb`, `gpu-24gb`, `gpu-48gb`, `gpu-80gb`), and the adapter picks the card.
Images are pinned by digest, because each start from zero pulls the image again.

A backend is refused at start-up if it:

- cannot pass a plain HTTP request to the container's port (a queue-only
  product would leak its own request format to customers), or
- loses usage when a resource is deleted (the last minutes could not be billed).

### 2. Placement

Each region lists its backends in order. A new endpoint goes to the first one
that supports the specification and has a price. The record keeps the backend's
ID and a fingerprint of its non-secret settings. A missing or changed backend
fails closed. Changing the order affects only new endpoints.

Region and GPU class cannot change on an existing endpoint. They decide
placement and the price of the hour being recorded.

An endpoint holds no data, so moving one to another provider means starting it
there and switching traffic. That is much simpler than moving a managed
database, but it is not built here.

### 3. Lifecycle

Each pass claims an endpoint under a two-minute lease. Every provider result is
written only while that lease is live. A customer change made during a pass wins
over the pass's result.

The start of a create is stored before the provider is called. If the answer is
lost and the customer deletes the endpoint, "nothing found" is not accepted as
final until 15 minutes after that start.

Turning the feature off stops new endpoints only. Existing ones are still
metered, capped and deleted.

### 4. Usage, price and the cap

Usage is stored per endpoint and UTC hour, in GPU-milliseconds, with the
provider's price and the customer's price. An hour keeps the price it was first
recorded with. Costs are integer millicents, rounded up.

Before each `Apply`, a pass adds this month's cost to the most the endpoint could
cost before the next pass (all workers, for the usage delay plus one minute). If
that reaches the cap, the endpoint is suspended: the provider stops its workers
at once and refuses new ones. It stays suspended until the month ends or the
customer raises the cap.

If usage is more than 15 minutes behind, the endpoint is suspended until usage
returns. Gregale does not run GPUs whose cost it cannot see.

A cap must exceed what the endpoint could cost during that allowed delay.
Otherwise it would be suspended without doing anything wrong.

The cap is as exact as the provider's stop. Cost that arrives after it is
Gregale's: a month is billed at no more than the highest cap the endpoint had in
that month.

If the operator withdraws a price, a running endpoint keeps the last price it
had, so it stays metered and capped.

### 5. Who does what

`apid` records intent and seals values. `outboundd` runs the passes, talks to
providers and carries requests. `outboundd` already is the daemon that holds
customer credentials for outside services.

A ready endpoint is applied again every 10 minutes. This repairs a resource that
somebody changed at the provider, and creates it again if it is gone.

### 6. Environment values and private images

`apid` seals the environment and the registry login to the outbound seal domain
(ADR-20261029202403). It cannot open them again. Only `outboundd` can, when it
applies the endpoint. The API returns names, never values. Sealed data carries
its account, so a row copied to another account does not open.

### 7. Request path

Callers use `/gpu/{endpoint id}/...` on `outboundd`'s public listener with a
token made for that endpoint. Gregale stores a keyed hash of the token. The proxy
removes the caller's token, adds the provider's credential, streams both ways and
applies the endpoint's request timeout. A cold start counts towards it.

Requests in flight are limited to 100 per worker. A stopped, starting or
overloaded endpoint answers with a problem document and `Retry-After`. Customer
apps, their gateway and their wake path are not involved.

### 8. Accounts and billing

`api.PlanLimits.GPUEndpointsMax` is the number of endpoints per account: none on
Free and Hobby, 3 on Pro and 10 on Scale.

A suspended account's endpoints are suspended. An account that is being deleted
has them deleted after 29 days, before the account itself goes on day 30. The
database refuses to remove an endpoint whose provider resource is not confirmed
gone, so an account cannot disappear while its GPUs still run.

`apid` sends owed charges hourly. It sends the difference between the capped
month and what was already delivered. The charge ID names where the difference
starts, so a retry after a lost answer is a duplicate. A month closes after 7
days. `FAAS_POLAR_GPU_ENDPOINT_BILLING_MODE` is `off` by default and needs its
own Polar meter.

### 9. Operator settings

Backends and the names of their secret variables are in the file
`FAAS_GPU_ENDPOINTS_CONFIG` names. The switch and the provider prices are the
runtime setting `gpu_endpoints_policy`. The markup is
`api.GPUEndpointMarkupPercent`. The routes are also behind the platform flag of
the capability `gpu-endpoints`. `gregale gpu` is hidden unless
`FAAS_GPU_ENDPOINTS_PREVIEW=1` is set in the shell.

An adapter must pass `pkg/gpuendpoints/providertest` before it is added to
`gpuendpoints.Drivers`. The kit runs against a real account and spends money.

## Amendment 1 (2026-12-25): Runpod is the first provider

The owner chose Runpod, with one North America region over its Montreal and US
data centers. Google Cloud Run is the second choice: its standard terms forbid
resale. `pkg/gpuendpoints/runpod` implements the five calls on Runpod's REST API
v2 and its load-balancing endpoints.

- **Usage by resource.** Runpod reports usage by its own ID only. The endpoint
  record now keeps every resource ID it ever had, so usage of a lost resource is
  still billed. All endpoints share one billing call per hour and sweep. Figures
  count as final after 5 minutes, which is an assumption to confirm.
- **Lost create answers.** A create carries an idempotency key and our ID in its
  name. A second copy gets no requests, so it costs nothing; delete removes all.
- **No needless restarts.** Settings are compared first, because sending them
  again would replace running workers.
- **Two keys.** `api-key` manages endpoints and `request-key` only calls them.
  Runpod does not say whether a container sees the key of a request.
- **Refused values.** Runpod replaces `{{ RUNPOD_SECRET_x }}` in an environment
  value with a secret of our account, so such values are rejected.
- **Limits.** A request may take 330 seconds. A container's health path must
  answer exactly 200. `PORT`, `PORT_HEALTH`, `HEALTH_CHECK_PATH` and
  `GREGALE_SPEC` in the environment are ours.
- **Disk.** Runpod bills container disk separately. The operator's price per
  GPU-hour must include it.

Example backend file:

```json
{
  "backends": [{
    "id": "runpod-na", "driver": "runpod", "region": "north-america", "namespace": "gregale",
    "settings": {"data-centers": "CA-MTL-3,US-IL-1,US-KS-2", "max-workers": "8", "disk-gb": "50"},
    "secret_env": {"api-key": "FAAS_GPU_RUNPOD_API_KEY", "request-key": "FAAS_GPU_RUNPOD_REQUEST_KEY"}
  }],
  "placement": {"north-america": ["runpod-na"]}
}
```

`TestRunpodLive` runs the kit on a real account. Before launch, these must hold:

1. Runpod permits resale in writing.
2. A container cannot use a credential it sees: neither the request key, which
   could reach other customers' endpoints, nor the `RUNPOD_API_KEY` that Runpod
   documents for its pods.
3. Usage is final within 5 minutes and stays readable after deletion.
4. Setting max workers to 0 stops running workers at once.
5. Workers start only in the listed data centers. The API calls them preferred.
6. What a caller gets when no worker starts within Runpod's 2 minutes; the proxy
   should turn it into a retryable answer.

## Not decided or built

1. **Launch checks.** The list in amendment 1.
2. **Logs.** Customers cannot read container output. `Provider` has no call for
   it, because its shape depends on the first provider.
3. **Operations.** Alerts on `outboundd_gpu_endpoints` and
   `outboundd_gpu_endpoints_unstopped`, and a provider-loss runbook.
4. **Terms.** Sub-processor and data-location terms, since customer requests
   leave Gregale's hosts.

## Alternatives considered

- **Expose a provider's own API.** Faster, but changing provider would break
  every customer.
- **GPU jobs first.** Cost is bounded by a timeout and it is a smaller step. The
  owner chose endpoints.
- **Pick a cheaper provider at run time.** Cold caches and different cards would
  make latency unpredictable. Placement stays fixed per endpoint.
