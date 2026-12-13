# Change roles, remove members and add owners

Each member of an organization has one role. Owners change roles, remove
members and decide who else is an owner.

## The roles

| Role | Can |
|---|---|
| `owner` | Everything an admin can, plus roles, members, the plan, owners and deleting the organization |
| `admin` | Everything a developer can, plus delete apps and projects, manage databases and storage, invite members other than admins, manage organization API keys |
| `developer` | Read apps and logs, deploy, change app settings, manage secrets, approve releases |
| `viewer` | Read apps, logs, projects, databases, storage and queues |
| `billing` | Manage billing and the organization's name, read usage; cannot see apps |

The full list is in [Roles](account.md#roles). An action a role does not
allow fails with `403 org_role_forbidden`.

## Change a role or remove a member

Find the member's user ID, then change or remove them:

```bash
gregale org members list acme
gregale org members update --org acme --user USER_ID --role viewer
gregale org members delete --org acme --user USER_ID
```

Only owners can do this. A member removed this way may still hold
organization API keys they created: see [When a member
leaves](account-org-api-keys.md#when-a-member-leaves).

## Add another owner

An organization can have several owners, and they are equal. Add a second
owner before the first one is away:

```bash
gregale org owner grant --org acme --member USER_ID
```

Neither an invitation nor `members update` can grant `owner`: an owner makes
an existing member an owner with `owner grant`.

## Transfer ownership or step down

To transfer ownership, hand it to an existing member; they become an owner
and you become an admin. To demote another owner, revoke their ownership:

```bash
gregale org owner set --org acme --to USER_ID
gregale org owner revoke --org acme --member USER_ID   # that owner becomes an admin
```

The last owner cannot step down, be removed or leave
(`409 org_last_owner`). Every owner is emailed when an owner is added,
removed or changes.

## These need a browser

Adding, removing or demoting an owner, transferring ownership and deleting
the organization need a signed-in browser, so an API key alone cannot do any
of them. The `owner` commands open a confirm page where you type the
organization's slug. The organization's page offers the same as **Add as
owner**, **Remove as owner** and **Make owner** next to each member.

## Leave or delete the organization

```bash
gregale org leave acme
gregale org delete acme
```

An owner can leave once another owner remains, and a billing contact is
replaced first. Delete the organization's apps before deleting it; a deleted
organization cannot be restored. If you are the only member left, you can
instead [convert it to a personal
account](account-move-projects.md#turn-an-organization-into-a-personal-account).

## Related

- [Invite people to an organization](account-invite-members.md)
- [Changing roles, removing members and ownership](account.md#changing-roles-removing-members-and-ownership)
