# Route resource peaks and route splits

Find out which route makes an app big, and move that one route to its own
app so the rest of the app can run smaller.

A common case: an API serves hundreds of light requests a minute, and one
rarely called route (an export, a report, an image resize) needs 2 GB for a
few seconds. The whole app is sized for that route, and every instance pays
for memory it almost never uses. A route split gives the heavy route an app
sized for it and lets the app shrink to what its other routes need.

Route splits are in beta on the Hobby, Pro and Scale plans.

## See which routes size an app

```bash
gregale metric resources my-api --since 24h
```

For each route, the report shows how many of the app's memory and CPU peaks
happened in minutes when that route was serving, and in how many of the
app's minutes it served at all. A memory peak is a minute in which an
instance's memory rose well above where it was before; an instance that stays
large is not a new peak every minute. A route that holds most of the peaks while
serving in few minutes is the one sizing the app.

Gregale records each instance's memory and CPU per minute, and the routes it
served in the same minutes, for 14 days. `--since` reads from 1 minute up to
336 hours (14 days); the default is 24 hours.

## Get a suggestion

```bash
gregale app scale my-api --suggest
```

Gregale suggests a split when one route holds at least 80% of the app's
memory (or CPU) peaks, with at least 3 peaks in the window, while serving in
at most 30% of the app's minutes, and when the app would get smaller without
it. The suggestion names:

- the route and its method;
- the size of the route's app: the route's peak plus 25% headroom, rounded up
  to 64 MB;
- the app's new size: what its other routes need.

No suggestion means no route stands out; the report above shows why.

## Apply the split

```bash
gregale app scale my-api --suggest --apply-split
```

Applying the suggestion:

1. creates the route's app, named after the app and the route, with the app's
   live build, variables, secrets and Postgres and bucket bindings;
2. deploys it at the suggested size;
3. adds a route rule that sends the route's requests, on the app's own
   hostnames, to the route's app;
4. sizes the app down (for a memory split).

Requests for every other route keep going to the app. Follow the split until
its phase is `done`:

```bash
gregale app scale my-api --split-status
```

The phases are `creating`, `deploying`, `rule_live` and `done`. If a step
fails before the route moves, the split rolls back (`rolled_back`): the
route's app is deleted and the app keeps its size. Two cases need a look at
the split's `warning` and `error` fields:

- The route moved but the app could not be sized down: the split ends `done`
  with a `warning`, and the app keeps its old size. Size it with
  `gregale app scale my-api --ram MB`.
- A rollback could not delete the route's app within an hour: the split ends
  `rolled_back` with an `error` naming the app. Delete that app yourself; it
  counts toward your plan's app limit until you do.

If the suggestion changed between reading it and applying it, the split is
refused with `route_split_changed`; read the suggestion again.

## How the route's app behaves

- It answers only through the app's route. Its own hostnames, deployment
  URLs and any custom domain return 404, it cannot get a public TCP or UDP
  port, and other apps cannot call it by service name or service address.
- It is an app in your account: it counts toward your plan's app limit, and
  its running time is billed like any app's.
- Edge rules on the app's hostnames that match the route still apply. Rules
  that would change where the route goes are refused while the split is live
  (`route_split_rule_conflict`).

## Undo a split

```bash
gregale app scale my-api --suggest --undo-split SPLIT_ID
```

Undo gives the app its earlier size, sends the route back to it, and deletes
the route's app and its bindings. Only a `done` split can be undone.

If the app is running, Gregale first replaces its instances with ones at the
earlier size. The route's app keeps serving the route until that is done, so
no request reaches an instance that is too small for it. Follow it with
`--split-status`, which shows the split as `undoing` and then `undone`.

If the instances are not replaced within 15 minutes, the undo stops and the
split's `warning` says why. The route stays on its own app and the app keeps
its earlier size; run the undo again to retry.

## When a split is refused

A split is refused (`route_split_unsupported`) for:

- previews and apps in a project;
- apps with a static egress IP;
- apps with app-wide (`@app`) edge rules, or with an edge rule that already
  routes, rewrites, redirects or rate-limits the route's path;
- apps that other apps allow as a service caller by name;
- apps whose bindings are still being set up, or apps with no live
  deployment.

It is also refused when the route needs more memory than your plan allows for
one app (`plan_limit_ram`), or when the app already has a split in flight
(`route_split_in_flight`).

## From an agent

The Gregale MCP server has the same steps as tools:
`gregale_get_route_resources`, `gregale_list_route_splits` and
`gregale_plan_route_split`. A split is planned for review and applied with
`gregale_apply_operation`, like any other change.
