# Change your email or password

Change the address you sign in with, set a new password, or reset a
forgotten one. Each of these signs out your browsers, so plan for it.

## Change your sign-in email

```bash
gregale account email update
```

This opens the account page. Confirm with your current password, or with a
fresh authenticator code when two-factor authentication is on.

1. Your current address is told about the request straight away, with how
   to stop it.
2. Gregale mails a link to the new address. It is valid for 1 hour.
3. Confirming signs out every browser and cancels any password-reset link
   sent to the old address. The old address gets a notice.

API keys keep working. Your billing email moves too, and so does the billing
email of any organization that billed to the old address. If the billing
provider refuses the change, you get an email saying which one to update.

Confirming also removes the Google or GitHub sign-ins linked under the old
address, such as a work Google account you no longer control, and emails you
for each.

If someone else changed your email, Gregale support can move the account
back within 30 days after checking your identity.

## Change your password

```bash
gregale account password update
```

This opens the form. A new password needs at least 12 characters, and is
refused when it is a common breached password, one repeated character, or a
plain sequence such as `123456789012`. The breached-password check uses a
list built into Gregale; your password is not sent anywhere.

## Reset a forgotten password

Use **Forgot password** on the sign-in page. A reset:

- signs out every browser and revokes the keys that sign-ins created;
- keeps API keys you made by hand working, and emails you a list of them so
  you can revoke any you do not recognise;
- removes linked Google or GitHub sign-ins whose email is not your Gregale
  email, and emails you for each;
- cancels a pending email change and invitations you sent that were not
  accepted yet.

## Too many wrong passwords

After 20 wrong passwords for one email address within an hour from one
network, password checks for that address pause on that network until the
hour is over, and you get one email. Someone guessing from elsewhere does not
lock you out. After 300 wrong passwords within an hour from all networks
together, checks pause everywhere.

Sign-in, changing your password or email, and turning off two-factor
authentication all count, and all pause. A password reset lifts the pause.

## Change your display name

```bash
gregale account update --name "Ada Lovelace"
gregale account update --clear-name
```

A name can be up to 80 characters.

## Related

- [Secure your Gregale sign-in](account-sign-in-security.md)
- [Profile, sign-in and sessions](account.md#profile-sign-in-and-sessions)
