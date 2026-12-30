# Deploy a Django app

**To deploy a Django project on Gregale, add Gunicorn, WhiteNoise and
psycopg to `requirements.txt`, read the settings from environment variables,
and run `gregale deploy`.** Gregale finds `django` in your dependencies (or a
`manage.py`), builds the project without a `Dockerfile`, runs your migrations,
and serves the site over HTTPS. A site nobody visits is parked and wakes on the
next request; ours was running 115 ms after the request arrived.

This `gregale.yaml` holds the whole setup, database included:

```yaml
access: public
hosting:
  health: /healthz
release:
  command: python manage.py migrate --noinput
databases:
  - database: my-site-db
    env: DATABASE_URL
    access: read_write
    create:
      postgres_major: 17
  - database: my-site-db
    env: MIGRATION_DATABASE_URL
    access: migration
```

With the settings on this page in place, these commands put the site online:

```bash
gregale deploy --create-only --name my-site
gregale env set --app my-site DJANGO_SECRET_KEY="$(python -c 'import secrets; print(secrets.token_urlsafe(50))')" DJANGO_ALLOWED_HOSTS=my-site.gregale.app
gregale deploy --name my-site
```

To start from working code, clone the [example repository](#example-repository).
What every framework shares is on [Deploy a web framework](frameworks.md).

## Prepare the project

Add the production server and the packages this page uses:

```text
# requirements.txt
django
gunicorn
whitenoise
dj-database-url
psycopg[binary]
tzdata
```

Gregale's Python runtime has no system time zone database. Django needs one
to show dates with `USE_TZ = True`, the default, so include `tzdata`;
without it, a page that renders a date fails with
`ZoneInfoNotFoundError: 'No time zone found with key UTC'`.

Set the start command in a `Procfile`:

```text
# Procfile
web: python manage.py collectstatic --noinput && exec gunicorn mysite.wsgi:application --bind 0.0.0.0:$PORT --workers 2 --threads 4
```

`exec` replaces the shell with Gunicorn, so Gunicorn gets the stop signal
itself and can finish open requests when an instance is replaced.

Without a start command, Gregale finds the project's `wsgi.py` and infers
`gunicorn mysite.wsgi:application --bind 0.0.0.0:$PORT`. If it cannot find one
it falls back to `app.wsgi` and warns.

Never deploy `manage.py runserver`; it is a development server.

## Settings

Read configuration from the environment in `settings.py`:

```python
import os

import dj_database_url

SECRET_KEY = os.environ["DJANGO_SECRET_KEY"]
DEBUG = os.environ.get("DJANGO_DEBUG") == "1"
ALLOWED_HOSTS = os.environ.get("DJANGO_ALLOWED_HOSTS", "").split(",")

# Release commands receive MIGRATION_DATABASE_URL; serving instances do not.
DATABASES = {
    "default": dj_database_url.parse(
        os.environ.get("MIGRATION_DATABASE_URL") or os.environ["DATABASE_URL"],
        conn_max_age=0,
    )
}
DATABASES["default"]["DISABLE_SERVER_SIDE_CURSORS"] = True
```

- `DJANGO_ALLOWED_HOSTS` lists the app's host names: its default host
  `<app>.gregale.app` and any [custom domain](#use-your-own-domain). Set it
  before the first deploy. Every deploy ends with a request to the default
  host, and Django answers `400 Bad Request` to a host it does not allow,
  which fails the deploy. Health checks do not use these names; see
  [Health check](#health-check).
- `DATABASE_URL` goes through a connection pooler in transaction mode.
  `DISABLE_SERVER_SIDE_CURSORS` and `conn_max_age=0` are the settings Django
  needs behind one.

The app must exist before `gregale env set`, which is why the commands above
start with `gregale deploy --create-only`. You can also hand the values to the
first deploy in a `KEY=VALUE` file with `--secrets-file PATH`; keep that file
out of the repository.

## Who can open the site

On Hobby, Pro and Scale a new app is private, and its URL answers `401` until
you open it. `access: public` in `gregale.yaml` opens it from the first
deploy. If the site is already deployed without that line, run:

```bash
gregale app update my-site --no-require-authn
```

To keep a staging site private, leave the line out or
[ask for a password](app-access-control.md#password-protect-an-app).

## Database and migrations

The `databases:` block creates a PostgreSQL database on the first deploy,
waits until it is ready, and binds it twice:

- `DATABASE_URL` goes to the serving app. It can read and write rows but not
  change the schema.
- `MIGRATION_DATABASE_URL` goes to the release command only. It can change
  the schema.

`python manage.py migrate` then runs before each new version takes traffic.
If it fails, the previous version keeps serving. Because the old version is
still running while the migration applies, add columns in one deploy and
remove old ones in a later deploy. See
[Safe releases](releases.md#releases-that-change-the-database).

For an app that is already deployed, one command creates both bindings:

```bash
gregale add postgres --app my-site --with-migrations
```

Managed PostgreSQL needs the Hobby plan or higher. Moving existing data?
[Migrate a Django app from SQLite to PostgreSQL](https://gregale.dev/docs/migrate-django-sqlite-to-postgres)
keeps its public IDs. More on the credentials is in
[Managed PostgreSQL](postgres.md#connect-an-app).

## Create an admin user

`createsuperuser` normally asks questions. Django can take the answers from
flags and an environment variable instead, so it runs as a one-off command
against the live app:

```bash
gregale env set --app my-site DJANGO_SUPERUSER_PASSWORD="$ADMIN_PASSWORD"
gregale app exec my-site -- python manage.py createsuperuser --noinput --username admin --email admin@example.com
gregale env unset DJANGO_SUPERUSER_PASSWORD --app my-site
```

The command runs in a separate copy of the app with the same settings and
database, and took 2.6 seconds in our test. One-off commands are in preview;
`gregale feature list` shows whether your account has them. Any other
management command runs the same way.

## Static files

The build does not run `collectstatic`, and the app's own directory is
read-only while it runs, so a `STATIC_ROOT` inside the project fails with a
permission error. Collect into a writable directory when the app starts, as
the `Procfile` above does, and serve the files from the app with
[WhiteNoise](https://whitenoise.readthedocs.io/):

```python
STATIC_ROOT = os.environ.get("STATIC_ROOT", "/tmp/staticfiles")
```

Put WhiteNoise's middleware right after `SecurityMiddleware`, as in the
[next section](#health-check). The admin's own styles are static files too, so
an admin page with no styling means this step is missing.

The filesystem is ephemeral and there is no shared disk: user uploads belong
in [object storage](object-storage.md), not `MEDIA_ROOT`. The bucket speaks
the S3 API, so `django-storages` works with it.

## Health check

Gregale checks the health path from inside the instance, when a new
version starts and while it runs. The check's `Host` header is the
instance's internal address, not `<app>.gregale.app`, and Django answers a
host missing from `ALLOWED_HOSTS` with `400 Bad Request` before any view
runs. If the health path is a view in `urls.py`, every check fails and the
deploy fails with `app_startup_timeout`. Answer the health path in a
middleware that runs before Django checks the host:

```python
# mysite/health.py
from django.http import HttpResponse


class HealthCheckMiddleware:
    def __init__(self, get_response):
        self.get_response = get_response

    def __call__(self, request):
        if request.path == "/healthz":
            return HttpResponse("ok")
        return self.get_response(request)
```

Put it first in `MIDDLEWARE`, above `SecurityMiddleware`:

```python
MIDDLEWARE = [
    "mysite.health.HealthCheckMiddleware",
    "django.middleware.security.SecurityMiddleware",
    "whitenoise.middleware.WhiteNoiseMiddleware",
    # ... the rest of the project's middleware
]
```

Gregale finds the `/healthz` comparison in the source and uses it as the
health path. Do not add the internal address to `ALLOWED_HOSTS`: it is not
stable. Without a health path Gregale only waits for the port to accept
connections.

## HTTPS

Gregale terminates TLS and passes requests to the app with
`X-Forwarded-Proto: https`. Tell Django to trust that header, and mark the
cookies as HTTPS-only:

```python
SECURE_PROXY_SSL_HEADER = ("HTTP_X_FORWARDED_PROTO", "https")
SECURE_SSL_REDIRECT = True
SESSION_COOKIE_SECURE = True
CSRF_COOKIE_SECURE = True
```

Without the first line Django believes every request is plain HTTP. With
`SECURE_SSL_REDIRECT` on, that redirects forever; with it off, forms fail with
`Origin checking failed`, because the browser sends an `https://` origin.

Health checks call the app over plain HTTP. The health middleware answers
them before `SecurityMiddleware` can redirect, so nothing needs exempting.

`REMOTE_ADDR` is Gregale's internal address. The visitor's address is in
`X-Forwarded-For`, a single value that Gregale sets itself:

```python
client_ip = request.META.get("HTTP_X_FORWARDED_FOR") or request.META["REMOTE_ADDR"]
```

Check the result with `python manage.py check --deploy`. With these settings
it only suggested HSTS, which is worth turning on once your own domain works
over HTTPS.

## Workers and memory

`--workers 2 --threads 4` answers eight requests at a time. Each worker is a
separate process with its own copy of the project, and threads share one. In
512 MB, two workers fit most Django projects; add threads before workers when
views mostly wait on the database. Gregale sends an instance up to 80 requests
at once before it starts another, so a single worker with no threads makes
visitors queue. [Gunicorn workers](https://gregale.dev/articles/gunicorn-workers)
shows how to measure the right number.

Raise the memory with `gregale app update my-site --ram 1024` on Pro or
Scale.

## Scheduled and background work

Threads and timers inside the app stop while it is parked. For scheduled
work, add a view and let a [cron](crons.md) call it; the request wakes the
app:

```yaml
# gregale.yaml
triggers:
  - kind: cron
    app: my-site
    schedule: "0 3 * * *"
    path: /jobs/clear-sessions
```

A cron calls the app from inside, like a health check: the `Host` is an
internal address and there is no `X-Forwarded-Proto`. Without a fix, Django
refuses it with `Invalid HTTP_HOST header` and the run fails with a 400.
Visitors cannot send `X-Faas-*` headers, so a small middleware can tell the
cron apart and give it the right host:

```python
# mysite/health.py, below HealthCheckMiddleware
from django.conf import settings


class CronHostMiddleware:
    def __init__(self, get_response):
        self.get_response = get_response

    def __call__(self, request):
        if request.headers.get("X-Faas-Invocation-Source") == "cron":
            request.META["HTTP_HOST"] = settings.ALLOWED_HOSTS[0]
            request.META["HTTP_X_FORWARDED_PROTO"] = "https"
        return self.get_response(request)
```

Put it second in `MIDDLEWARE`, before `SecurityMiddleware`. The request has no
CSRF token, so exempt the view, and let only the cron in:

```python
@csrf_exempt
def clear_sessions(request):
    if request.headers.get("X-Faas-Invocation-Source") != "cron":
        return HttpResponse(status=404)
    call_command("clearsessions")
    return HttpResponse("ok")
```

The view has 30 seconds to answer. We ran the same cron with and without the
middleware: with it the run succeeded, and without it Django answered 400.

Send mail through your provider's HTTPS API, for example with
`django-anymail`. Ports 25 and 2525 are closed; 465 and 587 work only for
hosts on the app's [egress allowlist](networking.md).

## Choose the Python version

With no declaration the project builds on Python 3.13. `3.12` in
`.python-version` or `runtime.txt` selects Python 3.12. See
[Runtime versions](frameworks.md#runtime-versions) for other versions.

## Deploy and check

```bash
gregale deploy --dry-run
gregale deploy --name my-site
curl -I https://my-site.gregale.app/
```

`--dry-run` shows the detected framework, start command and health path
without uploading anything. Check a page of your own with `curl`, not
`/healthz`, which Gregale can answer at the edge without Django. To deploy on
every push, see [Deploy from GitHub](deploys.md#deploy-from-github).

## Use your own domain

Add the name to `DJANGO_ALLOWED_HOSTS` first, then attach it:

```bash
gregale env set --app my-site DJANGO_ALLOWED_HOSTS="my-site.gregale.app,www.example.com"
gregale domain create --app my-site --domain www.example.com
gregale domain verify www.example.com --wait --timeout 10m
```

The second command prints what to add at your DNS provider, and the third
waits until the domain works over HTTPS. See [Domains](domains.md).

## What it costs

You pay for memory while an instance runs, and nothing while the site is
parked. Hobby costs $10 a month and includes 200 GB-RAM-hours, about 394 hours
of a 512 MB instance, and one PostgreSQL database with 1 GiB of storage. Usage
past that is $0.05 per GB-RAM-hour, up to your
[spend cap](billing.md#spend-cap). A site busy for three hours a day uses about
46 GB-RAM-hours. See [Plans and pricing](plans.md).

## Common errors

Start with these two commands:

```bash
gregale app health my-site --errors
gregale logs my-site
```

| What you see | Cause and fix |
| --- | --- |
| `401` on every page | The app is private. Add `access: public` to `gregale.yaml`. |
| `DisallowedHost` naming `<app>.gregale.app` or your domain | The host is missing from `DJANGO_ALLOWED_HOSTS`. |
| `DisallowedHost` naming an IP address | A health check or a cron reached Django's host check. Put the [health middleware](#health-check) first, and add the [cron middleware](#scheduled-and-background-work). |
| `403` with `Origin checking failed` on a form | `SECURE_PROXY_SSL_HEADER` is missing. |
| `ERR_TOO_MANY_REDIRECTS` | `SECURE_SSL_REDIRECT` is on without `SECURE_PROXY_SSL_HEADER`. |
| `PermissionError` from `collectstatic` | `STATIC_ROOT` is inside the project. Use `/tmp/staticfiles`. |
| `permission denied for schema public` | A migration ran with `DATABASE_URL`. Run it as the release command and read `MIGRATION_DATABASE_URL`. |
| `ZoneInfoNotFoundError` | Add `tzdata` to `requirements.txt`. |

## Example repository

[gregale-dev/django-postgres](https://github.com/gregale-dev/django-postgres)
is a Django 6.1 notes app on this page's setup: the health middleware,
WhiteNoise, `collectstatic` into `/tmp` at start, and migrations as the
release command with their own credential. Its `gregale.yaml` creates the
database, so after the two settings, one command deploys both:

```bash
git clone https://github.com/gregale-dev/django-postgres
cd django-postgres
gregale deploy --create-only --name my-site
gregale env set --app my-site DJANGO_SECRET_KEY="$(python -c 'import secrets; print(secrets.token_urlsafe(50))')" DJANGO_ALLOWED_HOSTS=my-site.gregale.app
gregale deploy --name my-site
```

In our test on December 25, 2026, a deploy took 94 seconds with the database
already there, and the app layer was 87 MB. A parked copy was restored from its
snapshot in 61 ms and was running 115 ms after the request arrived.
