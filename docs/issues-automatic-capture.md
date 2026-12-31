# Capture unhandled errors automatically

Gregale reports your app's unhandled errors to [Gregale Issues](issues.md)
without an SDK or any code. Each one arrives with its stack trace, route pattern
and HTTP status.

Automatic capture is available on Hobby, Pro and Scale, for Node and Python
apps.

## Check whether it is on

New apps start with it on. An app you created before automatic capture was
released stays off until you turn it on. To see the setting:

```sh
gregale debug issue capture get --app exports
```

## Turn it on or off

```sh
gregale debug issue capture enable --app exports
```

Then deploy the app. To turn it off, use `disable`.

You can also set it in `gregale.yaml`, which wins over the command at the next
deployment:

```yaml
lifecycle:
  issue_capture: auto   # or off
```

`auto` takes effect with the next deployment. `off` also stops events from
instances that are already running.

## What it captures

| Runtime | Frameworks |
| --- | --- |
| Node | Express 4 and 5, Fastify 4 and 5, Next.js 15 and 16, Hono (Node 22.15 or later) |
| Python | FastAPI, Starlette, Django, Django REST framework, Flask |

- Errors a request handler throws that end in a 5xx response, including errors
  you raise with a 5xx status on purpose.
- Uncaught errors that end the process, in any Node or Python app, with or
  without one of these frameworks.

A 4xx response never opens an issue.

## What an event contains

- the error's type, message, stack trace and causes
- the route pattern, such as `/orders/:id`, never the real URL
- the HTTP status, request ID and trace ID
- the outgoing HTTP calls the request made: host and status only

Gregale never adds query strings, headers, request bodies or user data. The
error message is your app's own text, so keep personal data out of it. Gregale
redacts common secrets before it stores an event.

## Use it with the SDK

You can keep [reporting exceptions yourself](issues-report-exceptions.md), for
example to add tags or a customer. An error you report through the SDK is not
captured a second time. Update `@gregale/sdk-node` or `gregale-sdk` to 0.1.16 or
later first: older versions don't tell automatic capture about their reports, so an error can count twice in the
same issue.

## What it does not capture

- Errors your code catches and turns into a 5xx itself. Gregale still records
  the response as an [automatic HTTP error](issues.md#automatic-http-errors).
- Request errors in an app bundled into one file with esbuild or webpack.
  Uncaught errors are still captured. Next.js is not affected.
- Bun and Deno apps, and sidecars that run their own image.
- Python started with `-S`, `-E` or `-I`.
- An error raised while a Flask response is already streaming.

One process reports at most 30 errors in a burst, then one every two seconds.
Your plan's Issues limits apply as well.

## If an error doesn't show up

1. Check that `gregale debug issue capture get --app exports` says it is on, and
   that you deployed after turning it on.
2. Check that the response was a 5xx.
3. Check that your app doesn't set `GREGALE_ISSUE_CAPTURE`. An app that sets it
   is left alone.
