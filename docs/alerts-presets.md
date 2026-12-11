# Turn on an alert with a preset

A preset is a ready-made alert rule: the metric, comparison, threshold, window
and cool-down are chosen for you, and you pick where the notice goes. Alerts
need the Hobby plan or above.

## See the presets

```bash
gregale alert preset list
```

Presets cover availability, latency, error rate, out-of-memory kills,
certificate expiry, quota, spend, failed boots and job runs, and missed cron
runs. Treat a preset as a starting point; you can change its threshold and
window afterwards.

## Enable one

Send it to a [notification channel](alerts-channels.md) (Slack, PagerDuty or
email), so you need no receiver of your own:

```bash
gregale alert preset enable availability --app shop --channel OPS_SLACK_ID
```

Or to a webhook you run, passing the signing secret on stdin so it stays out
of your shell history:

```bash
printf '%s\n' "$ALERT_SECRET" | gregale alert preset enable availability --app shop \
  --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

The receiver should [verify each delivery](alerts-webhooks.md) before it acts
on it.

## Check, tune or remove it

```bash
gregale alert list --app shop
gregale alert update --app shop --threshold 2 --cooldown-minutes 60 ALERT_ID
gregale alert delete --app shop ALERT_ID
```

The cool-down (15 minutes by default, 5 to 1,440) limits repeat notices for
one incident: while the metric stays in breach, the rule fires again only
after the cool-down. Once the rule recovers, the next breach is a new incident
and fires at once.

A rule on an error rate, cold-start share or latency percentile fires only
when the window holds at least 10 requests. With fewer, the rule reads
`unknown` and stays quiet, so a quiet app does not page you over one failed
request.

## Watch spend beyond your plan

The spend preset (`account_spend_eur`; the name predates USD billing, and the
threshold is in your billing currency) compares this month's charges beyond
your plan with the threshold: compute, egress once you have opted in to egress
overage, and object storage. It is the same overage the billing page shows.

## After a plan change

Rules are evaluated every minute. If your plan stops including a rule, it is
kept but stops being evaluated, and it resumes when you upgrade. Past your
plan's rule limits after a downgrade, your oldest enabled rules keep running
and the rest wait; disable the ones you can do without to choose which run.
On an organization's app, the organization's plan decides.

## Related

- [Send alerts to Slack, PagerDuty or email](alerts-channels.md)
- [Verify and handle alert webhooks](alerts-webhooks.md)
- [Alerts reference](alerts.md)
