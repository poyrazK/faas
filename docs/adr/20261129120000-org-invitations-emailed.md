# ADR-20261129120000 · Organization invitations are emailed

- **Status:** accepted
- **Date:** 2026-11-29
- **Amends:** org features review round 2 (2026-11-28): "Gregale does not
  email invitations".

## Context

An invitation returned a single-use token and nothing else; the inviter had
to send it to the invitee over another channel. Most teams expect the
invitee to get an email. The owner chose (2026-11-29) to email invitations.

## Decision

1. `POST /v1/orgs/{slug}/members` mails the invitee: the organization's
   name, the inviter (masked email), the role, the expiry and a link to
   `/login?next=/dashboard/invitations/{token}`. The invitation page already
   checks that the signed-in email matches the invited one before it offers
   Accept.
2. `send_email: false` (CLI `--no-email`) skips the mail. The token is
   returned either way, and the response's `emailed` says whether a mail was
   queued.
3. One inviter sends at most `api.OrgInvitationMailsPerHour` (20) invitation
   mails an hour, through the shared mail throttle. Past it the invitation is
   still created and its token returned, unmailed. Inviting already needs a
   verified email, an admin role and room under the plan's pending
   invitation cap, which bound how many strangers one account can mail.
4. The mail is sent off the request path; a failed send logs and the token
   still works.

## Consequences

- The sign-up page lives on the web frontend and does not carry `next`, so
  an invitee without an account signs up and then opens the link again. The
  mail says so.
- The link carries the plaintext token, as the token itself always did when
  the inviter forwarded it. It expires after 14 days and works once.
