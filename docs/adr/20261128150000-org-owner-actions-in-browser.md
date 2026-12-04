# ADR-20261128150000 · The CLI hands transferring ownership and deleting an organization to the browser

- **Status:** accepted
- **Date:** 2026-11-28
- **Scope:** `pkg/apid/apidserver` (two dashboard confirm pages), `pkg/dashboard` (confirm page, org page links), `cmd/gregale` (`org owner set`, `org delete`), `docs/account.md`
- **Amends:** ADR-061 (organizations), ADR-20261127200000

## Context

`POST /v1/orgs/{slug}/transfer_ownership` and `DELETE /v1/orgs/{slug}` refuse
anything but a signed-in browser session (`browser_session_required`), with
step-up and, for an account without two-factor, a recent sign-in. These
actions cannot be undone, and a leaked API key must not be able to do them.

There was no supported way to do either:

- the CLI's `gregale org owner set` and `gregale org delete` sent the CLI's
  API key and always got 403;
- the dashboard's organization page told owners to call
  `POST /v1/orgs/SLUG/transfer_ownership`, which a browser user cannot do by
  hand.

The docs documented both CLI commands as working.

## Decision

1. apid serves two confirm pages behind the dashboard session:
   - `GET /dashboard/orgs/{slug}/transfer?to=ACCOUNT_ID` names the member
     (read from the member list) and asks for the slug before it calls
     `POST /v1/orgs/{slug}/transfer_ownership`;
   - `GET /dashboard/orgs/{slug}/delete` asks for the slug before it calls
     `DELETE /v1/orgs/{slug}`.

   The pages carry no authority of their own: the API routes still check the
   owner role, step-up and recent sign-in. On `step_up_required` or
   `mfa_required` the page sends the browser to `/dashboard/mfa`, and on
   `recent_sign_in_required` to `/login?reauth=1`, each coming back to the
   page.
2. `gregale org owner set --org SLUG --to ID` and `gregale org delete SLUG`
   open the matching page, as `gregale org invitation accept` already does.
   With `--json` they print `{url, requires_browser: true}`, and under
   `--non-interactive` they print the URL without opening a browser. They no
   longer call the API. `org delete --yes` is still accepted; the page
   confirms.
3. The organization page offers **Make owner** next to each member and a
   delete link, for the owner only.

## Consequences

- Owners can transfer and delete again, and the browser-only rule is
  unchanged.
- Scripts that ran these commands expecting the API call get a URL and exit 0
  instead of a 403. Nothing changes on the server, so a script that called
  the API directly with a key is still refused.
