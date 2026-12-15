# Inspect the cache without waking your app

Check whether a public URL is cached, how fresh it is and which content version
each gateway holds, all from cache metadata. These checks keep a parked app
asleep and leave the cache untouched.

## Inspect one URL

In your app's **Edge rules** tab, choose **Inspect cache without waking** for
a public GET URL on a production hostname. Gregale checks the anonymous variant, with no request headers, and reports:

- **Fresh** or **Stale**, with the copy's age, remaining freshness and whether
  it came from the gateway cache or the shared tier;
- **Missing** when no copy is stored;
- **Unavailable** when the gateways are serving a traffic split or the
  gateway cannot verify the route or read the cache.

## Save the check

After inspecting a URL, choose **Save this check**. Gregale saves the cache
rule, hostname and the exact URL, query string included. An app can keep up
to ten saved checks.

After a deploy or purge, open **Wakes → Cache activity → Saved cache checks**
and choose **Run check**. If the saved hostname or rule is no longer valid, the
result shows **Needs update** with the reason; remove the check and save a new
one. Running a saved check needs permission to configure the app, and an API
key needs `deploy:write` or `admin`.

## Check every gateway

Choose **Check all serving gateways** to compare the same URL across gateways.
The summary counts Fresh, Stale, Missing and Unavailable results and how many
gateways answered. **Gateway results** shows each gateway's check time and
cache tier. A gateway that cannot be reached, or does not answer in time,
counts as Unavailable.

## Check the cached content version

Open a saved check, choose **Edit expected content version** and enter a
case-sensitive version such as `pricing-42`. The check reads the
`X-Content-Version` response header, the same one [verified cache
publishes](cache-refresh-on-publish.md#check-the-content-version) use.

**Check all serving gateways** then shows how many cached copies match, differ
or have an unknown version. A copy with a missing or invalid version header
shows **Version unknown**. After changing the expected version, run the check
again; each result keeps the version it checked against. Clear the field and
save to stop comparing versions.

## Related

- [Refresh and verify the cache from CI](cache-ci.md)
- [Test a cache rule](cache.md#test-a-cache-rule)
- [Save a cache check](cache.md#save-a-cache-check)
