# Deploy a Phoenix app

Gregale builds Node, Python and Go from source, but not Elixir. A Phoenix
app deploys from the `Dockerfile` that `mix phx.gen.release --docker` writes:
it builds a Mix release and copies it onto a slim Debian image. What every
framework shares is on [Deploy a web framework](frameworks.md).

Gregale snapshots the running BEAM after it starts, and a parked app wakes
from that snapshot instead of booting the release again.

## Prepare the app

Generate the release scripts and the `Dockerfile`:

```bash
mix phx.gen.release --docker
```

This adds `rel/overlays/bin/server`, which starts the release with
`PHX_SERVER=true`, and `rel/overlays/bin/migrate`, which runs the
migrations and exits. `config/runtime.exs` already reads `PORT`.

Add a health route that doesn't touch the database:

```elixir
# lib/my_app_web/router.ex
scope "/", MyAppWeb do
  get "/healthz", HealthController, :show
end

# lib/my_app_web/controllers/health_controller.ex
defmodule MyAppWeb.HealthController do
  use MyAppWeb, :controller
  def show(conn, _params), do: json(conn, %{ok: true})
end
```

Exclude it from `force_ssl` in `config/prod.exs`. Gregale's edge
terminates HTTPS, but the health probe reaches the app over plain HTTP
from inside the network. Without the exclusion it gets a redirect, and the
deploy stops with `app_startup_timeout`:

```elixir
config :my_app, MyAppWeb.Endpoint,
  force_ssl: [
    rewrite_on: [:x_forwarded_proto],
    exclude: [paths: ["/healthz"], hosts: ["localhost", "127.0.0.1"]]
  ]
```

```yaml
# gregale.yaml
hosting:
  health: /healthz
```

## Set the secret key base

Phoenix won't start without `SECRET_KEY_BASE`. Create the app without
deploying it, set the secret, then deploy:

```bash
gregale deploy --name my-app --create-only
printf 'SECRET_KEY_BASE=%s\n' "$(openssl rand -base64 48)" \
  | gregale env set --app my-app --from-stdin
gregale deploy --name my-app
```

If the deployment fails:

```bash
gregale app health my-app --errors
gregale logs my-app
```

A warning at boot that Erlang failed to open `libsctp.so.1` is harmless.

## Add PostgreSQL

```yaml
# gregale.yaml
databases:
  - database: my-app-db
    env: DATABASE_URL
    access: read_write
    create:
      postgres_major: 17
  - database: my-app-db
    env: MIGRATION_DATABASE_URL
    access: migration
```

`DATABASE_URL` goes through a connection pooler in transaction mode and
ends in `?sslmode=require`, which Ecto doesn't read. In
`config/runtime.exs`, drop the query, turn on verified TLS, use unnamed
prepared statements, and keep the reconnect backoff short:

```elixir
database_url =
  System.get_env("MIGRATION_DATABASE_URL") || System.get_env("DATABASE_URL") ||
    raise "environment variable DATABASE_URL is missing"

%URI{host: db_host} = uri = URI.parse(database_url)

config :my_app, MyApp.Repo,
  url: URI.to_string(%{uri | query: nil}),
  pool_size: 5,
  prepare: :unnamed,
  backoff_type: :exp,
  backoff_min: 10,
  backoff_max: 2_000,
  ssl: [
    verify: :verify_peer,
    cacerts: :public_key.cacerts_get(),
    server_name_indication: String.to_charlist(db_host),
    customize_hostname_check: [
      match_fun: :public_key.pkix_verify_hostname_match_fun(:https)
    ]
  ]
```

- **`prepare: :unnamed`.** Gregale's pooler handles named prepared
  statements too. Unnamed ones also work behind
  [poolers that can't](pgbouncer-prepared-statements.md).
- **`backoff_min`.** A wake from a snapshot drops every database
  connection. With DBConnection's default 1 s backoff, the first request
  after a wake waited 1.7 to 2.3 s in our test; with 10 ms it answered in
  about 0.5 s.
- **`MIGRATION_DATABASE_URL` first.** Only the release command receives it,
  so migrations get the credential that can change the schema and serving
  instances get the pooled one.

## Run migrations as a release command

```yaml
# gregale.yaml
release:
  command: /app/bin/migrate
```

The release command runs before each new version takes traffic. If it
fails, the previous version keeps serving. Don't migrate from the start
command: the serving credential can't change the schema. See
[Managed PostgreSQL](postgres.md#connect-an-app).

## Things to know

- **Instances don't form a cluster.** Leave `DNS_CLUSTER_QUERY` unset and
  keep shared state in PostgreSQL.
- **Processes stop while the app is parked.** A `GenServer` timer doesn't
  fire when nothing is running. Use a [cron job](crons.md) or a
  [job](jobs.md) for scheduled work.
- **LiveView and channels** need WebSockets turned on
  (`gregale app update my-app --websocket-enabled`), and an open socket
  keeps the app running. [Managed realtime](realtime.md) holds browser
  connections while the app is parked.
- Each build gets 2 vCPU, 2048 MB of memory and 15 minutes; see
  [Builds and framework detection](build.md).

## Example repository

[gregale-dev/phoenix-postgres](https://github.com/gregale-dev/phoenix-postgres)
is a Phoenix 1.8 JSON API with Ecto, the generated release `Dockerfile`,
and every setting on this page. Clone it, or create your own repository
from it as a GitHub template.
