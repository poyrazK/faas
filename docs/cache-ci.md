# Refresh and verify the cache from CI

After your pipeline publishes new content at the app, refresh the cached routes
and wait until every serving gateway has the new version. Then check it again
later without waking the app.

## Refresh and wait for confirmation

Run this after the app serves the new content:

```sh
gregale edge cache refresh shop \
  --path /api/pricing --path /api/plans \
  --expect-release pricing-42 --retain-previous --wait 2m
```

- Repeat `--path` for up to five exact GET routes. The CLI finds their rules
  for the app's Gregale hostname, or for the verified hostname you pass with
  `--host`. If several rules match, pass the rule IDs with `--rule`.
- `--expect-release` requires each route's `X-Content-Version` header to equal
  that ID. A mismatch reports the route and both IDs.
- `--allow-wake` lets the refresh wake a parked app.
- `--retain-previous` keeps the previous verified release for
  [undo](cache-refresh-on-publish.md#undo-the-last-publish).

The command waits two minutes by default and succeeds once the serving
gateways confirm the receipt. `--wait 0` returns the accepted receipt at once.
With `--json`, the output includes `id` (the receipt) and `rule_id`.

## Resume after a timeout

A wait timeout exits with status 124 and prints the receipt and the command to
resume it:

```sh
gregale edge cache refresh shop --rule "$RULE_ID" --receipt "$RECEIPT_ID"
```

Rerunning the same verified publish reuses its request key within the API's
idempotency window. Pass a new `--idempotency-key` to make a separate attempt,
and the same explicit key on retries of an unverified publish.

## Verify the cached release

Check a confirmed receipt from a publish with `--expect-release`, using the
`rule_id` and `id` from the refresh output:

```sh
gregale edge cache verify shop --rule "$RULE_ID" --receipt "$RECEIPT_ID" --json
```

Gregale reads cache metadata for every route of the receipt on every serving
gateway, so a parked app stays asleep. Fresh and stale copies can both match.

To also require at least 30 seconds of freshness on every gateway, and retry
temporary gateway failures for up to 45 seconds:

```sh
gregale edge cache verify shop --rule "$RULE_ID" --receipt "$RECEIPT_ID" \
  --min-fresh-for 30s --wait 45s --json
```

| Exit code | JSON status | Meaning |
| --- | --- | --- |
| 0 | `verified` | Every serving gateway reports the expected version for every route and meets any freshness threshold. |
| 10 | `mismatch` | At least one gateway reports a different version. |
| 11 | `incomplete` | The check lacks observations needed to verify every gateway. |
| 12 | `freshness_failed` | At least one matching copy is stale or falls below the freshness threshold. |

`--min-fresh-for` takes a positive duration, rounded up to whole seconds. With
it, a matching copy that is stale or has too little time left fails, and a
fresh copy whose remaining freshness is unknown counts as incomplete. The JSON
report includes the hostname, the expected version and each route and
gateway result; `min_fresh_for_seconds` records the threshold and each
gateway's `result.fresh_for_seconds` estimates the freshness left.

A mismatch wins over a freshness failure, which wins over an incomplete check.
A mismatch or freshness failure returns at once; an incomplete check retries
only while its gaps are temporary gateway failures. If the `--wait` budget runs
out, the command exits `11` with `attempts`, `timed_out: true` and the latest
observations. The `--wait` budget starts after Gregale reads the receipt.
The default `--wait 0` runs one check.

After a gateway is removed or changes address, checks can stay incomplete for
up to ten minutes. During a rolling upgrade they stay incomplete while any
serving edge cannot be reached.

## Publish from a CMS or another integration

Call the API with a deployment-scoped Gregale token and an idempotency key.
Use the app slug and the ID of the first cache rule, and list the others in
`additional_rule_ids` (leave it out to refresh one route):

```sh
curl -X POST "https://gregale.dev/v1/apps/shop/edge-rules/$CACHE_RULE_ID/cache-refresh" \
  -H "Authorization: Bearer $GREGALE_TOKEN" \
  -H "Idempotency-Key: pricing-release-2026-11-26" \
  -H "Content-Type: application/json" \
  -d '{"host":"shop.example.com","allow_wake":false,"additional_rule_ids":["11111111111111111111111111111111"],"expected_release_id":"pricing-42"}'
```

Poll the same path with GET and `receipt_id` set to the returned ID. The
receipt moves through `queued`, `waiting_for_app` if needed, `refreshing` and
`publishing`. `active` with `confirmed_at` means the gateways applied it; a
`failed` receipt has a reason and, when known, the failing path.

To keep the previous release for undo, send `"retain_previous": true` with
`expected_release_id`. A confirmed receipt that can be undone includes `undo`.
To restore it, POST to the same endpoint with an idempotency key and only
`{"undo_receipt_id":"<confirmed-publish-id>"}`, then poll the new receipt.

## Related

- [Refresh cached routes after you publish content](cache-refresh-on-publish.md)
- [Wait for cache confirmation in CI](cache.md#wait-for-cache-confirmation-in-ci)
- [Verify the current cached release in CI](cache.md#verify-the-current-cached-release-in-ci)
