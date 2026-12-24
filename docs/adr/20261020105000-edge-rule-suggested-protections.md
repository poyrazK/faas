# ADR-20261020105000: Suggested protections from an app's own traffic

- **Status:** accepted
- **Date:** 2026-10-14
- **Related:** ADR-986 (protection recipes), ADR-1191 (app-wide rules),
  ADR-960 (log mode), ADR-973 (bot signals)

## Context

Protection recipes (ADR-986) make a good rule one click away, but the user
still has to know which recipe their app needs. Request telemetry already
records, per app, the user-agent family of every request (`bot` for clients
that call themselves bots) and per-route request and error counts. That is
enough to say "your sign-in path is being hammered" or "a fifth of your
traffic is bots" without new collection.

## Decision

1. **Suggestions, not automation.** `GET /v1/apps/{slug}/edge-rules/suggestions`
   reads the app's recent request telemetry and returns at most five recipe
   suggestions, each with the parameters to add it with and the observation
   behind it. Nothing is added until the user applies one, and applying goes
   through the ordinary recipe path, so it starts in log mode and every
   validation, plan gate and quota still applies.

2. **Window follows the plan.** Suggestions read the last 7 days, or the
   plan's request-telemetry retention when shorter (3 days on Hobby), and
   each reason quotes the window. Plans without request telemetry (Free) get
   the request-analytics plan gate (402) from the API; the dashboard simply
   shows no suggestions.

3. **Three signals, each with a volume floor.** Thresholds are fixed over
   the window, so a quiet app is not nagged and a shorter window is
   stricter:
   - **Bots:** at least 500 requests from the `bot` user-agent family and at
     least 5% of all requests → `block-unverified-bots`.
   - **Sign-in paths:** a `POST` route whose path has a sign-in, sign-up or
     credential segment (`login`, `signin`, `auth`, `session`, `token`,
     `register`, `password`, `otp`, `verify`, `2fa`, `mfa`, …) with at least
     300 requests, or at least 50 failed requests that are at least 20% of
     its requests → `rate-limit-path` on that path for `POST`. At most two,
     busiest first. Templated routes (`/users/{id}`) are skipped.
   - **Admin:** at least 20 requests to `/admin` or below → `allow-ips-only`
     on `/admin/**`. The allowed IPs are left for the user to enter.
   - **Scanner probes** (added 2026-10-15): at least 20 requests to the
     `block-scanner-paths` prefixes (ADR-986 amendment) →
     `block-scanner-paths`. A prefix that belongs to software an app could
     really run (`/wp-`, `/xmlrpc.php`, `/phpmyadmin`, `/pma/`, `/cgi-bin/`,
     `/server-status`) is left out of the suggested list when the app
     answered most of its requests successfully; secret paths (`/.env`,
     `/.git/`, …) are always kept, since an SPA that answers every path
     with its index page still has no business serving them.

4. **Skip what the app already has.** A recipe already added (recognized by
   its recipe description) is not suggested again, and neither is a path an
   enabled rule of the recipe's kind already matches: a throttle rule for a
   sign-in path, an ip rule for `/admin`. A rule created by a different
   recipe does not count, because its match condition does something else
   (the bot recipe's ip rule covers `/**` but only blocks bots).

5. **Pure and read-only.** The thresholds live in `pkg/api`
   (`SuggestEdgeRuleRecipes`): signals in, ranked suggestions out, tested
   without a database. apid only reads telemetry and rules; no table, no
   background job, no new counter on the request path.

6. **Surfaces.** The edge-rules dashboard page shows a "Suggested for this
   app" section above the recipes, each with an "Add in log mode" button and
   inputs for any required parameter the suggestion cannot fill; a telemetry
   error hides the section rather than failing the page. The CLI's
   `gregale edge-rules suggest` prints each suggestion with the
   `gregale edge-rules recipe` command that adds it.

## Consequences

- An app with real sign-in traffic or bot load sees the matching recipe
  without reading the catalog, and the first step is always log mode.
- Suggestions are only as good as request telemetry: apps with little
  recorded traffic see fewer or none, and the bot signal is the
  self-declared user agent, not the verified-bot check the recipe enforces.
- The path signals (sign-in paths, `/admin`, scanner probes) need per-route
  telemetry, which gateways record only for apps with route metrics turned
  on; other apps report every request under one overflow route and get
  only the bot suggestion. Route labels are also capped at 50 per app on
  each gateway, so on an app with many routes, probes that arrive after the
  cap is reached are not seen.
- Thresholds are fixed constants; tuning them, or adding signals such as
  geographic concentration, is a change to one pure function and its table
  test.

## Amendment (2026-10-21): challenge as the softer alternative

A sign-in-path or `/admin` suggestion now carries an `alternative`:
`challenge-path` on the same path (ADR-986 amendment, ADR-831 amendment 7).
It suits apps that cannot list their admin IPs or would rather slow
credential stuffing with a browser check than a per-IP limit. The
alternative is left out when an enabled challenge rule already covers the
path. The dashboard offers it as a second "log mode" button and
`gregale edge-rules suggest` prints its command.

## Amendment 2 (2026-12-01): suggest the WAF, then offer block

No app used the WAF (ADR-831) in production, and nothing pointed an app at
it: suggestions never named a WAF recipe, and an app without a WAF rule is
never scored, so there were no detections to point at. ADR-20261116120000
keeps edge recipes as suggestions, not rules created for the user, and this
amendment keeps that line.

1. **Recipe `inspect-attacks`.** One `kind=waf` rule on `/**` in WAF
   `observe` mode. It is created enforced, not in log mode: a log-mode rule
   is left out of the rules a request is scored against
   (`gateway.ApplicableProtectiveEdgeRules`), so a log-mode WAF rule would
   record nothing to review. Observe is the WAF's log mode: it scores
   sampled requests and never blocks. The dashboard's catalog shows it as
   Pro and above (`EdgeRulesWAFPerApp`).

2. **WAF suggestion from the attack surface.** Without a WAF rule the
   evidence is the app's own traffic: at least 200 `POST`, `PUT`, `PATCH`
   or `DELETE` requests, or at least 20 requests to scanner paths
   (`EdgeRuleScannerPaths`), in the window. It is suggested only when the
   plan includes WAF rules and the app has no enabled `kind=waf` rule, and
   it ranks right after the bot suggestion so the five-suggestion cap does
   not drop it.

3. **Offer block when the review is clean.** The suggestions response
   gains `waf_promotions`: each enabled, enforced `observe` or `warn` WAF
   rule that is at least 14 days old
   (`EdgeWAFPromotionMinRuleAgeDays`), unchanged since the review window
   began, and whose WAF false-positive review (ADR-831 amendments 13, 21
   and 25) over the plan's event window (7 days on Pro and Scale) holds no
   group assessed `likely_false_positive` or `review` that the rule does not
   already exclude. The offer reads every review group, not the review
   endpoint's first 50, and counts detected requests rather than group
   matches (one request can trip several CRS rules). A truncated review
   offers nothing. A log-mode rule is never offered: it is never scored,
   so it has no review to vouch for it. Offers need WAF blocking released
   to the account (`edge_waf_blocking`). Each offer quotes what the review
   showed; switching runs at paranoia level 1, as block requires.
   - The user's choice was "clean for 14 days". Detections are kept for the
     plan's event window, 7 days, so the rule must be 14 days old and clean
     across the 7 days it has been unchanged; an exclusion restarts the
     7 days.

4. **Surfaces.** `gregale edge rule suggest` prints the recipe with "Add in
   observe mode" and lists "WAF rules ready to block" with the review and
   update commands. The dashboard shows the recipe with an "Add in observe
   mode" button and a "WAF rules ready to block" card whose "Switch to
   block" changes only the rule's mode and paranoia level. Under the
   edge-rule mutation lock it checks the rule is as it read it and
   otherwise refuses with a conflict, so an exclusion made meanwhile is
   never overwritten. The recipe's CLI output and catalog say it starts in
   observe mode, and the catalog offers no "enforce immediately" for it.

### Consequences

- Apps that take writes or are being scanned are pointed at the WAF without
  a rule being created for them, and the step after observe is offered from
  evidence rather than left to the customer to remember.
- An undecided review group blocks the offer, so apps with mixed traffic
  may wait for an exclusion or a quieter week. That is deliberate: block is
  offered only when nothing in the review needs a human.

## Amendment 3 (2026-12-22): nothing for internal apps

A check of production suggestions found four internal apps told to add the
WAF. The public edge does not serve an internal app, and service-to-service
calls do not evaluate edge rules, so a rule cannot match that app's traffic.
The endpoint now returns no suggestions and no block offers for an app the
public edge does not serve.

- **Visibility is the gateway's, not the row's.** The gateway takes a project
  app's visibility from the settings each live deployment was built with. So
  a project app counts as public when any live deployment resolves to public,
  in any environment, and as internal when none does. An app without a
  project, or with nothing live, follows its own `visibility`.
- **Block offers are dropped on purpose.** An internal app's rule with match
  host `*` or a host pattern still applies to the account's public apps in
  the same scope. Its detections are stored under the app that served the
  request, while the offer reviews only the rule owner's events, so a clean
  review there means nothing was looked at, not that nothing was found.

Known limit, left as is: since ADR-20261026143210 a path the app answers
with 404 is recorded under `__route_other__`, so probes of paths the app
does not serve no longer reach the `block-scanner-paths` suggestion or the
probe half of the WAF suggestion. Production showed no scanner traffic in a
week of edge-rule events or a day of gateway logs, so a separate probe
signal is not worth its cost yet. The write half of the WAF suggestion is
not affected.

## Amendment 4 (2026-12-22): block offers read every app a rule covers

A WAF rule with match host `*` or a host pattern applies to the account's
other apps in the same scope, and a PR preview applies its production app's
rules. A detection is stored under the app that served the request, but the
offer read only the rule owner's events. It could therefore say "no
detections" about a rule that was flagging a sibling app's real traffic,
which block would then refuse.

1. The offer reads the candidate rules' detections by rule id, whichever app
   served the request, within the same bound and window.
2. Each serving app's detections are reviewed on their own, as that app's
   review page does, and any app's undecided or likely false-positive group
   holds the offer back. Pooled, a client flagged on a few paths in each of
   several apps would count as a scanner, and a scan of one app would hide
   another app's false positives on the same path.
3. Only rules that could be offered (enabled, enforced, not in block mode, old
   enough, unchanged) are read, so a busy blocking rule cannot fill the bound
   and hide the other rules' offers.
4. This replaces amendment 3's second point. An app the public edge does not
   serve still gets no recipes. Its host-pattern rules are offered block only
   when they have detections in the window: without one, nothing shows that
   the rule reaches a public app at all. Its app-wide (`@app`) rules match
   none of its own traffic and are not offered.

The WAF review page and `gregale edge rule waf review` still show one app's
detections. An offer can be held back by a detection that is visible only in
the covered app's own review.
