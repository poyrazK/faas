# Deploy a Go app

**To deploy a Go web service on Gregale, listen on the port in `PORT` and run
`gregale deploy` from the folder with `go.mod`.** Gregale builds the module
with the Go release its `go` line names, runs the binary, and serves it over
HTTPS, with no `Dockerfile`. `net/http`, Gin, Echo, chi and other routers work
the same way. An idle service is parked and wakes on the next request; ours was
running about 100 ms after the request arrived.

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

```go
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("hello"))
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	srv := &http.Server{Addr: ":" + port, Handler: mux, ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go func() {
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Print(err)
	}
}
```

- `":" + port` listens on every interface. Do not bind `localhost:` or
  `127.0.0.1:`. With Gin, `router.Run(":" + port)` does the same.
- The last lines finish open requests when Gregale replaces an instance. The
  app gets 15 seconds on Free and 30 on Hobby before it is killed; see
  [How an instance shuts down](health-checks.md#how-an-instance-shuts-down).
- Keep database calls out of `/healthz`, so a slow database does not make
  Gregale replace a healthy instance.

## Where Gregale finds the program

With the main package at the module root, nothing else is needed: the build
compiles it to `./out` and runs that. For another layout (for example
`cmd/server`), check what `gregale deploy --dry-run` finds; if it finds no
runnable start command, add a `Dockerfile` (see
[Container compatibility](container-compatibility.md)).

A `Procfile` from Heroku's Go buildpack names a binary that buildpack
installs (`web: my-app`); on Gregale that command does not exist and the app
crashes at start. Point the start command at the build's binary:

```yaml
# gregale.yaml
hosting:
  start: ./out
```

Templates, migrations and static files are easiest to ship inside the binary
with `go:embed`. Then nothing depends on the working directory.

## Go version

The `go` line in `go.mod` picks the Go release the build uses. See
[Builds and framework detection](build.md).

## Who can call the API

On Hobby, Pro and Scale a new app is private, and its URL answers `401` until
you open it. `access: public` opens it from the first deploy. If the service is
already deployed without that line, run:

```bash
gregale app update my-api --no-require-authn
```

That `401` comes from Gregale, before your handlers run. For your own tokens,
set `access: public` and check them in middleware. A private Gregale app takes
the `Authorization` header for its own key and does not pass it on.

## HTTPS links and visitor IPs

Gregale handles HTTPS and sends the app plain HTTP, so `r.TLS` is `nil` and
`r.RemoteAddr` is an internal address. The original scheme and the visitor's
address are in headers, and Gregale replaces any value a visitor sends for
them:

```go
func clientIP(r *http.Request) string {
	if ip := r.Header.Get("X-Forwarded-For"); ip != "" {
		return ip
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}
```

`X-Forwarded-For` holds one address, so there is no list to split. With Gin,
`c.ClientIP()` returned the visitor's address in our test with no settings.

Three habits avoid the usual proxy bugs:

- Set `Secure: true` on cookies always, not only when `r.TLS != nil`. The check
  is false for every request here, and the cookie goes out unprotected.
- Build absolute links from a configured public URL, or `"https://" + r.Host`.
  Ignore `X-Forwarded-Host`, which any client can send.
- Don't redirect to HTTPS when `r.TLS` is `nil`. Gregale already redirects
  `http://` visitors, and the check loops forever.

If a browser app on another domain calls the API, add CORS headers in
middleware, for example with `github.com/rs/cors`.

## Configuration and secrets

```bash
gregale deploy --create-only --name my-api
gregale env set --app my-api API_KEY="$API_KEY"
```

Values arrive as environment variables (`os.Getenv("API_KEY")`). The first
command reserves the app, so the value is there for the first deploy; skip it
when the app exists. Exit with a clear message when a required one is missing:
the deploy fails, and the previous version keeps serving. See
[Secrets](secrets.md).

## Add PostgreSQL

Declare the database and the migration command in `gregale.yaml`:

```yaml
release:
  command: ./out migrate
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
migration, and only then sends traffic to the new version. If the migration
fails, the previous version keeps serving.

`DATABASE_URL` can read and write rows, and goes through a connection pooler in
transaction mode. With pgx, keep the pool small and don't cache prepared
statements:

```go
cfg, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
if err != nil {
	log.Fatal(err)
}
cfg.MaxConns = 5
cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
pool, err := pgxpool.NewWithConfig(ctx, cfg)
```

The pool connects on the first query, so the service starts and answers
`/healthz` while the database is still waking.

`MIGRATION_DATABASE_URL` can change the schema and reaches only the release
command. The simplest setup is one binary with two modes:

```go
if len(os.Args) > 1 && os.Args[1] == "migrate" {
	if err := migrate(ctx, os.Getenv("MIGRATION_DATABASE_URL")); err != nil {
		log.Fatal(err)
	}
	return
}
```

`goose` and `golang-migrate` both work as libraries here, with the SQL files
embedded. The [example repository](#example-repository) does it with pgx alone.
Don't migrate when the server starts: every instance would try, with a
credential that can't change the schema.

For an app that is already deployed,
`gregale add postgres --app my-api --with-migrations` creates the same two
bindings. Managed PostgreSQL needs the Hobby plan or higher. See
[Managed PostgreSQL](postgres.md#connect-an-app).

## Memory

Go services are small, and 256 MB is enough for many APIs. Set it with
`gregale app update my-api --ram 256`; half the memory costs half as much per
hour. If memory climbs under load, set `GOMEMLIMIT` to about 90% of the
instance's memory (`GOMEMLIMIT=230MiB` at 256 MB), so the garbage collector
works harder before the limit instead of the process being killed.

## Scheduled and background work

Tickers and goroutines left running after a response stop while the app is
parked. Let a [cron](crons.md) call a handler instead; the request wakes the
app:

```yaml
triggers:
  - kind: cron
    app: my-api
    schedule: "0 3 * * *"
    path: /jobs/nightly
```

```go
mux.HandleFunc("POST /jobs/nightly", func(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Faas-Invocation-Source") != "cron" {
		http.NotFound(w, r)
		return
	}
	if err := cleanUp(r.Context()); err != nil {
		http.Error(w, "cleanup failed", http.StatusInternalServerError)
	}
})
```

Gregale removes that header from visitors' requests, so only your cron can
pass the check. The handler has 30 seconds to answer.

The filesystem is ephemeral, and each instance has its own. Keep uploads in
[object storage](object-storage.md), which works with the AWS SDK for Go.

## Deploy and check

From the module's root, preview what Gregale detects, then deploy the Go
HTTP API:

```bash
gregale deploy --dry-run
gregale deploy --name my-api
curl -i https://my-api.gregale.app/
```

Check one of your own routes with `curl`, not `/healthz`, which Gregale can
answer at the edge without your app. To deploy on every push, see
[Deploy from GitHub](deploys.md#deploy-from-github).

## Use your own domain

```bash
gregale domain create --app my-api --domain api.example.com
gregale domain verify api.example.com --wait --timeout 10m
```

The first command prints what to add at your DNS provider, and the second
waits until the domain works over HTTPS. See [Domains](domains.md).

## What it costs

You pay for memory while an instance runs, and nothing while the app is
parked. Hobby costs $10 a month and includes 200 GB-RAM-hours, about 776 hours
of a 256 MB instance, and one PostgreSQL database with 1 GiB of storage. A month
has 730 hours, so one 256 MB service that never parks fits in the plan. Usage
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
| `401` on every route | The app is private. Add `access: public` to `gregale.yaml`. |
| "No process listening on $PORT" (app_not_listening) | The address is `localhost:8080` or the port is fixed. Use `":" + os.Getenv("PORT")`. |
| The app exits at start with `not found` | A `Procfile` names another binary. Set `hosting.start: ./out`. |
| `missing go.sum entry` in the build | Run `go mod tidy` and commit `go.sum`. |
| `prepared statement "stmtcache_…" already exists` | pgx caches statements. Set `QueryExecModeExec`. |
| `permission denied for schema public` | The migration used `DATABASE_URL`. Read `MIGRATION_DATABASE_URL`. |
| `unknown time zone Europe/Istanbul` | The image has no time zone data. Add `import _ "time/tzdata"`. |

## Example repository

[gregale-dev/go-postgres](https://github.com/gregale-dev/go-postgres) is a
notes API on `net/http` and pgx with its SQL migrations embedded in the
binary: `./out` serves and `./out migrate` is the release command. Its
`gregale.yaml` creates the database, so one command deploys both:

```bash
git clone https://github.com/gregale-dev/go-postgres
cd go-postgres
gregale deploy --name my-api
```

On November 29, 2026, it built in about a minute, first migration included,
with a 97 MB app layer. A parked copy was restored from its snapshot in 55 to
60 ms and was running about 100 ms after the request arrived.
