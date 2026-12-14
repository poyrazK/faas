# Refresh the cache after a production deploy or rollback

Save a production cache plan once, and Gregale refreshes your most important
cached routes every time a new deployment takes production traffic.

## Save the plan

In **Wakes → Cache activity**, select **Refresh after deploy**. Save one
production hostname and up to five exact public GET cache rules. The plan
starts with the next full production cutover. Before publishing the group,
Gregale checks that every response comes from the promoted deployment.

If the promoted instance is not running, the refresh waits up to 15 minutes.
Enable **Allow a wake** to let it start the deployment. If production moves to
a newer deployment while it waits, Gregale closes the older refresh. Save the
plan again after changing a selected rule, and use **Turn off** to stop
automatic refreshes.

## Follow a refresh

The deployment page shows **Production cache refresh**, with gateway
confirmation and, when known, the route that failed.

Choose Slack or email channels under **Notify if a production refresh fails**.
Each notice names the deployment, the reason and any failed path, and links to
the attempt. **Retry refresh** on the release page runs the same routes again,
with the saved wake setting, while the deployment still serves all production
traffic.

## Refill hot routes after a wake

Enable **Refresh hot routes after a wake** in the plan. After a production
request wakes the app, Gregale refills missing or nearly expired responses for
the saved routes from that same instance, within the time it is awake anyway.
Each wake gets one pass of up to five seconds. Once it has seen three cache-miss
wakes in 24 hours, Gregale refills the routes that caused the most wakes first.

**Cache activity** shows refreshed and skipped routes, the extra requests to
your app, and wakes per 1,000 eligible GETs. **Pause after-wake refill** stops
refills for one route while keeping it in the plan for cutovers. Gregale
suggests a pause when 10% or fewer of at least 20 refills were used while
fresh. **Compare pause impact** then compares two 24-hour windows around the
pause.

## Undo a cache refresh from the deployment

Enable **Keep an eligible previous snapshot for undo** in the plan to restore
the previous confirmed group from the deployment page.

## What happens on a rollback

Traffic returns to the release you roll back to as soon as it is ready, and
each gateway uses that release's cache entries once it switches. If the plan
keeps the previous snapshot, Gregale restores that release's verified
responses when they are still fresh and the rules allow it. Otherwise it
refreshes the saved routes in the background with your saved wake setting.

The rollback receipt shows **Restoring cache**, **Cache restored** or the
progress of the refresh.

## Related

- [Prepare the cache before you promote a release](cache-before-promote.md)
- [Refresh after production deploy](cache.md#refresh-after-production-deploy)
- [Roll back to an earlier revision](rollback-to-revision.md)
