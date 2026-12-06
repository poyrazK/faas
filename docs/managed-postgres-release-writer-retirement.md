# Managed Postgres release-writer retirement

This is an internal native-provider primitive, not a user-visible rollout feature.
No current release or rollback automatically invokes it.

A Firecracker managed Postgres writer can be retired by exact credential
generation. The administrative operation checks the provider's database scope
and a restricted runtime role, and rejects roles with incoming or outgoing
memberships. PostgreSQL persists `NOLOGIN`, clears the password, removes the
database's direct CONNECT grant, and records a retirement marker. A remaining
effective CONNECT grant aborts retirement. The credential issuer checks the
marker under the same transaction lock in the target database. Enabling the
role and granting CONNECT happen in that one transaction. A retry of the old generation
cannot reactivate it. The native provider then removes the proxy verifier,
signals remaining backends, and reports any observed sessions and prepared
transactions. An absent database/role or failure is not retirement proof.

## Before wiring this into release promotion

- Restrict the opt-in lane to a single native managed Postgres binding and one
  runtime release identity per generation. Do not call this for existing
  shared bindings, migration/admin identities, alternate writers, or writable
  canaries. Define the authentication/admission barrier for connections
  already in flight and for the live pooler; a zero observation alone is not
  that barrier.
- Store exact source release, target release, binding, provider identity, and
  monotonic attempt in a durable receipt. Persist identity ownership before
  provisioning credentials. Keep the successor unable to write until retirement
  and admission evidence is complete; preserve the fence on unknown outcomes.
  Recovery and rollback must use a fresh generation, never reopen the old one.
- Exercise the complete path on a disposable native deployment: hold open a
  transaction, isolate the old runtime from the scheduler while leaving its SQL
  path reachable, then prove the old pooled and direct sessions and fresh
  connections cannot write while the new release can. Also verify prepared
  transactions block admission, repeat after a control-plane restart, and prove
  failure at each provider step does not admit the new writer. Test the
  replicated provider's promotion/restore timeline separately.

This does not provide shared filesystem or arbitrary-volume writer fencing.

## Successor admission receipt

The native provider has an internal successor gate. It will issue a writer in
its reserved release-identity namespace only when the predecessor is sealed
and has no observed sessions or prepared transactions. In the same target
database transaction that grants login and write privileges, it stores the
exact successor in the predecessor's retirement marker. Concurrent candidates
cannot both win; a retry can return only the previously selected successor,
and cannot revive one that later retired. Normal credential issuance rejects
these reserved identities. This gives the release controller a durable
SQL-side decision to reconcile; it does not replace the release controller's
ownership record, timeline pin, or in-flight admission barrier.

## Control-plane continuation and acceptance

The release-writer controller records the exact account, app, database
incarnation, binding generation and old/new deployment IDs in a separate
control database before the first effect. Only one unfinished reservation can
own an app or database. The sequence is reservation, runtime fence, provider
retirement, scoped credential delivery, and guarded traffic publication. It
does not clear a fence on failure. An ambiguous reply is recovered using the
original intent ID and the corresponding exact receipt.

The local acceptance test uses PostgreSQL for both the control journal and the
application database (separate databases), the native credential code, and
an HTTP serving fixture. It holds a real source SQL session independently
of HTTP, recreates the controller between steps, drops the first publication
reply, and proves the same route writes on the successor only after the
handoff. The source SQL session and a fresh source login both fail after
retirement. This does not exercise the production runtime/network fence.

Neither the catalog nor the controller is automatically installed by existing
deploy endpoints. A real runtime adapter must prevent alternative routes,
jobs, cron wakeups and existing pool leases from acquiring the next identity,
seal delivery to the intended deployment (not an app-wide mutable secret),
and use the release store's compare-and-swap for traffic. Keep the draft
unmerged until that wiring and a disposable two-host partition run pass.

## Dark standalone release path

The native adapter is intentionally disabled by default. For qualification,
only set `FAAS_SINGLE_WRITER_PREVIEW_ACCOUNT` to the same dedicated, disposable
account on apid and every participating gateway. The migration must be
installed before starting those binaries. Do not enroll an existing
production app, enable this for a shared database, or remove the flag while
a lane is active. Preview decommission is not implemented.

A verified caller on that account with deploy and `postgres:manage` access
can repeat this exact request:

```http
POST /v1/apps/:slug/single-writer-releases
Content-Type: application/json

{"binding_id":"BINDING_UUID","source_deployment_id":"SERVING_UUID","target_deployment_id":"STAGED_UUID"}
```

The serving deployment must have exactly 100% of traffic. The target must be
a built, zero-traffic standalone release that has not booted. Use one
single-zone native database and one ready runtime binding named
`DATABASE_URL`, with no other app secrets, custom role memberships, sidecars
or automatic 5xx rollback. The API returns the retained operation ID and
phase. A `202` means repeat the original request. A `200` means the exact
new deployment now owns the lane. Do not launch another promotion to
recover an uncertain response.

Databases with any declared custom roles or bindings with an explicit
timeout policy are out of scope. The provider also rehearses the actual
writer retirement checks in a bounded transaction it rolls back before
traffic changes, leaving existing logins and sessions alone.

The catalog reserves and fences in one transaction. Before retiring the old
writer, it runs normal promotion checks and records the exact 100% traffic
change while keeping all public routes and starts fenced. A definitive
policy rejection may clear an unprepared reservation only if the original
release is still the sole traffic owner. An ambiguous result leaves the
fence in place for exact retry. The dark preview excludes cron, trigger and
event subscription routes.

The catalog fences instance admission and refuses unrelated traffic updates,
binding rotation, or dataset replacement. The gateway checks the same
lane before serving cached or pinned routes. The old role is sealed, its
native access and public-schema write grants are removed, then sessions
and prepared transactions are checked. The new ciphertext is pinned to
the exact target deployment's runtime snapshot, not written to the shared
app secret. The fence remains until the target is the sole traffic
owner and its scoped credential is durably delivered. A later rollback must be a new handoff with a fresh staged
deployment, not revival of an earlier writer credential.

This can interrupt requests during the fence; it is not a zero-downtime
canary. Do not treat successful local PostgreSQL tests as evidence of
the two-host native scheduler/gateway and pooled-connection partition drill.
