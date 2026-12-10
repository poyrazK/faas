# ADR-20261208152756 · Keyless bucket bindings

- **Status:** accepted (owner 2026-12-08: chosen over jobs over a prefix and
  read-only bucket mounts; full scope; decisions below)
- **Date:** 2026-12-08
- **Amends:** ADR-20261122191423 §3 (workload S3 credentials: a second source
  of grants, any environment, 30-minute lifetime), ADR-20261106114500
  (key-scoped bindings: a keyless binding keeps its key prefix).

## Context

`gregale add bucket` (and `buckets:` bindings in gregale.yaml) give an app a
compute binding: a `GRGA` access key and its secret, sealed into the app's
environment as `<PREFIX>_ACCESS_KEY_ID` / `<PREFIX>_SECRET_ACCESS_KEY` beside
four non-secret settings. The key lives until someone rotates or revokes it.
Anything that reads the environment (a crash dump, a debug endpoint, a log
line, a dependency) can copy it, and it keeps working from anywhere.

ADR-20261122191423 §3 already removed static keys for one case: a project
service whose gregale.yaml `uses: buckets:` grants a bucket trades its
workload-identity token (vmmd-signed, `gregale:bindings` audience) for a
one-hour `GRGW` credential through guest-init's loopback endpoint, which AWS
SDKs read as `AWS_CONTAINER_CREDENTIALS_FULL_URI`. That path serves only
production instances of project services, and only through `uses:`.

## Decision

A compute binding can be **keyless**: it grants the same bucket, permission
and key prefix, but the app never receives a stored key. It reuses the
loopback path of ADR-20261122191423 §3 instead of a new STS service or token
file, so no guest-init or schedd release is needed.

Owner decisions (2026-12-08): reuse the existing loopback path; opt-in during
the preview (`--keyless`, default stays stored keys until GA, an existing
binding can switch in place); a binding admits only the environment it was
created in; workload credentials live 30 minutes.

### 1. The binding

- `POST /v1/apps/{slug}/buckets/{bucket}/compute-bindings` takes
  `"keyless": true` (CLI `gregale add bucket --keyless`, gregale.yaml
  `keyless: true` on a bucket binding). The row is an ordinary compute binding
  (`object_s3_credentials`, new column `keyless`): same permission, key
  prefix, scope, limits, borrowing and revocation. It still holds a generated
  access key so every existing column and inventory keeps its shape, but that
  key is never delivered and **never resolves** at the gateway.
- Its environment, sealed and scoped like any binding's, is
  `<PREFIX>_ENDPOINT`, `<PREFIX>_REGION`, `<PREFIX>_BUCKET`,
  `<PREFIX>_ADDRESSING_STYLE` and `<PREFIX>_CREDENTIALS_URI`
  (`http://127.0.0.1:2773/v1/credentials/object-storage?bucket=<name>`).
- **AWS SDK defaults.** The first keyless binding in an environment also sets
  `AWS_CONTAINER_CREDENTIALS_FULL_URI` (its credentials URI),
  `AWS_ENDPOINT_URL_S3` and `AWS_REGION`, so `new S3Client({ forcePathStyle:
  true })` works with no other code. It sets none of the three when the app
  already has any of them (as a secret in that environment or in its
  manifest env): an app that talks to AWS keeps its own settings and points
  one client at `<PREFIX>_CREDENTIALS_URI` instead. The binding view reports
  `aws_sdk_defaults`. The defaults belong to that binding and go with it.
- **Bucket names.** The guest endpoint selects a credential by bucket name, so
  an app cannot hold two keyless bindings in one environment on buckets with
  the same name (its own and a borrowed one): the second answers 409
  `object_storage_keyless_bucket_name_taken`.
- **Switching in place.** `POST .../compute-bindings/{id}/keyless` converts a
  keyed binding. It reuses the rotation stage: the current key is kept as the
  hidden previous credential, the binding's two key secrets are replaced by the
  keyless set, and the same rolling runtime refresh delivers it; the old key
  stops when the refresh finishes (CLI `gregale app binding object-storage
  keyless <app> <bucket> <binding-id> [--wait]`). Switching back is not
  offered: bind again without `--keyless`.
- Rotation does not apply to a keyless binding (409
  `object_storage_binding_keyless`): there is no key to rotate.
- The object-storage binding probe fetches a credential from
  `<PREFIX>_CREDENTIALS_URI`, as an SDK would, and lists the bucket with it, so
  verification proves the keyless path end to end. It accepts only the guest's
  own loopback URL.
- An environment clone copies a keyless binding as keyless (amendment 1):
  capture records `keyless` and whether the binding owns the AWS SDK
  defaults, and the copy sets the same variable set with a fresh,
  undelivered key. A shared or copied bucket binding made for a new
  environment outside a captured clone stays keyless the same way.
- Environment qualification cannot reach a guest's loopback endpoint: for a
  keyless binding it checks the sealed variables and that the credentials URL
  names the bucket; the in-guest probe checks the credentials themselves.
- A switch whose runtime refresh failed after the binding changed is retried
  by switching again: the pending refresh is delivered again.

### 2. Issuing credentials

`POST /v1/workload/object-storage/credentials` (guest-init calls it; the app
never does) keeps its `gregale:bindings` token and live-instance checks, and
now resolves the bucket in this order:

1. a **keyless binding** the caller holds in the instance's environment whose
   bucket has the requested name (or the only one, when no name is given and
   the app has no `uses:` bucket grants);
2. otherwise a `uses:` grant, as before, production instances only.

For a keyless binding the instance may run **any** environment, but only the
binding's own: the token's `environment` claim and the instance's deployment
scope must both equal the binding's scope (`default` and `production` count as
one). A staging binding never serves production code and the reverse. The
issued `GRGW` credential records `binding_id`; the route stays behind the
`object-storage-keyless-bindings` capability for this path and the
cross-app-bindings flag for `uses:`.

### 3. Revocation and scope changes

The gateway resolves a `GRGW` key with a binding through that binding's row:
the binding must be active and keyless, and its **current** permission and key
prefix apply. Revoking or narrowing a binding therefore stops or narrows every
credential issued from it within the gateway's two-second read cache, with no
per-credential bookkeeping; deleting the binding deletes them
(`ON DELETE CASCADE`). The caller-app and live-instance checks of §3 still
apply.

### 4. Lifetime

`api.WorkloadObjectCredentialTTL` drops from one hour to **30 minutes** for
every workload credential, `uses:` grants included. guest-init and AWS SDKs
already refresh five minutes before `Expiration`, and the per-instance cap of
8 live credentials per bucket still leaves room.

### 5. Release

Preview capability `object-storage-keyless-bindings` (every plan that has
compute bindings). Without it `keyless` answers 403
`object_storage_keyless_unavailable` and the issue route ignores keyless
bindings. Deploy order: data (migration) → control plane (apid, s3-gatewayd)
→ edge/node → runtime. Credentials need no guest change; only the binding
probe does, so until the runtime release a keyless binding's probe reports
its environment incomplete.

## Consequences

- An app with a keyless binding holds no long-lived storage secret; what can
  leak is a credential that expires within 30 minutes, works only for the
  binding's bucket, permission and prefix, and stops when the binding or the
  instance does.
- Staging and preview deployments get keyless access to their own buckets,
  which `uses:` never offered.
- The credential is still a bearer secret once issued (ADR-20261122191423 §3
  "Exposure"); keyless removes the static key, not bearer tokens.
- Each instance asks apid for a credential per bucket every ~25 minutes; at
  the per-instance cap and the API request budget that is negligible.
- Code running outside Gregale cannot use a keyless binding: it keeps a keyed
  binding or a customer credential.

## Alternatives rejected

- **An STS `AssumeRoleWithWebIdentity` endpoint on the gateway plus a
  guest-init token file.** Works with every SDK's web-identity chain, but
  duplicates the loopback path that already ships, needs a guest-init release
  and a second credential format.
- **Keyless by default.** Breaks code that runs outside Gregale with the
  binding's key and doubles the change in one release; revisit at GA.
- **Any environment of the app.** Lets staging code reach production data.

## Amendment 1 (2026-12-09): environment clones copy keyless bindings

The preview refused a full environment clone of an app holding a keyless
binding. Clone capture now records `keyless` on the frozen binding (present
only when true, so keyed catalogues hash as before) and `aws_sdk_defaults`
when the binding owns the unprefixed AWS SDK variables. The checkpoint
expects that variable set, and the copy is created keyless with a fresh,
undelivered key and the same variables. The `keyless_bucket_binding_unsupported`
blocker is gone.

The copy is made without the preview capability and same-name checks that
`add bucket --keyless` runs. The source already holds a keyless binding the
clone must reproduce. Refusing at copy time would stall a clone that capture
accepted, and falling back to a keyed copy would hand a key to the guest. The
copy's bucket is the clone's own fresh bucket, so the name check has nothing
to compare against. Checkpoint clones carry the same flags on their credential
slots and validate them, along with the key prefix, against the prepared copy.

## Amendment 2 (2026-12-09): moving existing bindings off stored keys

Switching meant finding each keyed binding by hand and running `keyless`
once per binding. The CLI now helps, using the existing list and convert
endpoints, with no new API:

- `gregale app binding object-storage audit [<app>]` lists the active bindings
  that still hand their app a stored key, for one app or every app the caller
  can see.
- `gregale app binding object-storage convert <app> --all` (the tree name of `keyless`, now aliased) switches each of
  one app's stored-key bindings after one confirmation (`--yes` skips it).
  Each conversion is its own rolling refresh, as a single switch is. A refused
  binding does not stop the rest, and the command exits 1 when any binding did
  not finish.
- `gregale add bucket` without `--keyless` mentions the switch command after
  creating a binding, but only for accounts that can see the keyless
  capability.

Both commands belong to the `object-storage-keyless-bindings` capability, so
the CLI hides them where keyless bindings are not released.
