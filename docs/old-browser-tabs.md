# Keep tabs opened before a deploy working

> Preview. It is off until Gregale turns it on for your account.

When you deploy, the names of your scripts and styles change. A tab that was
open before the deploy still asks for the old names, gets 404 and breaks until
the visitor reloads. Old tab protection keeps those tabs working.

## Turn it on

```bash
gregale app my-app --old-tab-protection
```

Replaced releases now stay reachable for 24 hours. Choose another time, up to
7 days (`168h`):

```bash
gregale app my-app --old-tab-protection --revision-pin-ttl 72h
```

It protects tabs of releases that are replaced after you turn it on.

The old release runs beside the new one, so the app needs
`--max-concurrency 2` or more. Free apps run one instance and cannot use it.

## What an old tab gets

| Request | Answered by |
| --- | --- |
| A script, style, image, font or worker the new release no longer has | the release that has it |
| Next.js page data and server actions | the release the tab loaded |
| Your own API calls, and opening or reloading a page | the current release |

This works with every framework. During a canary it also covers a page that
came from one release while its files were requested from the other.

Your API must still accept calls from the previous version of your page. To
send those to the old release too, set the
`X-Gregale-Revision` request header to the value the page's response had.

## Next.js

Apps on Next.js 14 or later that Gregale builds without a Dockerfile need no
change; deploy once after turning the setting on. With your own Dockerfile,
page data and server actions go to the current release, and files are still
protected. The same is true when `next` is not in the `package.json` of the
folder you deploy, as in some monorepos.

## Limits and cost

- Gregale looks in at most 3 other releases, newest first.
- A release you rolled back or aborted is never used.
- When the old release cannot start, because the current one uses all of
  `--max-concurrency`, the current release answers.
- A canary that only [chosen customers](rollouts.md#start-with-chosen-customers) get gives
  its files only to them. A file requested without the customer's sign-in, as
  from another domain, gets 404 until the canary reaches everyone else.
- An old release that answers is billed while it runs, like any other
  instance.

## Turn it off

```bash
gregale app my-app --old-tab-protection=false --revision-pin-ttl 0
```

Without `--revision-pin-ttl 0`, replaced releases stay reachable through
`X-Gregale-Revision`.

## Related

- [Keep one user on one revision during a rollout](rollouts-sticky-revisions.md)
- [Rollouts](rollouts.md)
