# Get alerted when your app fails to start

An app that crashes on start (a missing secret, a bad config, a failed
migration) can still answer some requests between attempts, so the
availability and error-rate alerts may stay quiet while visitors wait on
failed wakes. `boot_failures` counts the times the app's instances failed to
start within the window.

## Turn on the preset

```bash
gregale alert preset enable boot_failing --app shop --channel OPS_SLACK_ID
```

It fires at 3 failed boots in 15 minutes and waits 60 minutes before firing
again.

## Or set your own threshold

```bash
gregale alert create --app shop --name "Boot failures" \
  --metric boot_failures --comparison gte --threshold 5 --window-spec 1h \
  --channel OPS_SLACK_ID
```

The rule needs an app. Boots of a canary's mirrored candidate do not count.

## What the notice says

It lists the newest failed boots it counted, up to 5, each with when it
failed, the deployment and the node. Use the deployment to read its logs:

```bash
gregale logs shop --deployment DEPLOYMENT_ID
gregale debug status shop
```

If the logs show a missing secret, set it with `--restart` so running
instances pick it up now ([secrets](secrets.md)):

```bash
gregale env set --app shop DATABASE_URL="$DATABASE_URL" --restart
```

## Related

- [Get alerted when your app runs out of memory](alerts-out-of-memory.md)
- [Send alerts to Slack, PagerDuty or email](alerts-channels.md)
- [Alerts reference](alerts.md#boot-job-and-cron-failures)
