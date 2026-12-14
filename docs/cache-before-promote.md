# Prepare the cache before you promote a release

With a [production cache plan](cache-after-deploy.md) saved, Gregale can check
a release's cached routes before it takes traffic, and stage fresh responses so
the first visitors after the cutover get cache hits instead of waking the app.

## Check a release before promoting it

Open a ready release with no traffic and select **Check cache before
promoting**. Gregale requests the saved GET paths anonymously from an
already-running instance of that release, on the production hostname. The
report sits beside **Promote** and explains route failures such as a cookie, a
private cache header or a response over the refresh limit. It leaves the live
cache untouched. Run it again if the plan changes.

If no instance is running, select **Start candidate and check**. Starting the
release can use billable compute. If the start times out, **Check again**
shows whether it has become ready since.

## Prepare the cache, then promote

Once every saved route passes, select **Prepare cache for promotion**. Gregale
captures fresh responses from the release and holds them privately. Use
**Promote** before the expiry shown. Each gateway serves the group once it sees
that exact deployment take all production traffic.

An app can hold one preparation for up to two minutes, bounded by the shortest
freshness window in the group. A changed plan, a purge or an expired
preparation falls back to the saved refresh plan.

## Prepare and promote in one step

Open **Promote** on a ready release with no traffic and choose **Prepare cache
and promote**. Gregale checks the release, captures the saved routes and stages
them on every serving gateway; the dialog shows how many gateways are ready.

If the preparation expires, changes or misses its deadline, traffic stays where
it is. **Retry preparation** checks the routes again, and **Promote with
regular refresh** promotes and applies the saved refresh plan after cutover.

**Production cache refresh** on the deployment then shows the estimated fresh
cache hit rate and app wakes for eligible GETs in the first minute after
cutover.

## Prepare the cache for the last canary step

In the plan, choose a policy under **Final canary step**. Gregale checks the
saved routes once the canary serves traffic; the rollout's **Early cache check**
shows each route, and **Rerun cache check** runs it again. Near the end of the
final canary stage, Gregale stages responses from the release and the rollout
shows **Cache ready until**. Before moving to 100%, it checks approvals,
health, freshness and gateway readiness. If the early preparation failed or
expired, it tries one fresh capture once the final checks pass, then applies
the policy you chose.

- **Prepare before 100% and hold the split if preparation fails** keeps the
  canary split. **Review cache hold** shows the reason and the ways to
  continue.
- **Prepare before 100% and continue if preparation fails** lets the canary
  reach 100% once the release gates pass, with the ordinary refresh settings.

After a hold, choose **Retry cache preparation** once the issue is fixed, or
**Continue with regular refresh** for this release. Selected Slack or email
channels get one alert per hold that needs action, and the rollout timeline
records the hold, your choice and how the release reached 100%.

## Schedule a release with a prepared cache

Choose **Schedule rollout** on a release with no traffic, select **All traffic
at once** and turn on **Prepare cache at cutover**. Gregale tries to capture
the saved routes in the 30 seconds before the scheduled time and rechecks the
release gates, freshness and gateway readiness at cutover. The schedule pins
the deployment and the saved plan version, shows how many gateways are ready,
and afterwards records the planned and actual start and the cache outcome.

- **Hold release and notify**, the default, keeps the release without traffic
  and alerts the schedule's channels if preparation cannot finish.
- **Continue with regular refresh** lets the release start when only cache
  preparation failed.

**Start the candidate before cutover**, off by default, lets Gregale start a
parked release for the capture, which can use compute. Moving or canceling a
schedule discards its unused preparation. If the saved plan changed, choose
**Use current saved cache plan** when moving the schedule.

## Related

- [Refresh the cache after a production deploy or rollback](cache-after-deploy.md)
- [How the default canary decides](rollouts-automatic-canary.md)
- [Check cache before promoting](cache.md#check-cache-before-promoting)
