# See what looks different in a release

A release can pass every test and still look broken. With a visual check,
Gregale opens the pages you name in a real browser after each production
release goes live, once in the release that serves now and once in the new one,
and shows you what differs.

```bash
gregale release visual-check --app my-api --pages /,/pricing
```

Visual checks are for apps on Hobby and up. Each check opens one sandbox
browser, usually for a minute or two, and its time counts as your account's
[sandbox usage](sandbox-beta.md). Apps that do not turn the check on pay nothing.

## Read a result

```bash
gregale release visual v42 --app my-api
gregale release visual v42 --app my-api --save pictures
```

`--save` writes each page's pictures: `1-before.jpg`, `1-after.jpg` and, when
something changed, `1-difference.jpg`, which is the new page with the changes in
red.

| Result | Meaning |
|---|---|
| `unchanged` | No page differs by more than you allow. |
| `changed` | A page looks different, answers another status or redirects somewhere else. |
| `first` | There was no earlier release or picture to compare with. |
| `failed` | A page could not be opened or compared. The result says why. |
| `pending` | The pages are still being compared. |

The same result is at `GET /v1/deployments/{id}/visual-check`.

## Wait for a person when something changed

By default a changed release goes on, and the result tells you. With `--hold`,
it stays in its first canary stage until someone accepts it:

```bash
gregale release visual-check --app my-api --pages /,/pricing --hold
gregale release visual v42 --app my-api --accept --comment "new pricing page"
```

- A release that did not change goes on by itself.
- A check that failed also waits, because nobody has seen the pages. A page
  that answers an error fails when there is no earlier release to compare with.
- After 24 hours without an answer the rollout is aborted and traffic goes back
  to the release before it. A release you gave traffic by hand keeps its share.
- Anyone who may deploy the app may accept. To require named people, use
  [release approvals](release-controls.md#release-approvals).
- Only a release that rolls out in stages, or was deployed with no traffic or a
  share of it, can wait. A release that takes all traffic at once is only reported, and an app
  with the `immediate` release policy cannot use `--hold`.
- `gregale release visual-check --app my-api --off` turns the check off and lets
  a held release go on.

## What counts as a difference

- The whole page is pictured, up to 16,384 pixels high, at 1280 pixels wide.
  Choose another width with `--width`, for example 390 for a phone.
- The new release is pictured twice. What differs between those two, such as an
  animation, a clock or a rotating banner, is left out.
- By default a page counts as changed when more than 0.02% of it differs. Use
  `--allow-difference 0.5` to allow half a percent.
- Pages whose data differs from one minute to the next can still show as
  changed. Pick pages with stable content.

## Limits

- Up to 5 pages for each app.
- The browser is not signed in, so pages behind a login show the login page. An
  app that needs an API key for every request cannot use visual checks.
- It opens the release at its own address, `<number>-<app>` on the deployment
  preview domain, so code that reads the host name sees that one.
- A visit runs your page's scripts: it can show up in your own analytics.
- Production releases only. Previews and other environments are not checked.
- Pictures are deleted 30 days after the check once the release no longer
  serves, and soon after the app or your account is deleted for good.
- An account's checks run one after another.

Agents on the [MCP server](mcp.md) read the result and its pictures with
`gregale_get_visual_check` from the `release` toolset. They cannot accept a
change.

## Related

- [What changed between releases](releases-diff.md)
- [Release approvals, freezes and schedules](release-controls.md)
- [How the default canary decides](rollouts-automatic-canary.md)
