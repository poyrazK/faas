# @gregale/issues-browser

Reports a web page's unhandled errors and rejected promises to [Gregale Issues](https://gregale.dev/docs/issues).

## Set up

Create a key for the addresses that serve your pages. The key is public: it is built into the page and can only report errors.

```sh
gregale debug issue browser-key create --app shop --origins https://shop.example
```

With a bundler:

```sh
npm install @gregale/issues-browser
```

```js
import { initIssues } from '@gregale/issues-browser';

const issues = initIssues({ key: 'gib_…' });
```

Or with a script tag, before your other scripts. Copy `dist/script.js` from the package to your site:

```html
<script src="/gregale-issues.js" data-key="gib_…"></script>
```

The client is then `window.gregaleIssues`. The tag also reads `data-deployment`, `data-user`, `data-activity="off"` and `data-debug`.

If your site has a content security policy, add `https://api.gregale.dev` to `connect-src`.

## Report an error you caught

An error your code or framework catches never reaches the page, so report it yourself. In a React error boundary:

```js
componentDidCatch(error) {
  issues.captureError(error, { boundary: 'checkout' });
}
```

## Options

| Option | Meaning |
|---|---|
| `key` | The browser key. |
| `deploymentId` | The deployment that built the page. Without it, errors are filed under the live deployment. |
| `userId` | Your own opaque ID for the user, up to 128 bytes. Do not use an email address. Change it with `issues.setUser(id)`, and pass `null` on sign-out. |
| `tags` | Up to 16 short values added to every error. |
| `activity` | `false` stops recording page changes and failed requests. |
| `beforeSend` | Changes an error before it is sent, or drops it by returning `null`. |
| `debug` | Logs dropped errors, and why, to the console. |

## What is sent

- The error's type, message and stack trace.
- The page's path, without its query string.
- The browser's name and major version.
- Up to 16 page changes and failed requests before the error: method, path and status.
- The user ID and tags you set.

IP addresses, cookies, clicks and form fields are not stored. An error's message is sent as your code wrote it. If messages can hold personal data, remove it in `beforeSend`.

## Limits

- A page sends the same error at most 5 times and at most 100 errors in all.
- Browser errors count toward your plan's Issues limits and can use at most half of each.
- An error in a script from another site is hidden by the browser. Add `crossorigin="anonymous"` to that script's tag, and have its server allow your site.
