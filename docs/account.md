# Account and organization management

Account settings cover identity, organizations, members, billing, and data export.

```bash
gregale account status
gregale account export -o export.json
gregale orgs ls
gregale org members list ORG_ID
```

Use organization-scoped keys for automation and grant members the smallest role that supports their work. `gregale org members list ORG_ID` lists current membership; invitations and role changes are explicit subcommands under `gregale orgs`.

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

- **Display name:** `gregale account update --name "Ada Lovelace"` (at most 80
  characters; `--clear-name` removes it).
- **Sign-in email:** change it from the account page (`gregale account email
  update` opens it). Confirm with your current password, or a fresh
  authenticator code when two-factor authentication is on. Your current
  address is told about the request straight away, with how to stop it. The
  link mailed to the new address is valid for 1 hour; confirming signs out
  every browser, cancels any password-reset link sent to the previous
  address, and your previous address gets a notice. If someone else changed
  it, Gregale support can move the account back within 30 days after checking
  your identity. API keys keep working. Your billing email
  moves too, and so does the billing email of any organization that billed to
  your previous address; if the billing provider refuses, you get an email
  saying which one to update. Wrong passwords count
  against the same limits as sign-in.
- **Failed passwords:** after 20 wrong passwords for one email address within
  an hour from one network (an IPv4 /24 or IPv6 /48), password checks for
  that address pause on that network until the hour is over, and you get one
  email; someone guessing from elsewhere does not lock you out. After 300
  wrong passwords within an hour from all networks together, checks pause
  everywhere. Sign-in, changing your password or email, and turning off
  two-factor authentication all count and all pause. A password reset lifts
  the pause on your network and the overall one.
- **Password:** `gregale account password update` opens the form. A new
  password needs at least 12 characters and is refused when it is a common
  breached password (checked against a list built into Gregale, without
  sending the password anywhere), one repeated character or a plain
  sequence such as `123456789012`. A reset
  (**Forgot password**) signs out every browser and revokes the keys that
  sign-ins created. API keys you created by hand keep working; the reset
  emails you a list of them and the account page shows it, so you can revoke
  any you do not recognise.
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
  links whichever provider account you sign in with, even if its email
  differs from your Gregale email; it is also the only way to add back a
  provider you removed ("Continue with Google" with the same email is refused
  after a removal). Linking needs a verified email and, like removing, a
  code from the last 5 minutes when two-factor authentication is on, else a
  sign-in from the last 15 minutes. Linking or removing a provider emails you.
  Signing in with a provider verifies your email only when the provider's
  verified email is your Gregale email.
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
- **Two-factor changes:** turning two-factor authentication on signs out
  every other browser and revokes CLI and agent sign-in keys; hand-made API
  keys keep working. Turning it off with your password also needs a code
  from the last 5 minutes; without your authenticator, use a recovery code
  or the emailed disable link. While an emailed disable is waiting out its
  24 hours, the two-factor page shows it with a **Cancel** button (only to a
  session that passed two-factor), and signing in with your authenticator
  or a recovery code cancels it; either way you get an email.
- **Sign-in keys and recovery:** CLI and agent sign-in keys are also revoked
  when you confirm an email change and when an operator signs out your
  browsers or resets your two-factor authentication.
- **Sessions:** `gregale account sessions list`, `gregale account sessions
  revoke SESSION_ID`, or `--all` to sign out every browser. A sign-in from a
  browser and network none of your recent sessions used sends an email. A
  browser session lasts at most 7 days and ends after 48 hours without use.
- **Remembered browsers:** with two-factor authentication on, tick **Remember
  this browser for 30 days** when you enter the sign-in code, and that browser
  skips the code at sign-in until then. Sensitive actions still ask for a
  code. The account page lists remembered browsers (at most 10) with
  **Forget** and **Forget all browsers**; changing your password or email, or
  signing out everywhere, forgets them all.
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
single-use invitation token once. They open the link and sign in with the
invited email address (someone without an account signs up with that
address first, then opens the link again), or run
`gregale org invitation peek TOKEN` to see the organization and role, then
`gregale org invitation accept TOKEN` while signed in as the invited email
address. `--no-email` skips the mail, for you to send the token yourself; past
20 invitation mails in an hour the invitation is still created but not mailed. An invitation expires after 14 days. Accepting an expired, revoked
or already used token fails with `410 org_invitation_invalid`; send a new
invitation.

Owners and admins can invite. Only the owner can invite an admin.

```bash
gregale org invitation list --org acme                  # pending invitations
gregale org invitation revoke --org acme --invitation ID
```

Resetting your password, confirming an email change or signing out everywhere
also cancels the invitations you sent that were not yet accepted.

### Changing roles, removing members and ownership

Only owners change roles and remove members:

```bash
gregale org members update --org acme --user USER_ID --role viewer
gregale org members rm --org acme --user USER_ID
gregale org owner grant --org acme --member USER_ID   # another owner
gregale org owner revoke --org acme --member USER_ID  # the owner becomes an admin
gregale org owner set --org acme --to USER_ID         # hand over; you become an admin
```

An organization can have several owners, and every owner can do everything
the others can, so add a second owner before the first is away. Invitations
and `members update` cannot grant `owner`: an owner adds an existing member
as an owner with `gregale org owner grant`. `gregale org owner set` transfers
ownership: the member becomes an owner and you become an admin. Every owner is
emailed when an owner is added, removed or changes.

Adding, removing or demoting an owner, transferring ownership and deleting the
organization need a signed-in browser, so an API key alone cannot do any of
them. `gregale org owner grant|revoke|set` and `gregale org delete SLUG` open a
confirm page in your browser, where you type the organization's slug; the
organization's page offers the same as **Add as owner**, **Remove as owner**
and **Make owner** next to each member, and **delete the organization**.
Delete an organization's apps before deleting it; a deleted organization
cannot be restored. The last owner cannot step down, be removed or leave
(`409 org_last_owner`); another owner can leave with `gregale org leave`.

### Member limits

| Plan | Members | Pending invitations |
|---|---|---|
| Free | 0 | 0 |
| Hobby | 10 | 5 |
| Pro | 50 | 25 |
| Scale | 200 | 100 |

The plan is the organization's own plan. `gregale org usage --org acme` shows
how many seats are used. The owner holds a seat; on Free it is the only one.

An invitation is refused when it could never be accepted:
- when the members and pending invitations already fill the seats, or past
  the pending limit: `403 org_invitation_cap_exceeded`;
- when the email already has a pending invitation (`409 conflict`; revoke it
  first) or belongs to a member (`409 org_already_member`).

Accepting an invitation when the organization is full fails with
`403 org_member_cap_exceeded`. Accepting while signed in with another email
fails with `403 org_invitation_email_mismatch`, which names the account to
use.

A plan change must fit the team. Moving to a plan with fewer seats than the
organization has members, or a smaller pending limit than its pending
invitations, fails with `409 conflict`, which says how many to remove or
revoke first. Besides its personal organization,
an account can own one team organization on the Free plan; creating or taking
over another fails with `403 org_free_limit_exceeded` until one is upgraded.

### Organization API keys

Owners and admins create keys that belong to the organization rather than to
a person:

```bash
gregale org key create ci-deploy --org acme --scopes deploy:write
gregale org key list --org acme
gregale org key rotate --org acme KEY_ID
gregale org key delete --org acme KEY_ID
```

Creating one emails the owner. Scopes, lifetime and rotation work as for
personal keys; see [API keys](auth.md#api-keys).

A key acts with its creator's role, or a narrower one you pick with
`--role developer` (or `viewer`, `billing`); `gregale org key list` shows
each key's role. While its creator is a member it follows their role and
never does more than they can. It keeps working when its creator
leaves or is removed, at most as an admin, so CI does not break; revoke the
keys a departing member made with `gregale org key delete` if they may still
hold them. Transferring ownership and deleting the organization always need
a signed-in browser. A key cannot make its creator leave the organization.

### Moving a project or app into another organization

A project moves with every app in it; an app that is not in a project moves
on its own. Use this when work that started on a personal account belongs to
a team organization now, or to move it back.

```bash
gregale project move shop --to-org acme
gregale app move api --to-org acme
gregale project move shop --from-org acme --to-org acme-labs
```

The command opens a confirm page in your browser. You must be an owner or
admin of both organizations, signed in recently. The page lists the apps and
managed PostgreSQL databases that move and asks you to type the project or
app name. `--from-org` defaults to the app's own organization, or to your
personal account for a project.

What moves with the apps: their crons, custom domains, alert rules, object
buckets, queue bindings, managed PostgreSQL databases (with their backup
schedules), caches, secrets and environment variables. A database restored
from one that is being deleted takes that source along. Storage namespaces, bucket contents and secret values do not change, and
running instances keep running. Usage up to the move stays with the old
organization; usage after it bills the new one.

The target plan must fit what moves: app count, RAM per app, crons, alert
rules and managed PostgreSQL databases and classes. Databases, crons and
alert rules count against the same plan as ones created there: the
organization's once it pays for its resources, otherwise the plan of the
account that created them. Otherwise
the move is refused with the limit it exceeds. Nothing moves out of an
organization that is suspended, past due or being deleted. If an app or
database is added or removed while the move runs, nothing moves and you can
try again. These keep a move from happening until you
deal with them, and the page names each one:

- a database, cache grant, backup bucket or redirecting domain shared with an
  app that stays behind;
- a running restore drill, or a project held for an environment clone;
- a static egress IP, an open pull request preview, an application standard
  the old organization assigned, or a queue binding an enforcing Git source
  manages;
- a project slug the target organization already uses;
- a personal account as the target for an app another member created: a
  personal account holds only its owner's apps.

There is no undo window. To undo a move, move the project or app back; the
same checks apply. Both organizations' activity feeds record the move, and
the owners of both organizations get an email about it.

### Converting an organization to a personal account

When you are the only member left, convert the organization instead of
keeping it: everything in it moves into your personal account and the
organization is deleted.

```bash
gregale org convert --org acme
```

The command opens a confirm page in your browser. You must be the
organization's only member and its owner, signed in recently. The page lists
every project and app that moves and asks you to type the organization's
slug. One step moves them all, with the same things a single move carries;
either everything moves or nothing does.

- Your personal plan must fit everything at once: app count, RAM per app,
  crons, alert rules and managed PostgreSQL databases. Upgrade it first if it
  does not.
- The organization's API keys and pending invitations are revoked, and the
  people who created the keys get an email. Make new keys on your personal
  account for CI.
- The organization's subscription ends at the end of the billing period.
  Usage up to the conversion stays with the organization.

The conversion is refused, naming each one, while the organization holds:

- an app or project another account created: a personal account holds only
  its owner's apps. Delete it or move it to another organization first;
- a managed PostgreSQL database or object bucket bound to no app, since
  nothing carries it. Delete it or bind it to an app first;
- anything that keeps a single move from happening (listed above).

A conversion cannot be undone in one step. To go back, create an organization
and move projects into it.

### Require two-factor authentication

The owner can require every member to use two-factor authentication with
`PUT /v1/orgs/{slug}/security-policy` and `{"require_mfa": true}`. The owner
needs it turned on first. Members without it get `403 org_mfa_required` until
they turn it on.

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
emails you. Confirm the target account or organization in the command output before continuing, and revoke tokens first. The API rejects cross-organization resource references so a valid user cannot accidentally read or mutate another tenant's data.
