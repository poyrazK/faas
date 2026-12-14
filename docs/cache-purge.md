# Purge cached responses

Purge an app's cached responses when content changes before the cache would
expire on its own, for example when prices change.

## Purge everything or a path

Purge every cached response of an app:

```sh
gregale edge cache purge shop
```

Purge matching normalized paths:

```sh
gregale edge cache purge shop --path '/products/*'
```

For a rule that matches one exact path, **Purge this path** in **Wakes → Cache
activity** does the same and shows a receipt.

## Purge by tag

For content that appears on several routes, have the app mark cacheable
responses with a `Cache-Tag` header:

```
Cache-Tag: product:42, collection-winter
```

Gregale stores the tags with the entry and removes the header from the
response the client sees. Then purge every entry carrying a tag, whatever its
path:

```sh
gregale edge cache purge shop --tag product:42
```

Tags are case-insensitive ASCII identifiers using letters, digits, `-`, `_`,
`.`, `:` or `/`. A response may carry up to 32 distinct tags, each at most 128
bytes, in at most 2 KiB of `Cache-Tag` values. Invalid tags make the response
ineligible for caching. `--tag` and `--path` cannot be combined.

## Confirm every gateway applied it

A purge is asynchronous and durable: the command records it, and gateways apply
it from a replayable ledger, so a missed notification never leaves stale
entries behind. `GET /v1/apps/{slug}/policy/status` shows progress in its
`response_cache` component: `active` means every serving gateway has applied
it, `pending` means at least one is still behind.

Once it is applied, check a URL with **Test this URL** in the **Edge rules**
tab, or run a [saved cache check](cache-inspect-without-waking.md#save-the-check).

## Other things that clear the cache

Changing a cache rule and deploying both invalidate the affected entries.
Purges apply to every cache tier.

## Related

- [Refresh cached routes after you publish content](cache-refresh-on-publish.md)
- [Purge entries](cache.md#purge-entries)
