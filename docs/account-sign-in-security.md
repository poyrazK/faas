# Secure your Gregale sign-in

Turn on two-factor authentication, see where you are signed in, and check
what changed on your account. An organization's owners can also require
two-factor authentication from every member.

## Turn on two-factor authentication

```bash
gregale account mfa enroll
```

This opens authenticator setup in your browser, where you scan the QR code
and enter a code. Turning it on signs out every other browser and revokes the
keys that CLI and agent sign-ins created. API keys you made by hand keep
working. `gregale account mfa rotate` gives you new recovery codes; the old
ones stop working.

When you enter a sign-in code, tick **Remember this browser for 30 days** to
skip the code on that browser until then. Sensitive actions still ask for a
code. The account page lists remembered browsers (at most 10) with
**Forget** and **Forget all browsers**. Changing your password or email, or
signing out everywhere, forgets them all.

To turn two-factor authentication off (`gregale account mfa disable`), you
need your password and a code from the last 5 minutes. Without your
authenticator, use a recovery code or the emailed disable link, which waits
24 hours before it takes effect. Signing in with your authenticator or a
recovery code during that time cancels it.

## See and end your sessions

```bash
gregale account sessions list
gregale account sessions revoke SESSION_ID
gregale account sessions revoke --all      # sign out every browser
```

A browser session lasts at most 7 days and ends after 48 hours without use.
A sign-in from a browser and network that none of your recent sessions used
sends you an email.

## Link Google or GitHub

```bash
gregale account provider list
```

This shows whether you have a password and two-factor authentication, and
which Google or GitHub identities are linked. **Link Google** and **Link
GitHub** on the account page link the provider account you sign in with,
even if its email differs from your Gregale email. Linking needs a verified
email and a recent sign-in, or a code from the last 5 minutes when two-factor
authentication is on.

Remove a linked provider from the account page. The last way to sign in
cannot be removed. After a removal, "Continue with Google" with the same
email is refused: use **Link Google** to add it back. Linking or removing a
provider emails you.

## Check your security activity

```bash
gregale account activity list
```

The list, also on the account page under **Security activity**, shows the
last 90 days of sign-ins, API keys, CLI and agent sign-ins, and changes to
your password, email, two-factor authentication and sign-in methods.

Gregale also emails you whenever an API key, a deploy token, or a CLI or
agent sign-in is created or rotated, so a credential you did not create gets
noticed.

## Require two-factor authentication in an organization

An owner who has two-factor authentication can require it from every
member:

```
PUT /v1/orgs/{slug}/security-policy  {"require_mfa": true}
```

While it is on, a member without two-factor authentication is refused on the
organization's routes with `403 org_mfa_required`, in the dashboard and with
API keys alike, until they turn it on. Their personal apps and keys are not
affected. Owners and admins are emailed whenever the policy changes.

## Related

- [Change your email or password](account-change-email-password.md)
- [Create, scope and rotate API keys](api-keys.md)
- [Read your account's audit log](audit-log.md)
- [Profile, sign-in and sessions](account.md#profile-sign-in-and-sessions)
