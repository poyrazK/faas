# Send alerts to Slack, PagerDuty or email

Notification channels deliver alerts without a webhook receiver of your own.
Add a channel once per account, test it, then point rules at it.

## Add a channel

```bash
# Slack: create an incoming webhook in Slack, then paste its URL.
printf '%s\n' "$SLACK_WEBHOOK_URL" | gregale alert channel create --name ops-slack --kind slack --secret-stdin
# PagerDuty: an Events API v2 integration key from the service's Integrations tab.
printf '%s\n' "$PD_ROUTING_KEY" | gregale alert channel create --name oncall --kind pagerduty --secret-stdin --pagerduty-region eu
# Email: your account's own address.
gregale alert channel create --name me --kind email --email you@example.com
```

- Slack URLs must start with `https://hooks.slack.com/services/`.
- The Slack URL and PagerDuty key are sealed at rest and never shown again;
  `list` shows a short hint instead.
- An email channel can only send to your account's own address, once it is
  verified. It follows the account when you change your address.

## Test it

```bash
gregale alert channel test CHANNEL_ID
gregale alert channel list
```

`list` shows each channel's last successful delivery or last error, so a
revoked Slack webhook shows up before an incident does. An account can send 10
test messages a minute; more return `429 notification_channel_test_rate_limited`.

## Point rules at it

Pass `--channel` (repeatable, up to five). A rule with a channel needs no
webhook:

```bash
gregale alert create --app shop --name "checkout errors" --metric error_rate_pct \
  --comparison gt --threshold 5 --window-spec 5m --channel OPS_SLACK_ID --channel ONCALL_PD_ID
gregale alert preset enable availability --app shop --channel OPS_SLACK_ID
```

Channels get the fire and, when the rule recovers, a resolve: PagerDuty closes
the incident the fire opened, and Slack and email get a "Resolved" message.
Each channel is delivered to on its own, so a broken Slack webhook never
delays PagerDuty or the rule's webhook. A notice a channel refuses with a 5xx
or 429 is retried while the rule is still firing, and a resolve is retried for
up to a day, so a short outage does not leave a PagerDuty incident open.

## Replace a leaked URL or key

Update the channel in place; its ID and the rules bound to it stay:

```bash
printf '%s\n' "$NEW_SLACK_WEBHOOK_URL" | gregale alert channel update CHANNEL_ID --secret-stdin
gregale alert channel update CHANNEL_ID --name ops-alerts
```

The kind never changes, and an email channel can only be renamed. A PagerDuty
key cannot be replaced while a rule using the channel is firing, because its
incident is closed with the key that opened it. Wait for the rule to recover,
or disable it, then replace the key.

## Delete a channel

Deleting a channel removes it from every rule. If it is a rule's only
destination, the delete fails with `409 notification_channel_in_use`, naming
the rules, until each gets a webhook or another channel or is deleted.

The app dashboard's Alerts panel shows where each rule delivers and each
channel's last delivery or error.

## Related

- [Turn on an alert with a preset](alerts-presets.md)
- [Verify and handle alert webhooks](alerts-webhooks.md)
- [Alerts reference](alerts.md#notification-channels)
