# Keep a client on one instance (session affinity)

When an app runs more than one instance, the gateway spreads requests across
them. Session affinity sends each client back to the instance that served its
first request, so data that instance keeps in memory (an in-process session, a
warm cache, a multi-step upload) is still there on the next request. It is
best effort: when that instance is gone, the client moves to another one.

Session affinity is in beta on every plan. It only changes routing when an app
can run more than one instance at a time, so it matters on Hobby, Pro and
Scale, where an app can run 2, 5 or 20 instances.

## Turn it on

```sh
gregale app my-api --session-affinity
```

Turn it off with `--no-session-affinity`. Over the API, set
`"session_affinity": true` on the app with `PATCH /v1/apps/{slug}`.

## How it works

- The first response to a client sets a `gregale_affinity` cookie: `HttpOnly`,
  `Secure`, `SameSite=Lax`, path `/`, with no expiry, so it lasts until the
  browser closes.
- The cookie is encrypted and bound to your app. It never shows an instance
  ID, and a cookie made for another app, edited by hand or past 2 KB is
  ignored, so a client cannot pick an instance.
- Each response sets a fresh cookie value. Your app also receives the cookie
  with the request; it can ignore it.
- If the instance named in the cookie is paused, the request resumes that
  instance when it can.

Clients that don't keep cookies, such as `curl` without a cookie jar or most
server-to-server callers, get no affinity: each request is routed as if the
setting were off.

## When a client moves to another instance

Affinity fails open. The request goes to another healthy instance, and the
response carries a new cookie for it, when:

- the instance was replaced by a new deployment, stopped while scaling in, or
  restarted;
- the gateway that issued the cookie restarted, since cookies are sealed with
  a key that lives only as long as that gateway process;
- the instance can't take the request right now.

So keep anything that must survive in a database, [Redis](redis.md) or
[object storage](object-storage.md), and use affinity to make in-memory state
faster, not to hold the only copy.

## With rollouts and sticky revisions

During a [traffic split or canary](rollouts.md), the rollout first picks the
revision, then session affinity picks an instance inside it. A
[sticky revision key](rollouts-sticky-revisions.md) keeps a user on one
revision across instances; session affinity keeps a client on one running
instance. You can use both.

Async work, such as [async invocations](async-invocations.md) and
[delayed tasks](delayed-tasks.md), is not routed by the cookie.

## Related

- [Networking](networking.md)
- [Keep one user on one revision during a rollout](rollouts-sticky-revisions.md)
- [Progressive rollouts](rollouts.md)
