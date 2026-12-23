# Get alerted on new issues, regressions and error spikes

[Gregale Issues](issues.md) can notify you when an issue is new, comes back
after a fix, fails many times in a short window or reaches several of your
customers. Every Issues alert is delivered to an app webhook. Delivery to
chat tools is a preview for some accounts; see the
[Issues reference](issues-reference.md#slack-alerts).

| Alert | Fires when | Webhook event | Set up with |
|---|---|---|---|
| New issue, regression and other state changes | an issue is created, regresses, is resolved, reopened, assigned or ignored | `issue.created`, `issue.regressed`, `issue.resolved`, `issue.reopened`, `issue.assigned`, `issue.ignored` | the webhook alone |
| Event frequency | an issue records N events within a window | `issue.frequency_threshold_reached` | `gregale debug issue frequency set` |
| Customer impact | verified customers in 24 hours reach a threshold | `issue.impact_threshold_reached` | `gregale debug issue impact-alert` |
| Compound | events **and** verified customers reach thresholds in one window | `issue.compound_threshold_reached` | `gregale debug issue compound-alert set` |

## Send Issues alerts to a webhook

Subscribe an app webhook to the events you want:

```sh
gregale webhook create --app exports --target-url https://alerts.example.com/gregale \
  --event issue.created --event issue.regressed \
  --event issue.frequency_threshold_reached
```

The command prints a signing secret once; use it to verify deliveries. Each
payload carries the issue, a transition ID and the details of what fired.
Deliveries are signed and retried at least once, so deduplicate by delivery ID.
See [Webhooks](webhooks.md).

A regression is a resolved issue failing again in the release that contains the
fix, or a newer one. Resolve issues against the fixing deployment so
`issue.regressed` means what it says:

```sh
gregale debug issue resolve ISSUE_ID --app exports --release FIXED_DEPLOYMENT_ID
```

## Alert when an issue spikes

A frequency rule fires when one issue records at least a number of events
within a window. For example, 50 events in five minutes in production, at most
once every 30 minutes per issue:

```json
{
  "expected_revision": 0,
  "rules": [{
    "key": "production-burst",
    "enabled": true,
    "environment": "production",
    "minimum_events": 50,
    "window_seconds": 300,
    "cooldown_seconds": 1800
  }]
}
```

```sh
gregale debug issue frequency set --app exports --rules-file frequency.json
gregale debug issue frequency get --app exports
```

`set` replaces the whole rule set and prints the new revision; pass that
revision as `expected_revision` on the next change, or the write is refused
with `409`. Leave `environment` empty to match every environment. All rules
are checked separately and each has its own cooldown per issue.

An app can have up to ten rules. Windows run from 60 seconds to 24 hours,
thresholds from 1 to 100,000 events and cooldowns from 60 seconds to seven
days. Rules count stored occurrences, so sampled-out or rejected events don't
count, and there is no "recovered" notification. You can manage the same rules
under **Event-frequency alerts** on the app's Issues page.

## Alert when customers are affected

```sh
gregale debug issue impact-alert --app exports --min-customers 5
gregale debug issue impact-alert --app exports                    # read the policy
gregale debug issue impact-alert --app exports --min-customers 0  # turn it off
```

The alert fires when an issue's verified customers in the last 24 hours go from
below the threshold to at or above it. Verified customers are requests Gregale
authenticated itself, through a Gregale API consumer key or a platform tenant
credential. If your app authenticates its own users, it has no verified
customers and this alert never fires; use a frequency rule instead. See
[Customer impact](issues.md#customer-impact).

## Alert on events and customers together

A compound rule needs both an event count and a verified-customer count in the
same window. For example, 20 events and three customers in ten minutes in
production:

```sh
gregale debug issue compound-alert set --app exports --expected-revision 0 \
  --key production-impact --env production --minimum-events 20 \
  --minimum-customers 3 --window-seconds 600 --cooldown-seconds 1800
```

Check a draft rule against a real issue before saving it. Preview changes
nothing and reports each condition and whether the rule would fire:

```sh
gregale debug issue compound-alert preview --app exports --issue ISSUE_ID \
  --key production-impact --env production --minimum-events 20 \
  --minimum-customers 3 --window-seconds 600 --cooldown-seconds 1800
```

```json
{
  "observed_events": 23,
  "identified_customers": 3,
  "events_matched": true,
  "customers_matched": true,
  "cooldown_ready": true,
  "allowed": true,
  "reason": "eligible"
}
```

Read the rules with `gregale debug issue compound-alert get --app exports` and
remove one with
`gregale debug issue compound-alert delete --app exports --expected-revision 1 --key production-impact`.
`--minimum-customers 0` makes a rule count events only. Up to ten rules per
app.

## Quiet an issue

Ignoring an issue silences its frequency, customer-impact and compound alerts
until the date you choose, at most 90 days ahead. Occurrences keep counting:

```sh
gregale debug issue ignore ISSUE_ID --app exports --until 7d
```

## Related

- [Gregale Issues](issues.md): triage and regressions.
- [Route issues to owners](issues-ownership.md): assign new issues
  automatically.
- [Alerts](alerts.md): app-wide alerts beyond Issues.
- [Issues reference](issues-reference.md#notifications-and-recovery): every
  alert option.
