# Serve several functions from one address

In a [functions project](functions-several-in-one-project.md), one function can
take every request for the set and hand some paths to the others.

## Pick an entry function and give the others routes

Mark one function `entry: true` and give the others `routes:`, a list of
request path globs:

```yaml
functions:
  - name: web
    root: functions/web
    entry: true                   # serves every path no route claims
  - name: users
    root: functions/users
    routes: ["/users", "/users/*"]
  - name: admin
    root: functions/admin
    routes: ["/users/admin/*"]    # the more specific route wins
```

Requests to the entry function's address, and to its verified custom
domains, whose path matches a route go to that function. Everything else
goes to the entry function. A domain attached to the entry app is routed
from its next deploy.

## How paths match

`/users/*` matches anything below `/users/`. `/users/**` also matches `/users`
itself. When two routes match, the more specific one wins.

Routes take effect once every function in the project has deployed.

## See the routes

Each route is a `kind=route` edge rule on the entry app, named
`functions:<function>`. `gregale edge rule list --app <entry app>` shows them.
Rules you add by hand keep the default priority and are checked first. Gregale
changes and removes only the rules it named.

## Related

- [Edge rules](edge-rules.md)
- [One address for a function set](functions.md#one-address-for-a-function-set)
