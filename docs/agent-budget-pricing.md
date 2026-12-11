# Which agent changes count against its budget

An agent's monthly budget covers the always-on capacity its changes add (see
[Limit how much an AI coding agent can spend](agent-budget.md)). This page
lists the changes Gregale prices, and how an agent can see the cost before it
makes one.

## Preview a change's cost

Before making a change, an agent can ask what it would add, how much budget
is left and whether a person would be asked first:

- MCP: `gregale_plan_scale`.
- CLI: `gregale app <slug> scale --plan`.
- Any client: send the request with the header
  `Gregale-Agent-Preview: budget`. Gregale prices it as the real request and
  changes nothing.

The preview header works on every change the budget prices. Other routes
refuse it.

## Apps, scaling and deployments

In this release the budget covers:

- creating an app (`POST /v1/apps`). A service or worker is priced for the
  replicas it starts with.
- `PATCH /v1/apps/{slug}`, including the `execution_mode`,
  `service_replicas` and `worker_replicas` that `gregale deploy` applies from
  `gregale.yaml`.
- `POST /v1/apps/{slug}/scaling` and `POST /v1/apps/{slug}/prewarm`.
- `PATCH /v1/deployments/{id}`, such as a deployment's `min_instances`.

A source deploy (a Git source ref, a source tarball or an upload) applies the
source's own `gregale.yaml` deployment settings. It is priced for the replicas
or warm floor those settings add, before any of them is written. For a Git
source deploy, Gregale fetches the ref and prices its `gregale.yaml`.

## Crons

A cron that fires more often than its app idles keeps the app running, so
crons are priced too: `POST /v1/crons`, and a `PATCH /v1/crons/{id}` that
changes the schedule or timezone, or enables the cron.

- Each firing is priced as the app staying up for its idle timeout, or until
  the next firing when that comes sooner.
- A cron every minute costs as much as a warm instance; a daily one costs
  almost nothing.
- A command cron is priced for its own VM, up to the command's timeout.
- An HTTP cron on an app that already keeps a warm instance adds nothing.

## Managed PostgreSQL

A database is priced only when it never scales to zero: its service class's
smallest compute running all month at the Postgres overage rate. That is
0.25 compute units for development and burstable classes, and 1 for
production.

This covers creating such a database, turning scale-to-zero off, resizing to
a larger class, changing its compute policy, and restoring a copy of it. A
database that scales to zero adds nothing; its compute, storage and egress
follow use.

## Sandbox sessions

Sandbox sessions count by measured use, not ahead of time: what an agent's
sessions run is priced at $0.05 per GB-hour of their billed memory time and
added to the budget about every 30 seconds. This part resets on the 1st
(UTC); the always-on cost above does not.

Once the agent's spend reaches its budget, its new sessions are refused with
`403` and its running and paused ones are closed, with outcome code
`budget_exhausted`. Sessions closed because their key was revoked or expired
get `key_revoked`. Sessions can run past the budget by what they use before
they stop. Raise the budget to let the agent start
sessions again.

## Not counted

Traffic-driven usage: requests that wake an app, and the time it runs to
serve them. Your account's spend cap bounds that instead.

## Related

- [Limit how much an AI coding agent can spend](agent-budget.md)
- [Managed PostgreSQL](postgres.md)
- [Crons](crons.md)
