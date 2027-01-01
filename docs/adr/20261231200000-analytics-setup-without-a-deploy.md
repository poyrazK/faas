# ADR-20261231200000: Analytics on a website without a deploy

- Status: proposed 2026-12-31
- Date: 2026-12-31
- Amends: ADR-20261205221000 (event sources), ADR-20261220100138 (anonymous
  visitors)

## Context

We set up product analytics on our own site and hit three walls before the
first event:

- A project existed only after a deploy. A site served elsewhere has nothing to
  deploy, so it had nowhere to send events.
- A visitor's event can only use registered event names and property keys, and
  only an event that names a customer registered them. A site without signed-up
  customers had to invent a customer and send events by hand with a server key.
- Creating the key, the names and the page script took five commands and two
  documentation sections.

On production, one account had sent product events and nobody had saved a
report.

## Decision

1. **`POST /v1/projects/create {slug}`** (and the organization path) creates an
   empty project with its protected `production` environment, the same row a
   first deploy creates. A later deploy into the slug reuses it, and the first
   one gives it its repository and branch while it has no repository and no
   apps, as if that deploy had created it. It needs the
   permission a deploy needs. A taken slug answers 409 `project_exists`. An
   account or organization may hold `ProjectsMaxPerAccount` (500) projects when
   it creates one this way, because no app limit bounds empty projects. Deploys
   are not affected by that limit.
2. **`POST .../insights/event-names {events, properties}`** registers names and
   keys, all or nothing, within the existing bounds. Only an authenticated
   member with the configure permission can call it, so the reason visitors
   cannot add names (anyone can copy a browser key) still holds. `gregale.`
   names stay reserved.
3. **`gregale insight setup`** does the steps in order: project, names, browser
   key, page script, and in a terminal it waits for the first event. It can be
   run again: it reuses the project, the names and the key with the same name.
   It checks its input before it creates anything and creates the key last,
   because the key's text is shown once. The script sends no event time, so a
   visitor whose device clock is wrong is still counted.
4. **`gregale insight suggest`** builds a first funnel and retention report from
   the events of the last 7 days. The funnel runs from the most to the least
   common event; it is a starting point the customer edits, and the output says
   so.

## Consequences

- An empty project costs two rows and consumes no compute.
- A registered name that never gets an event still takes one of the 100 names.
- The key's text is shown once, so a second `setup` prints the script with a
  placeholder for a key it reuses.

## Validation

- Unit tests for both routes (personal, organization, limits, visitors' events
  accepted after registration) and for the CLI commands.
- After the release: `gregale insight setup` for a new project on production,
  with one page view from a real browser.
