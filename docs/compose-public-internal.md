# Public and internal services in a project

Each service in a project is either **public**, with its own URL on the
internet, or **internal**, reachable only by the project's other services.
Compose `ports:` decides which, and the plan shows the result before you
apply it.

## How Compose decides

| Compose service | Result |
|---|---|
| Publishes `ports:` | Public URL |
| No `ports:` | Internal |
| Every port bound to a loopback address, such as `127.0.0.1:8081:8080` | Internal. Docker publishes these only on your machine. The plan warns; remove the address to publish the service. |

The plan lists public services under **Public on the internet** and marks the
others `visibility=internal`.

## When a service changes

A production deploy makes a service internal once Compose stops publishing its
ports, and the plan says so: removing `ports:` takes a service off the
internet.

The reverse never happens on its own. A service that starts publishing ports
stays internal, and the plan tells you how to publish it:

```sh
gregale app shop-api --visibility public
```

## Which port a service listens on

Gregale sends requests to the container side of the first `ports:` mapping.
With `ports: ["8080:3000"]`, requests go to port 3000, and `PORT` is set to
3000 unless you set it yourself. This applies to services built from source
and to `image:` services.

A built service without `ports:` uses its Dockerfile's single `EXPOSE`, or
else `PORT`, which defaults to 8080.

## Internal web services and workers

An internal service is a web service (`class=http` in the plan) when another
service calls it:

- another service's `environment:` addresses it by URL, such as
  `API_URL: http://api:8000`; or
- a web service lists it in `depends_on`, and it shows that it listens. It
  does when it declares a port with `expose:`, when its Dockerfile has
  `EXPOSE` and Compose does not override `command:`, when it is an Express,
  Fastify, NestJS, Hono, FastAPI, Flask, Django or Gin app built without a
  Dockerfile, or when its public `image:` exposes a port. A private image
  counts only with `expose:` or a URL.

An internal web service parks when idle and wakes when it is called.

Any other service without `ports:` is a **background worker**
(`class=worker`). It runs all the time and requests never wake it. When a web
service lists a worker in `depends_on`, the plan warns, because Compose also
uses `depends_on` for start order. If the web service does call it, add
`expose:` or a URL.

## Who may open a public URL

`x-gregale-access` sets whether a service's public URL needs a Gregale API key:

```yaml
services:
  vote:
    build: ./vote
    x-gregale-access: public     # anyone can open the URL
  admin:
    build: ./admin
    x-gregale-access: key        # callers send a Gregale API key
```

`public` matches `gregale app update <app> --no-require-authn`. `key` turns
the API-key gate on. Free has no gate, so `key` changes nothing there.

The file is the source of truth on every production deploy: a later
`app update` is undone by the next deploy. Removing the key returns the
service to the plan default, which needs a key on Hobby and above. A service
that never declared access keeps what was set by hand, and basic auth set with
`--public-auth basic` is kept.

## Without a Compose file

A repository without Compose sets the same values in the `project:` block of
its root `gregale.yaml`:

```yaml
project:
  services:
    billing:
      visibility: internal       # no public URL; set when the app is created
    web:
      access: public             # no API key; applied on every deploy
```

To see which file sets a value, run:

```sh
gregale config explain services.billing.visibility
```

It prints the effective value and every layer that can set it, and marks the
one that wins.

## Related

- [Call one Compose service from another](compose-service-calls.md)
- [Networking](networking.md)
- [Deploy a multi-service app](multi-service-apps.md#public-and-internal-services)
