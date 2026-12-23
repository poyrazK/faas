# What browsers see while an app wakes

When someone opens a parked app in a browser and the wake takes more than 1.5
seconds, Gregale shows a short "Waking up your app…" page instead of a blank
tab. The page loads your app by itself as soon as it's ready. API clients never
get this page; they wait for the wake and receive your app's response.

## Which requests get the page

Gregale serves the waking page only to a browser opening a page, and only while
a wake is still running after 1.5 seconds. The request must:

- be a `GET` or `HEAD`;
- accept HTML (`Accept: text/html`); and
- be a page navigation: when the browser sends `Sec-Fetch-Mode` and
  `Sec-Fetch-Dest`, they must be `navigate` and `document`.

Everything else waits for the wake as usual and gets your app's response:
`fetch()` and XHR calls from a page, `POST` and other methods, API clients,
`curl` and health checks. They wait within the cold-wake queue limits
(`wake_max_queue_depth` and `wake_max_queue_wait_seconds`) in your
[scaling policy](scaling-policy.md).

If the wake finishes within 1.5 seconds, the browser gets your app's response
directly and never sees the page.

## What the page does

The page is a plain `200 OK` HTML document with no data from your app. It
checks the original URL again every second or so and, once your app answers,
loads it in place with the same URL, so the visitor ends up on the page they
asked for without reloading. Without JavaScript, the page refreshes itself
every second.

Its response headers keep it out of caches and search results:

| Header | Value |
|---|---|
| `Cache-Control` | `no-store` |
| `X-Robots-Tag` | `noindex, nofollow, noarchive` |
| `x-faas-wake-page` | `1` |
| `X-Faas-Wake-Id` | the ID of the wake, when it has one |

Use `x-faas-wake-page: 1` to tell the waking page apart from your app's own
response, for example in a browser test or a synthetic monitor.

## See when visitors got the page

The wake timeline records a `wake.page_served` event for a wake that showed
the page, once per wake however often the browser refreshed:

```sh
gregale app wake-timeline my-api
```

See [the wake timeline](wake-timeline.md) for what else it shows.

## Fewer visitors on the waking page

The page appears only when a wake takes longer than 1.5 seconds, usually a
cold boot without a snapshot. To make that rarer:

- [make the first request after a wake faster](scale-to-zero-faster-wakes.md);
- [keep instances warm](scale-to-zero-keep-warm.md) during busy hours; or
- [wake the services an app calls](service-wake-ahead.md) together with it.

## Related

- [How scaling to zero works](cold-wake.md)
- [The wake timeline](wake-timeline.md)
- [Make the first request after a wake faster](scale-to-zero-faster-wakes.md)
- [Keep instances warm](scale-to-zero-keep-warm.md)
