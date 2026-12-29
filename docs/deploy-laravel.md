# Deploy a Laravel app

**To deploy a Laravel app on Gregale, add a `Dockerfile` and a `Caddyfile`
that run it on FrankenPHP, set `APP_KEY` as a secret, and run
`gregale deploy`.** Gregale builds the image, runs `php artisan migrate`
against a PostgreSQL database it creates for you, and serves the app over
HTTPS. An idle app is parked and wakes on the next request; ours was running
102 ms after the request arrived.

This `gregale.yaml` holds the platform side of the setup:

```yaml
access: public
hosting:
  health: /up
release:
  command: php artisan migrate --force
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

With the files on this page in place, these commands put the app online:

```bash
gregale deploy --create-only --name my-app
gregale env set --app my-app APP_KEY="base64:$(openssl rand -base64 32)" APP_URL=https://my-app.gregale.app
gregale deploy --name my-app
```

Gregale builds Node, Python and Go from source, but not PHP, which is why
Laravel needs the `Dockerfile`. [FrankenPHP](https://frankenphp.dev) is a PHP
application server built on Caddy, so one process serves both PHP and the
files in `public/`, with no separate nginx or PHP-FPM. Symfony and other PHP
frameworks deploy the same way. What every framework shares is on
[Deploy a web framework](frameworks.md).

## Caddyfile and Dockerfile

Add a `Caddyfile` at the project root. Gregale sets `PORT`; 8080 is the
fallback for local runs:

```text
{
	frankenphp
	admin off
	auto_https off
}

:{$PORT:8080} {
	root * /app/public
	encode zstd gzip
	php_server
}
```

`auto_https off` is right here: Gregale terminates TLS at its edge and
forwards plain HTTP to the app.

Then a `Dockerfile`:

```dockerfile
FROM node:24-alpine AS assets
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
RUN npm run build

FROM dunglas/frankenphp:1-php8.5-alpine

RUN install-php-extensions pdo_pgsql opcache zip
COPY --from=composer:2 /usr/bin/composer /usr/bin/composer

# Run as an unprivileged user that owns Caddy's state and Laravel's writable
# directories. Gregale runs Dockerfile apps as uid 1000 when USER is unset.
RUN adduser -D -u 1000 app \
    && mkdir -p /app \
    && chown -R app:app /app /data/caddy /config/caddy
USER app

WORKDIR /app
COPY --chown=app:app composer.json composer.lock ./
RUN composer install --no-dev --no-scripts --no-autoloader --prefer-dist --no-interaction

COPY --chown=app:app . .
COPY --from=assets --chown=app:app /app/public/build public/build
RUN composer dump-autoload --optimize --no-dev \
    && php artisan package:discover \
    && php artisan view:cache \
    && php artisan event:cache

ENV APP_ENV=production \
    APP_DEBUG=false \
    DB_CONNECTION=pgsql \
    LOG_CHANNEL=stderr

# The base image checks Caddy's admin API, which the Caddyfile turns off.
# Gregale checks /up instead (hosting.health in gregale.yaml).
HEALTHCHECK NONE
EXPOSE 8080
CMD ["frankenphp", "run", "--config", "/app/Caddyfile"]
```

- **The `assets` stage** builds your CSS and JavaScript with Vite. Without it,
  a page that uses `@vite` fails with `Vite manifest not found`. An API with no
  front end can drop the stage and the `COPY --from=assets` line.
- **Alpine keeps it small.** This image unpacks to about 290 MB, which
  fits the Hobby plan's app filesystem. The Debian-based
  `dunglas/frankenphp:1-php8.5` image works the same way but unpacks to
  about 670 MB, which needs the Pro plan or higher; see
  [Plans and pricing](plans.md).
- **The user.** Gregale runs an app built from a `Dockerfile` as uid 1000
  when the image sets no `USER`. Laravel writes to `storage/` and
  `bootstrap/cache/`, and Caddy to `/data/caddy` and `/config/caddy`, so the
  image creates that user and gives it those directories. Without this, pages
  fail with `touch(): Utime failed: Operation not permitted` and Caddy logs
  `permission denied`.
- **`HEALTHCHECK NONE`.** The FrankenPHP image declares a health check
  against Caddy's admin API, which the Caddyfile turns off. Gregale waits for
  an image's `HEALTHCHECK` before serving, so without this line the
  deployment fails with `app_startup_timeout`.
- **`zip`.** Composer needs the `zip` extension (or `unzip`) to install
  packages from their archives.
- Commit `composer.lock` and `package-lock.json`. If you develop on a newer PHP
  than the image runs, set `config.platform.php` in `composer.json` (for
  example `"8.4.0"`) so the lock file only picks packages the image can run.
- Add a `.dockerignore` with `vendor/`, `node_modules/`, `.env` and
  `storage/logs/*`, so local files don't end up in the image.
- Don't run `php artisan config:cache` in the Dockerfile: it would bake in
  the build's environment, and Gregale passes configuration and secrets
  when the app starts.
- Each build gets 2 vCPU, 2048 MB of memory and 15 minutes; see
  [Builds and framework detection](build.md).

Laravel 11 and later answer `/up` without touching the database, so it is the
right health path. `LOG_CHANNEL=stderr` sends the logs where `gregale logs`
shows them.

## Set APP_KEY

Laravel encrypts cookies and sessions with `APP_KEY`, so the app needs one
before it serves pages. The commands at the top reserve the app, then set the
key as a secret:

```bash
gregale env set --app my-app APP_KEY="base64:$(openssl rand -base64 32)"
```

Never commit the key or put it in the `Dockerfile`, and keep the same one for
the life of the app: a new key logs everyone out and makes encrypted columns
unreadable. Moving an existing app? Bring its current key. See
[Secrets](secrets.md).

## Who can open the app

On Hobby, Pro and Scale a new app is private, and its URL answers `401` until
you open it. `access: public` opens it from the first deploy. If the app is
already deployed without that line, run:

```bash
gregale app update my-app --no-require-authn
```

To keep a staging site private, leave the line out or
[ask for a password](app-access-control.md#password-protect-an-app).

## HTTPS links and visitor IPs

Gregale handles HTTPS and sends the app plain HTTP, with the original scheme
and the visitor's address in headers. Laravel ignores those headers until you
trust the proxy. We deployed the same app both ways:

| | Default | With `trustProxies` |
| --- | --- | --- |
| `url('/login')` | `http://…` | `https://…` |
| `$request->ip()` | an internal address | the visitor's address |

With the default, browsers block the CSS from `asset()` as mixed content,
signed URLs fail their check, and rate limits by IP count all visitors as
one. Trust the two headers that matter in `bootstrap/app.php`:

```php
use Illuminate\Http\Request;

->withMiddleware(function (Middleware $middleware): void {
    $middleware->trustProxies(
        at: '*',
        headers: Request::HEADER_X_FORWARDED_FOR | Request::HEADER_X_FORWARDED_PROTO,
    );
})
```

`at: '*'` is safe because every request passes Gregale's proxy, which replaces
any `X-Forwarded-For` a visitor sends. Name the two headers instead of taking
the default list: that list includes `X-Forwarded-Host`, which any client can
send, and `Host` is already right.

Set `SESSION_SECURE_COOKIE=true` so the session cookie only travels over
HTTPS. `APP_URL` is used for links built outside a request, such as in queued
mail.

## Add PostgreSQL

The `databases:` block creates the database on the first deploy, waits until
it is ready, and binds it twice: `DATABASE_URL` for the serving app, and
`MIGRATION_DATABASE_URL`, which can change the schema, for the release command
only. Laravel reads a database URL from the connection's `url` key; point the
`pgsql` connection in `config/database.php` at them:

```php
'pgsql' => [
    'driver' => 'pgsql',
    'url' => env('MIGRATION_DATABASE_URL', env('DATABASE_URL', env('DB_URL'))),
    // ...the rest of the defaults
],
```

`DB_CONNECTION=pgsql` (set in the Dockerfile) makes it the default
connection. `DATABASE_URL` goes through a connection pooler in transaction
mode; see [Managed PostgreSQL](postgres.md#connect-an-app).

With the default `.env` settings, sessions, the cache and queued jobs use the
database too. That works, but it means every page view queries PostgreSQL and
keeps it from suspending. For a mostly static site, `SESSION_DRIVER=cookie`
avoids that.

For an app that is already deployed,
`gregale add postgres --app my-app --with-migrations` creates the same two
bindings. Managed PostgreSQL needs the Hobby plan or higher.

## Run migrations as a release command

`php artisan migrate --force` runs before each new version takes traffic. If
a migration fails, the deploy stops and the previous version keeps serving.
`--force` skips the confirmation question Laravel asks in production.

The old version still serves while the migration runs, so add columns in one
deploy and drop old ones in a later deploy. Don't call `migrate` in the
Dockerfile, which has no database, or at startup, where every instance would
run it with a credential that can't change the schema.

Other Artisan commands run as one-off tasks against the live app, for example
`gregale app exec my-app -- php artisan db:seed --force`. One-off commands are
in preview; `gregale feature list` shows whether your account has them.

## Queues and the scheduler

`php artisan queue:work` and `schedule:work` wait for work in a loop, and they
stop while the app is parked. Let a [cron](crons.md) wake the app instead. A
route runs the scheduler, then works the queue until it is empty:

```php
// routes/api.php
Route::post('/cron/minute', function (Request $request) {
    abort_unless($request->header('X-Faas-Invocation-Source') === 'cron', 404);
    Artisan::call('schedule:run');
    Artisan::call('queue:work', [
        '--stop-when-empty' => true,
        '--sleep' => 0,
        '--max-time' => 20,
        '--tries' => 3,
    ]);

    return ['ok' => true];
});
```

```yaml
# gregale.yaml
lifecycle:
  pause: between_requests
triggers:
  - kind: cron
    app: my-app
    schedule: "* * * * *"
    path: /api/cron/minute
    skip_if_running: true
```

Routes in `routes/api.php` skip the CSRF check, and Gregale removes `X-Faas-*`
headers from visitors' requests, so only your cron gets in. The route has 30
seconds to answer.

Running it every minute at 256 MB used about 6 GB-RAM-hours a month in our
test, 3% of what Hobby includes. With the `database` queue it also keeps
PostgreSQL awake; if jobs can wait, run it every 15 minutes. If you have no
queued work, set `QUEUE_CONNECTION=sync` so nothing piles up unseen. More on
this setup is in
[Host a Laravel app with a queue worker and database](https://gregale.dev/articles/host-laravel-app-queue-worker-database).

## Files and mail

The filesystem is ephemeral, and each instance has its own, so
`storage/app` and `php artisan storage:link` are not for uploads. Store them in
[object storage](object-storage.md) with Laravel's `s3` disk: install
`league/flysystem-aws-s3-v3`, set `AWS_ENDPOINT=https://s3.gregale.dev` and
`AWS_USE_PATH_STYLE_ENDPOINT=true`, and use the bucket's credentials.

Send mail through a driver that uses your provider's HTTPS API, such as
Laravel's `resend`, `postmark` or `ses`. Ports 25 and 2525 are closed; 465 and
587 work only for hosts on the app's [egress allowlist](networking.md).

## Memory and Octane

FrankenPHP starts two PHP threads per CPU core, so memory rather than a worker
count decides what fits. Hobby apps get up to 512 MB. On Pro and Scale, raise it
with `gregale app update my-app --ram 1024`.

FrankenPHP can also run Laravel Octane in worker mode, which keeps the app
booted between requests. The setup on this page boots Laravel per request,
which is simpler and needs no changes to your code.
[Octane vs PHP-FPM](https://gregale.dev/articles/laravel-octane-vs-php-fpm)
measures the difference.

## Deploy and check

```bash
gregale deploy --dry-run
gregale deploy --name my-app
curl -I https://my-app.gregale.app/
```

Check one of your own pages with `curl`, not `/up`, which Gregale can answer
at the edge without Laravel. To deploy on every push, see
[Deploy from GitHub](deploys.md#deploy-from-github).

## Use your own domain

```bash
gregale domain create --app my-app --domain www.example.com
gregale domain verify www.example.com --wait --timeout 10m
gregale env set --app my-app APP_URL=https://www.example.com
```

The first command prints what to add at your DNS provider, and the second
waits until the domain works over HTTPS. See [Domains](domains.md).

## What it costs

You pay for memory while an instance runs, and nothing while the app is
parked. The image needs Hobby, which costs $10 a month and includes five apps,
200 GB-RAM-hours (about 394 hours of a 512 MB instance) and one PostgreSQL
database with 1 GiB of storage. Usage past that is $0.05 per GB-RAM-hour, up
to your [spend cap](billing.md#spend-cap). See [Plans and pricing](plans.md).

## Common errors

Start with these two commands:

```bash
gregale app health my-app --errors
gregale logs my-app
```

| What you see | Cause and fix |
| --- | --- |
| `401` on every page | The app is private. Add `access: public` to `gregale.yaml`. |
| `No application encryption key has been specified` | `APP_KEY` is not set. |
| `Vite manifest not found` | The image has no built assets. Add the `assets` stage. |
| Page loads without CSS, links start with `http://` | Add `trustProxies`. |
| `419 Page Expired` on every form | The session cookie is lost. Check `SESSION_DOMAIN` matches your domain, or leave it unset. |
| `app_startup_timeout` | The image's own health check fails. Add `HEALTHCHECK NONE`. |
| `touch(): Utime failed: Operation not permitted` | The app user does not own `storage/`. Use the `chown` lines above. |
| `permission denied for schema public` | A migration ran with `DATABASE_URL`. Read `MIGRATION_DATABASE_URL` first, as in `config/database.php` above. |

## Example repository

[gregale-dev/laravel-postgres](https://github.com/gregale-dev/laravel-postgres)
is the app on this page: Laravel 13 on FrankenPHP with a small notes API,
migrations as the release command and the settings above. Its `gregale.yaml`
creates the database; set `APP_KEY` first, then deploy:

```bash
git clone https://github.com/gregale-dev/laravel-postgres
cd laravel-postgres
gregale deploy --create-only --name my-laravel-app
gregale env set --app my-laravel-app APP_KEY="base64:$(openssl rand -base64 32)"
gregale deploy --name my-laravel-app
```

In our test on December 25, 2026, a deploy took 81 seconds with the database
already there. A parked copy was restored from its snapshot in 70 ms and was
running 102 ms after the request arrived.
