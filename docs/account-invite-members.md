# Invite people to an organization

An organization shares apps, projects, databases and billing between people.
Your personal organization cannot take members, so create a team
organization, give it a plan with seats, and invite people with a role.

## Create the organization

```bash
gregale org create --name "Acme" acme
gregale --org acme billing plan hobby
```

A new organization starts on the Free plan, which has no seats for anyone
but the owner. Hobby seats 10 members, Pro 50 and Scale 200. Only an owner
changes the plan.

Besides your personal organization, you can own one team organization on
the Free plan. Creating or taking over another fails with
`403 org_free_limit_exceeded` until one of them is upgraded.

## Invite someone

```bash
gregale org members invite --org acme --email ada@example.com --role developer
```

Gregale emails them a link and prints a single-use invitation token once. The
role defaults to `developer`; invite people who only need to look, such as
support staff or auditors, as `viewer`. See [Roles](account.md#roles) for
what each role can do.

Owners and admins can invite. Only an owner can invite an admin. To send the
token yourself instead of the email, add `--no-email`.

## Accept the invitation

The invited person opens the link and signs in with the invited email
address. Without a Gregale account, they sign up with that address first,
then open the link again. From the CLI, while signed in as that address:

```bash
gregale org invitation peek TOKEN     # see the organization and role
gregale org invitation accept TOKEN
```

An invitation expires after 14 days.

## Manage pending invitations

```bash
gregale org invitation list --org acme
gregale org invitation revoke --org acme --invitation ID
```

Resetting your password, confirming an email change or signing out
everywhere also cancels the invitations you sent that were not accepted yet.

## Seats and pending invitations

| Plan | Members | Pending invitations |
|---|---|---|
| Free | 0 | 0 |
| Hobby | 10 | 5 |
| Pro | 50 | 25 |
| Scale | 200 | 100 |

The owner holds a seat. `gregale org usage --org acme` shows how many are
used.

## When an invitation is refused

| Error | Means |
|---|---|
| `403 org_invitation_cap_exceeded` | Members and pending invitations fill the seats, or the pending limit is reached |
| `409 conflict` | The email already has a pending invitation; revoke it first |
| `409 org_already_member` | The email belongs to a member |
| `410 org_invitation_invalid` | The token expired, was revoked or was used; send a new invitation |
| `403 org_member_cap_exceeded` | The organization filled up before the invitation was accepted |
| `403 org_invitation_email_mismatch` | The person is signed in with another email; the error names the account to use |

## Work in the organization

Put `--org SLUG` before a command to act for the organization instead of
your personal account:

```bash
gregale --org acme deploy                 # a new app is created in acme
gregale --org acme add postgres           # the database belongs to acme
gregale --org acme billing status
```

Existing apps need no flag: your role in the app's organization decides what
you can do.

## Related

- [Change roles, remove members and add owners](account-member-roles.md)
- [Create API keys for an organization](account-org-api-keys.md)
- [Members, roles and invitations](account.md#members-roles-and-invitations)
