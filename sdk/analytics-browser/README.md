# @gregale/analytics-browser

Sends [product analytics](https://gregale.dev/docs/flags) events from a web page to
Gregale, for signed-in users and for visitors who have not signed up. It has
no dependencies and never throws into your page.

Create a browser key for the page's origin (Hobby plan or higher):

```sh
gregale insight key create shop --kind browser --origin https://shop.example
```

```ts
import { createAnalytics } from '@gregale/analytics-browser'

const analytics = createAnalytics({ key: 'gik_p_…', pageviews: true })

analytics.track('checkout_started', { plan: 'pro' })
analytics.track('order_completed', { plan: 'pro' }, 4900) // a whole number, such as cents

analytics.identify('user_17')      // at sign-in, with your own user ID
analytics.setCustomer('acct_42')   // your ID for the customer they belong to
analytics.reset()                  // at sign-out
```

Without a build step:

```html
<script type="module">
  import { createAnalytics } from 'https://esm.sh/@gregale/analytics-browser@0.1.0'
  createAnalytics({ key: 'gik_p_…', pageviews: true })
</script>
```

## Visitors and users

The first visit gets a random identifier, kept in the page's `localStorage`
(or a cookie where storage is blocked), and every event carries it.
`identify()` links it to your user, so what they did before signing in counts
as theirs in subject queries (`--unit subject`). Calling it on every page load
is fine.

Call `reset()` when they sign out, so the next person on the device is a new
visitor. Identifying a different user without it also starts a new visitor.
Tabs share the identifier: signing out in one tab also ends the user's events
in the others, and `identify()` with that user is ignored there until the tab
calls `reset()` or reloads.

Pass `persistence: 'memory'` to store nothing on the device, for example until
the visitor agrees to it. Each page load then counts as a new visitor until
they sign in. When the visitor agrees, call `createAnalytics` again with the
same key and without `persistence`: the page keeps its client and the visitor's
identifier, and starts storing it.

## Before you start

Anyone can copy a browser key, so Gregale limits what it can do:

- **Send each event name and property once from your server first**, naming a
  customer. An anonymous visitor cannot add names: until then their events are
  dropped, and new properties are left off.
- Events without a customer count per subject only, and may use at most half of
  the plan's monthly event quota.
- `set()` and the properties of `identify()` change a user's profile only after
  your server created it.
- Browser events never count in experiments.

Turn on `debug: true` while you set it up: it logs every dropped event and the
reason.

## Where visitors come from

With `pageviews`, the first `page_viewed` after someone arrives carries what
the browser knows about it:

| Property | From |
|---|---|
| `referrer` | The host of the site they came from, such as `news.example`. Left out for your own pages. |
| `utm_source`, `utm_medium`, `utm_campaign` | The campaign tags of the link they followed. A tag with an `@` is left out, because it may be an email address. |

`gregale insight setup` registers these properties. Then ask which source
brings people who sign up:

```sh
gregale insight funnel get page_viewed signup --unit subject --by property:utm_source --project my-site
```

## Options

| Option | Default | |
|---|---|---|
| `key` | required | A browser ingest key (`gik_p_…`). A server key is refused. |
| `customerRef` | none | Your ID for the customer, when you know it at load. |
| `pageviews` | `false` | Send `page_viewed` with the page's `path`, on load and on client-side navigation. The first one of a page load also carries [where the visitor came from](#where-visitors-come-from). The rest of the query string and the fragment are never sent. |
| `persistence` | `browser` | `memory` stores nothing on the device. |
| `debug` | `false` | Log dropped events to the console. |

## Delivery

Events go out in batches, a second after the first one, and when the page is
hidden or closed. A closing page can send about 60 kB; more than that waiting
at once is lost. Events wait while the browser is offline, and are sent again
when the API answers that it is busy. When the device's clock is wrong, Gregale
corrects the events' times. A request that fails on the way is not
sent again, because it may have arrived and would count twice. On a server
(during a server render) every call does nothing.
