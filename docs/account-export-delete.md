# Export your data or delete your account

Download everything Gregale holds for your account, or delete the account.
A deletion waits 30 days, and you can cancel it until then.

## Export your data

```bash
gregale account export -o export.json
gregale account export -o export.json --no-secrets
```

`--no-secrets` leaves out the sealed secret ciphertext.

An export needs your sign-in or an `admin` key. An `apps:read` or agent key
cannot export. Exports are rate-limited and recorded in the audit log. The
file holds your account's data, so store it somewhere safe and delete it once
you no longer need it.

## Delete your account

```bash
gregale account delete
```

Check that the command names the account you mean before you confirm, and
revoke the API keys and tokens you no longer need first.

The account is deleted after 30 days. If your browser session is old and
your account has neither a password nor two-factor authentication, sign in
again first.

## Change your mind

Until the 30 days are up, cancel the deletion:

```bash
gregale account restore
```

or use **Restore** on the account page. Cancelling needs a full-access API
key or a browser sign-in, and emails you.

## Delete an organization instead

To delete a team organization rather than your own account, see [Leave or
delete the organization](account-member-roles.md#leave-or-delete-the-organization).

## Related

- [Export and deletion](account.md#export-and-deletion)
- [Secure your Gregale sign-in](account-sign-in-security.md)
