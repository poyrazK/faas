# ADR-20261223211542 · Automatic issue capture for Node and Python apps

- **Status:** accepted; on in production for Hobby, Pro and Scale since 2026-12-29 (platform flag `issue_auto_capture`)
- **Date:** 2026-12-23
- **Builds on:** ADR-20261207194149 (Issues beta), ADR-958 (guest tracing bridge), ADR-687 (preload injection), ADR-20261215205834 (runtime failure issues).
- **Decision:** guest-init loads a small hook into an app's Node and Python processes. The hook notes the errors that web frameworks hand to their own error paths and reports those that end in a 5xx, or that kill the process, to Gregale Issues. The customer writes no code.
- **Owner decisions (2026-12-23):**
  1. Activation is automatic, with no code.
  2. Frameworks: Express, Next.js, FastAPI/Starlette, Django, Flask, Fastify and Hono.
  3. Both unhandled errors and exceptions deliberately raised with a 5xx status count.
  4. Events carry the route pattern, status, request ID, trace ID and a breadcrumb trail of outgoing HTTP calls (host and status). They never carry real URLs, query strings, headers, bodies or user data.
  5. New apps on Hobby, Pro and Scale start with it on. Existing apps opt in. One setting turns it off.

## The setting

- `issue_capture: auto | off` in the app manifest, on `POST`/`PATCH /v1/apps`, and as `lifecycle.issue_capture` in `gregale.yaml`.
- An app that never chose has no value, which is off. While the flag is released to the account, creating an app on a plan with Issues stores `auto`.
- `auto` needs a deployment, because the preload is chosen when a VM boots. `off` also takes effect at once for running instances: vmmd and apid refuse their events.
- imaged clears the value from the guest manifest unless the plan has Issues and the flag is released, so no other guest loads a hook.
- A process that sets `GREGALE_ISSUE_CAPTURE` itself gets no preload.

## The hooks

- One dependency-free file per runtime, embedded in guest-init. Node loads it with `NODE_OPTIONS=--require`, and Python as a `sitecustomize` that chains to the next one.
- Every entry point swallows its own failures. A hook opens no socket, starts no timer or thread, writes nothing to stdout and holds no credential.
- One context per incoming request (AsyncLocalStorage, contextvars) holds the last error a framework saw, the route pattern, the IDs and at most 16 breadcrumbs. When the response finishes with a 5xx, the error becomes an event. A 4xx never does.
- Capture points:

| Framework | Where the error is seen |
| --- | --- |
| Express 4, 5 | `next(err)` in `Layer.handle_request` / `handleRequest` and the error variants |
| Fastify 4, 5 | `handleError` in `lib/error-handler` |
| Hono | the two error call sites in its source, through `module.registerHooks` (Node 22.15 and later), installed only when the app has Hono |
| Next.js 15, 16 | `instrumentationOnRequestError`, which also sees errors after streaming began with a 200 |
| Starlette, FastAPI | `wrap_app_handling_exceptions` and `Starlette.__call__` |
| Flask | `handle_user_exception`, `handle_exception` |
| Django, DRF | `response_for_exception`, `process_exception_by_middleware`, `APIView.handle_exception` |
| Any | `uncaughtExceptionMonitor`; `sys.excepthook`, `threading.excepthook` |

- Express reports the matched text of a mounted router in `req.baseUrl`. The hook keeps the pattern each router was mounted with and reports that instead; a mount it cannot name becomes `/*`. Matched text is never sent.
- Frames, causes and grouping match the SDKs, so an automatic event and an SDK event for one failure land in one issue.
- The SDK claims an error it reports itself, and the hook then leaves it alone. For a crash, the hook stores the event and the SDK sends its own report under the same event ID; the control plane keeps the first, so neither a refused spool event nor a dying process loses it. SDK versions from before this ADR do not, so an app that uses one with `auto` counts such an error twice in the same issue.
- One process writes at most 30 events in a burst and then one every two seconds. The plan's per-app limit applies on top.

## Delivery

- A hook writes each event synchronously to a spool: a 4 MiB tmpfs that guest-init mounts with 256 inodes and mode 1733. The write survives the process dying right after it.
- guest-init watches the spool with inotify, so an idle app has no timer. It sends each file over the ADR-958 vsock port with a new signal bit (`0x80`) and deletes it. What the host cannot take is retried up to `IssueSpoolAttempts` times. New events wait out the retry pause, and only the event that was sent uses up an attempt. The rest is flushed for at most `IssueSpoolFinalFlush` before poweroff.
- The spool's contents are untrusted. guest-init runs as root, so it opens files with `O_NOFOLLOW` and `O_NONBLOCK`, and reads only regular files up to the event limit.
- vmmd stamps the instance's identity and forwards the bytes unparsed to apid's `IngestGuestIssue`. apid checks the setting, plan, capability and flag, then uses the same normalization, redaction, grouping, quota and rate limit as `POST /v1/apps/{slug}/issue-events`.
- An event captured in a snapshot is sent again by every restore. Its event ID makes the repeats duplicates.
- An older vmmd or apid refuses the frame, and guest-init drops the event.

## Limits of this approach

- A framework that the app bundled into one file (esbuild, webpack) cannot be recognized. Uncaught errors are still reported. Next.js is not affected.
- Bun, Deno, `python -S/-E/-I` and sidecars with their own root filesystem load no hook.
- An error a handler catches and turns into a 5xx without the framework seeing it has no exception to report. The gateway still records that response as an HTTP issue.
- A crash that also ends the VM can open both an exception issue and a runtime failure issue. They answer different questions.
- An error raised while a Flask response body is already streaming is not seen.

## Rejected alternatives

- **The OpenTelemetry preloads of ADR-958:** they are opt-in and sampled, load a full SDK, and record only errors that instrumentation chose to attach to a span.
- **Loading the Gregale SDK:** it needs a token or an identity endpoint call, a background queue inside the customer's process, and network access while the process dies.
- **Turning it on for existing apps:** a deploy that changes nothing would start adding code to their processes and sending error text.

## Amendment 1 (2026-12-29): let existing apps find it

Existing apps still opt in, but the only ways were `gregale.yaml` and a raw API call, and nothing told an owner that capture exists.

- `GET /v1/apps/{slug}/issues` answers `automatic_capture` with the app's `setting` and `suggested`. It is absent where the account cannot use capture.
- `suggested` is true when nobody chose a setting and the page has an open HTTP 5xx issue. A chosen `off` is never questioned. The platform does not record an app's language reliably, so clients say that capture works in Node and Python apps instead of promising it.
- `gregale debug issue capture get|enable|disable` reads and changes the setting. `enable` refuses where capture is not available, because `PATCH /v1/apps/{slug}` stores `auto` there without effect.
