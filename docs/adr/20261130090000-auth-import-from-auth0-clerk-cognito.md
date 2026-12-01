# ADR-20261130090000 · Importing users from Auth0, Clerk and Cognito

- **Status:** accepted
- **Date:** 2026-11-30
- **Amends:** ADR-1190 (application Auth).

## Context

`gregale auth import` takes Gregale's own JSON format: `id` (a UUID),
`email`, `password_hash` (bcrypt, argon2 or Firebase scrypt, the families
GoTrue v2.197.0 verifies), `email_confirmed`, `user_metadata` and
`app_metadata`. A team leaving Auth0, Clerk or Cognito must write that
conversion itself. The conversion also loses things:

- Phone-only users have no place in the format.
- The old provider's user ID is dropped, so the team's own tables, which
  key on it, no longer match.
- Clerk's PBKDF2, SHA and scrypt digests are refused.
- Cognito and Auth0, which never hand out hashes or need a support ticket
  to do so, leave every user to reset their password.

The owner chose (2026-11-30):

- a `--from` flag that reads each provider's native export;
- for users without a usable hash, both lazy migration against the old
  provider and a reset-link command for the users left over;
- imported TOTP secrets, linked social identities, organizations and the
  extra hash formats;
- stable UUIDv5 IDs, the old ID kept on the user, and a mapping file.

## What each provider exports

- **Auth0.**
  - The bulk user export job gives NDJSON with `user_id`
    (`<connection>|<id>`), `email`, `email_verified`, `phone_number`,
    `phone_verified`, `user_metadata`, `app_metadata` and `identities`.
  - Password hashes and MFA secrets come only through a support ticket, as a
    separate PGP-encrypted NDJSON file. Each row carries `_id.$oid` (the id
    after `auth0|`), `email`, `passwordHash` (bcrypt) and no metadata.
- **Clerk.** The dashboard export is a CSV with these columns, among others:
  - `id` (`user_...`), `first_name`, `last_name`, `username`;
  - `primary_email_address`, `verified_email_addresses`;
  - `primary_phone_number`, `verified_phone_numbers`;
  - `totp_secret`, `password_digest`, `password_hasher` (`bcrypt`, `argon2id`,
    `pbkdf2_sha256`, `pbkdf2_sha256_django`, `scrypt_firebase`, `sha256`, …).
- **Cognito.**
  - `aws cognito-idp list-users` gives `{"Users": [...]}`. Each user has
    `Username`, `UserStatus` and `Attributes` as name/value pairs: `sub` (a
    UUID), `email`, `email_verified`, `phone_number`, `phone_number_verified`,
    standard profile attributes and `custom:*`.
  - Cognito never exports password hashes or TOTP secrets.

## Decision

### Slice 1: reading the exports (CLI only)

1. `gregale auth import NAME --file FILE --from auth0|clerk|cognito
   [--hashes FILE] [--map-out FILE] [--dry-run]`. Without `--from` the
   command reads Gregale's own format, as before. `--hashes` takes Auth0's
   password-hash export and is refused with any other `--from`.
2. Each provider's records are converted in the CLI into Gregale's own
   format. The converted records then go through the same validation,
   batches and Auth app endpoint as before. The Auth app learns nothing
   about providers in this slice.
3. **IDs.**
   - A user's new ID is the UUIDv5 of `<provider>:<old id>` in the
     namespace `UUIDv5(URL, "https://gregale.dev/auth/import")`.
   - Re-running an import gives every user the same ID. Users created
     earlier come back as `email_exists`.
   - Cognito's `sub` is already a UUID and is kept as the ID, so tokens'
     `sub` claims stay the same.
   - Every converted user gets `app_metadata.legacy_provider` and
     `app_metadata.legacy_id` (Auth0 `user_id`, Clerk `id`, Cognito
     `Username`). An application can still look up its own rows by them.
4. **Mapping file.**
   - A real import writes a CSV `provider,legacy_id,id,email,phone` for every
     converted record to `--map-out`. It defaults to `<file>.gregale-ids.csv`
     beside the input. Its path is printed.
   - It is written before any user is created, so a run that stops halfway
     still leaves the mapping. The mapping is deterministic.
   - A dry run writes it only when `--map-out` is given.
5. **Phone numbers.**
   - The format gains `phone` (E.164) and `phone_confirmed`.
   - A record needs an email, a phone, or both. Phone-only users from Auth0,
     Clerk and Cognito are no longer lost.
   - The Auth app passes them to GoTrue's admin create as `phone` and
     `phone_confirm`.
   - Release N-1 Auth apps refuse a record with `phone` as `unknown_field`,
     which the CLI reports. Redeploying the Auth app fixes it.
6. **Passwords.**
   - A hash in a family GoTrue verifies (bcrypt, argon2, Firebase scrypt) is
     imported as `password_hash`.
   - Any other hash is left out in this slice and reported, and so is a
     TOTP secret. Those users are imported without a password; they can use
     any other sign-in method, or a reset, until slice 2 lands.
   - Auth0's `--hashes` rows are matched to users by `auth0|<$oid>`, falling
     back to the email.
7. **Reporting.**
   - Besides skipped records, the result lists what a converted record
     dropped: field, code, and record number. Codes are
     `password_hasher_unsupported:<name>`, `totp_secret_not_imported` and
     `identities_not_imported`.
   - `--dry-run` shows these, and counts the users with and without a
     password, before anything is created. Dropped fields don't fail the
     command; skipped records do, as today.
8. **Identities.**
   - Auth0 users whose `user_id` is not `auth0|…`, Clerk users without a
     password, and Cognito users in `EXTERNAL_PROVIDER` status signed in
     with a social provider.
   - They are imported with their email. Signing in with the same provider
     links by verified email, as GoTrue already does. Explicit identities
     come in slice 4.

### Slice 2: verifying other hashes and the old provider on first sign-in

1. New table `gregale_auth.legacy_passwords`:
   - `user_id uuid PRIMARY KEY REFERENCES auth.users ON DELETE CASCADE`;
   - `hasher text CHECK (hasher IN ('pbkdf2_sha256', 'pbkdf2_sha256_django',
     'pbkdf2_sha512', 'sha256_salted', 'sha512_salted', 'scrypt', 'md5'))`
     and `digest text`, both null when no digest was imported;
   - `placeholder text`, `reset_sent_at`, `created_at`.

   The import endpoint accepts `legacy_password: {hasher, digest}` and
   stores it there instead of passing it to GoTrue.

   A row marks "no password of their own yet". GoTrue v2.197.0 gives a user
   created without a password a random one (`adminUserCreate`), so
   `encrypted_password` is never empty. The import keeps that placeholder
   hash in the row, for every user with a digest or a `legacy_provider` and
   no hash GoTrue took. A row counts only while `encrypted_password` still
   equals it, so a user who sets a password any other way is never checked
   against the old provider again.
2. New sealed setting `legacy_sign_in`: `{provider: cognito|auth0, …
   endpoint, client id and, for Auth0, a client secret and connection,
   until: <cutoff>}`, kept as the Auth app's `AUTH_LEGACY_*` secrets. It is
   set with `gregale auth legacy set NAME --provider … --until DATE` (at most
   `api.AuthLegacySignInMaxDays` ahead) and removed with `gregale auth legacy
   off`; the client secret is read from stdin.
3. The Node front sees the answer to `POST /token?grant_type=password`. The
   check runs only after GoTrue has refused the password, so GoTrue has
   already checked the CAPTCHA when the app uses one. When GoTrue answers
   `invalid_credentials` and the user has no password, the front checks:
   - a `legacy_passwords` row, verified locally with `node:crypto`
     (constant-time compare);
   - or, before the cutoff, a user with `app_metadata.legacy_provider`
     matching `legacy_sign_in`, verified remotely: Cognito `InitiateAuth`
     `USER_PASSWORD_AUTH` for the imported `Username`, or the Auth0
     `password-realm` grant. Anyone can sign up at an Auth0 database
     connection with another user's email, so Auth0 counts only for an
     `auth0|…` user and only when the returned ID token's `sub` is that
     user's `legacy_id`.

   On success it sets the password through GoTrue's admin API (stored as
   bcrypt) and deletes the row. It then sends the grant again; when the app
   checks a CAPTCHA, whose token is single-use, it instead answers with a
   session minted from a magic link for the user's confirmed email. A user
   without one signs in again. Only a completed sign-in at the old provider
   counts: one that asks for a second factor or a new password does not. Attempt budgets
   (migration 0024) apply to every legacy check exactly as to a normal
   password attempt. A remote failure answers as GoTrue did, never with
   detail from the old provider.
4. The hash formats Clerk and Django write are covered, and so are salted
   SHA-256/512 (`salt$hex`) and plain scrypt (`$scrypt$n=,r=,p=$salt$hash`).
   GoTrue's own families keep going straight to GoTrue.

### Slice 3: reset links for the users left over

`gregale auth legacy send-resets NAME [--provider P] [--dry-run]` emails
a recovery link to imported users (`app_metadata.legacy_provider` set) who
still have no password. It goes through the Auth app's existing recovery
email and send budgets, in batches of `api.AuthImportResetBatch`. It
reports the number sent and skipped, and turns `legacy_sign_in` off, since
the old provider is being retired.

As built: each user emailed is marked (`legacy_passwords.reset_sent_at`)
and not picked again, so a stopped run is resumed by running it again and
no link already sent is replaced. `legacy_sign_in` is turned off only when
no email failed, no pending user lacks an email, and `--provider` was not
given. Only users who had a password at the old provider are pending: a
digest, or `password_at_provider` (Auth0 `auth0|…`, Cognito users not in
`EXTERNAL_PROVIDER` status); social-only users get no link. The links go
straight to the mailer, outside the per-recipient send budgets, since each
user is sent one once.

### Slice 4: authenticator secrets, identities and organizations

1. Import records gain the following fields:
   - `totp_secret` (base32): a verified TOTP factor in `auth.mfa_factors`,
     encrypted the way GoTrue stores its own;
   - `identities: [{provider, provider_id, email}]`: rows in
     `auth.identities` for providers the Auth app has configured.
   - Unconfigured providers are reported, not refused.
2. `gregale auth import-orgs NAME --from auth0|clerk --file FILE` reads:
   - Auth0 Management API organizations with their members and member
     roles;
   - or Clerk Backend API organizations with their memberships.

   It creates `gregale_auth.organizations` with memberships for users
   found by legacy ID. Roles not defined in the Auth app are created first
   as custom roles. Org IDs are UUIDv5 too, and the old ID is kept in
   org metadata.
3. Auth0's support export can carry MFA secrets too: `--hashes` reads them
   once this slice lands.

As built (2026-11-30):

1. **Social identities.** Only providers whose user id at the old provider
   is the provider's own subject are linked: Google, GitHub, Apple,
   Facebook (and Discord and GitLab in Gregale's own format). Others are
   reported.
2. **Organizations.**
   - They need no migration. Their ids are UUIDv5 of
     `<provider>:org:<old id>`, and the old id is kept in the mapping file
     rather than on the row.
   - Members are named by their imported user ids, which the CLI derives,
     so users are imported first.
   - A role the app does not define is not created, since roles are the
     app's declarative `AUTH_AUTHZ`. Those members get `member` and are
     counted, so the owner defines the role and changes them.
3. **Auth0 MFA secrets.** Their export format is not documented. They stay
   unsupported until a sample is available.
4. **Owners.** Owner-only actions need an owner in every organization.
   Clerk's `org:admin` has full control and becomes `owner`; Auth0 has no
   built-in role, so `--owner-role ROLE` names the one that does. The Auth
   app reports organizations left without an owner.
5. **Cognito custom attributes** go to `user_metadata`, not
   `app_metadata`: an app client lets users write them unless it was set
   up not to, so they are not claims an app may trust.

Command naming: `gregale auth import` takes the app name as its only
positional, so the later commands are `gregale auth legacy …` and
`gregale auth import-orgs` rather than `auth import` subcommands.

## Consequences

- A team can move in one command per provider and keep its own user keys.
  Users with an exported or verifiable hash keep their password. The rest
  either sign in once against the old provider before the cutoff, or get a
  reset link.
- The Auth app holds legacy digests for weaker schemes until each user's
  first sign-in. The table is admin-only, and rows are deleted after the
  password is upgraded or the user is deleted.
- Remote verification makes the Auth app call Cognito or Auth0 during
  sign-in until the cutoff. The cutoff and `send-resets` bound that window.
- New limits (`AuthImportResetBatch`, the legacy digest length) go in
  `pkg/api/limits.go`.
