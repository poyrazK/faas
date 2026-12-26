# Keep one user on one revision during a rollout

During a canary, each request goes to a revision by the current traffic
weights, so one user can see the old and the new version in turn. Give
Gregale a stable key per user or tenant, and every request with that key
lands on the same revision for the whole rollout.

## Send a version key

Put a stable, opaque user or tenant identifier in `Gregale-Version-Key`:

```bash
curl -H 'Gregale-Version-Key: customer-42' https://my-api.gregale.app/account
```

Gregale hashes the app, the revisions in the rollout and the key, then
applies the current traffic weights, so the same key picks the same revision
on every gateway. As a canary grows from 1% to 10% to 50%, callers already on
the new revision stay there and the group only grows.

The value is trimmed and must be a single header of at most 256 bytes with no
control characters. A missing or invalid key gets the normal weighted
routing.

The key is forwarded to your app and honored by managed service-to-service
calls: pass it on when one request chain must see a consistent revision.
Response-cache entries are kept per revision too.

## Use a cookie for browser traffic

Browsers load pages, images and scripts without your JavaScript setting a
header. Name a cookie that holds a stable, opaque, non-secret visitor id
instead:

```bash
gregale app my-api --version-affinity-cookie visitor_id
gregale app my-api --version-affinity-cookie ""   # turn it off
```

An explicit `Gregale-Version-Key` header still wins, even when it is invalid.
Gregale hashes the cookie value before passing the derived key to your app or
to service calls.

If your app sets no visitor cookie, let Gregale set one:

```bash
gregale app my-api --version-affinity-managed-cookie
gregale app my-api --no-version-affinity-managed-cookie   # turn it off
```

Gregale then sets a random `__Host-gregale_version` cookie before the first
rollout decision, so the first page and its assets share a revision. It is
host-only, `Secure`, `HttpOnly`, `SameSite=Lax`, and expires after seven
days. The edge removes it before your app sees the request, and your app
cannot set a cookie of that name. The two cookie settings cannot be used
together.

## What it is not

- **Not a revision override.** A client cannot name a deployment with the
  key. The traffic weights still decide how many keys land on each revision.
- **Not an authorization boundary.** Anyone can send any key.
- **Not session affinity.** Session affinity (`session_affinity`) keeps a
  client on one running instance. With both on, session affinity picks an instance
  inside the revision the version key selected.

## Related

- [Keep tabs opened before a deploy working](old-browser-tabs.md)
- [Choose how a release reaches traffic](rollouts-canary-ladders.md)
- [Keep one user on one revision](rollouts.md#keep-one-user-on-one-revision)
