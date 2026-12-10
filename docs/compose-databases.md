# Databases, caches and buckets in a Compose project

Gregale does not run datastore containers such as `postgres`, `redis`,
`mysql` or `mongo` as apps. A `postgres` service becomes a managed database;
for the others, you point your services at a provider you run elsewhere.

## Postgres becomes a managed database

Where [managed PostgreSQL](postgres.md) is available to your account, a
`postgres` service in Compose becomes a managed database in production,
created and bound by the deploy:

```yaml
services:
  db:
    image: postgres:17
  api:
    build: ./api
    environment:
      DATABASE_URL: postgres://app:secret@db:5432/app
```

In a project called `shop`, the database is named `<project>-<service>`
(for example `shop-db`).

- **Which services get it:** each service whose Compose variable points at
  the database gets that variable bound, such as `DATABASE_URL` above. A
  service that only lists the database in `depends_on` gets `DATABASE_URL`.
- **Version:** the database runs the PostgreSQL major of the image
  (`postgres:17` gets 17), or the nearest newer one Gregale offers. An
  untagged image gets the newest.
- **The plan** shows the database and its version under **Managed PostgreSQL
  (provided by this deploy)**.

A variable you already set on the app keeps its value, and later deploys
reuse the same database. Removing the service from Compose never deletes the
database.

In a project owned by an organization, the database belongs to the
organization. The deploy needs a role and key that may create and bind
organization databases (`postgres:manage`); otherwise the plan lists the
service with the reason `permission`.

## Only a reviewed deploy creates the database

`gregale deploy` and the dashboard create the managed database. A GitHub push
does not. When a push adds a `postgres` service, the services that need its
variable and have no value for it are left out of that push, and their GitHub
check says so. Run a reviewed deploy, or set the variable yourself, and the
next push deploys them.

## Redis, MySQL and other datastores

Other datastores, and `postgres` where managed PostgreSQL is not available,
appear in the plan under **Managed (not provisioned)**. The plan lists each
service variable that points at them and will have no value, such as
`api.REDIS_URL`. Point it at a provider you run elsewhere before the first
request:

```sh
gregale env set --app shop-api REDIS_URL=rediss://…
```

A GitHub push does not deploy a service whose variable is still unset, and
its check names the variable.

Plain TCP between your own services, for example a Redis you run as a
service, is off unless your operator has turned it on. See
[private TCP](networking.md#private-tcp-between-services).

## Declare databases and buckets by name

To create or bind resources by name instead, list them in the `gregale.yaml`
at the repository root. Give each entry the service it binds to, and add
`create` for any that do not exist yet:

```yaml
databases:
  - database: chronolake-db
    app: gateway
    create:
      postgres_major: 17
buckets:
  - bucket: segments
    app: store
    create: true
```

The plan lists databases under **Managed PostgreSQL (provided by this
deploy)** and buckets under **Object storage (from gregale.yaml)**. Applying
it creates whatever is missing and binds it after the services exist and
before they build, so the first deployment starts with its credentials. An
entry without `create` binds an existing resource, and a missing one stops
the plan before anything changes. Deploys never delete a database or a
bucket.

- A bound bucket's S3 settings arrive as `GREGALE_S3_<BUCKET>_*`, unless the
  entry sets `prefix`.
- Binding a bucket needs a credential with `storage:manage`; creating a
  database needs `postgres:manage`.
- Organization projects attach buckets with `gregale add bucket` for now; a
  project deploy refuses `buckets:` there.

See [connect an app](postgres.md#connect-an-app) for the database fields.

## Connect from your machine

```sh
gregale postgres connect shop-db
```

opens `psql` on your machine through a bound service. To reach anything else
on a service's network:

```sh
gregale app port-forward shop-api 5433:<host>:<port>
```

## Related

- [Run migrations and order service releases in Compose](compose-migrations.md)
- [Managed PostgreSQL](postgres.md)
- [Object storage](object-storage.md)
- [Deploy a multi-service app](multi-service-apps.md#what-becomes-a-service)
