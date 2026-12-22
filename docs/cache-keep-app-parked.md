# Serve cached responses without waking a parked app

By default, a stale cached response is refreshed in the background, and that
refresh can wake a parked app. Limit refreshes to times the app is already
running, then watch the **Wakes** tab to see what still wakes it.

## Start from a suggested rule

Open your app's **Wakes** tab. The **What keeps it awake** panel offers
**Review cache rule** for routes the Route Advisor has drafted a rule for.
Review the freshness window, how often responses changed, the share of
anonymous requests and the matching hostnames. Save the drafts, then enable
them from the app's **Edge rules** tab.

## Refresh only while the app is running

Turn on **Refresh only while the app is running** on a cache rule, or from a
linked app:

```sh
gregale edge cache GET /api/pricing for 30s \
  --stale-while-revalidate 2m \
  --stale-if-error 0s \
  --refresh-only-when-awake
```

Give it a positive stale-while-revalidate window and set stale-if-error to 0.

This rule serves an entry for up to 150 seconds after it was stored. After 30
seconds, a request can refresh it in the background if the deployment is
already running. While the deployment is parked, the gateway keeps serving the
stored copy until its lifetime ends. A miss, an expired entry or a purge lets
the next request wake the app and fetch a fresh copy.

## See what the cache did

In **Wakes**, **Cache activity** shows the last 24 hours for each rule:

- **Edge responses**: fresh and stale copies served by the gateway.
- **Origin requests**: forwarded attempts, retries and background refreshes.
- **Refresh wakes**: background refreshes that woke the app. Wakes from
  explicit publishes are recorded separately.
- **Top bypass reason**: the most common reason a request skipped the cache.

Counts are rounded from sampled gateway counters. **Test this URL** and
synthetic route probes are left out. A dash means no count is available.

**Compare awake time** shows app-wide billed GB-hours in the 24 hours before
and after you enabled a rule. It needs complete request telemetry, at least 20
requests in each window and no more than a 20% change in volume.

## See why requests woke the app

Open **Why requests woke the app** in a rule's **Request wakes** column:

- **Expired copy**: the gateway found a copy past its serving window. Review
  the rule's freshness and stale windows.
- **No usable copy found**: no reusable response was stored. The route may
  need a [refresh after publish or deploy](cache-refresh-on-publish.md).
- **Cache store unavailable**: a shared cache read failed. Check cache
  availability before changing the rule.
- **Unknown**: incomplete evidence, or wakes recorded before this breakdown
  existed.

## Get alerted when refreshes wake the app

Choose **Create wake alert** on the rule in **Cache activity**. The form starts
at three refresh wakes in one hour. Set the threshold and window, pick
notification channels or a webhook, and add the rule. Only wakes caused by
background cache refreshes count, and channels send a recovery notice when the
count falls below the threshold. Gregale pauses the alert while telemetry is
missing.

## Compare before and after the switch

After switching **Refresh only while the app is running** on or off, choose
**Compare refresh settings** on the rule. Gregale shows background refresh
wakes, wakes from eligible GET requests and eligible GET volume for two full
24-hour windows around the switch, skipping the hour it happened. Each window
needs at least 20 eligible GETs, with volume within 20% of the earlier window.

**Collecting data** means the first full day after the switch is not over yet.
**Traffic changed** shows both volumes when they differ too much for a fair
comparison.

## Related

- [Cache a public API route at the edge](cache-create-rule.md)
- [Keep the app parked during refresh](cache.md#keep-the-app-parked-during-refresh)
