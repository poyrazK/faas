# ADR-20261129091127 · `gregale auth dev` and test users

- **Status:** accepted
- **Date:** 2026-11-29
- **Amends:** ADR-1190 (application Auth).

## Context

Building against Gregale Auth today needs a deployed Auth app: a managed
database, an app on the plan, and the application_auth flag. Local work and
CI either wake that app or hand-write a fake. The local trial of `gregale
auth init` (2026-11-29) did the latter for every framework. End-to-end tests
also need a real inbox or phone to sign in, so most teams skip the sign-in
flow in CI or call admin endpoints by hand.

The owner chose (2026-11-29): a local emulator built into the CLI, covering
core sign-in, the authenticator-app second step and organizations; test
users that work in the emulator always and on real Auth apps only outside
production; both fixed codes and a session API.

## Decision

### `gregale auth dev`

1. `gregale auth dev [--port 9999] [--state FILE] [--reset] [--site-url URL]
   [--redirect-url URL]... [--test-code CODE] [--org-claims on|off]` runs an
   Auth app emulator in the CLI process on `http://localhost:PORT`. It needs
   no Docker, database or account and works offline.
2. It serves the Auth app's own hosted pages (`templates/auth/ui`, embedded in
   the CLI) and the subset of the GoTrue and `/authz/v1` APIs those pages and
   `@gregale/auth` use: password, email-code and phone-code sign-up and
   sign-in, magic, recovery and email-change links, refresh, `/user`, logout, the authenticator-app (TOTP)
   factor, sessions, organizations, members, invitations, the active
   organization, `authorize`, `/settings/v1`, `/auth/v1/settings` and the
   JWKS. Anything else answers `501 not_in_emulator` naming the feature, so a
   missing piece is obvious rather than silently different.
3. Tokens have production's shape: ES256 with a `kid`, issuer
   `http://localhost:PORT/auth/v1`, audience `authenticated`, `aal`, `amr`,
   `session_id`, and the `org_*` claims when organization claims are on (the
   default in the emulator). The SDK verifiers already accept http on
   loopback, so backends verify emulator tokens unchanged.
4. Nothing is sent. Every email or text the Auth app would send (codes, magic
   links, recovery links, invitations) is printed to the terminal instead.
5. State (the signing key, users, sessions, organizations) is kept in
   `.gregale/auth-dev/state.json` in the project, so sessions survive a
   restart; `--reset` starts empty. That directory gets its own `.gitignore`
   (`*`), because the rest of `.gregale` is usually committed. Passwords are
   stored as bcrypt hashes and the file is written mode 0600. The emulator
   listens on 127.0.0.1 only and answers CORS only for loopback origins.
   `gregale auth init --local` wires a project to it without an account.
6. Roles are the Auth app's defaults (owner `*`, admin `members:manage` and
   `org:read`, member `org:read`). `authorize` reads the same authorization
   file as `gregale auth authz` when one is given with `--authz FILE`.

### Test users

7. A test address is an email address under the reserved `.test` top-level
   domain (RFC 6761: it can never receive mail), such as `ann@shop.test`, or a
   phone number in +1 555 555 0100 to 0199 (the 555 area code is unassigned
   and 555-01xx lines are reserved for fiction; one hundred numbers, so GoTrue
   can list them). Messages to test addresses are never sent and spend no
   message budget. A code sent to one is the app's test code
   (`--test-code`, six to ten digits), so UI tests type a known code through
   the real pages. In the emulator a test user's test code also completes the
   authenticator-app step, so tests need not compute TOTP; real Auth apps do
   not extend it to second steps: since GoTrue answers a test number with the
   test code for any text, a real app refuses a test number as a phone factor
   or as a new number for an existing user (`test_number_refused`). Neither
   takes the test code for an email change. Mail only to test addresses needs
   no email provider.
8. A test session is minted for a test address without any message: `POST
   /admin/v1/test-sessions {"email"|"phone"}` with an admin key holding
   `users:write` on a real Auth app, without one on the emulator. It creates
   the user, confirmed, if needed and returns GoTrue's session JSON. `gregale
   auth test-session (NAME | --url URL | --local) ADDRESS` prints it (or just
   the access token), and `createTestSession` in `@gregale/auth/server` calls
   it, for API tests that skip the sign-in pages.
9. On real Auth apps test users are off unless turned on with `gregale auth
   config APP --test-users on --test-code CODE`, and allowed only outside
   production: automatically in any scope other than `default` and
   `production` (staging, PR previews, environment branches), and there only
   for an app marked `--test-app on`. A test app says so in `gregale auth
   config` and `/settings/v1`. The CLI refuses the setting otherwise. The
   platform does not tell an app its scope, so the CLI also records the scope
   it turned test users on in (`AUTH_TEST_SCOPE`), and the Auth app refuses
   them at start unless that scope is not a production one or the app is a
   test app: a test code set by hand without that scope stays inert.
   `AUTH_TEST_SCOPE` is itself an app secret, so setting it by hand does turn
   test users on; the app logs `test_users_enabled` at every start, and a
   platform-provided scope would close this (not available today). Every test
   address shares one code, so wrong codes for test addresses spend a
   per-network attempt budget, and the code is compared in constant time. Fixed SMS codes
   (`GOTRUE_SMS_TEST_OTP`) are no longer an owner's passthrough setting; only
   this setting sets them, for the test numbers alone, and a value an owner
   set before is ignored with a `managed_secret_ignored` warning rather than
   refused, so those apps keep starting. Each test sign-in and
   test session is a security event (`test_user_signed_in`).
10. How a real Auth app honours the test code: GoTrue itself answers the test
   numbers with it (`GOTRUE_SMS_TEST_OTP`), so it never texts them; for a test
   email address the front drops the email GoTrue asks it to send, and when
   `/verify` brings the test code it exchanges it for a link GoTrue's admin
   API generates (`/admin/generate_link`), so GoTrue verifies a code of its
   own. It does so only for an existing user: the admin API would create a
   missing one past the app's sign-up policy, so a test address first signs
   up (or asks for a code) the ordinary way. A test sign-in neither trusts
   its network nor triggers a new-device alert. A test session for a number does not go through `/otp`, which
   allows one code a minute per number: the front sets the user's password
   to a fresh random one through the admin API and signs in with it. GoTrue
   is not patched.

## Consequences

- Local development and CI need no Auth app, database or flag; the emulator
  is close enough for the SDK, the hosted pages and backend verification, but
  it is not GoTrue: providers, passkeys, phone sign-in, SSO, SCIM, the OAuth
  server, CAPTCHA, hooks and rate limits are not emulated (501).
- Test codes and sessions never exist on production apps by default, and
  test addresses cannot belong to real people.
- Test numbers signed in with the test code still count against GoTrue's
  texts-sent rate limit (30 an hour per app) and its one code a minute per
  number; test sessions avoid both, but replace a test phone user's password.
- Copying a staging scope's secrets into production would carry
  `AUTH_TEST_SCOPE` with them; the CLI never does, and the setting shows in
  `gregale auth config` for that scope.
- Whether an environment is protected is checked when test users are turned
  on (and when `--test-app off` is passed, which must say whether test users
  stay on); protecting an environment later does not turn them off, so turn
  them off when you protect it.
- The emulator ships in slice 1; test users on real Auth apps (front, CLI
  config, `test-session`, SDK helper) in slice 2.
