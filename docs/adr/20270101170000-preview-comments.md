# ADR-20270101170000: Reviewers comment on the pages of a preview

**Status:** accepted (owner decisions 2027-01-01); preview.

## Context

Feedback on a preview arrives as "the button on the second page looks wrong" in
a chat. Designers, product people and customers often have no GitHub account,
and the person or agent who fixes the page has to guess which element they
meant.

## Decision

1. **The edge serves a comment page** at
   `/.well-known/gregale/preview-comments` on the release's own address. It
   shows the preview in a frame. Both have the same origin, so the page can read
   which element was clicked. Nothing is added to the app's HTML, which would
   break its caching, compression and content security policy.
2. **A link is for one release.** It works for 7 days while that release serves
   and the preview is open. The token is in the URL's fragment; the page trades
   it for a `__Host-` cookie, and only its digest is stored. Every use checks
   that the account that made it still owns the app or is a member of its
   organization, so a removed member's links end with the membership.
3. **Team and invited reviewers.** A member's link writes under the member's
   name. An external link asks for a name, its comments are marked, and only an
   admin can make one. Everyone with a link reads all open notes of the pull
   request, the team's included. An organization that wants to know who wrote a note
   shares no external links.
4. **Each note becomes one comment on the pull request**, which changes when the
   note is resolved or opened again. An apid worker writes it, so GitHub being
   down delays the comment and loses nothing. It writes the notes of different
   apps at the same time and takes a few of each, so one slow repository delays
   no other customer. Apps without a connected repository
   keep the notes in Gregale only.
5. **Ownership:** gatewayd adds notes through a narrow store interface, as it
   does for browser grants; apid owns links, states and deletion.

## Limits

In `pkg/api/limits.go` (`PreviewComment*`): 2,000 characters, 50 notes per link,
200 per pull request, 180 days. They are the same on every plan, because a note
costs a database row.

## Security

- The app's code runs on the preview's origin, so while a reviewer has the page
  open it can read and write that pull request's notes as the reviewer. The
  cookie works for nothing else: no account API, no other release. This is the
  same trust a preview has today, and forks get no previews.
- On a preview that asks for an API key or password, the link also gives the
  existing browser cookie, which allows GET and HEAD only. Tenant, network and
  private-app rules still apply, and a link to such a preview is refused.
- `X-Frame-Options` and `frame-ancestors` are relaxed to "self" only for a
  same-origin frame request that carries the comment cookie.
- Notes and names are cleaned, bounded and escaped, and are marked untrusted for
  agents. A page's query and fragment are not stored, because they can hold a
  visitor's tokens.
- Members' email addresses are cut at the `@` before a reviewer or a pull
  request sees them.

## Consequences

- An app that leaves its frame with a script, or signs in on another site,
  cannot be commented on.
- A push ends the links. A note stays, but its element can be gone in the new
  release.
