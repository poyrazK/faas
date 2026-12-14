# Create API keys for an organization

An organization API key belongs to the organization rather than to a person,
so CI keeps working when people come and go. Owners and admins manage them.

## Create a key

```bash
gregale org key create ci-deploy --org acme --scopes deploy:write
```

The key is shown once. Creating it emails the owners. Scopes, expiry and
rotation work as for personal keys; see [Create, scope and rotate API
keys](api-keys.md).

## Limit its role

A key acts with the role of the member who created it, and never does more
than they can while they are a member. To give it less, pick a narrower
role:

```bash
gregale org key create ci-read --org acme --scopes apps:read --role viewer
```

`--role` takes `developer`, `viewer` or `billing`.

## List, rotate and delete keys

```bash
gregale org key list --org acme        # shows each key's role
gregale org key rotate --org acme KEY_ID
gregale org key delete --org acme KEY_ID
```

## When a member leaves

A key keeps working when the member who created it leaves or is removed, at
most as an admin, so CI does not break. If that person may still hold the
key, delete it and create a new one.

## What a key cannot do

Transferring ownership and deleting the organization always need a signed-in
browser. A key also cannot make the member who created it leave the
organization.

## Related

- [Change roles, remove members and add owners](account-member-roles.md)
- [Organization API keys](account.md#organization-api-keys)
