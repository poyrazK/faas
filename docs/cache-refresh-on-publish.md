# Refresh cached routes after you publish content

After you publish a new price list or catalog, replace the cached responses for
a few routes at once. Each gateway switches every selected route together once
all the replacements are ready, so visitors never see a mix of old and new.

## Refresh a group of routes

Open **Wakes → Cache activity → Refresh on publish**, choose a hostname and
select up to four more routes.

- A group covers up to five exact public GET paths on one app and hostname.
- Each route's cache rule needs a positive freshness window and no conditions
  or header variants.
- Gregale accepts a complete, cacheable HTTP 200 response of up to 128 KiB.

While Gregale checks the replacements, the previous responses keep their
normal expiry. If a route fails, the receipt names it and the previous copies
stay. A later publish can replace one route of the group while the others
keep their cache windows.

## Let the refresh wake the app

By default the refresh waits up to 15 minutes for a running instance. To let
it start a parked app, select **Allow this refresh to wake a parked app**. The
first route can trigger one wake. The receipt shows whether the group woke the
app and how long the gateways took to confirm it.

## Check the content version

Enter an **Expected release ID** to make sure the app is serving the content
you just published. Every selected route must return one `X-Content-Version`
response header with that ID. IDs are case-sensitive, up to 128 visible ASCII
characters, with no commas.

If a route returns a different ID, or no valid version header, the receipt
names the path and shows the expected ID, and the ID the app returned when
there is one. The existing responses keep their normal expiry.

## Recheck what the gateways hold

Once a verified publish is confirmed, open its receipt and choose **Recheck
cached release** (for a group, pick one route first). Gregale shows which
gateways hold the expected version. A copy can be fresh and still show
**Version mismatch**; results also show missing copies, unknown versions and
unavailable gateways. **Recheck all published routes** shows one result per
route of a group.

These rechecks leave the app parked and the cache untouched.

## Keep checking the route later

Choose **Save route as a cache check** on a confirmed, version-verified
receipt. Gregale copies the hostname, route, cache rule and verified version
into **Wakes → Cache activity → Saved cache checks**. If the route already has
a check with a different expected version, choose **Update expected version**
or **Keep saved version**. See [Inspect the cache without waking your
app](cache-inspect-without-waking.md).

## Undo the last publish

When you enter an expected release ID, select **Keep the previous verified
release for undo**. Gregale keeps a snapshot of the previous confirmed release
for the same hostname and set of rules, if it can still be replayed.

After the new release is confirmed, its receipt shows the previous release,
its age and when undo expires. Choose **Undo last cache publish** and confirm.
Gregale applies the saved responses at every gateway without waking the app
and issues a new receipt. The restored responses keep their original age and
expire together within the shortest freshness window of the selected rules.

Undo is available for up to five minutes after confirmation, and never more
than 15 minutes after the previous publish. A purge, an overlapping publish or
a change to a selected cache rule ends it. Fix the app before the restored
responses expire and normal cache fills resume.

## Related

- [Refresh and verify the cache from CI](cache-ci.md)
- [Refresh the cache after a production deploy or rollback](cache-after-deploy.md)
- [Refresh on publish](cache.md#refresh-on-publish)
