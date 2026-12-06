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
