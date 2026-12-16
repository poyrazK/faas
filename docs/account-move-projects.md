# Move a project or app to another organization

Work that started on your personal account can move to a team organization,
or back. A project moves with every app in it; an app that is not in a
project moves on its own.

## Move it

```bash
gregale project move shop --to-org acme
gregale app move api --to-org acme
gregale project move shop --from-org acme --to-org acme-labs
```

The command opens a confirm page in your browser. You must be an owner or
admin of both organizations, signed in recently. The page lists the apps and
managed PostgreSQL databases that move and asks you to type the project or
app name.

`--from-org` defaults to the app's own organization, or to your personal
account for a project.

## What moves with it

The apps' crons, custom domains, alert rules, buckets, queue bindings,
managed PostgreSQL databases with their backup schedules, caches, secrets and
environment variables. Bucket contents and secret values do not change, and
running instances keep running.

Usage up to the move stays with the old organization; usage after it bills
the new one.

## What can stop a move

The target organization's plan must fit what moves: app count, RAM per app,
crons, alert rules, and managed PostgreSQL databases and classes. Otherwise
the move is refused with the limit it exceeds. Nothing moves out of an
organization that is suspended, past due or being deleted.

The confirm page also names anything that has to be dealt with first, such
as:

- a database, cache grant, backup bucket or redirecting domain shared with an
  app that stays behind;
- an open pull request preview or a static egress IP;
- a project slug the target organization already uses;
- a personal account as the target for an app another member created: a
  personal account holds only its owner's apps.

If an app or database is added or removed while the move runs, nothing moves;
try again.

## Undo it

There is no undo window: move the project or app back, and the same checks
apply. Both organizations' activity feeds record the move, and the owners of
both get an email.

## Turn an organization into a personal account

When you are the only member left, convert the organization: everything in
it moves into your personal account and the organization is deleted.

```bash
gregale org convert --org acme
```

You must be its owner and only member, signed in recently, and you confirm
in the browser by typing the organization's slug. Either everything moves or
nothing does.

- Your personal plan must fit everything at once; upgrade it first if it
  does not.
- The organization's API keys and pending invitations are revoked, so
  automation needs new keys from your personal account.
- The organization's subscription ends at the end of the billing period.

The conversion is refused while the organization holds an app another
account created, or a database or bucket bound to no app. To go back
afterwards, create an organization and move the projects into it.

## Related

- [Invite people to an organization](account-invite-members.md)
- [Moving a project or app into another organization](account.md#moving-a-project-or-app-into-another-organization)
