# Deploy a FastAPI app

**To deploy a FastAPI app on Gregale, list `fastapi` and `uvicorn` in
`requirements.txt` and run `gregale deploy`.** Gregale finds `fastapi` in your
dependencies, builds the app without a `Dockerfile`, starts it with Uvicorn on
the port it assigns, and serves it over HTTPS. A small API was live 31 seconds
after the command. An API with no traffic is parked and wakes on the next
request.

Put the start command, the health path and public access in `gregale.yaml`:

```yaml
access: public
hosting:
  start: uvicorn main:app --host 0.0.0.0 --port $PORT --forwarded-allow-ips '*'
  health: /healthz
```

```bash
gregale deploy --name my-api
curl https://my-api.gregale.app/
```

What every framework shares is on [Deploy a web framework](frameworks.md). To
check an existing repository and verify its exact release through MCP, follow
the [FastAPI agent quickstart](agents.md#agent-quickstart-for-an-existing-fastapi-repo).

## Prepare the app

```python
# main.py
from fastapi import FastAPI

app = FastAPI()


@app.get("/healthz")
def healthz():
    return {"ok": True}


@app.get("/")
def root():
    return {"message": "hello"}
```

List the server with the app's dependencies, since Gregale starts it with
`uvicorn`:

```text
# requirements.txt
fastapi
uvicorn
```

`pyproject.toml`, `Pipfile` and `setup.py` work too; the lockfile picks the
package manager (`uv.lock`, `poetry.lock`, `Pipfile.lock`, else pip).

Without a start command, Gregale looks for the module that creates `FastAPI()`
and infers `uvicorn main:app --host 0.0.0.0 --port $PORT`. If it cannot find
one it falls back to `app:app` and warns. For an app in a package, write the
import path yourself, such as `app.main:app`.

Keep `--host 0.0.0.0` and `--port $PORT`: Uvicorn's defaults
(`127.0.0.1:8000`) are unreachable. Start the server directly rather than
through `uv run` or `poetry run`; the package manager is not part of the
running app. Leave out `--reload`, which is for development.

Keep the health route free of database calls, so a slow database does not make
Gregale replace a healthy instance.

## Who can call the API

On Hobby, Pro and Scale a new app is private, and its URL answers `401` until
you open it. `access: public` opens it from the first deploy. If the API is
already deployed without that line, run:

```bash
gregale app update my-api --no-require-authn
```

`401` from a private app comes from Gregale, before your code runs. For your
own API keys or JWTs, set `access: public` and check them in a FastAPI
dependency. A private Gregale app takes the `Authorization` header for its
own key and does not pass it on.

`/docs` and `/openapi.json` are public along with the rest. To hide them in
production, create the app with `FastAPI(docs_url=None, redoc_url=None,
openapi_url=None)`.

## HTTPS links and visitor IPs

Gregale handles HTTPS and sends the app plain HTTP, with the original scheme
and the visitor's address in headers. Uvicorn ignores those headers unless
they come from an address it trusts, and by default that is only the local
machine. We deployed the same app with and without the flag:

| | Default | With `--forwarded-allow-ips '*'` |
| --- | --- | --- |
| `request.url.scheme` | `http` | `https` |
| `request.client.host` | an internal address | the visitor's address |
| `GET /items` when the route is `/items/` | redirects to `http://…/items/` | redirects to `https://…/items/` |

The last row is the one people notice: a browser on an HTTPS page refuses the
`http://` redirect as mixed content, and the call fails.

`'*'` is safe here because visitors have no other way in: every request passes
Gregale's proxy, which replaces any `X-Forwarded-For` a visitor sends.
Behind Gunicorn, set the same value in the `FORWARDED_ALLOW_IPS` environment
variable.

If a browser app on another domain calls the API, add FastAPI's
`CORSMiddleware` with that domain in `allow_origins`.

## Configuration and secrets

```bash
gregale env set --app my-api API_KEY="$API_KEY"
```

Values arrive as environment variables (`os.environ["API_KEY"]`), which
`pydantic-settings` reads too. The app must exist first: run
`gregale deploy --create-only --name my-api` if you want to set them before
the first deploy. See [Secrets](secrets.md).

## Add PostgreSQL

Declare the database and the migration command in the same `gregale.yaml`:

```yaml
release:
  command: alembic upgrade head
databases:
  - database: my-api-db
    env: DATABASE_URL
    access: read_write
    create:
      postgres_major: 17
  - database: my-api-db
    env: MIGRATION_DATABASE_URL
    access: migration
```

The next deploy creates the database, waits until it is ready, runs the
migration, and only then sends traffic to the new version. A failed migration
leaves the previous version serving. `MIGRATION_DATABASE_URL` can change the
schema and reaches only the release command; the API's own `DATABASE_URL` can
read and write rows.

Point Alembic at the migration credential in `alembic/env.py`:

```python
import os

url = os.environ["MIGRATION_DATABASE_URL"].replace("postgresql://", "postgresql+psycopg://", 1)
config.set_main_option("sqlalchemy.url", url.replace("%", "%%"))
```

`DATABASE_URL` goes through a connection pooler in transaction mode. Keep the
app's pool small, turn prepared statements off, and open the pool without
waiting, so the app starts and wakes even when the database is still waking:

```python
import os
from contextlib import asynccontextmanager

from fastapi import FastAPI
from psycopg_pool import AsyncConnectionPool

pool = AsyncConnectionPool(
    os.environ["DATABASE_URL"],
    min_size=0,
    max_size=5,
    open=False,
    kwargs={"prepare_threshold": None},
)


@asynccontextmanager
async def lifespan(app: FastAPI):
    await pool.open(wait=False)
    yield
    await pool.close()


app = FastAPI(lifespan=lifespan)
```

Install it with `psycopg[binary]` and `psycopg-pool`. With SQLAlchemy, use a
`postgresql+psycopg://` URL and pass
`connect_args={"prepare_threshold": None}` to the engine.

For an app that is already deployed,
`gregale add postgres --app my-api --with-migrations` creates the same two
bindings. Managed PostgreSQL needs the Hobby plan or higher. See
[Managed PostgreSQL](postgres.md#connect-an-app), and
[fix "too many connections"](https://gregale.dev/articles/fix-fastapi-postgres-too-many-connections)
for sizing pools across instances.

## Workers and memory

One Uvicorn process handles many requests at once as long as the slow parts
are `await`ed. A blocking call inside an `async def` route (`requests`,
`time.sleep`, a synchronous database driver) stops every other request on that
process; use `def` for those routes, and FastAPI runs them in threads.

Start with one process. Gregale sends an instance up to 80 requests at once,
then starts another instance, up to your plan's limit. Add a second process
when one is busy computing, and check memory first, because each has its own
copy of the app:

```yaml
hosting:
  start: uvicorn main:app --host 0.0.0.0 --port $PORT --workers 2 --forwarded-allow-ips '*'
```

`--workers` replaces the older Gunicorn setup: Uvicorn now marks
`-k uvicorn.workers.UvicornWorker` as deprecated.

## Background and scheduled work

`BackgroundTasks` run in the same process after the response is sent. They
suit short work you can afford to lose, such as a notification: a crash or a
redeploy drops a task that has not finished. For work that must finish, see
[FastAPI background jobs with PostgreSQL](https://gregale.dev/articles/fastapi-background-jobs-postgres).

Schedulers inside the app, such as APScheduler, stop while it is parked. Let a
[cron](crons.md) call a route instead; the request wakes the app:

```yaml
triggers:
  - kind: cron
    app: my-api
    schedule: "0 3 * * *"
    path: /jobs/nightly
```

```python
from fastapi import Header, HTTPException


@app.post("/jobs/nightly")
def nightly(x_faas_invocation_source: str | None = Header(default=None)):
    if x_faas_invocation_source != "cron":
        raise HTTPException(status_code=404)
    ...
    return {"ok": True}
```

Gregale removes that header from visitors' requests, so only your cron can
pass the check. The route has 30 seconds to answer.

Model output and other incremental responses work without extra settings:
[deploy a FastAPI SSE endpoint and check for buffering at the public URL](https://gregale.dev/articles/deploy-fastapi-sse-streaming).

## Files

The filesystem is ephemeral, and each instance has its own. Write temporary
files to `/tmp`, and keep uploads in [object storage](object-storage.md),
which works with `boto3`.

## Choose the Python version

With no declaration the app builds on Python 3.13. `3.12` in
`.python-version` or `runtime.txt` selects Python 3.12. See
[Runtime versions](frameworks.md#runtime-versions) for other versions.

## Deploy and check

```bash
gregale deploy --dry-run
gregale deploy --name my-api
curl -i https://my-api.gregale.app/
```

`--dry-run` shows the detected framework, start command and health path
without uploading anything. Check one of your own routes with `curl`, not
`/healthz`, which Gregale can answer at the edge without your app.

## Deploy on every push from GitHub

Bind the app to its GitHub repository and every push to the repository's
default branch builds and deploys it; each pull request into that branch gets
its own preview:

```bash
gregale github connect                          # once per account: install the Gregale GitHub App
gregale github link my-api --repo acme/my-api   # production branch: the repository's default
git push                                        # builds and deploys my-api
```

See [Deploy from GitHub](deploys.md#deploy-from-github) for other branches,
previews and deploying from GitHub Actions instead.

## Use your own domain

```bash
gregale domain create --app my-api --domain api.example.com
gregale domain verify api.example.com --wait --timeout 10m
```

The first command prints what to add at your DNS provider, and the second
waits until the domain works over HTTPS. If you use Starlette's
`TrustedHostMiddleware`, add the new name to `allowed_hosts`, and answer
`/healthz` before that middleware runs: health checks use an internal address
as `Host`. See [Domains](domains.md).

## What it costs

You pay for memory while an instance runs, and nothing while the API is
parked. Hobby costs $10 a month and includes 200 GB-RAM-hours, about 394 hours
of a 512 MB instance or 776 hours at 256 MB, and one PostgreSQL database with
1 GiB of storage. Usage past that is $0.05 per GB-RAM-hour, up to your
[spend cap](billing.md#spend-cap). See [Plans and pricing](plans.md).

## Common errors

Start with these two commands:

```bash
gregale app health my-api --errors
gregale logs my-api
```

| What you see | Cause and fix |
| --- | --- |
| `401` on every route | The app is private. Add `access: public` to `gregale.yaml`. |
| "No process listening on $PORT" (app_not_listening) | Uvicorn is on its default host or port. Pass `--host 0.0.0.0 --port $PORT`. |
| `Error loading ASGI app. Could not import module "main"` | The start command names the wrong module. Use the path from the project root, such as `app.main:app`. |
| Redirects to `http://`, or mixed content in the browser | Add `--forwarded-allow-ips '*'`. |
| `prepared statement "_pg3_0" already exists` | Set `prepare_threshold=None`. |
| `permission denied for schema public` | The app is creating tables at startup. Move `create_all()` to a migration that the release command runs. |

## Example repositories

[gregale-dev/fastapi-postgres](https://github.com/gregale-dev/fastapi-postgres)
is a small notes API with an async psycopg pool set up for the connection
pooler, a migration run as the release command, and tests. One command
deploys it with its database:

```bash
git clone https://github.com/gregale-dev/fastapi-postgres
cd fastapi-postgres
gregale deploy --name my-api
```

In our test on December 15, 2026, that took about 70 seconds, first migration
included. A parked copy was restored from its snapshot in 55 ms and was running
91 ms after the request arrived. The first query then opened a new database
connection, so its answer started after 0.51 seconds.

[gregale-dev/fastapi-postgres-jobs](https://github.com/gregale-dev/fastapi-postgres-jobs)
is a complete FastAPI app with a durable job queue in PostgreSQL, with no
Redis and no always-on worker. Its `gregale.yaml` creates the database and
runs the migration as the release command. Clone it, or create your own
repository from it as a GitHub template.

To serve a React frontend and FastAPI behind the same hostname, see
[Deploy React and FastAPI on one domain](https://gregale.dev/articles/deploy-react-fastapi-same-domain).
