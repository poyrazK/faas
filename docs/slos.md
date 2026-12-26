# SLOs and error budgets

An SLO (service level objective) states how reliable an app should be — for
example "99.9% of requests succeed over 30 days" or "99.5% of requests finish
within 250 ms over 7 days". The gap between the objective and 100% is the
error budget: the failures you can afford before the objective is missed.
Gregale tracks each SLO's budget so you can see how much risk is left before
a release.

Every app also has the fixed 99.5% availability panel from
`gregale alert slo list --window 24h`.
Use your own SLOs when a different target, a latency goal, or a 30-day budget
matters.

## Define an SLO

```sh
gregale alert slo create --app shop --name checkout --objective 99.9
gregale alert slo create --app shop --name fast-pages --sli latency \
  --latency-threshold-ms 250 --objective 99.5 --window-days 7
gregale alert slo list --app shop
gregale alert slo delete --app shop checkout
```

The API equivalent is `POST /v1/apps/{slug}/slos`; `GET`, `GET .../{id}` and
`DELETE .../{id}` read and remove definitions.

An SLO cannot be edited, and an alert rule or release gate cannot be moved to
another SLO. To change one:

1. Create a new SLO under a new name. It starts with an empty window.
2. Create new alert rules for it.
3. Delete each release gate that uses the old SLO and create it again with the
   new one. The old SLO cannot be deleted while a gate uses it (`409`).
4. Delete the old SLO. **This also deletes its alert rules.**

| Field | Values |
|---|---|
| `sli` | `availability`: share of non-5xx responses among 2xx and 5xx responses (4xx are the client's error and do not count). `latency`: share of requests that finish within the threshold and do not fail; a fast 5xx counts against the budget. |
| `latency_threshold_ms` | Latency SLI only (a WebSocket, a server-sent event stream or another long-lived response counts the time until its response headers, not how long it stays open): 5, 10, 25, 50, 100, 250, 500, 1000, 2000, 5000 or 10000. These are the gateway's histogram buckets, so attainment is counted exactly rather than estimated. |
| `objective_pct` | 90 to 99.99, at most two decimals. |
| `window_days` | 7 or 30; the budget is measured over this rolling window. |

## Check the error budget

```sh
gregale alert slo status --app shop checkout
```

```
checkout — 99.9% available over 30 days
  Attained:          99.950% (2398800 of 2400000 requests)
  Budget remaining:  50.000%
  Burn rate:         0.80× (1h) · 1.10× (6h)
  History:           720 of 720 hours since 2026-09-09T12:00:00Z
```

- **Budget remaining** is 100% when nothing failed, 0% when failures have used
  the whole budget, and negative once the objective is missed for the window.
- **Burn rate** compares the recent failure rate with the rate that would use
  exactly the whole budget over the window: 1× is on pace, 14.4× spends a
  30-day budget in about two days. Burn rates are live; the budget moves in
  whole hours.
- **History** counts completed hours Gregale has recorded. A new SLO's window
  starts at the hour it was created and grows to the full window. Hours missed
  during a metrics outage are recovered automatically for up to 14 days;
  fewer recorded than expected hours means a gap older than that, which is
  left out rather than guessed.

`GET /v1/apps/{slug}/slos/{id}` returns the same figures in `status`.

## Alert on an SLO

Two alert metrics watch one SLO, named with `slo_id` (`--slo` in the CLI):

```sh
# Page when the budget is burning fast: both the last hour at 14.4x and the
# last six hours at 6x the sustainable rate.
printf '%s\n' "$ALERT_SECRET" | gregale alert create --app shop --name "checkout burning" \
  --metric slo_budget_burn --slo checkout --comparison gt --threshold 14.4 --window-spec 1h \
  --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin

# Warn when less than a quarter of the window's budget is left.
printf '%s\n' "$ALERT_SECRET" | gregale alert create --app shop --name "checkout budget low" \
  --metric slo_budget_remaining_pct --slo checkout --comparison lt --threshold 25 --window-spec 1h \
  --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

- `slo_budget_burn` is the 1-hour burn rate, with the 6-hour rate scaled onto
  the same threshold, so `gt 14.4` fires only when both windows burn fast. A
  short spike that has already passed, or a slow leak, stays below it. A
  window with fewer than 20 requests reads as no burn, so one failed request
  on a quiet app does not alert. This is
  the same shape as the fixed `slo_burn_rate` alert, measured against your
  own objective.
- `slo_budget_remaining_pct` is the budget-left figure from
  `gregale alert slo status`. With no traffic in the window the rule is `unknown` rather than
  reading as 100%.
- The rule's `window_spec` is required but ignored: the SLO defines the
  windows. Deleting the SLO deletes its alert rules.

Without a rule, Gregale emails the app's owner when an SLO burns at 14.4x or
more, at most once a day per SLO. An enabled `slo_budget_burn` rule on the SLO
replaces that email; a budget-remaining rule does not.

The dashboard's app page lists every SLO with its budget left and current
burn rate under **Your SLOs**.

An app can hold up to 10 SLOs. SLOs are available on Hobby and above, like
the per-app metrics they are computed from. SLOs cover the whole app; route
SLOs are a planned follow-up.
