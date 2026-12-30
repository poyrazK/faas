# Call apps and other sandboxes privately

A sandbox session can call your internal apps, your apps can connect to a
sandbox, and sessions of a group can reach each other. The traffic stays inside Gregale and works in every network
mode, `none` included. Neither side needs a public URL or a token.

## Call an app from a sandbox

Both sides agree first. The app lists the environments that take sandbox
calls, and the session names the apps it calls.

1. Let sandboxes call the app's staging environment:

   ```sh
   gregale app orders --sandbox-callers staging
   ```

   An app takes no sandbox calls until you do this. Use `production` for
   production, a comma for more than one, and `none` to stop.

   The list is for the whole app, so set it without `--environment`.

2. Name the app when you create the session:

   ```sh
   gregale sandbox session create --private-app orders@staging
   ```

   Over HTTP that is `"private": {"apps": [{"app": "orders", "environment":
   "staging"}]}` on `POST /v1/sandboxes`. Leave the environment out for
   production.

3. Call it from the session:

   ```sh
   curl http://orders.staging.internal/recent
   ```

A production app is `http://orders.internal`. Call it over plain HTTP on port
80; port 10081 works too, so a URL copied from another app works. A parked app
wakes for the call. WebSockets and gRPC work when the app has them on.

Hosted agents have [their own setting](agent-run-tools.md#call-your-internal-apps),
`--agent-callers`.

The app sees `X-Faas-Caller-Sandbox` with the session's ID. Gregale sets it and
removes one that anybody else sends, so the app can trust it.

During a traffic split, a session stays on one deployment.

Your API key must be able to read apps (`apps:read`).

## Connect an app to a sandbox

An app can open connections to a server in a sandbox, on any TCP port. Both
sides agree here too.

1. Let the app's production code connect to sandboxes:

   ```sh
   gregale app orders --sandbox-targets production
   ```

2. Name the app when you create the session:

   ```sh
   gregale sandbox session create --private-caller orders
   ```

   Over HTTP that is `"private": {"callers": [{"app": "orders"}]}`. The answer
   has the session's name in `private.host`.

3. Connect from the app:

   ```sh
   curl http://<session id>.sandbox.internal:8080
   psql -h <session id>.sandbox.internal -U postgres
   ```

- A server can listen on `127.0.0.1` or on all addresses.
- A frozen session thaws for a connection. A paused one does not resume: the
  connection fails until you resume it.
- Ports 25, 53, 443, 465, 587, 10080 and 10081 are not available.
- The server sees no caller name. Only the apps you named can connect.

## Use an organization's apps

You can name an app of your organization in either direction if your role can
read it. Sign in with `gregale login` or use the dashboard: other API keys reach
only the apps of your personal account.

Access ends when you leave the organization or lose the role. The next request
or connection is refused.

## Sandboxes of platform tenants

A session you create for a [platform tenant](platform-tenants.md) can call your
apps too. The app allows it with a setting of its own:

```sh
gregale app orders --tenant-sandbox-callers production
```

`--sandbox-callers` does not cover tenants' sessions. Gregale sends the tenant's
ID in `X-Faas-Platform-Tenant-Id`, and a sandbox cannot set or change it. Use it
to return only that tenant's data. The apps must be in the account that has the
tenant.

Snapshots and profiles saved by such a session can be used by that tenant's
sessions and by your own, not by another tenant's.

## Connect sandboxes to each other

Give sessions the same group, and each its own name:

```sh
gregale sandbox session create --private-group eval-7 --private-name db
gregale sandbox session create --private-group eval-7 --private-name worker
```

`worker` now reaches any TCP port of `db` at `db.sandbox.internal`:

```sh
psql -h db.sandbox.internal -U postgres
```

- A server can listen on `127.0.0.1` or on all addresses.
- Sessions of a group can run on different machines.
- A frozen session thaws when a member connects. A paused one does not resume:
  the connection fails until you resume it.
- A name is free again once its session ends.
- A session that can call apps is reachable only from sessions that can call
  apps too, so a group cannot be used to borrow that access.

## Reach your own network

A connector lets sessions use a database or an internal page of your own
network. You run it there. It dials out to Gregale over HTTPS, so you open no
inbound port. Paid plans only.

1. Create a connector and keep the token it prints, which is shown once:

   ```sh
   gregale sandbox connector create office
   ```

2. Run it on a machine that can reach the services, and list them:

   ```sh
   export GREGALE_CONNECTOR_TOKEN=<token>
   gregale sandbox connector run \
     --service orders-db=10.0.3.7:5432 \
     --service wiki=wiki.corp:80
   ```

   It needs no login and runs until you stop it. Use your service manager to
   keep it running.

3. Name the services a session may use:

   ```sh
   gregale sandbox session create --connector office:orders-db
   ```

   Over HTTP that is `"private": {"connectors": [{"connector": "office",
   "services": ["orders-db"]}]}` on `POST /v1/sandboxes`.

4. Connect from the session:

   ```sh
   psql -h orders-db.office.connector.internal -U reader orders
   ```

The connector connects sessions only to the addresses on its own list. A
session never sees those addresses, and nothing Gregale sends can add one. Give
the session its own database user with only the access it needs: code in a
sandbox can use everything the service lets that user do.

- `gregale sandbox connector list` shows which connectors run and what they serve.
- Run a connector in up to 4 places with the same token. Connections spread
  over them, and go to another one when a service cannot be reached from the
  first.
- The connector prints a line for each connection with the session's ID.
- For HTTPS, the certificate must match the name the client checks. Set it in
  the client, for example `curl --connect-to wiki.corp:443:wiki.office.connector.internal:443 https://wiki.corp/`.
- Traffic passes through Gregale's servers. Use TLS to the service to keep it
  unreadable on the way.
- `gregale sandbox connector delete office` stops the token and closes open
  connections within seconds.

Your API key must be able to read apps (`apps:read`). A session created for a
platform tenant cannot use a connector. In a group, a session with a
connector's services is reachable only from sessions that have them too.

## Limits

| Limit | Value |
|---|---|
| Apps a session can name to call | 20 |
| Apps a session can let in | 20 |
| Open connections from one app to sandboxes, on one machine | 512 |
| Open private TCP connections of your apps, to apps and sandboxes, on one machine | Free 16, Hobby 64, Pro 256, Scale 1,024 |
| Sessions in a group | 32 |
| Connectors | Hobby 1, Pro 5, Scale 20 |
| Services a connector lists | 50 |
| Services a session can name | 20 |
| Open connections through one connector | 128 |
| Open connections through all your connectors | 256 |
| Open private connections per session | 48 |
| Open private connections into one session, from one machine | 256 |
| Open private connections per account on one machine | 512 |
| Requests a session sends to apps | 100 a second, after a burst of 200 |

Only TCP is carried. When either side closes its half of a connection, the
whole connection ends.

## When a call fails

| You see | Why |
|---|---|
| The name does not resolve | The session was not created with that app or group. In an app: the app does not list its environment in `--sandbox-targets`, or it started before its machine had private TCP, so deploy it again |
| 403 `sandbox_private_denied` | The app does not list the environment, or the session has no access to it. The answer says which |
| 429 `sandbox_private_denied` | The session sent requests too fast. Wait for the `Retry-After` seconds |
| 503 `sandbox_private_denied` | The app has no deployment in that environment, or is in maintenance; or access could not be checked, so retry |
| A `.connector.internal` connection closes at once | The connector does not run, does not list the service or cannot reach it; its output says which. Or the session was not given the service |
| The connection from an app closes at once | The session is paused or ended, nothing listens on the port, or a [limit](#limits) is reached |
| The connection to a group member closes at once | The group has no running session with that name, nothing listens on the port, or a [limit](#limits) is reached |
