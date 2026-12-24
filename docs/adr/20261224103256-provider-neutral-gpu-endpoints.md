# ADR-20261224103256: Provider-neutral GPU endpoints

Date: 2026-12-24
Status: Accepted as a foundation (owner decisions 2026-12-24). Nothing starts
it: there is no API, no daemon wiring and no provider adapter yet.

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
Gregale's; the billing slice must never charge above the cap.

### 5. Operator settings

Backends and their secret variable names are configuration. The switch, the
per-account limit and provider prices are read through `Policy` on every call, so
they can come from runtime configuration. The markup is
`api.GPUEndpointMarkupPercent`.

## Not decided or built

Before any customer can use this:

1. **Provider.** Choose one, get written permission to resell its capacity, and
   check its real prices, isolation between tenants, regions and cold starts.
   Then write and qualify the adapter.
2. **Environment values and private images.** The specification has neither yet.
   Both need sealed delivery to the provider.
3. **Request path.** The gateway must authenticate the caller, proxy and stream
   to `Target`, and apply the request timeout.
4. **Billing.** Invoice lines, plan limits for Pro and Scale, and never charging
   above the cap.
5. **Account deletion and suspension.** Both must delete or stop endpoints first.
   Until then the foreign key blocks deleting an account that has one.
6. **Operations.** Wiring in apid, metrics, alerts for `usage_stale` and stuck
   deletes, audit events and a provider-loss runbook.
7. **Terms.** Sub-processor and data-location terms, since customer requests
   leave Gregale's hosts.

## Alternatives considered

- **Expose a provider's own API.** Faster, but changing provider would break
  every customer.
- **GPU jobs first.** Cost is bounded by a timeout and it is a smaller step. The
  owner chose endpoints.
- **Pick a cheaper provider at run time.** Cold caches and different cards would
  make latency unpredictable. Placement stays fixed per endpoint.
