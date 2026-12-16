# Get alerted when your app runs out of memory

When an instance uses more memory than the app is given, the kernel kills it.
A live release keeps serving (the instance is replaced and the next request
starts a new one), but requests in flight fail. The `oom_kills` metric counts
those kills so you hear about them.

## Create the rule

```bash
gregale alert create --app shop --name "Out of memory" \
  --metric oom_kills --comparison gt --threshold 0 --window-spec 1h \
  --channel OPS_EMAIL_ID
```

This fires on any kill within an hour. One kill now and then can be a traffic
spike; to hear only about repeated kills, raise the threshold:

```bash
gregale alert create --app shop --name "Repeated out of memory" \
  --metric oom_kills --comparison gte --threshold 3 --window-spec 6h \
  --channel OPS_EMAIL_ID
```

The rule needs an app and accepts every window. Use `--channel` for Slack,
PagerDuty or email ([channels](alerts-channels.md)), or a webhook.

## When it fires

See the kills, the app's peak memory and what to change:

```bash
gregale debug status shop
```

```text
Out of memory     11:50:02  peak 600 MB, plan 512 MB  deployment 3f2a9c41  (instance replaced)

Memory:
  • raise the app's memory from 512 MB to at least 608 MB, e.g. `gregale app <app> --ram 1024` (your account plan sets the per-app maximum)
  • trim in-memory state (caches, buffers, large request bodies held in memory)
```

Then either give the app more memory, up to your plan's per-app maximum, or
reduce what it holds in memory. A deployment that runs out of memory while it
is still starting or rolling out fails instead, and your previous release keeps
serving.

## Related

- [Check an app and explain a rollback](debug-status.md#is-my-app-ok)
- [Get alerted when your app fails to start](alerts-boot-failures.md)
- [Alerts reference](alerts.md#out-of-memory-kills)
