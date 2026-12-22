# Rewrite paths or serve them from another app

Two edge rules change where a request goes without the client seeing it.
A `rewrite` rule changes the path your app receives. A `route` rule serves
the request from another of your apps. The client keeps its original URL in
both cases, and both are on every plan.

## Strip or replace a path prefix

```sh
gregale edge rule create --app my-api --kind rewrite \
  --match-host @app --match-path '/api/**' --rewrite-from /api --rewrite-to /v1
```

A request for `/api/users` reaches the app as `/v1/users`.

- `--rewrite-to /` strips the prefix: `/api/users` becomes `/users`, and
  `/api` becomes `/`.
- `--rewrite-from '*'` puts the `--rewrite-to` value in front of every path.

`--rewrite-from` is a plain prefix, so pair it with a `--match-path` that
selects only the requests you mean.

## Serve a path from another app

A `route` rule sends matched requests to another app you own:

```sh
gregale edge rule create --app my-api --kind route \
  --match-host api.example.com --match-path '/legacy/**' --route-target-slug legacy-api
```

The target must have the same owner as the rule's app: one of your personal
apps for a personal app, or an app of the same organization. The path is
unchanged; add a `rewrite` rule to change it. Renaming the target app updates
the rules that name it.

A deploy token, or another credential bound to one app, can only write a
route rule that points at that same app. Routing to another app needs an
account API key.

## Which rules apply after routing

A routed request runs as the target app's request. The target app's `@app`
rules apply, and the source app's `@app` rules do not. Rules written for the
host itself (an exact host, `*` or a glob) still apply. To keep a `jwt`,
`ip` or other gate on routed paths, put it on the host, or on the target
app's `@app`.

## Gates see both paths

`ip`, `geo`, `jwt`, `throttle`, `waf` and `challenge` rules match both the
path the client sent and the rewritten path. A gate on `/api/**` keeps
applying after a rewrite removes `/api`. `limit` and `validate` rules see only
the rewritten path. See [Order of kinds](edge-rules.md#order-of-kinds).

## Related

- [Redirect URLs or a whole domain at the edge](edge-redirects.md)
- [Test edge rules safely and roll them back](edge-rule-testing.md)
- [Edge rules](edge-rules.md#rewrite)
