# Account and organization management

Account settings cover identity, organizations, members, billing, and data export.

```bash
gregale account status
gregale account export -o export.json
gregale orgs ls
gregale org members list ORG_ID
```

Use organization-scoped keys for automation and grant members the smallest role that supports their work. `gregale org members list ORG_ID` lists current membership; invitations and role changes are explicit subcommands under `gregale orgs`.

## Guides

- [Invite people to an organization](account-invite-members.md)
- [Change roles, remove members and add owners](account-member-roles.md)
- [Create API keys for an organization](account-org-api-keys.md)
- [Move a project or app to another organization](account-move-projects.md)
- [Secure your Gregale sign-in](account-sign-in-security.md)
- [Change your email or password](account-change-email-password.md)
- [Export your data or delete your account](account-export-delete.md)

## Feature availability

Run `gregale feature list` to inspect the features available to the authenticated
account. The output includes maturity, eligible plans, and an explanation when
a feature is unavailable. `gregale feature list --json` and
`GET /v1/capabilities` expose the same account-scoped view.

For a disabled feature, `unavailable_reason` is `plan_not_entitled` when the
account's plan does not include it, or `runtime_unavailable` when its existing
platform runtime gate is closed. Plan restrictions take precedence when both
apply. `unavailable_detail` provides a customer-safe explanation and next
action; use the reason code, rather than that text, for automation. Enabled
features omit both fields. Older servers may omit the explanation fields even
when a feature is disabled; clients should retain a generic unavailable state.

Internal capabilities are omitted. Availability is informational and does not
guarantee fleet health, remaining quota, or successful resource creation; each
operation still enforces its own authorization and admission checks.

## Profile, sign-in and sessions

See [Change your email or password](account-change-email-password.md) and
[Secure your Gregale sign-in](account-sign-in-security.md) for the
step-by-step versions.

- **Display name:** `gregale account update --name "Ada Lovelace"` (at most 80
  characters; `--clear-name` removes it).
- **Sign-in email:** `gregale account email update` opens the account page.
  Confirm with your current password, or a fresh authenticator code when
  two-factor authentication is on. Your current address is told about the
  request straight away. The link mailed to the new address is valid for 1
  hour; confirming signs out every browser, cancels any password-reset link
  sent to the previous address, and moves your billing email and that of any
  organization that billed to the previous address. Gregale support can move
  the account back within 30 days after checking your identity. API keys keep
  working. Wrong passwords count against the same limits as sign-in.
- **Failed passwords:** after 20 wrong passwords for one email address within
  an hour from one network (an IPv4 /24 or IPv6 /48), password checks for
  that address pause on that network until the hour is over; after 300 within
  an hour from all networks together, checks pause everywhere. Sign-in,
  changing your password or email, and turning off two-factor authentication
  all count and all pause. A password reset lifts the pause on your network
  and the overall one.
- **Password:** `gregale account password update` opens the form. A new
  password needs at least 12 characters and is refused when it is a common
  breached password (checked against a list built into Gregale), one repeated
  character or a plain sequence. A reset (**Forgot password**) signs out every
  browser and revokes the keys that sign-ins created; API keys you created by
  hand keep working, and the reset emails you a list of them.
- **Recovery cancels pending grants:** resetting or changing the password,
  confirming an email change, signing out everywhere and claiming an
  unverified address with an email link also cancel a pending email change,
  invitations you sent that were not yet accepted, and CLI sign-ins approved
  in the browser but not yet picked up by the CLI. Security activity records
  it.
- **Sign-in methods:** `gregale account provider list` shows whether a password
  and two-factor authentication are set and which Google or GitHub identities
  are linked. Remove a linked provider from the account page or with an API
  key (`DELETE /v1/account/sign-in-methods/{provider}`); the last way to sign
  in cannot be removed. **Link Google** / **Link GitHub** on the account page
  links whichever provider account you sign in with, and is the only way to
  add back a provider you removed. Linking needs a verified email and, like
  removing, a code from the last 5 minutes when two-factor authentication is
  on, else a sign-in from the last 15 minutes. Signing in with a provider
  verifies your email only when the provider's verified email is your Gregale
  email.
- **Recovery removes unknown provider sign-ins:** a password reset, claiming
  an unverified address with an email link, and an operator's email revert or
  two-factor reset remove every linked provider whose email is not your
  Gregale email, and email you for each. Link it again from the account page
  if it was yours. Confirming an email change removes the providers linked
  under your previous address (for example a work Google account you no
  longer control) and emails you for each.
- **Signing in again for sensitive changes:** if your account has neither a
  password nor two-factor authentication, setting a first password,
  changing the email, removing a sign-in method and setting up two-factor
  authentication need a sign-in from the last 15 minutes. An older browser
  session is sent to the sign-in page first (`recent_sign_in_required` from
  the API). Deleting the account and transferring an organization's
  ownership from such a browser need the same recent sign-in.
- **Approving a CLI or agent (MCP) sign-in** in the browser needs a verified
  email, and a sign-in from the last 15 minutes (with two-factor
  authentication on, a code from the last 15 minutes). An older browser
  signs in again and comes back to the same code. With the one-click
  `gregale login`, the page shows the login's code and the port it hands
  the sign-in to: approve only when your terminal shows the same.
- **Two-factor changes:** `gregale account mfa enroll` opens setup in the
  browser. Turning it on signs out every other browser and revokes CLI and
  agent sign-in keys; hand-made API keys keep working. Turning it off with
  your password also needs a code from the last 5 minutes; without your
  authenticator, use a recovery code or the emailed disable link, which waits
  24 hours and is cancelled by a sign-in with your authenticator or a recovery
  code.
- **Sign-in keys and recovery:** CLI and agent sign-in keys are also revoked
  when you confirm an email change and when an operator signs out your
  browsers or resets your two-factor authentication.
- **Sessions:** `gregale account sessions list`, `gregale account sessions
  revoke SESSION_ID`, or `--all` to sign out every browser. A sign-in from a
  browser and network none of your recent sessions used sends an email. A
  browser session lasts at most 7 days and ends after 48 hours without use.
- **Remembered browsers:** with two-factor authentication on, **Remember this
  browser for 30 days** skips the code at sign-in on that browser. The account
  page lists them (at most 10); changing your password or email, or signing
  out everywhere, forgets them all.
- **Security activity:** the account page's **Security activity** table and
  `gregale account activity list` (`GET /v1/account/security-activity`, a
  full-access key) show sign-ins, API keys, CLI and agent sign-ins, and
  password, email, two-factor and sign-in method changes of the last 90 days.
- **Credential emails:** creating or rotating a deploy token (the mail names
  the app), and creating or rotating an API key, a CLI or agent
  (MCP) sign-in, and a password sign-in through the API each email you, so a
  credential you did not create is noticed.
- **Rotation grace window:** `gregale key grace-window set --days N` keeps a
  rotated key working for N days (0 to 30). Changing it asks for a recent
  sign-in or authenticator code. To end it sooner for one rotation, for a key
  that leaked, run `gregale key rotate KEY_ID --revoke-old` (or
  `--grace-days N`); the old key stops working at once.
- **Key lifetime:** every new API key, full-access keys included, expires a
  year after it is made (agent keys after 90 days); rotate it before then.
  `gregale login` keeps your five newest CLI sign-ins and signs older ones
  out.
- **Leaving an org:** `gregale org leave SLUG`. Owners transfer ownership first,
  billing contacts are replaced first, and a personal org cannot be left.

## Members, roles and invitations

An organization shares apps, projects, databases and billing between people.
Every account also has a personal organization, which cannot take members,
change owner or be deleted on its own. To work with others, create a team
organization and invite them:

```bash
gregale org create --name "Acme" acme
gregale --org acme billing plan hobby       # a new organization starts on Free
gregale org members invite --org acme --email ada@example.com --role developer
```

A new organization starts on the Free plan, which has no seats for other
members: inviting fails with `403 org_invitation_cap_exceeded` and names the
upgrade. Hobby seats 10 members, Pro 50 and Scale 200. The owner changes the
organization's plan with `gregale --org SLUG billing plan PLAN`.

An organization's name is up to 64 characters of plain text, without
anything an email client would turn into a link (`/`, `\`, `@` or a web
address such as `acme.dev`), angle brackets or control characters, because
invitation emails show it to the people you invite.

### Working in an organization from the CLI

Put `--org SLUG` before the command to act for the organization instead of
your personal account:

```bash
gregale --org acme deploy                 # a new app is created in acme
gregale --org acme add postgres           # the database belongs to acme
gregale --org acme billing status         # acme's plan and billing
gregale --org acme billing portal
gregale --org acme deploy --project       # acme's projects
```

`--org` applies to projects, new apps, managed PostgreSQL, buckets, the plan,
billing status, the billing portal, budgets, overage caps, costs and monthly
usage. Existing apps need no flag: an app's name is global and your role in
its organization decides what you can do.

A command that shows or changes only your personal account fails with
`unsupported_by_cli` under `--org`, rather than acting on your personal
account or showing its data as if it were the organization's. Examples are
`gregale billing cancel`, the billing forecast and daily usage. For the
organization's API keys, use `gregale org key list|create|rotate|delete
--org SLUG`.

### Roles

Each member has one role. The default for an invitation is `developer`;
invite people who only need to look, such as support staff or auditors, as
`viewer`.

| Role | Can |
|---|---|
| `owner` | Everything an admin can, plus change roles, remove members, change the plan, require two-factor authentication, add or remove owners, transfer ownership and delete the organization. An organization can have several owners; they are equal. |
| `admin` | Everything a developer can, plus delete apps and projects, change their access and security settings, manage databases and object storage, replay queue messages, invite members other than admins, and create or revoke organization API keys. |
| `developer` | Read apps and logs, change app settings, deploy, manage secrets, approve releases, attach databases and storage, and send and consume queue messages. |
| `viewer` | Read apps, logs, projects, databases, storage and queues. Changes nothing. |
| `billing` | Manage billing details and the organization's name, and read usage. Cannot see apps. |

`gregale org members list acme` shows each member's user ID, email, name and
role. An action your role does not allow fails with `403 org_role_forbidden`.

### Invitations

`gregale org members invite` emails the person a link to accept and prints a
single-use invitation token once; `--no-email` skips the mail, and past 20
invitation mails in an hour the invitation is still created but not mailed.
The person signs in with the invited email address and opens the link, or
runs `gregale org invitation accept TOKEN` (`peek` shows the organization and
role first). An invitation expires after 14 days; an expired, revoked or used
token fails with `410 org_invitation_invalid`, as does one whose inviter has
since left, lost the right to invite or, for an admin invitation, stopped being
an owner. Owners and admins can invite, and only an owner can invite an admin. `gregale org invitation list|revoke
--org SLUG` manages pending invitations. See [Invite people to an
organization](account-invite-members.md).

### Changing roles, removing members and ownership

Only owners change roles (`gregale org members update`) and remove members
(`gregale org members rm`). An organization can have several equal
owners: invitations and `members update` cannot grant `owner`, so an owner
adds an existing member with `gregale org owner grant`, demotes one with
`owner revoke`, or transfers ownership with `owner set` (you become an
admin). Every
owner is emailed when an owner is added, removed or changes.

Adding, removing or demoting an owner, transferring ownership and deleting the
organization need a signed-in browser, so an API key alone cannot do any of
them; the commands open a confirm page where you type the organization's
slug. Delete an organization's apps before deleting it; a deleted
organization cannot be restored.

API keys bound to the organization cannot require or stop requiring
two-factor authentication, change the plan, move the billing email, open
the billing portal, raise the overage cap or turn egress overage on or off,
whatever their role: those changes fail with
`403 org_key_person_required`, so make them in the dashboard or from the CLI
after `gregale login`. When a member is removed, the organization API keys
they created keep working with at most admin access, so CI does not break;
the owners' removal email says how many, and an owner revokes them with
`gregale org key delete` if they are no longer needed. The last owner cannot step down, be removed
or leave (`409 org_last_owner`). See [Change roles, remove members and add
owners](account-member-roles.md).

### Member limits

| Plan | Members | Pending invitations |
|---|---|---|
| Free | 0 | 0 |
| Hobby | 10 | 5 |
| Pro | 50 | 25 |
| Scale | 200 | 100 |

The plan is the organization's own plan. `gregale org usage --org acme` shows
how many seats are used. The owner holds a seat; on Free it is the only one.
A full organization refuses invitations with `403 org_invitation_cap_exceeded`
and acceptances with `403 org_member_cap_exceeded`; an email with a pending
invitation gets `409 conflict`, a member's email `409 org_already_member`, and
accepting with another email `403 org_invitation_email_mismatch`.

A plan change must fit the team. Moving to a plan with fewer seats than the
organization has members, or a smaller pending limit than its pending
invitations, fails with `409 conflict`, which says how many to remove or
revoke first. Besides its personal organization, an account can own one team
organization on the Free plan; creating or taking over another fails with
`403 org_free_limit_exceeded` until one is upgraded.

### Organization API keys

Owners and admins create keys that belong to the organization rather than to
a person, with `gregale org key create|list|rotate|delete --org SLUG`.
Creating one emails the owners. Scopes, lifetime and rotation work as for
personal keys; see [API keys](auth.md#api-keys). A key acts with its creator's
role, or a narrower one picked with `--role developer` (or `viewer`,
`billing`), and never does more than its creator can while they are a member.
It keeps working when its creator leaves or is removed, at most as an admin;
revoke the keys a departing member made if they may still hold them.
An organization that pays for its own resources caps its keys at its plan's
key limit, counting every member's organization keys; otherwise each key
counts toward its creator's personal limit. Transferring ownership and deleting the organization always need a signed-in
browser. See [Create API keys for an organization](account-org-api-keys.md).

### Moving a project or app into another organization

`gregale project move shop --to-org acme` moves a project with every app in
it, and `gregale app move api --to-org acme` moves an app that is not in a
project (`--from-org` defaults to the app's own organization, or your
personal account for a project). The command opens a confirm page; you must
be an owner or admin of both organizations, signed in recently.

The apps' crons, custom domains, alert rules, buckets, queue bindings,
managed PostgreSQL databases (with their backup schedules), caches, secrets
and environment variables move with them. A database restored from one that
is being deleted takes that source along. Storage namespaces, bucket contents
and secret values do not change, and running instances keep running. Usage up
to the move stays with the old organization.

The target plan must fit what moves (app count, RAM per app, crons, alert
rules, managed PostgreSQL databases and classes), counted against the
organization's plan once it pays for its resources, otherwise the plan of the
account that created them. Nothing moves out of an organization that is
suspended, past due or being deleted, and a concurrent change to its apps or
databases makes the move stop with nothing moved. The confirm page names
anything that blocks the move: shared databases, cache grants, backup buckets
or redirecting domains, a running restore drill or environment clone, a
static egress IP, an open PR preview, an application standard the old
organization assigned, a queue binding an enforcing Git source manages, a
project slug the target uses, or a personal account as the target for an app
another member created. There is no undo window: move it back. Both
organizations' activity feeds record the move and their owners are emailed.
See [Move a project or app to another organization](account-move-projects.md).

### Converting an organization to a personal account

When you are its owner and only member, `gregale org convert --org acme` moves
every project and app into your personal account in one step and deletes the
organization; either everything moves or nothing does. Your personal plan
must fit everything at once. The organization's API keys and pending
invitations are revoked (the key creators are emailed), and its subscription
ends at the end of the billing period. The conversion is refused while the
organization holds an app or project another account created, a managed
PostgreSQL database or bucket bound to no app, or anything that blocks a
single move. To go back, create an organization and move projects into it.

### Require two-factor authentication

The owner can require every member to use two-factor authentication with
`PUT /v1/orgs/{slug}/security-policy` and `{"require_mfa": true}`. The owner
needs it turned on first. Members without it get `403 org_mfa_required` until
they turn it on. See [Secure your Gregale
sign-in](account-sign-in-security.md#require-two-factor-authentication-in-an-organization).

## Export and deletion

Export your data with `gregale account export -o export.json`
(`--no-secrets` leaves out the sealed secret ciphertext). Export needs your
sign-in or an `admin` key: an `apps:read` or agent key cannot export, and
reads only app-scoped audit events (no sign-ins, keys or members). Exports are
rate-limited and produce an audit event; store the resulting archive securely
and delete it when no longer needed.

Delete your account with `gregale account delete`. Deletion waits 30 days, and
until then `gregale account restore` (or **Restore** on the account page)
cancels it. Cancelling needs a full-access API key or a browser sign-in, and
emails you. Confirm the target account or organization in the command output
before continuing, and revoke tokens first. The API rejects
cross-organization resource references so a valid user cannot accidentally
read or mutate another tenant's data. See [Export your data or delete your
account](account-export-delete.md).
