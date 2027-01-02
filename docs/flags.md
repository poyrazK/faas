# Gregale Flags

Gregale Flags releases already deployed application behavior to selected
customers without a new deployment: boolean and variant flags, targeting by
customer, user and request attributes, staged rollouts, a kill switch,
experiments and product analytics, with Node, Python and Go runtime SDKs.
Business logic must explicitly check a flag. Flags do not grant permissions or
paid entitlements and are independent from deployment traffic splits.

Every command, configuration field, API route, error code and limit is in the
[Flags reference](flags-reference.md).

## Start in five minutes

Flags, events and saved insights belong to a project. An app that was
deployed on its own has none yet. Create one from the app's directory; `APP`
is the app's name:

```bash
gregale deploy --project --project-slug APP --adopt
```

This creates project `APP`, moves the app into it and deploys it again. The
app keeps its URL, custom domains, secrets, variables, start command and
deployment history. If the directory has several services (a Compose file, or a
Procfile with more than one process), one of them must be named `APP`;
otherwise the deploy stops before it changes anything.
Then add `--project APP` to the commands on this page. To put another app in
the same project, run `gregale project add-app PROJECT APP`. An app in a
project cannot leave it yet.

1. **Start from the example, or add Flags to your app.** `gregale init
   --template flags-node` scaffolds a Node.js app with one flag and one
   tracked event and no dependencies (its README walks through customers,
   rollout and results). In an existing app, run this in its directory:

   ```bash
   gregale flag init new-export        # creates the flag, off, and prints the code for Node, Python or Go
   ```

   The SDK reads the API URL from `GREGALE_API_URL`, which Gregale sets in
   every app.

2. **Check the flag where the behavior changes, and deploy.**

   ```ts
   const on = flags.boolean('new-export', false).value;
   flags.used('new-export');
   ```

3. **Turn it on step by step.** Flag commands run in a linked checkout take
   the project from it; elsewhere add `--project`.

   ```bash
   gregale flag rollout set new-export 10                          # 10% of customers
   gregale flag rollout set new-export 10 --stages 10,50,100 --every 1h --metric export_done
   ```

   With `--every`, each stage advances on its own after a healthy hour and
   rolls back if `export_done` clearly drops; without it, `gregale flag
   promote` advances it.

4. **Measure it.** `flags.track('export_done')` records an event for the
   request's customer. `gregale insight event list export_done --by
   flag:new-export` splits it by the flag's value; an experiment on a variant
   flag (below) gives significance.

5. **Stop it at once if needed.** `gregale flag kill set new-export` serves
   your code's fallback from the next request.

## Change one flag from the CLI

The short commands read the current configuration, change one thing and
publish it with the version they read. If someone else published in between,
they apply the same change to the new configuration, at most three times.

```bash
gregale flag create new-export --project exports              # enabled, default false
gregale flag rollout set new-export 10 --project exports      # 10% of customers get true
gregale flag rule create new-export --id pilot --group pilot-customers --project exports
gregale flag disable new-export --project exports             # also sets default false
gregale flag list --project exports
gregale flag create checkout --variants legacy,new --project exports
gregale flag delete new-export --project exports
```

### Kill a flag

```bash
gregale flag kill set new-export --project exports     # every check serves the fallback in your code
gregale flag kill unset new-export --project exports
```

A killed flag (`"killed": true`) evaluates to the **fallback your code passes**
at the call site, with reason `killed`, whatever its default, rules or a
decision inherited from another service say. The fallback is the behavior your
code had before the flag existed, so a kill never turns something on.

Gregale's gateway lists each environment's killed flags on every request
(`X-Faas-Flag-Kills`), and the SDKs honor that list before their cached
configuration, so a kill applies from the next request rather than the next
refresh. Work that does not arrive through the gateway (queued messages, cron)
picks the kill up on the SDK's next refresh. SDKs advertise capability
`kill-v1`; an older SDK receives configurations without killed flags, so it
also serves its fallback (reason `flag_missing`) after its next refresh. A kill
is a published version like any other change, with history and rollback.

`rollout set` manages a rule named `everyone-percent` that always stays last;
`rule create` inserts new rules before it, so targeted rules win. `disable` on a
boolean flag also sets its default to `false`, because a disabled flag serves
its default. Use `flags apply --file` for whole-configuration changes. The earlier spellings
(`flags on`, `off`, `percent`, `rule-add`, `rule-rm`, `kill`, `unkill`, `stale`)
keep working.

### Owners, expiry and stale flags

Give each flag an owner and a removal date when you create it:

```bash
gregale flag create new-export --owner payments --expires 2027-01-31 --project exports
gregale flag set new-export --expires never --project exports
gregale flag stale list --project exports          # add --all for every flag
```

`flag stale list` (`GET .../flags/lifecycle`) reports, for each flag, its owner,
expiry, the newest version that changed it (looking back 200 versions), whether
it serves one value to everybody, and how many requests decided it in the last
7 days when your plan keeps request telemetry. A flag needs attention when it
is `expired`, `expires_soon` (within 7 days), `stale` (serves one value and
unchanged for 14 days), `never_evaluated` (enabled, unchanged for a week and no
decisions) or has `no_owner`. Gregale also checks every environment hourly and
records one `flags.lifecycle_attention` audit event per flag, reason and
configuration version. Owner and expiry never change evaluation.

## Publish a customer release

### Register your customers

Customer rules, rollouts and experiments decide for a verified customer: a
request that carries a consumer key whose consumer is linked to a platform
tenant. Register each customer once, then give their client the key:

```bash
gregale api tenant create --external-ref acme --name "Acme"            # prints the tenant id
gregale api consumer create my-app --external-ref acme --name "Acme"   # prints the consumer id
gregale api tenant consumer link --id TENANT_ID --consumer-id CONSUMER_ID
gregale api consumer key create my-app CONSUMER_ID --name production --scopes read
```

The client sends the key as `Authorization: Bearer ck_...`. To refuse
requests without one, run `gregale app my-app --consumer-auth-mode required
--platform-tenant-required`. Use the tenant id in rules and in `gregale flag
inspect --customer-id`. Free accounts can register up to 10 customers
(tenants) and 10 consumer keys, and create up to 50 consumers. These are
lifetime limits: suspended tenants and revoked consumers still count.
Upgrade to register more.

Flags are scoped to a project and named environment. A project app's `default`
deployment scope reads `production`; other scopes must match the environment
registry. Standalone apps and PR preview apps do not currently read runtime flags.
Rules and groups name platform tenants by UUID or by `ref:EXTERNAL_REF`
(the tenant's external reference, for example `ref:acme`). Gregale resolves
a reference to the tenant's UUID when the change is saved, so the stored rule
keeps working if the reference is renamed; an unknown or inactive reference is
refused. `gregale flag inspect`, `flag requests` and `flag outcomes` accept
`--customer-id ref:acme` too.

A protected environment other than production takes flag changes, rollbacks and
rollout promotions from an approved project plan or promotion, like its other
configuration; a direct change answers `409`. Production keeps direct edits.

```bash
gregale flag get --project exports --env production
```

Save an update using the version returned by that read:

```json
{
  "expected_version": 0,
  "config": {
    "groups": { "internal": ["11111111-1111-4111-8111-111111111111"] },
    "flags": [{
      "key": "new-export",
      "description": "Enable the new export implementation",
      "enabled": true,
      "default": false,
      "rules": [{
        "id": "selected-customers",
        "customers": [
          "11111111-1111-4111-8111-111111111111",
          "22222222-2222-4222-8222-222222222222",
          "33333333-3333-4333-8333-333333333333"
        ],
        "value": true
      }]
    }]
  }
}
```

```bash
gregale flag apply --project exports --file flags.json
gregale flag inspect --project exports --key new-export --customer-id 11111111-1111-4111-8111-111111111111
```

The update replaces the full configuration atomically; omitted flags are
removed. An outdated `expected_version` returns `409 flags_version_conflict`;
read again before editing. Rules run in order and the first match wins; a
rollout of `1000` means 10% of eligible customers and `10000` all of them. The
[reference](flags-reference.md#rules) lists every field and how allocation
works.

## Target authenticated application users

Use `subjects` for a bounded list of opaque, stable user IDs supplied by the
application after it authenticates the user. Every subject rule must also have a
`customers` or `group` constraint, so a user ID is always scoped to a verified
Gregale tenant. Do not pass an unverified request parameter, email address, or
display name as the subject. Subject IDs are used to evaluate the rule, but the raw
ID is not stored in request evidence or decision propagation.

```json
{
  "key": "new-export",
  "enabled": true,
  "default": false,
  "rules": [{
    "id": "named-pilot-users",
    "customers": ["11111111-1111-4111-8111-111111111111"],
    "subjects": ["user-17", "user-42"],
    "value": true
  }]
}
```

Set `rollout_unit` to `subject` when percentage eligibility should be stable per
authenticated user rather than shared by all users in a customer. The rule still
needs a tenant constraint. The rollout and variant buckets then include both the
verified customer and subject ID; the same user keeps its cohort across requests,
while another customer with the same local user ID receives an independent cohort.

```json
{
  "key": "export-pipeline",
  "type": "variant",
  "enabled": true,
  "default": "legacy",
  "variants": [
    { "key": "legacy", "weight": 5000 },
    { "key": "new", "weight": 5000 }
  ],
  "rules": [{
    "id": "customer-user-rollout",
    "group": "pilot-customers",
    "rollout": 1000,
    "rollout_unit": "subject"
  }]
}
```

Subject-targeted configurations require SDK capability `subject-targeting-v1`.
The runtime endpoint returns `426 flags_sdk_capability_required` to older SDKs
instead of allowing them to evaluate a user-specific rule as a customer-wide rule.

Variant flags use a string `default`, a `variants` list whose integer weights total
10000 basis points, and targeting rules. A matching rule without `value` assigns a
weighted variant; a rule with a string `value` selects that named variant directly.
For example, target named customers to a 10% experiment while selecting their
variant consistently:

```json
{
  "key": "export-pipeline",
  "type": "variant",
  "enabled": true,
  "default": "legacy",
  "variants": [
    { "key": "legacy", "weight": 9000 },
    { "key": "new", "weight": 1000 }
  ],
  "rules": [{
    "id": "customer-rollout",
    "customers": ["11111111-1111-4111-8111-111111111111"],
    "rollout": 1000
  }]
}
```

## Target request attributes

A rule's `attributes` lists conditions that must all hold, alongside its other
constraints:

```json
{"id": "eu-pro", "attributes": [
  {"attribute": "gregale.country", "op": "in", "values": ["DE", "FR"]},
  {"attribute": "app.plan", "op": "in", "values": ["pro", "scale"]}
], "value": true}
```

- `gregale.country` (ISO 3166-1 alpha-2) and `gregale.ua_family` (`chrome`,
  `firefox`, `safari`, `bot`, ...) come from Gregale's gateway, which stamps
  them on each request. Clients cannot set them; an unknown value is absent.
- `app.<name>` attributes come from your application after it authenticates
  the user: `flags.withAttributes({plan: 'pro'}, fn)` in Node,
  `async with flags.for_attributes({"plan": "pro"})` in Python and
  `flags.WithAttributes(ctx, map[string]string{"plan": "pro"})` in Go. Names
  are lowercase identifiers, at most 16 per request; values are printable ASCII
  up to 128 bytes, and an invalid value is dropped.
- `gregale.tenant_plan` is the name of the verified customer's
  [tenant plan](platform-tenants.md) in effect, or `-` for a customer on
  none. Rules may only name plans that exist (a rollback to a version that
  names a removed plan is refused too); a plan any rule names, enabled or
  not, cannot be renamed until the rule changes. A new assignment reaches rules
  within about a minute; if the lookup fails the attribute is missing.
  Runtime SDKs need capability `tenant-plan-targeting-v1`.
- Operators are `in`, `not_in` and, for `app.*` only, `ends_with`. A condition
  on a missing attribute never matches, including `not_in`.
- A verified customer is still required: anonymous requests use the default.
- Attribute values are not stored in request evidence or propagated to other
  services.
- Runtime SDKs need capability `attribute-targeting-v1`; older SDKs receive
  `426 flags_sdk_capability_required` while an enabled flag uses attributes.

From the CLI, `--attr country=DE,FR` means `in`, `--attr 'plan!=free'` means
`not_in` and `--attr 'email$=@example.com'` means `ends_with`. `country` and
`ua_family`, `cohort` and `tenant_plan` are the gateway's attributes; any other bare name is `app.<name>`:

```bash
gregale flag rule create new-export --id eu-pro --attr country=DE,FR --attr plan=pro --project exports
gregale flag rule create new-export --id paid --attr tenant_plan=growth,enterprise --project exports
gregale flag inspect --project exports --key new-export --customer-id 11111111-1111-4111-8111-111111111111 --attr country=DE --attr plan=pro
```

## Check behavior in a Node application

Use `@gregale/sdk-node/flags` in an app running on Gregale; it authenticates
with the app's workload identity, so it needs no key.
Only accept these context headers on the app's Gregale gateway listener: the SDK
relies on the gateway replacing reserved headers. It does not authenticate an
arbitrary public request by itself.

```ts
import { createGregaleFetch } from '@gregale/sdk-node';
import { GregaleFlags, GREGALE_FLAG_EVIDENCE_HEADER } from '@gregale/sdk-node/flags';

const flags = new GregaleFlags({ apiURL: process.env.GREGALE_API_URL! });
await flags.start();
const serviceFetch = createGregaleFetch(fetch, { flags });

async function handle(request: Request): Promise<Response> {
  return flags.runRequest(request.headers, async () => {
    const decision = flags.boolean('new-export', false);
    flags.used('new-export'); // mark when the selected behavior is entered
    const response = decision.value
      ? await exportV2(request)
      : await exportV1(request);
    response.headers.set(GREGALE_FLAG_EVIDENCE_HEADER, flags.responseEvidence());
    return response;
  });
}
```

After authenticating the application user, scope its opaque ID around the checks
that depend on that user:

```ts
return flags.runRequest(request.headers, async () => {
  const actor = await authenticate(request);
  return flags.withSubject(actor.stableId, async () => {
    const decision = flags.boolean('new-export', false);
    return decision.value ? exportV2(request) : exportV1(request);
  });
});
```

For a multivariate behavior, call `variant()` and branch on the returned string:

```ts
const decision = flags.variant('export-pipeline', 'legacy');
flags.used('export-pipeline');
const response = decision.value === 'new'
  ? await exportWithNewPipeline(request)
  : await exportWithLegacyPipeline(request);
```

Set the evidence header before headers are committed, including error responses
when possible. For Node `http`, pass `req.headers` to `runRequest` and call
`res.setHeader(GREGALE_FLAG_EVIDENCE_HEADER, flags.responseEvidence())`. The SDK
records checks separately from explicit exposure (`used`). At most 32 flag keys
per request are recorded. Recording may be absent on an application crash, cached
response, edge response, overflow or disabled debugger; absence is not false.
`flags.close()` stops refresh on shutdown.

The SDK refreshes every 15 seconds and serves your fallback when its
configuration is more than 60 seconds old or a flag is missing; see
[Runtime SDKs](flags-reference.md#runtime-sdks). Changes do not interrupt
requests already using an earlier version. For an emergency stop of
application behavior, use `gregale flag kill set`.

### Use flags in a Python ASGI application

The Python runtime SDK evaluates the same immutable bundles and stable
allocations as the Node SDK. Start the client with Gregale's public API URL,
then wrap an ASGI app with the middleware. It reads customer and inherited
decision headers from Gregale's gateway, pins one bundle for the request, and
replaces the response evidence header before response headers are sent:

~~~python
import os
from gregale.flags import GregaleFlags, GregaleFlagsMiddleware

flags = GregaleFlags(api_url=os.environ["GREGALE_API_URL"])
async def on_startup():
    await flags.start()

async def on_shutdown():
    await flags.close()

# Wrap your existing ASGI application.
app = GregaleFlagsMiddleware(existing_app, flags)

async def handle_request():
    decision = flags.boolean("new-export", False)
    flags.used("new-export")
    if decision.value:
        ...
~~~

After authenticating the application user, use its opaque stable ID for
user-specific checks:

~~~python
async def handle_request(request):
    actor = await authenticate(request)
    async with flags.for_subject(actor.stable_id):
        decision = flags.boolean("new-export", False)
        return await export_v2(request) if decision.value else await export_v1(request)
~~~

Use the asynchronous HTTPX transport to forward only explicitly used decisions
to managed services. For queued work, put flags.propagation_header() in the
message's flag_context field, following the Node example below. Close the flags
client during ASGI shutdown with await flags.close(). By default, the client
uses the workload identity endpoint in FAAS_WORKLOAD_IDENTITY_ENDPOINT and the
gregale:flags audience.

These headers are trusted only when Gregale's gateway supplies them. Do not
use caller-provided customer or flag-context headers from arbitrary public
requests. Evidence is application-reported exposure; it is not authorization
or proof of a business side effect.

~~~python
import httpx
from gregale.flags import AsyncGregaleFlagsTransport

service_client = httpx.AsyncClient(transport=AsyncGregaleFlagsTransport(flags))
~~~

### Use flags in a Go HTTP application

The Go runtime SDK evaluates the same immutable bundles and stable allocations
as the Node and Python clients. Start it with Gregale's HTTPS API URL and apply
its middleware to handlers served behind the Gregale gateway:

```go
import "github.com/gregale-dev/gregale-go/flags"

flagClient, err := flags.NewGregaleFlags(flags.GregaleFlagsOptions{
    APIURL: os.Getenv("GREGALE_API_URL"),
})
if err != nil {
    return err
}
if err := flagClient.Start(ctx); err != nil {
    return err
}
defer flagClient.Close()

app := flagClient.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
    actor, err := authenticate(r)
    if err != nil {
        http.Error(w, "unauthorized", http.StatusUnauthorized)
        return
    }
    subjectContext, err := flagClient.WithSubject(r.Context(), actor.StableID)
    if err != nil {
        http.Error(w, "flag subject unavailable", http.StatusInternalServerError)
        return
    }
    r = r.WithContext(subjectContext)
    decision, err := flagClient.Boolean(r.Context(), "new-export", false)
    if err != nil {
        http.Error(w, "flag context unavailable", http.StatusInternalServerError)
        return
    }
    if err := flagClient.Used(r.Context(), "new-export"); err != nil {
        http.Error(w, "flag evidence unavailable", http.StatusInternalServerError)
        return
    }
    if decision.Value.(bool) {
        // Run the new implementation.
    } else {
        // Run the existing implementation.
    }
}))
```

Use `flagClient.Variant(ctx, key, fallback)` for named variants. The middleware pins
one configuration version per request and writes bounded decision evidence
before response headers are committed. `Start` performs a best-effort initial
refresh and refreshes every 15 seconds by default. Configuration is considered
fresh for at most 60 seconds; after that the middleware attempts a bounded
refresh and flag checks use the application's explicit fallback if it fails.
The loopback identity endpoint defaults to `FAAS_WORKLOAD_IDENTITY_ENDPOINT`.

Pass the request context through the standard `net/http` client to carry only
decisions marked used into managed service calls:

```go
serviceHTTP := &http.Client{Transport: flags.GregaleFlagsTransport{Flags: flagClient}}
request, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
    "http://billing.svc.gregale/exports", body)
```

For queued work, set `flagClient.PropagationHeader(r.Context())` as the message's
`flag_context`. Caller-provided customer and flag-context headers are trusted
only when Gregale's gateway replaces them; do not use the middleware on arbitrary
public ingress. Decision evidence is application-reported behavior, not
authorization or proof of a business side effect.

### Carry decisions across managed service calls

Pass the `GregaleFlags` instance to `createGregaleFetch(fetch, { flags })` to
opt in. While `runRequest` is active, the helper attaches only decisions marked
with `used()` to calls targeting `*.svc.gregale`. The downstream SDK reuses a
matching inherited decision before checking its local configuration, so a
config refresh between service hops does not change the selected behavior.
The service proxy accepts a bounded envelope only after its existing caller
identity and binding checks, then stamps the customer context for the target.
Public ingress clears caller-supplied copies, malformed or duplicate envelopes
are dropped, and the helper removes the context header from external requests.

For example, call a managed service inside the request scope after marking the
selected behavior:

```ts
await flags.runRequest(request.headers, async () => {
  const decision = flags.variant('export-pipeline', 'legacy');
  flags.used('export-pipeline');
  return serviceFetch('http://billing.svc.gregale/exports', {
    method: 'POST',
    body: JSON.stringify({ implementation: decision.value }),
  });
});
```

Downstream evidence reports `source: "inherited"` and the originating app and
environment under `inherited_from`; its configuration version and rule ID refer
to the original decision. The envelope carries behavior context, not permission
or entitlement.

## Serve variants at the edge

A variant flag can route requests at Gregale's gateway, so a page serves its
variants without an SDK: a static site, a marketing page, or a route your code
does not branch on. For each GET or HEAD request to a
routed path, the gateway decides the flag and rewrites the path for the decided
variant before the response cache and your app see it:

```sh
gregale flag create pricing --variants a,b --project site
gregale flag rollout set pricing 100 --project site
gregale flag edge set pricing --path /pricing --variant b --rewrite /pricing-b --project site
gregale flag edge set pricing --path '/docs/*' --variant b --rewrite /docs-b --project site
gregale flag edge list --project site
```

`/pricing` matches exactly; `/docs/*` matches `/docs` and everything under it
and replaces the prefix (`/docs/start` serves `/docs-b/start`). Variants
without a rewrite serve the path unchanged. Deploy both pages: the rewrite
target is an ordinary path of your app.

- A **verified customer** (consumer key, platform tenant) gets the variant an
  SDK would give it, and its exposure counts in experiments like an SDK
  decision, so `gregale flag experiment` works on routed pages.
- An **anonymous visitor** gets a random first-party cookie
  (`__Host-gregale_vid`, one year) and keeps its variant across visits.
  Percentage and weighted rules split visitors; customer, group and cohort
  targeting never match them. Anonymous visitors are served but not counted
  in experiments.
  The cookie is the platform's: your app never receives it.
- A kill (`gregale flag kill set pricing`) serves the unrouted path on the
  next request, even if the default variant has a rewrite.
  `gregale flag edge delete pricing [--path /pricing]` removes routes.
- Each environment routes with its own flags. PR preview links are never
  routed.
- A rewrite is served only when the target path passes the same gates as the
  requested one (declared routes, IP, geo, JWT, rate limit, WAF and
  challenge rules); otherwise the requested path is served and no exposure is
  recorded.
- Each variant is cached separately, and routed responses are kept out of
  shared caches such as Cloudflare. Request logs and analytics show the path
  served (`/pricing-b`), not the one requested.

An environment routes at most 16 flags, 8 paths each; paths are up to 256
bytes without query, fragment or dot segments.

## Carry decisions into queued work

For work created while handling a customer request, include the SDK's bounded
context in `flag_context` when sending a queue message or app-inbox message:

```ts
await flags.runRequest(request.headers, async () => {
  const decision = flags.boolean('new-export', false);
  flags.used('new-export');
  const flagContext = flags.propagationHeader();
  await QueuesService.queueSend({
    slug: 'export-worker',
    requestBody: {
      payload: { exportId },
      ...(flagContext ? { flag_context: flagContext } : {}),
    },
  });
});
```

Gregale validates the bounded envelope, binds its customer to an active
platform tenant in the app's account, and stores it with the durable invocation.
Each attempt, including retries, reaches the app as a synthetic request carrying
the original `X-Faas-Platform-Tenant-Id` and `X-Faas-Flag-Context`. The worker
can use the regular `flags.runRequest(request.headers, handler)` wrapper. A
marked decision keeps its original value, rule, configuration version, app,
and environment; decisions that were not marked used are not carried forward.
Subsequent managed service calls can propagate the same context using
`createGregaleFetch`.

This applies to `queues/send` and the app inbox. Cron, delayed-task, and external
broker deliveries continue to evaluate flags using their existing request
identity unless the producer explicitly creates a new customer-bound invocation.

## Inspect decisions and request outcomes

```bash
gregale flag requests --project exports --key new-export --value true --used true --since 24h
gregale flag requests --project exports --key export-pipeline --variant new --used true --since 24h
gregale flag requests --project exports --key new-export --customer-id 11111111-1111-4111-8111-111111111111
gregale flag outcomes --project exports --key export-pipeline --since 24h
gregale flag outcomes --project exports --key new-export --customer-id 11111111-1111-4111-8111-111111111111
gregale flag outcomes --project exports --key new-export --rule-id selected-customers --config-version 4 --since 6h
gregale flag history --project exports
gregale flag inspect --project exports --key new-export --customer-id 11111111-1111-4111-8111-111111111111 --version 1
gregale flag inspect --project exports --key new-export --customer-id 11111111-1111-4111-8111-111111111111 --subject-id user-17
gregale flag inspect --project exports --key future-export --fallback-variant legacy
gregale flag rollback --project exports --expected-version 2 --version 1
```

An explanation contains value, matched rule ID, configuration version, source,
and the allocation bucket when a percentage or weighted variant rule matched.
Variant decisions identify their type and show a separate rollout eligibility
bucket when both percentage eligibility and weighted allocation apply. For a
`--customer-id`, the inspector uses the customer's tenant plan and cohorts as
they are now, unless you pass `--attr tenant_plan=` or `--attr cohort=`; pass
other attributes a rule needs, such as `country`, with `--attr`. Inspector
subject simulations require a verified `--customer-id` and use the same
tenant-scoped allocation as the SDK. Simulations do not record exposure.
Historical versions remain available; rollback publishes a new version. History returns up to 100 versions; continue using
`--before-version` with the oldest version returned.

Request evidence reports gateway-attributed customer identity alongside status,
latency, deployment and trace identity. The flag decisions and `used` marker are
application-reported. Different decisions remain separate during aggregation;
`count` weights represented requests and latency may be conservatively quantized.
Request pages contain up to 100 rows and a `next_cursor`; pass it with the same
filters using `--cursor`. The debugger's plan entitlement, rate caps and retention
apply. Inspecting cohorts provides operational evidence, not a causal experiment.
Customer-level IDs and flag combinations are not added as Prometheus labels.

`flags outcomes` summarizes the selected flag's retained requests by boolean
value or named variant. Each cohort reports its request count, application-reported
`used` count, HTTP 5xx count and rate, and request-weighted p50/p95 latency over
the requested window. Latency percentiles use the conservative upper bounds of
the stored telemetry buckets. At most 100 groups are returned; if historical
configuration changes produce more groups, the response keeps the highest-volume
ones and sets `truncated: true`. Filter to one verified customer with
`--customer-id` when investigating a specific account. This view is read-only;
it does not advance a rollout or establish that a flag caused an outcome. When
configuration or targeting rules changed during the window, rows for the same
value may include decisions from more than one configuration version.

## Run an experiment

An experiment compares the variants of one weighted rule of a variant flag by
the share of customers who, after first seeing a variant, send a conversion
event. The flag's own allocation is the experiment: nothing else changes in
the configuration.

1. Make the behavior a variant flag with a weighted rule. An on/off test is a
   two-variant flag (`off`, `on`); a plain percentage rollout of a boolean flag
   cannot be an experiment, because the customers it leaves out cannot be told
   apart from customers the rule never targeted.

   ```bash
   gregale flag create checkout --variants legacy,new --project shop
   gregale flag rollout set checkout 100 --project shop   # everyone, split by variant weight
   ```

2. Record the conversion in the application, inside the request, for the
   request's verified customer. Return evidence on the response as usual
   (`flags.responseEvidence()`); exposures are read from it.

   ```ts
   await flags.runRequest(request.headers, async () => {
     const checkout = flags.variant('checkout', 'legacy');
     // ...
     if (orderPlaced) flags.track('order_completed', { value: totalCents });
   });
   ```

   Python: `flags.track("order_completed", value=total_cents)`. Go:
   `flags.Track(ctx, "order_completed", totalCents)`. Events are sent in
   batches every 5 s; `flush()` (Node, Python) or `Flush` (Go) sends the rest,
   and Python's `close()` and Go's `Close()` flush first. An event without a
   verified customer, with an invalid name (`^[a-z][a-z0-9_.-]{0,63}$`) or a
   non-integer value is dropped and counted in `droppedEvents()`.

3. Create and start the experiment, then read results whenever you like:

   ```bash
   gregale flag experiment create checkout-v2 --flag checkout --rule everyone-percent \
     --control legacy --metric order_completed --start --project shop
   gregale flag experiment result get checkout-v2 --project shop
   gregale flag experiment stop checkout-v2 --project shop
   ```

Results compare each variant with control: customers exposed, customers
converted, rate, absolute lift, a 95% confidence interval on the lift and a
p-value. They use a sequential test (mSPRT), so looking early and often does
not inflate false positives: a result marked `significant` stays trustworthy
however many times you checked. A variant reports `insufficient_data` until
each arm has 100 customers and 10 conversions. If the customers exposed do not
match the rule's weights (`sample_ratio_mismatch`), something other than the
flag decides who sees what, and the results are not trustworthy. Customers who
saw more than one variant (because the rule changed) are left out and counted.

Experiments need a plan with events (Hobby or higher, see [Limits](#limits)).
An environment runs at most 20 experiments, one per rule.

### Measure a value instead of a conversion

`--metric-kind mean` compares the mean event `value` per exposed customer,
such as revenue per customer from `track('order_completed', { value:
totalCents })`. A customer who sent nothing counts as 0. The 1% smallest and
largest customer values are capped to the 1st and 99th percentile before the
means are compared, so one very large order cannot decide the result. Values
from the last two UTC days are read live; older days are folded into each
customer's record, so results outlive the daily event rows.

```bash
gregale flag experiment create checkout-revenue --flag checkout --rule everyone-percent \
  --control legacy --metric order_completed --metric-kind mean --start --project shop
```

### Measure a funnel or retention

With product analytics on ([Analyze product events](#analyze-product-events)),
an experiment can measure what customers do over hours or weeks:

- `--metric-kind funnel` with 2 to 6 `--step` events and a `--window` (1h to
  720h): a customer converts when it sends the first step after its first
  exposure and each later step after the previous one, all within the window.
- `--metric-kind retention` with `--return-event`, `--period day|week` and
  `--period-number N` (1 to 12): a customer converts when it sends the return
  event in period N after its first exposure.

```bash
gregale flag experiment create onboarding --flag checkout --rule everyone-percent --control legacy \
  --metric-kind funnel --step signup --step add_to_cart --step order_completed --window 72h --start --project shop
gregale flag experiment create week-one --flag checkout --rule everyone-percent --control legacy \
  --metric-kind retention --return-event order_completed --period week --period-number 1 --start --project shop
```

A step or return event may carry a property filter in the API
(`{"event": "order_completed", "where": {"plan": "pro"}}`). A customer is
counted only once its window, or N+1 periods, after its first exposure has
passed, so results appear that long after the experiment starts and a counted
customer's outcome never changes.

### Variance reduction (CUPED)

Results are adjusted for each customer's behavior in the 14 days before the
experiment started: the sum of the metric event's values for `mean`, otherwise
whether it sent the metric event (the first funnel step, the return event).
Customers with steady habits then add less noise, so significant results
usually come sooner. `result get` shows the adjusted comparison, which drives
status and the recommendation, beside the unadjusted one, with the variance
reduction. The adjustment needs product analytics; without it, or when no
customer has pre-period events, results are unadjusted and say why. It is not
applied to subject, ratio or percentile experiments (`not_supported`). Turn it
off with `--no-cuped` on create.

### Guardrails

Every experiment watches two guardrails from request telemetry, with no
instrumentation:

| Guardrail | Breached when the variant, compared with control, has | Default tolerance |
|---|---|---|
| `server_error_rate` | a higher share of 5xx responses (platform refusals excluded) | +0.5 percentage points |
| `p95_latency` | a higher share of requests slower than control's p95 latency | +2 percentage points |

Only requests that evaluated the experiment's rule count, and customers, not
requests, are the units. A guardrail breaches when a 99% always-valid
confidence interval on the difference lies wholly above the tolerance, after
each arm has 100 customers and 1,000 requests. Control's p95 is fixed as the
latency threshold once control has 1,000 requests; results also report each
variant's p95.

On a breach Gregale publishes a new flag configuration in which the rule
serves control to every customer it matches, then stops the experiment with
`stop_reason: guardrail_breach` and records the breach. Restore the previous
configuration version to undo it (`gregale flag history`, then
`gregale flag apply`). Change the tolerances, or turn guardrails off, when you
create the experiment:

```bash
gregale flag experiment create checkout-v2 ... --max-error-increase 0.01 --max-slow-increase 0.05
gregale flag experiment create checkout-v2 ... --no-guardrails
```

An AI cost guardrail (in preview, released per account) is off unless you
set it. It watches the mean AI gateway cost per exposed customer and rolls
back like the others when a variant costs clearly more than control, by
more than the tolerance you give:

```bash
gregale flag experiment create checkout-v2 ... --max-ai-cost-increase 20%
```

It breaches when a 99% always-valid interval puts the variant's extra cost
above 20% of control's mean, once each arm has 100 customers, 50 of them
with AI use, and control spends something.

### AI cost and issues per variant

Results of a customer experiment also show what each variant costs: AI
gateway use (calls from the project's apps) and issue events (from the
environment's deployments) per exposed customer, counted from each
customer's first exposure. Customers without any
count as 0, so the arms compare like for like.

```text
AI cost and issues per exposed customer (no significance test):
VARIANT           EXPOSED  AI COST / CUSTOMER  CHANGE  AI COST    TOKENS  ISSUE EVENTS / CUSTOMER  CHANGE
legacy (control)  5000     $0.00100            -       $5.00000   9000    0.000                    -
new               5000     $0.00142            +42.0%  $7.10000   12000   0.005                    -
```

These figures are descriptive: no p-value. AI figures trail live traffic by
about five minutes; issue figures by about 70 minutes, the time Gregale takes
to settle which customer an issue event belongs to. Subject experiments have none, because AI use and issues name
a customer, not a subject.

To test whether a variant is cheaper, make AI cost the metric (in preview,
released per account). Lower is better: the recommendation ships the
variant that costs significantly less, and keeps control when every
significant variant costs more.

```bash
gregale flag experiment create cheaper-prompt --flag prompt --rule weighted \
  --control v1 --metric-kind ai_cost --start
```

### Recommendations and shipping

`gregale flag experiment result get` ends with a recommendation and the
command that carries it out: `ship_variant` (a variant is significantly better
and breaches no guardrail), `keep_control` (every significant variant is
worse), `keep_running`, `fix_allocation` (sample ratio mismatch), `decide`
(stopped with no significant difference) or `rolled_back`. Gregale never ships
a variant on its own. To ship:

```bash
gregale flag experiment promote checkout-v2 new --project shop
```

`promote` publishes the rule serving that variant to every customer it matches
and stops the experiment. MCP agents read the same results and recommendation
with `gregale_list_flag_experiments` and
`gregale_get_flag_experiment_results` (release toolset).

### Experiment on end users

By default the units are customers. When each customer has many end users, an
experiment can count them instead.
Give the rule `rollout_unit: subject` (the SDK then splits by customer and
subject), turn product analytics on, and create the experiment with
`--unit subject`:

```bash
gregale flag experiment create checkout-users --flag checkout --rule by-user --control legacy \
  --metric order_completed --unit subject --start --project shop
```

The SDK reports each end user's first exposure to the rule, at most hourly,
and only a hash of the subject is kept. Conversions are the subject's
`track()` events (send them with the subject, see
[Send properties and a subject](#send-properties-and-a-subject)). Subject
experiments take `conversion`, `funnel` or `retention` metrics and have no
guardrails: request telemetry is per customer. SDKs need capability
`subject-exposures-v1`; older SDKs get `426` while the experiment runs.

### Run experiments side by side

Experiments on different flags can share customers, so one can skew another.
Put experiments that must not overlap in one layer: each holds a slice of the
layer's customers while it runs, and the slices never overlap.

```bash
gregale flag experiment layer create checkout --project shop
gregale flag experiment create checkout-v2 --flag checkout --rule everyone-percent --control legacy \
  --metric order_completed --layer checkout --traffic 50 --start --project shop
gregale flag experiment layer list --project shop
```

`--traffic` is the percent of the layer the experiment takes; the start fails
with `409 flag_experiment_layer_full` when the layer has no free slice that
large. A customer outside the slice skips the rule. An environment has at
most 10 layers; a layer in use cannot be deleted.

The holdout keeps a share of customers (up to 20%) out of every experiment:
they see each experiment's control. Its report shows the cumulative effect of
everything you shipped while it ran:

```bash
gregale flag experiment holdout set 5 --project shop
gregale flag experiment holdout report --event order_completed --project shop
```

The holdout cannot change while an experiment runs. Layers and the holdout
need SDK capability `experiment-layers-v1`.

### Ratio and percentile metrics

- `--metric-kind ratio --denominator-event EVENT` compares the sum of the
  metric event's values over the sum of the denominator event's values, such
  as revenue per order. It uses the same always-valid test as other metrics.
- `--metric-kind percentile --percentile 95` compares the 95th percentile of
  each customer's summed metric values, with a bootstrap interval. It has no
  sequential guarantee: results say `fixed_horizon`, so read them once, at
  the end you planned.

### Split results by a cohort

```bash
gregale flag experiment result get checkout-v2 --segment pro-buyers --project shop
```

This adds the results of the cohort's members and of everyone else, with
p-values adjusted for the number of comparisons (Benjamini–Hochberg). Use
segments to explore; the recommendation ignores them. Binary metrics of
customer experiments only.

`--segment plan:growth` splits by [tenant plan](platform-tenants.md) instead
(`plan:-` for customers on none). Customers are grouped by the plan they are
on now, not the plan they had when exposed, and each segment says
`segment_basis: "current_plan"`.

### Let a bandit allocate traffic

With `--allocation bandit`, Gregale moves traffic toward the variant that
converts best while the experiment runs (Thompson sampling), keeping at least
10% on each variant. Weights move at most hourly, once every variant has 100
customers. Results show each variant's probability of being best and its
expected loss instead of p-values, and recommend shipping a variant once it
is best with 95% probability at an expected loss under 0.1 points. The rule
must be the flag's only weighted rule, and the metric a conversion, funnel or
retention.

## Get notified about experiments and stale flags

Gregale can tell your team when an experiment needs a decision and when flags
need cleaning up, on the notification channels you already use for alerts
(Slack, PagerDuty, email; find their IDs with `gregale alert channel list`).
Set the channels per environment:

```sh
gregale flag notify set --channel CHANNEL_ID --project shop --env production
gregale flag notify get --project shop
gregale flag notify clear --project shop
```

An experiment can send to its own channels instead:

```sh
gregale flag experiment create checkout --flag checkout-flow --rule weighted --control legacy \
  --metric order_completed --notify CHANNEL_ID --start --project shop
```

What is sent:

- **Experiment decisions:** when results recommend shipping a variant or
  keeping control. The message carries the summary and the command to run
  (`gregale flag experiment promote ...` or `stop ...`).
- **Experiment problems:** when a guardrail rolls the experiment back, or
  customers are not split as configured (sample ratio mismatch). These are
  sent as alerts.
- **Weekly flag digest:** once a week, the flags that are expired, expire
  within 7 days, are stale, are never evaluated or have no owner, each with
  the command that resolves it.
- **Flag expiry:** one message when a flag's `--expires` date passes.

Each notification is sent once: a recommendation that comes back after
changing does not repeat. Gregale only notifies; it never ships, stops or
deletes anything for you. Up to 5 channels per environment or experiment.
Failed deliveries are retried with backoff for up to 6 attempts.

## Analyze product events

The same `track()` events also feed product analytics: event series, funnels
and retention, each of which can be split by the variant a customer saw.
It needs a plan with analytics retention, Hobby or higher (see
[Limits](#limits)). Analytics events share the monthly event quota with experiments; an event is
counted once.

The last 90 days answer every query. On Scale, older days move to Gregale's
archive storage, sealed with your account's key. For those
days you can still chart an event per day and download every event; funnels,
retention, breakdowns, filters and hourly series cover the last 90 days only
and answer older ranges with `analytics_range_archived`.

### Send properties and a subject

An event may carry up to 10 string properties (keys
`^[a-z][a-z0-9_]{0,63}$`, values up to 256 bytes; at most 50 distinct keys per
environment) and an end-user subject. The subject defaults to the one the
request's flags were evaluated for; Gregale stores only a hash of it. The SDK
also attaches every flag decision the request made before the call, so any
event can be split by variant without extra code.

```ts
flags.track('order_completed', { value: 4200, properties: { plan: 'pro' } });
```

```python
flags.track("order_completed", 4200, properties={"plan": "pro"})
```

```go
flagClient.TrackWith(ctx, "order_completed", flags.TrackOptions{Value: 4200, Properties: map[string]string{"plan": "pro"}})
```

SDKs that send these fields advertise the `track-v2` capability; older SDKs
keep working without them.

### Send events from any backend or a browser

`track()` sends events from apps that run on Gregale. Events from anywhere
else go to `POST https://api.gregale.dev/v1/events` with an ingest key:

```
gregale insight key create backend                      # server key, secret
gregale insight key create shop --kind browser \
  --origin https://shop.example                         # browser key, publishable
gregale insight key list
gregale insight key delete KEY_ID
```

A key is shown once, when it is created. A **server key** (`gik_s_…`) is a
secret for your backends, jobs and other clouds; its events count for
experiments and analytics. A **browser key** (`gik_p_…`) is publishable: it
sends analytics events only, and only from its 1 to 10 allowed origins
(`https` only, `http` only for localhost). A server key sent from a page with
an `Origin` header is refused, so it is not pasted into front-end code by
mistake. An environment holds 10 active keys; each key sends at most 20
batches a second (bursts of 40).

The body is the `track()` batch, up to 100 events. Name the customer by its
Gregale tenant ID (`customer_id`) or by your own reference for it
(`customer_ref`, the tenant's external reference):

```
curl -X POST https://api.gregale.dev/v1/events \
  -H "Authorization: Bearer $GREGALE_INGEST_KEY" -H "Content-Type: application/json" \
  -d '{"events":[{"name":"order_completed","customer_ref":"acct_42","value":4900,
                  "properties":{"plan":"pro"},"subject":"user_17"}]}'
```

The response counts accepted and dropped events as `track()` does; an unknown
customer is dropped as `unknown_customer`. Names starting `gregale.` are
reserved for events Gregale records itself.

#### Set up a website in one command

```
gregale insight setup --project my-site --origin https://shop.example
```

This creates the project if it does not exist (no deploy needed), registers the
`page_viewed` event, creates a browser key for your origin and prints a script
to paste into your pages. The script counts visitors who have not signed up,
with a random id kept in the page's storage and no cookies. In a terminal the
command then waits for the first event. It is safe to run again.

When a few visitors have come by, ask for your first reports:

```
gregale insight suggest --project my-site
```

It orders the events of the last 7 days from the most to the least common into
a funnel, and shows how many people come back each week. With more than 20
events it compares the 20 most recent ones and says so. `--save` keeps both as
`starter-funnel` and `starter-retention`; a report already saved under that name
is left as it is.

#### Browser events

Paste this into your pages with a browser key; it sends events in the
background and never throws:

```html
<script>
  window.gregaleTrack = (function (key, customerRef) {
    var queue = [], timer = null;
    function flush() {
      timer = null;
      if (!queue.length) return;
      var body = JSON.stringify({ events: queue.splice(0, 100),
                                   sent_at: new Date().toISOString() });
      fetch("https://api.gregale.dev/v1/events", {
        method: "POST", keepalive: true, body: body,
        headers: { "Authorization": "Bearer " + key, "Content-Type": "application/json" }
      }).catch(function () {});
    }
    addEventListener("pagehide", flush);
    return function (name, properties, value) {
      queue.push({ name: name, customer_ref: customerRef, value: value || 0,
                   properties: properties || {}, at: new Date().toISOString() });
      if (!timer) timer = setTimeout(flush, 1000);
    };
  })("gik_p_YOUR_KEY", "CUSTOMER_REF");
  gregaleTrack("page_viewed", { path: location.pathname });
</script>
```

Browser events never count as experiment conversions and never put a customer
in a [cohort](#target-a-cohort) or take one out: a publishable key can be
copied by anyone on the page. Trends, funnels and retention count them.

#### Visitors who have not signed up

A browser key can also record what people do before they belong to a customer,
such as reading your landing or pricing page. Leave the customer out and send
a `subject`: a random identifier your page keeps for that visitor.

```html
<script>
  window.gregaleVisit = (function (key) {
    var id = localStorage.getItem("visitor_id");
    if (!id) {
      id = "anon_" + crypto.randomUUID();
      localStorage.setItem("visitor_id", id);
    }
    return function (name, properties) {
      fetch("https://api.gregale.dev/v1/events", {
        method: "POST", keepalive: true,
        headers: { "Authorization": "Bearer " + key, "Content-Type": "application/json" },
        body: JSON.stringify({ events: [{ name: name, subject: id, properties: properties || {} }] })
      }).catch(function () {});
    };
  })("gik_p_YOUR_KEY");
  gregaleVisit("landing_viewed", { page: "home" });
</script>
```

**Register each event name and property key first.** Anyone can copy a browser
key, so a visitor's event cannot add new ones to your environment. Name them
when you set the site up; run it again to add more:

```
gregale insight setup --project my-site --origin https://shop.example \
  --event landing_viewed --property page
```

Or call `POST /v1/projects/{slug}/environments/{environment}/insights/event-names`
with `{"events": ["landing_viewed"], "properties": ["page"]}`. An event that
names a customer also registers its own name and properties.

Until then a visitor's event with a new name is dropped and counted as
`name_limit`, and a new property is left off the event.

- These events count per subject only: use `--unit subject`. Customer counts,
  cohorts, event paths and experiments leave them out.
- They take at most half of the plan's monthly event quota, so they cannot use
  up the room for events that name a customer. Events over their half are
  dropped and counted as `quota`.
- An event with neither a customer nor a subject is dropped as `invalid`, and
  so is one without a customer that is sent with a server key.
- When the visitor signs in, [send an identity](#join-anonymous-visitors-to-users)
  and their earlier events count as the user's.

#### Automatic request events

An environment can also turn every request its apps serve to a verified
customer into a `gregale.request` event, with no code:

```
gregale insight setting set --request-events on
```

Each event carries `route`, `method` and `status` properties, the latency in
milliseconds as its value and the request's flag decisions, so funnels and
breakdowns can start from real traffic (for example
`gregale insight funnel get gregale.request order_completed`).
Up to 100 events are kept per telemetry row; they count toward the monthly
event quota. Turning it on starts from that moment; past traffic is not
backfilled. Preview apps are left out.

### Import history from PostHog, Mixpanel or a file

Bring past events with you, so your first reports are not empty. Event imports
are released account by account; `insight import list` works before yours is.

```
gregale insight import create events.jsonl.gz --until 2026-12-20T00:00:00Z --dry-run
gregale insight import create events.jsonl.gz --until 2026-12-20T00:00:00Z
```

The dry run shows each event's new name and count, and what is left out. It
reads:

- **PostHog** batch exports in JSON lines format.
- **Mixpanel** raw exports. Projects created before 2023 export times in the
  project's time zone: add `--time-zone America/New_York`.
- **JSON lines** with `name`, `at`, and `subject`, `customer_id` or
  `customer_ref`, plus `value` and `properties` if you have them.
- **CSV** with an `event`, a `timestamp` and a `user_id` column. Other columns
  become properties; an event holds 10, so name the ones you need with
  `--property` when there are more.

`--time-zone` applies to times that name no zone, and to Mixpanel's Unix times.

Name several files to make them one import. Files may be gzipped.

Set `--until` to the time your live events started. Without it, the days both
tools were running count twice.

What an import keeps:

- Names become snake case (`Sign Up` is `sign_up`) and a page view is
  `page_viewed`. Rename with `--map 'Order Completed=order'`, or pick events
  with `--event`. The tool's own events such as `$identify` are left out.
- The path, referrer and `utm_` properties of PostHog and Mixpanel. Add others
  with `--property plan`; an event holds 10.
- The user identifier becomes the event's subject. When your live events use
  the same identifier, both are one person. `--customer-property org_id` also
  names the customer by its external reference.
- PostHog sign-ins. An identifier from before the sign-in (`$anon_distinct_id`)
  is [linked to its user](#join-anonymous-visitors-to-users), so a visit →
  sign-up funnel counts one person. Links your live events made stay as they
  are. Mixpanel exports only resolved users.
- A whole number as the value, with `--value-property cents`.

An import reaches back as far as your plan keeps events, at most 90 days. It
has a [monthly allowance](#limits) of its own, as large as your event quota,
and takes nothing from your live events. If it stops, run the same command
again: it goes on where it stopped, and the same files are never imported
twice.

Imported events count in series, funnels, retention, paths and saved insights.
Reports count customers unless you say otherwise, so events that name no
customer you have show only with `--unit subject`:

```
gregale insight event list sign_up --unit subject --from 90d
```

Reports that are always per customer, such as paths, leave those events out.
They never count in experiments or cohorts, and export destinations do not get
them.

```
gregale insight import list
gregale insight import delete IMPORT_ID
```

`delete` removes every event of the import, gives its events back to the
allowance of the months they came from, and frees the event names nothing else
uses. Property keys and sign-in links stay. On Scale, a day that moved to the
archive since stays.

An import adds new event names while your environment has fewer than 80 of its
100, and new property keys while it has fewer than 40 of its 50. The rest stays
free for your live events. Pick what you need with `--event` and `--property`.

### Join anonymous visitors to users

A visitor often sends events before signing in, under an identifier your page
made up, and then under the user's own ID. Send an identity when they sign in,
and subject queries count the visitor's earlier events as the user's. The link
also covers events sent before it, so a landing → sign-up → order funnel
counts one person, not two:

```ts
flags.identify(anonymousId, 'user_17');
```
```python
flags.identify(anonymous_id, "user_17")
```
```go
flagClient.Identify(anonymousID, "user_17")
```

From a page or any backend, send `identities` in the same batch as events,
with or without events:

```
curl -X POST https://api.gregale.dev/v1/events \
  -H "Authorization: Bearer $GREGALE_INGEST_KEY" -H "Content-Type: application/json" \
  -d '{"events":[],"identities":[{"anonymous_id":"anon_7f3c","subject":"user_17"}]}'
```

- Gregale stores only hashes of both identifiers, as it does for subjects.
- An anonymous identifier belongs to one user. The first link wins: a browser
  key cannot move it to another user later, but a server key or `identify()`
  in your app can. Two users are never merged, and a user has at most 100
  anonymous identifiers. The response counts each identity as `linked`,
  `unchanged`, `conflict`, `limit` or `invalid`.
- Identities do not count against the event quota.
- Only product analytics uses them. Experiment results count each subject as
  it was exposed, so an identity never moves someone between variants.
- A link expires once its anonymous identifier has no event inside the plan's
  analytics retention.

### User profiles

A profile holds a few current facts about a user, such as their plan or
company, so you can ask "how do Pro users convert?" without sending the plan
on every event. Set values when they change:

```ts
flags.setProfile('user_17', { plan: 'pro', company: 'acme' });
flags.setProfile('user_17', {}, ['company']); // remove a value
```
```python
flags.set_profile("user_17", {"plan": "pro", "company": "acme"})
```
```go
flagClient.SetProfile("user_17", map[string]string{"plan": "pro", "company": "acme"})
```

From a page or any backend, send `profiles` in a batch, or put `properties`
on an identity to set them as the visitor signs in:

```
curl -X POST https://api.gregale.dev/v1/events \
  -H "Authorization: Bearer $GREGALE_INGEST_KEY" -H "Content-Type: application/json" \
  -d '{"events":[],"profiles":[{"subject":"user_17","properties":{"plan":"pro"},"unset":["trial_ends"]}]}'
```

Then filter and break down subject queries by profile:

```bash
gregale insight event list --unit subject --by profile:plan checkout
gregale insight event list --unit subject --where profile.plan:pro checkout
```

Funnels and retention take the same `profile.KEY` filters and `profile:KEY`
breakdown with `--unit subject`.

- A profile holds up to 10 string values. Keys and values follow event
  properties (keys `^[a-z][a-z0-9_]{0,63}$`, values up to 256 bytes), and an
  environment has up to 50 distinct profile keys. Values over these limits
  are dropped and counted in the response as `dropped_keys`.
- A profile is the user's current state, not history. A query uses the
  values the profile holds when it runs, for old events too. To keep what
  was true at the time, send it as an event property instead.
- Gregale stores only a hash of the user's identifier. Do not put names or
  email addresses in a profile.
- A subject that is an anonymous identifier linked to a user changes that
  user's profile. Only a server key or `track()` in your app creates a
  profile. A browser key changes profiles that exist; for any other subject,
  from an identity's `properties` or a `profiles` item, the response counts
  `unknown_subject`. An identity that is refused writes no profile.
- An environment keeps up to 1,000 profiles on Hobby, 50,000 on Pro and
  500,000 on Scale. New profiles over that are dropped and counted as
  `limit`; existing ones keep updating.
- Profile changes do not count against the event quota. A profile is deleted
  when it has not been set for longer than the plan's analytics retention and
  its user has no event inside that retention.

### Query

```bash
gregale insight event list --project shop --by flag:checkout --from 14d order_completed
gregale insight funnel get --project shop --window 72h --by flag:checkout signup add_to_cart order_completed
gregale insight retention get --project shop --period week --periods 4 signup order_completed
gregale insight request list --project shop --flag checkout
```

- `--unit subject` counts end users instead of customers and ignores events
  without a subject.
- `--by flag:KEY` uses the flag value carried by the unit's earliest event in
  the range with that flag (for a funnel, its first-step event); `(none)`
  means the unit never sent an event with that flag. `--by property:KEY`
  splits by a property. At most 20 values are listed; the rest are `(other)`.
- Funnels and retention read at most 200,000 units and say `truncated` when
  they stop; narrow the range or filter.
- Ranges stop at the plan's retention and 90 days. A range that starts more
  than 90 days ago (Scale) is a daily event series without `--by` or
  `--where`; other queries refuse it with `analytics_range_archived`.
  `insight request list` reads request telemetry and follows its shorter
  retention.

The [reference](flags-reference.md#api) lists the API routes and MCP tools.

### Target a cohort

A cohort is a saved query whose customers a flag rule can target:

| Kind | Members |
|---|---|
| `did` | sent the event (optional property filter) at least `--min-count` times in the last `--days` days |
| `did_not` | were active in the last 30 days but did not send the event in the last `--days` days |
| `funnel` | completed the `--step` events within `--window`, starting in the last `--days` days |

```bash
gregale insight cohort create power-buyers --kind did --event order_completed --min-count 3 --days 30 --project shop
gregale insight cohort list --project shop
gregale flag rule create power-tools --id power --attr cohort=power-buyers --project shop
```

Gregale recomputes a cohort when it is created, hourly, and on
`gregale insight cohort refresh`; a new cohort or a requested refresh is
usually computed within about 15 seconds (longer while many cohorts are
being recomputed at once), and a rule that targets it applies on the next
request after that. A cohort keeps at most Hobby 1,000 / Pro
10,000 / Scale 100,000 customers (lowest customer IDs first; `truncated`
says when more matched), and an environment has at most 20 cohorts. Members
are verified customers; subjects cannot be cohort members. Events from browser
keys do not count, for any kind, because anyone who has the key can send them:
build cohorts on events your backend sends.

The gateway stamps each request's cohorts as the `gregale.cohort` attribute,
so rules use `in` and `not_in` on cohort keys like any other gateway
attribute; `ends_with` is refused. Membership seen by a request can lag a
refresh by up to a minute, and if the lookup fails the attribute is missing,
so neither `in` nor `not_in` matches. Runtime SDKs need capability
`cohort-targeting-v1`; older SDKs receive `426 flags_sdk_capability_required`
while an enabled flag targets a cohort. Edge-routed flags see a verified
customer's cohorts and tenant plan too.

#### React when customers enter or leave a cohort

With events on, each refresh that changes a cohort's members publishes to the
[event bus](events.md#platform-events): `cohort.entered` and `cohort.left`
from source `gregale.analytics`, with the cohort and the customer's tenant ID.
A workflow or subscription on them can email a nudge or open a task. The
cohort's first computation is the baseline and publishes nothing, as does
turning events on. One refresh publishes at most 1,000 per-customer events;
past that it adds one `cohort.changed` summary with the counts, so read the
members list for the rest. Events go to the cohort's environment's
subscriptions, and only production cohorts start workflows.

```bash
gregale insight cohort create quiet-14d --kind did_not --event order_completed --days 14 --events --project shop
gregale insight cohort update power-buyers --events=true --project shop
```

```yaml
event_triggers:
  - source: gregale.analytics
    type: cohort.entered
```

### Save, share and export an insight

A saved insight is a named events, funnel or retention query over the last
`--days` days (default 7, 28 for retention). Anyone who can read the project
lists and runs it; saving, replacing and deleting one needs deploy rights.

```bash
gregale insight saved create checkout-conv --kind funnel --step signup --step order_completed --days 14 --project shop
gregale insight saved list --project shop
gregale insight saved run checkout-conv --project shop
gregale insight saved run checkout-conv --format csv --project shop > checkout-conv.csv
```

Each saved insight has one value: an events total (`--measure value` sums
event values instead of counting events), a funnel's overall conversion, or
the share of units that came back in the first retention period. Funnel and
retention values are fractions (0.25 is 25%).

Send the value to [notification channels](alerts.md) with a digest, an alert
or both (up to 5 channels):

```bash
gregale insight saved create orders --kind events --event order_completed --days 1 \
  --digest daily --alert lt:100 --channel CHANNEL_ID --project shop
```

- Digests go out at 08:00 UTC, `weekly` ones on Mondays. PagerDuty channels
  get no digests.
- An alert (`gt`, `gte`, `lt` or `lte` a threshold) is checked every 15
  minutes. It notifies once when the value crosses the threshold and once
  when it comes back. If the query fails, nothing is sent, the state is kept,
  `last_error` says why and the insight is retried in 15 minutes; a due
  digest goes out once a run succeeds. A funnel without entrants or
  retention before its first period ends has no value and does not alert.
- Replace a saved insight with `gregale insight saved create KEY --replace ...`;
  changing its query, range or alert resets the alert state.

An environment holds at most 50 saved insights.

### Export raw events

Raw events leave Gregale three ways.
Each event is one JSON object per line: `id`, `name`, `at`, `customer_id`,
`subject_hash`, `value`, `properties`, `flags` and `source` (`app`, `server`,
`browser`, `request` or `import`). `customer_id` is absent on an anonymous visitor's
event and `subject_hash` on an event without a subject.

**Download.** `gregale insight export` fetches pages of 10,000 events until the
range is done (default the last 7 days, never past the plan's retention). On
Scale it reads days older than 90 from the archive first, so the whole
retention can be downloaded:

```
gregale insight export --from 2026-12-01T00:00:00Z --output events.ndjson
gregale insight export --event order_completed > orders.ndjson
```

The API is `GET /v1/projects/{slug}/environments/{environment}/insights/export`
with `from`, `until`, `event` and `cursor`; a full page carries the next
`cursor` in the `X-Gregale-Next-Cursor` header.

**Daily files to your bucket.** Any S3-compatible bucket (AWS S3, R2, GCS
interop, MinIO) gets each complete UTC day after 00:15 UTC as gzipped NDJSON,
100,000 events a file:

```
AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=... \
  gregale insight destination create warehouse --kind bucket \
  --endpoint https://s3.us-east-1.amazonaws.com --region us-east-1 \
  --bucket acme-events --prefix gregale
```

Files land at
`<prefix>/environment=<slug>/date=YYYY-MM-DD/events-<n>.ndjson.gz`, a layout
BigQuery, Snowflake, Athena and DuckDB read as partitions. The first file is
yesterday's; a day without events writes no file. Give the key write access
(`s3:PutObject`) to the prefix only. The secret is read from
`$AWS_SECRET_ACCESS_KEY` or `--secret-access-key-stdin`, never from a flag,
and is sealed at rest.

**Webhook stream.** A webhook gets new events every minute in batches of up to
500, signed like app webhooks (`X-Faas-Webhook-Signature`, with the signing
secret shown once at creation):

```
gregale insight destination create stream --kind webhook --url https://hooks.example.com/gregale
gregale insight destination list
gregale insight destination delete stream
```

The body's `payload` holds `environment` and `events`; a delivery's
`X-Faas-Delivery-Id` is stable across retries, so a receiver can drop
duplicates. A webhook starts with events received after it was created. A
failed run is retried every 30 minutes and shown under `LAST ERROR`; it
resumes where the last success stopped. An environment holds 5 destinations.

## Promote a guarded rollout stage

For the everyone-percent rollout, one command writes the plan:

```bash
gregale flag rollout set new-export 1 --stages 1,5,25,100                 # manual: promote each stage
gregale flag rollout set new-export 1 --stages 1,5,25,100 --every 30m \
  --min-requests 25 --max-error-rate 2 --max-p95 800ms                    # advances on its own while healthy
gregale flag rollout set new-export 5 --stages 1,5,25,100 --every 1h \
  --metric checkout_completed --max-decrease 0.5                          # also guarded by a track() event
gregale flag rollout set new-export 25 --stages none                      # keep 25%, drop the plan
```

The first number is the current stage and must be one of `--stages`; a list
that stops short of 100 gets 100 added. Unset thresholds default to 100 used
requests, a 1% 5xx rate, a 2 s p95 and a 1 h window. `--max-decrease` is in
conversion points (default 1) and `--min-units` is the customers each group
needs before the metric decides (default 100). While a plan is attached, a
plain `rollout set` is refused, so a stage is not skipped by accident.

For any other boolean rule, attach a progression plan to a boolean rule that selects `true`. The rule's
`rollout` must equal its current stage; stages use basis points, increase
strictly, and end at 10000 (100%). The rule's stable allocation seed keeps
customers in the same cohort as the percentage grows.

```json
{
  "key": "new-export",
  "enabled": true,
  "default": false,
  "rules": [{
    "id": "selected-customers",
    "rollout": 100,
    "value": true,
    "progression": {
      "stages": [100, 500, 2500, 10000],
      "current_stage": 0,
      "minimum_used_requests": 25,
      "maximum_http_5xx_rate_basis_points": 200,
      "maximum_p95_latency_ms": 800,
      "window_seconds": 1800
    }
  }]
}
```

After publishing the plan and observing its first stage, request one promotion:

```bash
gregale flag promote --project exports --key new-export \
  --rule-id selected-customers --expected-version 4
```

Promotion reads retained evidence matched to that exact rule, active
configuration version, and configured window. It advances one stage only when
application-reported `used` requests meet the minimum and both the 5xx-rate and
conservative p95 latency limits pass.
A `held` response explains the failed gate and leaves configuration unchanged;
refresh the flag version before trying again. `complete` means the final stage is
already active. Promotion requires debugger telemetry entitlement and retention
at least as long as the configured window. These thresholds are operational
signals, not proof that the flag caused an outcome; promotion is always an
explicit operator action when `auto_advance` is omitted or false.

Set `auto_advance: true` on the progression plan to opt this rule into
server-managed promotion. The platform waits for a complete configured window
after the active configuration version was published, checks evidence from
that exact version and rule, and advances at most one stage when all gates
pass. Insufficient or unhealthy evidence holds the stage; the reconciler logs
the reason and retries on a later pass. Automatic promotion respects debugger
telemetry entitlement and retention, and uses a version-checked write so a
concurrent operator edit wins. Rules without explicit opt-in remain manual.

A progression plan can also watch a conversion event. Add `metric` to it:

```json
"metric": { "event": "order_completed", "max_decrease": 0.01, "min_units": 100 }
```

After each stage's window, customers the stage serves are compared with every
other customer that evaluated the flag, on the share that sent the event
after their first evaluation. When their rate is clearly more than
`max_decrease` lower, Gregale sets the rule's rollout to 0, removes the plan
and audits `flags.rollout_auto_rolled_back`. The stage advances only when
both groups have `min_units` customers and the rate is not clearly worse.

## Limits

| Plan | Events a month | Analytics retention | Cohort members |
|---|---|---|---|
| Free | 0 | none | none |
| Hobby | 100,000 | 30 days | 1,000 |
| Pro | 1,000,000 | 90 days | 10,000 |
| Scale | 5,000,000 | 365 days | 100,000 |

Flags, rules, rollouts, `flag inspect` and edge routing work on every plan.
Free has no event quota, so creating an experiment, an ingest key, an export
destination or a saved insight there answers `402 plan_feature_gated`;
upgrade to Hobby or higher to measure. Events over a plan's monthly quota are
dropped and counted, never billed. Events from
[visitors who have not signed up](#visitors-who-have-not-signed-up) take at most
half of it. [Imported history](#import-history-from-posthog-mixpanel-or-a-file)
has a monthly allowance of the same size, on top of the quota. Every other limit is in the
[reference](flags-reference.md#limits).

