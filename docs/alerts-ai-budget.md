# Get alerted when an AI budget is nearly spent

The [AI gateway](ai-gateway.md) records a budget alert when an integration
reaches 80% and 100% of a budget. Those alerts go to the app's webhooks as
`outbound.ai_budget.threshold`. To get them by email, Slack or PagerDuty
instead, add an `ai_budget_alerts` rule.

## Set a budget

```bash
gregale ai policy <id> --daily-tokens 2000000 --daily-cost 25
```

## Create the rule

```bash
gregale alert create --app shop --name "AI budget" \
  --metric ai_budget_alerts --comparison gt --threshold 0 --window-spec 15m \
  --channel OPS_EMAIL_ID
```

The preset "AI budget threshold" creates the same rule, `gt 0` over 15 minutes.

The rule counts the thresholds crossed within the window by the AI gateway
integrations bound to the app: 80% and 100% of an integration's daily token or
cost budget or monthly cost budget, and of the per end user, per tag and app
budgets. Another app's own budget is not counted. The app's
`outbound.ai_budget.threshold` webhook is still sent.

The rule delivers to [notification channels](alerts-channels.md) only and
accepts windows `5m`, `15m`, `1h`, `6h` and `24h`. It needs the AI gateway
enabled for the account.

## When it fires

The notice lists up to five crossings: the integration, the budget, how much
of it was used and, for a per end user or per tag budget, whose. To see the
recorded alerts and usage:

```bash
gregale ai alerts <id>
gregale ai usage <id>
```

## Related

- [AI gateway](ai-gateway.md)
- [Send alerts to Slack, PagerDuty or email](alerts-channels.md)
- [Alerts reference](alerts.md#ai-budget-alerts)
