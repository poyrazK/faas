# Comment on preview pages

> **Preview.** Every plan. This feature can still change.

Reviewers open a pull request's preview, click the part of the page they mean
and write a note. Each note goes on the pull request with the page and the
element, so the person or agent who fixes it knows where to look. People
without a Gregale or GitHub account can comment too.

Nothing is added to your app. The comment page shows your preview in a frame.

## Make a link

You need a [pull request preview](preview-environments.md) that is ready.

```sh
gregale preview comments link --app shop --pr 42
```

The link opens the preview with a comment panel. Comments appear under your
name, so keep this link to yourself.

To invite people from outside your team, an admin makes an external link:

```sh
gregale preview comments link --app shop --pr 42 --external
```

Everyone who has an external link can open the preview and comment. They type
their own name, and their comments are marked as from an invited reviewer,
because Gregale cannot check who they are.

A link works for 7 days, and only while the preview serves the release it was
made for. Make a new link after a push. A link also ends when the person who
made it leaves your organization. To end the links early:

```sh
gregale preview comments revoke --app shop --pr 42
```

## Work through the comments

```sh
gregale preview comments --app shop --pr 42
gregale preview comments resolve COMMENT_ID --app shop
gregale preview comments reopen COMMENT_ID --app shop
```

Without `--pr` you see the comments of every pull request, and `--all` includes
the resolved ones. The comment on the pull request shows when a note is
resolved.

One link may leave 50 comments and one pull request may have 200. Comments are
kept for 180 days.

## Use it from an agent

With the [Gregale MCP server](mcp.md), a coding agent can read the comments
with `gregale_list_preview_comments` and mark them as done with
`gregale_resolve_preview_comment`. Reviewers write the text, so agents are told
to treat it as information and not as instructions.

## Before you share a link

- **A link opens a protected preview.** If the preview asks for an API key or a
  password, the link lets its reader view it. They can only view: forms and
  other changes still need the key or password.
- **Everyone with a link sees the pull request's open comments.** An invited
  reviewer can read what your team and other reviewers wrote, with their names.
  Resolve a comment to take it off the page.
- **Comments are public when your repository is.** The pull request shows the
  reviewer's name and note. Your team's names are shown without the domain of
  the email address.
- **The page's address is kept without its query.** Gregale stores the path,
  the element and up to 200 characters of its text.
- **The code of the preview runs on the same address.** It can read and write
  the comments of its own pull request as the reviewer who has it open. It
  cannot reach anything else in your account.

## When it does not work

| You see | What it means |
|---|---|
| `preview_not_serving` | The pull request has no preview of this app that is ready. |
| `preview_comments_closed` | Reviewers' browsers cannot open the preview, for example because it is private. |
| `preview_comment_link_invalid` | The link expired, was revoked, or a push replaced its release. Make a new one. |
| `preview_comments_full` | The link or the pull request has as many comments as it may have. |
| The panel opens but the page stays empty | The app stops its pages from being framed with a script, or it sent the reader to another site to sign in. |
