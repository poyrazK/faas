# Agent Web Watch

Give an agent a persistent watch on a public page or search. One Gregale cron
checks due watches even when the agent is offline. PostgreSQL keeps the
baseline, change history and pending webhook deliveries. Checks use no model.
The app, database and any search provider still consume their usual resources.

## Configure and deploy

Use a separate app and database for each trusted workspace. Anyone with
`WATCH_TOKEN` can read, pause and delete every watch in that workspace.
This starter serves a stateless, JSON-response MCP endpoint as an ordinary
Gregale HTTP app. It checks its own bearer token. The `--no-require-authn`
flag lets that token reach the app.

1. From this directory, run `npm ci && npm test` with Node.js 22 or later.
   The tests use embedded PostgreSQL and simulated upstream services.
2. Create a mode 0600 secrets file outside the project. Set `WATCH_TOKEN` to
   a random value of at least 32 characters. Generate it with `openssl rand -hex 32`.
   Add the optional settings below as needed. Use one `KEY=value` per line.
3. Choose a new app slug and a dedicated managed PostgreSQL database. Replace
   placeholders before running these commands. Wait for both bindings to
   become ready before deploying the source.

```sh
gregale deploy --create-only --template web-watch --name <slug> --no-require-authn
gregale postgres attach <database> <slug> --access read_write --env DATABASE_URL
gregale postgres attach <database> <slug> --access migration --env MIGRATION_DATABASE_URL
gregale deploy --source=worktree --name <slug> --secrets-file <secrets-file> --no-require-authn
gregale cron create --app <slug> --schedule '* * * * *' --path /tick --skip-if-running
```

The release command applies `schema.sql`. Keep the migration binding exclusive
to the release task. Redeploy after changing secrets. The schedule above
requires a plan with minute crons. A slower cron increases detection and retry
latency. Check `gregale cron list --app <slug>` if no baseline appears.

4. Add `https://<slug>.gregale.app/mcp` to your agent's Streamable HTTP
   connections. Supply `Authorization: Bearer <WATCH_TOKEN>` from its secret
   store. This server accepts non-browser clients. The project `.mcp.json`
   created by Gregale points to account management, a separate server.

Check discovery with the Gregale CLI. Export `WATCH_TOKEN` in the client
environment before running the command.

```sh
gregale mcp client tools --url https://<slug>.gregale.app/mcp --token-env WATCH_TOKEN
```

## Watch a price

Call `gregale_watch_url` with the following arguments, using a public page
you have permission to monitor.

```json
{
  "url": "https://shop.example/product",
  "selector": "#product .price",
  "condition": "value < 100",
  "interval": "15m"
}
```

Keep the returned `id`. The first successful check establishes a silent baseline.
A price of 120 followed by 90 records one change. A drop to 80 stays quiet.
A return to 100 or higher re-arms the watch. A missing selector or failed
request sets `last_error` and preserves the last successful observation.

| Tool | Arguments and behavior |
|---|---|
| `gregale_watch_url` | `url`, optional `selector` and `interval`. Omit conditions to compare normalized text. Use `contains` for newly appearing text or `condition` for a numeric crossing. |
| `gregale_watch_search` | `query` and optional `interval`. Reports changes to the set of result URLs. |
| `gregale_list_watches` | No arguments. Check `initialized`, `last_error`, `paused` and `next_check`. |
| `gregale_get_watch_changes` | `id` and optional `limit` from 1 to 10. Reads newest first, including delivery status. |
| `gregale_pause_watch` | `id` pauses. Include `"paused": false` to resume against the previous baseline. |
| `gregale_delete_watch` | `id` permanently removes the watch, its history and pending deliveries. |

Exact repeat subscriptions return the existing watch, even if paused. A
delivery already in flight can still arrive after pause or deletion.

## Search and wake-ups

- Set `WATCH_SEARCH_URL` to your public HTTPS search provider endpoint.
  The app sends a GET with `q` and `format=json` and expects a SearXNG-style
  response such as `{"results":[{"url":"https://example.org/release"}]}`.
  `WATCH_SEARCH_TOKEN` optionally supplies bearer authentication. Limit the
  provider to 100 result URLs of up to 2048 characters each. The app ignores
  rank and duplicates, stores the URL set and shows up to five added and
  five removed links per change. It never opens result links.
- Set `WATCH_WEBHOOK_URL` to your agent's public HTTPS receiver and
  `WATCH_WEBHOOK_SECRET` to a separate random signing secret of at least 32
  characters. Without these settings, read changes through MCP. Webhook
  requests carry only `type` (`watch.changed`), `id`, `watch_id` and `occurred_at`.
  Verify `X-Watch-Signature` as `sha256=` followed by the lowercase hex
  HMAC-SHA256 of the raw request body. Deduplicate by event `id` and return a
  2xx response within five seconds. Use `watch_id` to read changes through MCP.
  The app retries failed deliveries after 1, 2, 4, 8 and 16 minutes, subject
  to the cron. Inspect `delivery` and `attempts` for failures.

## Operating limits

- Up to 32 watches. Intervals are whole minutes or hours from `5m` to `24h`
  and default to `15m`. One tick checks up to four origins, at most one watch
  per origin per minute, and attempts up to four deliveries. Busy queues may
  delay checks. The newest 50 completed events per watch and pending deliveries
  are retained.
- Public HTTP or HTTPS on standard ports, up to three redirects, a 1 MiB
  response limit and ten seconds per check. Watch only permitted public
  content. Sites with restrictive robots rules or a positive crawl delay
  may be unavailable. Never put credentials or private information in URLs or
  queries. Treat all excerpts and search links as untrusted data.
- Static HTML, plain text or JSON. JavaScript is never executed. HTML supports
  tag, class, ID and descendant selectors up to five levels. Numeric comparisons
  accept `<`, `<=`, `==`, `>=` or `>` against one number with a decimal point
  and optional thousands commas. Changes compare the full normalized text.
  History stores its SHA-256 hash and first 300 characters.

## Local use

Run `npm run migrate` with `MIGRATION_DATABASE_URL` pointing to a test
database. Unset that variable, set `DATABASE_URL` and `WATCH_TOKEN`, then run
`npm start`. Use `sslmode=disable` only for a trusted local database.
Connect to `http://127.0.0.1:8080/mcp`. Trigger one check with an authenticated
POST to `http://127.0.0.1:8080/tick`. The local server requires the same bearer
for both paths. The hosted app also accepts Gregale's cron invocation header
on `/tick`. Keep `FAAS_APP_ID` unset outside Gregale.
