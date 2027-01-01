# Deploy a Flask app

**To deploy a Flask app on Gregale, add `gunicorn` to `requirements.txt`, set
the start command in a `Procfile`, and run `gregale deploy`.** Gregale finds
`flask` in your dependencies, builds the app without a `Dockerfile`, and serves
it over HTTPS. An app with no visitors is parked and wakes on the next
request; ours was running about 130 ms after the request arrived.

```text
# Procfile
web: gunicorn app:app --bind 0.0.0.0:$PORT --workers 2 --threads 4
```

```yaml
# gregale.yaml
access: public
hosting:
  health: /healthz
```

```bash
gregale deploy --name my-api
curl https://my-api.gregale.app/
```

What every framework shares is on [Deploy a web framework](frameworks.md).

## Prepare the app

```python
# app.py
from flask import Flask, jsonify
from werkzeug.middleware.proxy_fix import ProxyFix

app = Flask(__name__)
app.wsgi_app = ProxyFix(app.wsgi_app, x_for=1, x_proto=1, x_host=0)


@app.get("/healthz")
def healthz():
    return jsonify(ok=True)


@app.get("/")
def root():
    return jsonify(message="hello")
```

`ProxyFix` comes with Flask; [HTTPS links and visitor IPs](#https-links-and-visitor-ips)
explains the arguments.

Add Gunicorn to the dependencies, since Gregale starts the app with it:

```text
# requirements.txt
flask
gunicorn
```

Set the start command yourself. `gregale deploy --dry-run` shows the command
Gregale infers from the module that creates `Flask(...)` (here
`gunicorn app:app`), but a source build without a `Procfile` can start
`gunicorn main:app` instead, which fails with
`ModuleNotFoundError: No module named 'main'` unless the app lives in
`main.py`. The `Procfile` line settles it.

In `gunicorn app:app`, the first `app` is the file (`app.py`) and the second
is the variable. For an app factory, call it in quotes:

```text
web: gunicorn "myapp:create_app()" --bind 0.0.0.0:$PORT --workers 2 --threads 4
```

Never deploy `flask run` or `app.run()`; they start Flask's development
server.

## Who can open the app

On Hobby, Pro and Scale a new app is private, and its URL answers `401` until
you open it. `access: public` opens it from the first deploy. If the app is
already deployed without that line, run:

```bash
gregale app update my-api --no-require-authn
```

To keep it private on purpose, use an API key, a password or an IP list; see
[Make an app private](app-access-control.md).

## HTTPS links and visitor IPs

Gregale handles HTTPS and sends the app plain HTTP, with the original scheme
and the visitor's address in headers. Flask ignores those headers until you
add `ProxyFix`. We deployed the same app both ways:

| | Plain Flask | With `ProxyFix` |
| --- | --- | --- |
| `request.is_secure` | `False` | `True` |
| `request.remote_addr` | an internal address | the visitor's address |
| `url_for("page", _external=True)` | `http://…` | `https://…` |
| Redirect from `/about` to `/about/` | to `http://…` | to `https://…` |

The external links matter most: password-reset emails and OAuth callback
URLs built with `url_for` are wrong without it, and OAuth providers reject an
`http://` callback.

```python
app.wsgi_app = ProxyFix(app.wsgi_app, x_for=1, x_proto=1, x_host=0)
```

The numbers are how many proxies set each header. Keep `x_host=0`: the `Host`
header already carries the name the visitor used, and `X-Forwarded-Host` can
come from any client. In our test, `x_host=1` built links with whatever host the
client sent.

Mark the session cookie as HTTPS-only too:

```python
app.config.update(SESSION_COOKIE_SECURE=True, SESSION_COOKIE_SAMESITE="Lax")
```

Leave Flask's `TRUSTED_HOSTS` unset, or answer `/healthz` before Flask sees the
request. Health checks use an internal address as `Host`, and with the setting
on, Flask answers them with 400.

## Configuration and secrets

```bash
gregale deploy --create-only --name my-api
gregale env set --app my-api SECRET_KEY="$(python -c 'import secrets; print(secrets.token_urlsafe(50))')"
```

Values arrive as environment variables:

```python
app.config["SECRET_KEY"] = os.environ["SECRET_KEY"]
```

Set `SECRET_KEY` as a secret rather than generating it at startup. Flask signs
sessions with it, so a random key per process logs people out whenever another
worker answers. See [Secrets](secrets.md).

## Add PostgreSQL

Declare the database and the migration command in `gregale.yaml`:

```yaml
release:
  command: flask --app app db upgrade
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

The next deploy creates the database, waits until it is ready, runs
Flask-Migrate, and only then sends traffic to the new version. If the
migration fails, the previous version keeps serving. `MIGRATION_DATABASE_URL`
can change the schema and reaches only the release command; `DATABASE_URL` can
read and write rows.

With Flask-SQLAlchemy and psycopg 3, read the URL like this:

```python
import os

url = os.environ.get("MIGRATION_DATABASE_URL") or os.environ["DATABASE_URL"]
app.config["SQLALCHEMY_DATABASE_URI"] = url.replace("postgresql://", "postgresql+psycopg://", 1)
app.config["SQLALCHEMY_ENGINE_OPTIONS"] = {
    "pool_size": 5,
    "pool_pre_ping": True,
    "connect_args": {"prepare_threshold": None},
}
```

- SQLAlchemy needs the `postgresql+psycopg://` scheme to use psycopg 3. With
  `psycopg2`, leave the URL as it is and drop `connect_args`.
- `DATABASE_URL` goes through a connection pooler in transaction mode, which
  is why the pool is small and prepared statements are off.
- `pool_pre_ping` replaces a connection that closed while the app was parked.
- Remove `db.create_all()` from startup. The serving credential cannot create
  tables, and the migration already did.

For an app that is already deployed,
`gregale add postgres --app my-api --with-migrations` creates the same two
bindings. Managed PostgreSQL needs the Hobby plan or higher. See
[Managed PostgreSQL](postgres.md#connect-an-app).

## Workers and memory

Gunicorn starts one worker by default, and a default worker answers one
request at a time. `--workers 2 --threads 4` answers eight. Each worker is a
separate process with its own copy of the app, while threads share one, so when
routes mostly wait on a database or an API, add threads first. Gregale sends an
instance up to 80 requests at once before it starts another, so a single
worker with no threads makes visitors queue.

Module-level variables are not shared between workers or instances. Keep
counters, caches and rate limits in PostgreSQL or Redis.
[Gunicorn workers](https://gregale.dev/articles/gunicorn-workers) has the
measurements.

## Static files and uploads

Flask serves `static/` through Gunicorn, so CSS and images work without extra
setup. For a busier site, let Gregale's [response cache](cache.md) answer them
without waking the app.

The filesystem is ephemeral, and each instance has its own. Write temporary
files to `/tmp`, and keep uploads in [object storage](object-storage.md), which
works with `boto3`. SQLite files are lost the same way; use PostgreSQL.

## Scheduled and background work

Threads and in-process schedulers such as APScheduler stop while the app is
parked. Let a [cron](crons.md) call a route instead; the request wakes the
app:

```yaml
# gregale.yaml
triggers:
  - kind: cron
    app: my-api
    schedule: "0 3 * * *"
    path: /jobs/nightly
```

```python
from flask import abort, request


@app.post("/jobs/nightly")
def nightly():
    if request.headers.get("X-Faas-Invocation-Source") != "cron":
        abort(404)
    ...
    return jsonify(ok=True)
```

Gregale removes that header from visitors' requests, so only your cron can
pass the check. The route has 30 seconds to answer.

Send mail through your provider's HTTPS API. Ports 25 and 2525 are closed;
465 and 587 work only for hosts on the app's
[egress allowlist](networking.md).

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
without uploading anything. Check one of your own pages with `curl`, not
`/healthz`, which Gregale can answer at the edge without your app. To deploy on
every push, see [Deploy from GitHub](deploys.md#deploy-from-github).

## Use your own domain

```bash
gregale domain create --app my-api --domain www.example.com
gregale domain verify www.example.com --wait --timeout 10m
```

The first command prints what to add at your DNS provider, and the second
waits until the domain works over HTTPS. Flask needs no change, because links
follow the `Host` header. See [Domains](domains.md).

## What it costs

You pay for memory while an instance runs, and nothing while the app is
parked. Hobby costs $10 a month and includes 200 GB-RAM-hours, about 394 hours
of a 512 MB instance, and one PostgreSQL database with 1 GiB of storage. Usage
past that is $0.05 per GB-RAM-hour, up to your
[spend cap](billing.md#spend-cap). See [Plans and pricing](plans.md).

## Common errors

Start with these two commands:

```bash
gregale app health my-api --errors
gregale logs my-api
```

| What you see | Cause and fix |
| --- | --- |
| `401` on every page | The app is private. Add `access: public` to `gregale.yaml`. |
| `ModuleNotFoundError: No module named 'main'` | No start command. Add the `web:` line to a `Procfile`. |
| `Failed to find attribute 'app' in 'app'` | The variable has another name, or the app is built by a factory: `"myapp:create_app()"`. |
| Links or OAuth callbacks start with `http://` | Add `ProxyFix`. |
| People are logged out at random | `SECRET_KEY` differs between processes. Set it with `gregale env set`. |
| `permission denied for schema public` | `db.create_all()` runs at startup. Use a migration in the release command. |
| `Can't load plugin: sqlalchemy.dialects:postgres` | The URL starts with `postgres://`. SQLAlchemy wants `postgresql://`. |

## Example repository

[gregale-dev/flask-postgres](https://github.com/gregale-dev/flask-postgres)
is a Flask notes app with an app factory, Flask-SQLAlchemy on psycopg 3, and
Flask-Migrate migrations as the release command with their own credential.
Its `gregale.yaml` creates the database, so one command deploys both:

```bash
git clone https://github.com/gregale-dev/flask-postgres
cd flask-postgres
gregale deploy --name my-api
```

On November 29, 2026, it built in under a minute at 512 MB, first migration
included, with a 93 MB app layer. A parked copy was restored from its snapshot
in 83 ms and was running about 130 ms after the request arrived.
