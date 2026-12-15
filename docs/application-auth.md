# Application Auth

Application Auth gives your application its own users: sign-up, sign-in,
sessions, token refresh, sign-out, MFA and OAuth providers. It is separate from
your Gregale account login (`gregale login`). The design is
[ADR-1190](adr/1190-application-auth.md); this page covers what ships today.

## Quickstart

In your project's folder:

```sh
gregale auth init
```

`init` works out the framework from the project. It names the Auth app after
the folder (`shop` becomes `shop-auth`), or takes a name: `gregale auth init
shop-auth`. Then it:

1. Reuses an Auth app of that name if one is running. Otherwise it reuses the
   database `--database` names or `NAME-db`, or creates `NAME-db` (a
   development database that scales to zero). It shows what your plan
   includes and asks first. Auth needs a managed PostgreSQL database, so it
   runs on Hobby and above; the Free plan has none. Your first Auth app
   doesn't count against your plan's deployed apps. A second Auth app
   counts like any other app, and init stops
   before creating anything when your plan has no room for it. Pass
   `--yes` in scripts and agents.
2. Creates and deploys the Auth app as `gregale auth create` does. Sign-ins
   return to the framework's local dev URL unless you pass `--site-url`.
   Pass an email provider too, or add one before anyone signs up: without
   one, sign-up confirmations, password resets and magic links fail
   (see [Email](#email)).

   ```sh
   printf '%s' "$RESEND_API_KEY" | gregale auth init --yes --email-provider resend --email-from "Shop <auth@shop.example.com>" --email-api-key-stdin
   ```
3. Adds files to the project. It never overwrites one: a file already at the
   same path, under any script extension (`page.js` for `page.tsx`), or
   either Next.js edge file (`middleware` or `proxy`) is listed as `exists`.
   When your project already has middleware, `init` says what to add to it
   to protect `/dashboard`.

| Framework | Detected by | What it adds |
| --- | --- | --- |
| Next.js (App Router) | `next` in package.json | A `/sign-in` page that uses the hosted pages. `lib/gregale-auth*`: the browser client, which copies the access token to a cookie, and `currentUser()` for server components. Middleware (`proxy` on Next.js 16) that sends visitors without a session from `/dashboard` to `/sign-in`, and an example `/dashboard` page. `NEXT_PUBLIC_GREGALE_AUTH_URL` in `.env.local`. |
| React (Vite) | `vite` and `react` in package.json | `src/auth`, `src/RequireAuth` (sends signed-out people to the hosted sign-in page) and `src/UserBadge`. `VITE_GREGALE_AUTH_URL` in `.env.local`. Wrap the app in `<AuthProvider client={auth}>`. |
| Plain HTML | `index.html` | `gregale-auth.js`, which loads the SDK from esm.sh. Mark elements with `data-gregale-sign-in`, `data-gregale-sign-out`, `data-gregale-user`, `data-gregale-signed-in` and `data-gregale-signed-out`. |
| Node backend | package.json without either | `gregale-auth` with `verifyRequest(request)` and Express middleware `requireUser`. `GREGALE_AUTH_URL` in `.env`. |
| Python backend | pyproject.toml, requirements.txt or setup.py | `gregale_auth.py` with `verify_header()` (and `current_user` for FastAPI). `GREGALE_AUTH_URL` in `.env`. |

It also adds `@gregale/auth` to package.json, or `gregale-sdk[auth]` to
requirements.txt; install them as `init` says. `--framework` overrides the
detection. React without Vite (Create React App) is not wired. `--typescript`,
`--src`, `--next-major N`, `--fastapi` and `--esm` override what `init` reads
from the project. An existing Auth app keeps its database, so `--database` and
`--region` are refused with one. `--dry-run` shows what would be created and written and changes
nothing. `--no-write` sets Auth up and prints the files (with `--json`, their
contents) instead of writing them.

Agents use the MCP tool `gregale_auth_setup`. It runs the same steps and
returns the files for the agent to write. Called with `confirm=false`, it
returns the plan and its cost to show the user first. The CLI may not see the
project, so the agent passes `typescript`, `src`, `next_major`, `fastapi` and
`esm`, and skips any returned file the project already has.

If the Auth app's keys cannot be fetched (it is waking), the generated Next.js
middleware answers 503 instead of sending a signed-in visitor to `/sign-in`. `gregale_auth_status`
and `gregale_get_auth_config` read an Auth app's status and running settings.

## Local development

`gregale auth dev` runs an Auth app on your machine, with no account,
database or Docker:

```sh
gregale auth init --local   # wire the project to http://localhost:9999
gregale auth dev            # in another terminal
```

It serves the same hosted pages (`/ui/sign-in`, `/ui/sign-up`, `/ui/account`,
`/ui/invitation`, ...) and the API that they and `@gregale/auth` use:
password, email-code and phone-code sign-in, magic and reset links, refresh
and sign-out, the authenticator-app second step, sessions, organizations,
members, invitations, the active organization and `authorize`. Tokens look
like a deployed app's (ES256, the `org_*` claims, ten minutes), and the
backend verifiers accept them, because they allow `http://localhost`.

Nothing is sent: every email and text, with its code or link, is printed in
the terminal. Users, sessions, organizations and the signing key are kept in
`.gregale/auth-dev/state.json`, which has its own `.gitignore`; `--reset`
starts over. Sign-ins return to the framework's dev URL unless you pass
`--site-url`, and `--redirect-url` allows more. `--authz FILE` loads the
roles and policies you give `gregale auth create --authz`, and `--org-claims
off` leaves the active organization out of tokens.

Anything else (sign-in providers, passkeys, SSO, SCIM, the OAuth server,
CAPTCHA, hooks, rate limits, the rest of the admin API) answers `501
not_in_emulator`, so you know to try it on a deployed Auth app.

### Test users

Email addresses ending in `.test` (`ann@shop.test`) and the phone numbers
+1 555 555 0100 to 0199 are test users: they can never belong to a real
person. Nothing is ever sent to them. Their sign-in code is the test code
(`424242`, or `--test-code`), so end-to-end tests type it into the real pages.
In `gregale auth dev` it also completes the authenticator-app step. To skip
the pages, sign a test user in directly; the user is created if needed:

```sh
TOKEN=$(gregale auth test-session --local ci@shop.test --access-token)
curl -H "Authorization: Bearer $TOKEN" http://localhost:3000/api/me
```

Without `--access-token` it prints the whole session JSON (`access_token`,
`refresh_token`, `user`, ...). From a Node test, `createTestSession` in
`@gregale/auth/server` does the same:

```ts
import { createTestSession } from '@gregale/auth/server'
const { access_token } = await createTestSession({ url: 'http://localhost:9999', email: 'ci@shop.test' })
```

#### Test users on a deployed Auth app

A deployed Auth app has test users too, but only outside production. Turn
them on in a staging or preview scope with the code tests will type:

```sh
gregale auth config shop-auth --env staging --test-users on --test-code 424242
```

The CLI refuses this in the `default` and `production` scopes, and the Auth
app checks again at start, unless the app never serves real users and you mark
it with `--test-app on`. The code is never shown in `/settings/v1`; `gregale
auth config` shows `test users: on` (and `(test app)`). Test emails need no
email provider. A test number cannot be enrolled as a phone second step or
given to an existing user (`test_number_refused`), and the test code does not
confirm an email change.

There, a test session needs an admin key with `users:write` (`gregale auth
admin-key create shop-auth --scopes users:write`):

```sh
gregale auth test-session --url https://shop-auth-staging.gregale.app ci@shop.test --access-token --admin-key-stdin < admin-key.txt
```

and `createTestSession({ url, email, adminKey })` takes it as `adminKey`.
Every test sign-in and test session is a security event of kind
`test_user_signed_in` (`gregale auth activity shop-auth --security --kind
test_user_signed_in`). Test numbers need phone sign-in on. Signing one in
with the test code on the hosted pages counts against its 30 texts an hour,
though none is sent; a test session for a number does not, and sets the
user's password to a new random one each time, so don't give test phone
users passwords your tests rely on. Fixed SMS codes you set by hand
(`GOTRUE_SMS_TEST_OTP`, say for an app-store reviewer) keep working; test
users add the test numbers after them, and a test number answers only with
the test code.

## Create it

Start with a ready managed database whose backend advertises the `auth`
credential mode.

```sh
gregale auth create shop-auth --database shop-db --site-url https://shop.example.com
gregale auth status shop-auth
```

The command reserves an ordinary app, attaches an `auth` database binding,
generates an ES256 signing key and seals it with the other settings, and
deploys a pinned GoTrue (Supabase Auth) v2.197.0 server through the normal
builder and deploy path. Repeat with `--resume` to continue after a failure;
existing signing keys are never replaced.

| Flag | Meaning |
| --- | --- |
| `--site-url` | Where users return after sign-in. HTTPS, or HTTP on a loopback host. |
| `--redirect-urls` | Additional allowed redirect targets, comma-separated (at most 50). |
| `--autoconfirm` | Sign users in without email confirmation. Development only. |
| `--disable-signup` | Only invited or administrator-created users can sign in. |
| `--scope` | Environment scope for the binding, secrets and deployment. |

## Use the tokens

The API is served under `https://<auth-host>/auth/v1`. Access tokens are ES256
JWTs with `sub`, `session_id`, `aud=authenticated` and a 600-second lifetime;
refresh tokens rotate on every use. GoTrue's API is compatible with the
`supabase-js` auth client pointed at that URL.

Verify the tokens wherever they are used:

- **Data API:** `gregale data-api create NAME --database DB --auth shop-auth`,
  then write row-level security policies (see below).
- **Edge JWT rules:** `gregale edge rule create --app APP --kind jwt
  --match-host HOST --jwt-auth shop-auth` requires a valid token on a route.
- **Your own backend:** the Go, Python and Node SDKs (see below).

Sign-out and bans end refresh immediately. A token already issued stays valid
for edge-only checks until it expires, at most 600 seconds later.

A new password needs the current one (`updateUser({ password, currentPassword })`),
except in a password reset or for a user who has no password yet, so a stolen
access token cannot take over an account. Without it GoTrue answers
`current_password_required` or `current_password_invalid`.

### In your backend

The Go, Python and Node SDKs check a token's ES256 signature against the Auth app's
published keys, its issuer (`https://<auth-host>/auth/v1`), its audience
(`authenticated`) and its expiry, allowing 60 seconds of clock skew. They cache
the keys for five minutes and refetch at most every 30 seconds when a token
names an unknown key, so key rotation needs no restart and a parked Auth app is
not woken by verification. Until the first fetch succeeds (the Auth app is
waking or restarting) they answer 503 and refetch the keys after five seconds. While a refetch is failing, a token naming a key they have not cached also gets 503 rather than 401, since the key may be new. Like edge rules, a verified token stays valid until
it expires; `Authorize` asks the Auth app, which also checks that the session
is still active.

Go (`github.com/gregale-dev/gregale-go/auth`, standard library only):

```go
client, err := auth.New("https://shop-auth.gregale.app")
if err != nil {
	return err
}
// 401 without a valid token, 503 when the keys cannot be fetched.
mux.Handle("/api/docs/", client.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.FromContext(r.Context()) // claims.Subject is the user ID
	token, _ := auth.BearerToken(r)
	ok, err := client.Authorize(r.Context(), token, "read", auth.Resource(orgID, "doc", docID))
	// ...
})))
```

Python (install `gregale-sdk[auth]` as [Install the SDKs](sdks.md#python)
shows; `faas_sdk` on PyPI is not Gregale's), here as a FastAPI dependency:

```python
from fastapi import Header, HTTPException
from gregale.preview.auth import AuthClient, AuthUnavailableError, InvalidTokenError, NoTokenError, bearer_token, resource

auth = AuthClient("https://shop-auth.gregale.app")

async def current_user(authorization: str | None = Header(None)):
    try:
        return await auth.verify_async(bearer_token(authorization))
    except (NoTokenError, InvalidTokenError):
        raise HTTPException(401)
    except AuthUnavailableError:
        raise HTTPException(503)

# allowed = await auth.authorize_async(token, "read", resource(org_id, "doc", doc_id))
```

`verify` and `authorize` are the synchronous forms for Flask or Django.

Node, Deno, Bun and edge runtimes (`@gregale/auth/server`, WebCrypto only):

```ts
import { createVerifier, bearerToken, resource, AuthError } from '@gregale/auth/server'

const auth = createVerifier({ url: 'https://shop-auth.gregale.app' })

export async function handler(request: Request) {
  try {
    const token = bearerToken(request.headers.get('authorization'))
    const claims = await auth.verify(token) // claims.sub is the user ID
    if (!(await auth.authorize(token, 'read', resource(orgId, 'doc', docId)))) return new Response(null, { status: 403 })
    // ...
  } catch (err) {
    if (err instanceof AuthError) return new Response(null, { status: err.status }) // 401, or 503 when the keys cannot be fetched
    throw err
  }
}
```

### Custom claims

Put your own values, such as a plan, a tenant or feature flags, in a user's
tokens. Your backend sets them with the admin key whenever they change, for
example from a billing webhook:

```sh
gregale auth users claims shop-auth ada@example.com --set plan=pro --set seats=5 --unset trial
```

```ts
await fetch(`https://shop-auth.gregale.app/admin/v1/users/${userId}/claims`, {
  method: 'PATCH',
  headers: { Authorization: `Bearer ${adminKey}`, 'Content-Type': 'application/json' },
  body: JSON.stringify({ set: { plan: 'pro', seats: 5 }, unset: ['trial'] }),
})
```

Tokens carry them as `app_metadata`: `claims.appMetadata.plan` in Node,
`claims.AppMetadata["plan"]` in Go, `claims.app_metadata["plan"]` in Python,
and `gregale_auth.claims() -> 'app_metadata' ->> 'plan'` in row-level
security. Only the admin API can write them; users cannot change their own.
A change shows in the user's next token, issued at their next refresh, at
most ten minutes later (the access token lifetime). Names are letters,
digits and `_`, starting with a letter; `provider` and `providers` are
GoTrue's own. Values are any JSON except null (unset a claim instead), and a
user's claims are at most 1,000 bytes of JSON, because every token carries
them. On the command line a value that is JSON (`5`, `true`, `{"beta":true}`,
`"007"`) keeps its type, and anything else is text. `gregale auth users claims
shop-auth USER` without flags shows them, as does the dashboard's user panel,
where they can be edited as JSON.

### Open the app as a user (impersonation)

Support staff can see exactly what a user sees, without their password:

```sh
gregale auth config shop-auth --impersonation on
gregale auth users impersonate shop-auth ada@example.com --reason 'Ticket 4821: billing page blank' --minutes 15
```

The command prints a link to your site URL that carries a new session for
the user; open it in a private window, where `@gregale/auth`'s
`sessionFromUrl()` picks it up as it does after a hosted sign-in. The
dashboard's user panel has the same under **Open as this user**. The
session is real (row-level security, `authorize()`, realtime and storage
treat it like the user's own) and:

- lasts 5 to 60 minutes (default 30), after which it cannot refresh;
- is recorded with the admin key that opened it and the reason given:
  `gregale auth impersonations list shop-auth [--user ada@example.com]`;
  `gregale auth impersonations end shop-auth ID` ends it early;
- carries `act: {"sub": "admin:<key ID>"}` (RFC 8693) in its tokens, which
  the backend SDKs report as `claims.actor` (Node and Python) and
  `claims.Actor` (Go), `auth.actor()` in the browser, and row-level security
  reads as `gregale_auth.claims() -> 'act'`. Use it to show a banner and to
  refuse what only the person may do, such as paying;
- cannot change the user's password, email, phone, second factors,
  passkeys or linked sign-ins, approve third-party apps, end their other
  sessions or delete the account (`403 impersonation_restricted`); signing
  itself out works;
- cannot leave access behind in the user's organizations: no
  service-account secrets or invitations, role changes, or changes to the
  organization's second-factor rule, identity providers or domains (use the
  admin key for those, so they are recorded as yours). It may remove
  members and revoke invitations, including as team actions; those, like
  every organization change it makes, carry `impersonated_by` with your
  admin key's ID in the organization's audit log and team action history;
- appears to the user on their account page as opened by support.

Only users with a confirmed email address can be opened: GoTrue has no
"sign in as" for administrators, so the Auth app redeems a one-time sign-in
link for them, which also updates their last sign-in time. Banned users
cannot be opened. The admin API routes are `POST
/admin/v1/users/{id}/impersonate` `{reason, minutes?}`, `GET
/admin/v1/impersonations[?user=]` and `DELETE /admin/v1/impersonations/{id}`.

## Your data

Users, sessions and identities live in the `auth` schema of your own database,
so a `pg_dump` exports them. The `auth` binding acts as the owner of only the
`auth` and `gregale_auth` schemas: it cannot read or change your other tables,
and your runtime and read-only bindings cannot read `auth`. Creation fails if
your database already has an `auth` schema owned by another role.

GoTrue migrations run in the deployment's release task. The image checks every
pinned upstream migration byte for byte. The release runner verifies the raw
files again, applies the overlay for a migration whose grants assumed a role
named `postgres`, and records progress in `auth.schema_migrations`. Each file and
its version record commit together; retries skip recorded versions. GoTrue's
stock migration command uses embedded SQL and cannot apply this overlay, so the
release runner applies the verified files directly. Serving uses `auth serve`
and performs no migration.

## Change settings

`gregale auth config shop-auth` shows the running app's settings. Add flags to
change them; the app restarts to apply the change. The dashboard's Auth page
(`/dashboard/apps/shop-auth/auth`) shows and edits the same settings,
providers and email delivery, and rotates signing keys.

```sh
gregale auth config shop-auth --password-min-length 12 --password-require lower,upper,digit
gregale auth config shop-auth --signup off --mfa on
gregale auth config shop-auth --email-provider resend --email-from 'Shop <auth@shop.example.com>' --email-api-key-stdin
```

| Flag | Meaning |
| --- | --- |
| `--site-url`, `--redirect-urls` | Where users return after sign-in; `--redirect-urls none` clears the list. |
| `--signup on\|off` | Whether anyone may sign up, or only invited and administrator-created users. |
| `--autoconfirm on\|off` | Skip email confirmation. Development only. |
| `--password-min-length N` | Minimum password length, 8 (the default) to 72. |
| `--password-require CLASSES` | `lower`, `upper`, `digit` and `symbol`, comma-separated, or `none`. |
| `--leaked-password-check on\|off` | Refuse passwords found in known breaches (Have I Been Pwned). On by default; only the first five characters of the password's SHA-1 hash leave the app, and a password is accepted if the service cannot be reached. |
| `--mfa on\|off` | Let users enrol an authenticator app (TOTP). `off` stops new enrolments; enrolled users keep verifying. |
| `--mfa-phone on\|off`, `--recovery-codes on\|off` | SMS codes as a second factor, and one-time recovery codes (see Two-step verification). |
| `--email-provider`, `--email-from`, `--email-api-key-stdin` | HTTPS email delivery (see Email); `--email-provider none` removes it. |
| `--authz FILE` | Replace custom roles and policies (see Organizations and roles). |
| `--events on\|off` | Publish user lifecycle events to your event bus (see Lifecycle events). |
| `--link-customers on\|off` | Make each organization a platform tenant of your account (see [Platform tenants](platform-tenants.md#make-auth-organizations-your-customers)). Turns `--events` on; `off` keeps the tenants. |
| `--passkeys on\|off`, `--passkey-rp-id DOMAIN` | Passkey sign-in (see Passkeys). |
| `--brand-name`, `--brand-color`, `--brand-logo-url` | The hosted pages' name, accent colour and logo (see Hosted pages); `none` removes one. |
| `--captcha turnstile\|hcaptcha\|off`, `--captcha-site-key`, `--captcha-secret-stdin` | A CAPTCHA on sign-up, sign-in and password reset (see CAPTCHA). |
| `--activity-retention DAYS\|forever` | How long sign-in activity is kept (see Manage users). |
| `--security-log-days N\|default` | How long security events are kept, 30 days by default (see Security events). |
| `--sms PROVIDER\|off`, `--sms-account`, `--sms-sender`, `--sms-secret-stdin` | Phone sign-in by text message (see Phone sign-in). |
| `--sms-countries CODES\|all` | The countries phone sign-in may text (see Phone sign-in). |
| `--sso on\|off` | Organization single sign-on with SAML (see Organization single sign-on). |
| `--org-sso on\|off` | Let organizations connect their own identity provider (see Organization single sign-on). |

Settings are app secrets, which are write-only, so the CLI and the dashboard
read them back from the running app's public `/settings/v1`. It reports only
values that are public anyway or harmless: URLs, enabled providers, password
rules, whether MFA, passkeys and CAPTCHA are on, the email provider and
sender (never its API key), the branding, the activity retention and the
signing key IDs.

### Sign-in providers

```sh
gregale auth providers enable shop-auth google --client-id ID --client-secret-stdin
gregale auth providers list shop-auth
gregale auth providers disable shop-auth google
```

Register `https://<auth-host>/auth/v1/callback` as the callback URL with the
provider; the Auth app sets it for every enabled provider. Supported:
`apple`, `azure`, `bitbucket`, `discord`, `facebook`, `figma`, `github`,
`gitlab`, `google`, `kakao`, `keycloak` (requires `--url`), `linkedin_oidc`,
`notion`, `slack_oidc`, `spotify`, `twitch`, `workos`, `x` and `zoom`. `--url`
also points `gitlab`, `azure` or `workos` at a self-hosted server or tenant.
Enabling replaces the provider's credentials; disabling removes them. The
hosted sign-in page shows a button for each enabled provider.

### Passkeys

```sh
gregale auth config shop-auth --passkeys on
```

Users sign in with a fingerprint, face or device PIN instead of a password. The
hosted sign-in page gains **Sign in with a passkey**, and after a password
sign-in or sign-up it offers to add one to users who have none. Passkeys are
discoverable, so users don't type an email address. In your own pages, use
`auth.signInWithPasskey()` and `auth.passkeys.register()`, `list()`, `rename()`
and `remove()` from `@gregale/auth`.

A passkey belongs to one domain: the Auth app's host (`shop-auth.gregale.app`),
so passkeys work on the hosted pages and in your pages that call the Auth app.
Only HTTPS origins on that domain may use them: the Auth app, and your site URL
and redirect URLs that are on it. Custom domains are not supported for Auth
apps yet (see [Current limits](#current-limits)), so passkeys cannot be shared
with your site's own domain.

### Wallet sign-in (Web3)

Let people sign in with an Ethereum or Solana wallet:

```sh
gregale auth config shop-auth --web3 ethereum,solana   # or ethereum, solana, off
```

```ts
await auth.signInWithWeb3({ chain: 'ethereum' }) // window.ethereum; or { chain: 'solana' } with window.solana
```

The wallet asks its owner to sign a message naming your page (Sign-In With
Ethereum, EIP-4361, and its Solana equivalent); GoTrue checks the signature,
that the message names your site URL or an allowed redirect URL over HTTPS
(or localhost), and that it is at most ten minutes old. The first sign-in
creates the user, whose sign-in method is `web3`; a wallet has no email
address, so the [sign-up rules](#who-may-sign-up) that need one refuse it.
Pass `wallet` to use another injected wallet, `uri` when the page is not
your site URL, and `statement` to change the line the wallet shows. The
hosted sign-in page offers the wallets the visitor's browser has. GoTrue
does not remember the messages it accepted, so a signed message is a
ten-minute credential for whoever holds it: serve the page over HTTPS.

### Phone sign-in

Users can sign in with a code texted to their phone, sent through your own SMS
account; Gregale sells no messages. Supported: `twilio` (Programmable
Messaging), `twilio_verify`, `messagebird`, `textlocal` and `vonage`.

```sh
printf '%s' "$TWILIO_AUTH_TOKEN" | gregale auth config shop-auth --sms twilio --sms-account "$TWILIO_ACCOUNT_SID" --sms-sender "$TWILIO_MESSAGING_SERVICE_SID" --sms-secret-stdin
```

| Provider | `--sms-account` | `--sms-sender` | `--sms-secret-stdin` |
| --- | --- | --- | --- |
| `twilio` | Account SID | Messaging service SID or phone number | Auth token |
| `twilio_verify` | Account SID | Verify service SID | Auth token |
| `messagebird` | — | Originator | Access key |
| `textlocal` | — | Sender | API key |
| `vonage` | API key | From number or name | API secret |

The hosted sign-in page gains **Sign in with a phone number**
(`/ui/phone`): it texts a code, a new number signs up unless sign-up is
closed, and the code signs the user in. The message reads "Your <name> code is
123456" with the hosted pages' display name; set `GOTRUE_SMS_TEMPLATE` as an
app secret to change it. In your own pages, use
`auth.signInWithPhone({ phone })` and `auth.verifyPhone({ phone, code })` from
`@gregale/auth`. Numbers need their country code (`+447700900123`).

Anyone can make the Auth app text any number, which costs you money and
attracts SMS pumping fraud, where bots make apps text premium numbers abroad.
Turn on CAPTCHA with phone sign-in: it protects sending a code. Also limit
the countries the app texts to those you serve, by calling code:

```sh
gregale auth config shop-auth --sms-countries 1,44,49
```

The Auth app then refuses to text, or to add as a phone or MFA factor, any
number outside those countries, answering `sms_country_not_allowed` before
anything is sent. `1` covers the United States, Canada and the other North
American numbering plan countries. `--sms-countries all` removes the limit. GoTrue also sends at most 30 messages an hour per running
instance and one code a minute per number. Codes last five minutes; set
`GOTRUE_SMS_OTP_EXP` (seconds) to change that. `--sms off` turns phone sign-in off and
removes the provider's credentials; changing provider removes the previous
one's.

### Two-step verification

Users can add a second factor: an authenticator app (on by default), SMS codes
(`--mfa-phone on`, which needs an SMS provider; see Phone sign-in) or both.
With `--recovery-codes on` they can also create one-time recovery codes, which
stand in for a lost second factor but never replace it. A user who has a
second factor signs in at assurance level `aal1` and reaches `aal2` by
entering a code.

The hosted sign-in pages ask for the code after a password, phone or passkey
sign-in, offer the user's other factors and recovery codes, and hand the
application an `aal2` session. In your own pages, use `@gregale/auth`:

```ts
const { totp } = await auth.mfa.enrollTOTP({ friendlyName: 'Phone app' }) // show totp.qr_code
const challenge = await auth.mfa.challenge(factorId)
await auth.mfa.verify({ factorId, challengeId: challenge.id, code })
const { current, next } = await auth.mfa.assuranceLevel() // next is 'aal2' when the user must verify
const { codes } = await auth.mfa.recoveryCodes.generate()   // shown once
```

Require `aal2` where it matters: in row-level security with
`gregale_auth.claims()->>'aal' = 'aal2'`, or in a backend from
`claims.AAL` (Go), `claims.aal` (Python) or `claims.aal` (Node). An
organization can also require it of its own members; see
[Require a second factor](#require-a-second-factor).

### CAPTCHA

```sh
printf '%s' "$TURNSTILE_SECRET" | gregale auth config shop-auth --captcha turnstile --captcha-site-key "$TURNSTILE_SITE_KEY" --captcha-secret-stdin
```

GoTrue then requires a CAPTCHA token on sign-up, password, magic-link and
phone sign-in, password reset and passkey sign-in. The hosted pages render the
provider's widget (Cloudflare Turnstile or hCaptcha) and allow its origin, and
only its origin, in their content security policy. In your own pages, pass the
widget's token as `captchaToken` to `signUp`, `signInWithPassword`,
`signInWithMagicLink`, `resetPasswordForEmail` and `signInWithPasskey`.
`--captcha off` removes the keys. Changing CAPTCHA always takes all three
values.

### Who may sign up

Limit sign-up by email domain, refuse throwaway addresses, or open sign-up
only to invited and approved people, with an optional waitlist:

```sh
gregale auth config shop-auth --signup-domains acme.com,acme.io     # only these domains (any removes the list)
gregale auth config shop-auth --blocked-domains spam.example        # refused, with their subdomains (none removes)
gregale auth config shop-auth --block-disposable on                 # throwaway addresses refused
gregale auth config shop-auth --signup-access waitlist              # open, invite or waitlist
```

The Auth app checks every self-service sign-up through GoTrue's
before-user-created hook: email and phone, magic links and codes, OAuth
providers, SSO, anonymous users and Web3. Users you create or import with the
admin key are not checked. An allowed domain matches exactly (`eng.acme.com`
is not `acme.com`); a blocked or throwaway domain also covers its
subdomains. The throwaway list is the public-domain
[disposable-email-domains](https://github.com/disposable-email-domains/disposable-email-domains)
list, about 10,000 domains, updated with the Auth template. Phone and
anonymous sign-ups carry no address, so an allowlist or restricted access
refuses them.

With `--signup-access invite`, an address may sign up when it holds a
pending organization invitation or you approved it. With `waitlist`, a
refused sign-up also joins a waitlist (at most 10,000 waiting addresses;
GoTrue's sign-up rate limits and CAPTCHA stand in front of it). People
signing in through an identity provider you registered (SSO) are not held
back by either. Approve addresses, waiting or not:

```sh
gregale auth signups list shop-auth --status pending
gregale auth signups approve shop-auth ada@example.com bob@example.com   # emails them; --no-email to skip
gregale auth signups remove shop-auth eve@example.com
```

or from the dashboard's **Sign-ups** tab. With an email provider set up,
approval sends the `signup_approved` email (its wording can be changed like
the others) with a link to the hosted sign-up page. The admin API routes are
`GET /admin/v1/signups?status=pending|approved|all`, `POST
/admin/v1/signups/approve` `{emails, notify?}` and `DELETE
/admin/v1/signups/{email}`.

A refused sign-up fails with HTTP 403 and a stable code, which the hosted
pages explain and `@gregale/auth` reports as `AuthError.code`:
`email_domain_blocked`, `disposable_email`, `email_domain_not_allowed`,
`signup_restricted` (no address), `signup_invitation_required`, `waitlisted`
or `waitlist_full`. If the check itself cannot run, sign-up fails with 503
`signup_check_unavailable` rather than let a restricted sign-up through.
These rules apply when an account is created: an anonymous user who later
adds an address, or a user who changes theirs, is not checked again.

### Session limits

By default a session lasts until the user signs out. Limit how long a sign-in
lasts, how long it may go unused, or how many sessions a user keeps:

```sh
gregale auth config shop-auth --session-max-age 30d --session-idle 7d --single-session on
```

- `--session-max-age` ends a session that long after sign-in, whatever its use.
- `--session-idle` ends a session nobody has used for that long.
- `--single-session on` keeps only each user's most recently used session:
  signing in elsewhere ends the older ones.

Limits take `45m`, `12h` or `30d` (15 minutes to 365 days), or `off`. The
dashboard's Settings form has the same fields. The Auth app applies them when
a session renews its access token, so a session past its limit ends at its
next renewal, and an access token already issued keeps working until it
expires, at most ten minutes later. The user then signs in again. The account
page's list of sessions leaves out the ones past their limits.

### Wrong passwords and codes

The Auth app counts wrong passwords and wrong second-step codes in its
database, so every instance shares the count and it survives the app
parking and waking:

| Budget | Limit in 15 minutes |
| --- | --- |
| Wrong passwords for one account from one client address | 10 |
| Wrong passwords for one account from any address | 50 |
| Wrong authenticator, SMS or recovery codes for one user | 10 |

A spent budget answers `429` with `error_code` `too_many_attempts`, the
limit, the count, this page's address and a `Retry-After` header until its
window ends, before GoTrue checks the
password; a correct password from the same address is held too. Held
attempts are not counted, so hammering a held address does not spend the
account's budget.

Someone who spends an account's budget from many addresses cannot lock its
owner out on a network they use: past that budget, a password sign-in
still goes ahead from a network (an IPv4 address or IPv6 /64) the account
signed in from in the last 30 days, or, when the app uses
[CAPTCHA](#captcha), from anywhere with a solved CAPTCHA, which GoTrue
checks on every password sign-in, up to four times the budget (200 in 15
minutes). Without CAPTCHA, the owner on a network
they have not used (travelling, a new provider) waits for the window to
end like everyone else, so turn CAPTCHA on if that matters; magic links,
codes, providers and passkeys keep working meanwhile. A network counts as
trusted only once a client used a session there (a sign-in only an email
link's redirect showed is not enough, since link scanners follow those,
and refreshing a session trusts only a network the account is already
trusted on or where that device just got a session by redirect, so a
stolen refresh token does not make its network trusted),
and never when more than 20 accounts signed in from it in those 30 days,
such as your own server signing users in. Sign-ins your server completes
for a user (a code exchange or sign-in from Node, Python, Go, curl and
similar HTTP libraries, or with no user agent; Android's okhttp counts as a
device) are not recorded at all: they
neither trust a network nor alert. Signing in clears the address's count
but leaves the account's failures, so it does not hand the guesser a fresh
budget; a correct password is never counted as a failure. Failed
service-account secrets are counted the same way, per client address.
Counts are kept as digests, never as addresses or numbers, and are deleted
a day after their window.

### Messages sent

Sign-in codes, magic links, password resets, confirmation emails and texts,
email and phone changes, re-authentication codes and SMS second-factor
challenges cost you money and may reach a stranger. The Auth app counts
each request that may send one, in its database:

| Budget | Default an hour | Change it with |
| --- | --- | --- |
| Messages to one email address, phone number or (for re-authentication and SMS challenges) user | 5 | `--messages-per-recipient` (1-50, or `default`) |
| Messages one network asks for | off | `--messages-per-network` (1-1000, or `off`) |

```sh
gregale auth config shop-auth --messages-per-recipient 3 --messages-per-network 100
```

A spent budget answers `429` with `code` and `error_code`
`too_many_messages` (supabase-js reads the latter), `scope`
(`recipient` or `network`), the limit, the count, `Retry-After` and this
page's address, before GoTrue sends anything. A request GoTrue refuses is
not counted, nor is one GoTrue never answered. An email or phone change
also counts against the signed-in user, since GoTrue writes to the current
address too; a forged token's count is given back when GoTrue refuses it,
and a profile save that leaves the email and phone unchanged is not counted.
An email address's budget is its inbox's: `ann+1@example.com` shares
`ann@example.com`'s, and Gmail addresses ignore dots. So that a stranger asking
for someone's links cannot keep them from signing in, a request from a
network that account trusts (see above) passes a spent recipient budget,
up to four times the budget. The network budget is off by default
because an app that sends sign-in emails from its own server asks from one
network for all its users; turn it on only if your users call the Auth app
from their own browsers or apps.

### New-device alerts

When the app has an [email provider](#email), a sign-in from both a network
and a device the account has not used in 90 days emails the person, naming
the browser and system, the network and the time, so they can reset their
password if it was not them. A first sign-in, or the first after 90 days
away, sends nothing, and so does a sign-in only an email link's redirect
showed (link scanners follow those); a refreshed session from a new network
and device alerts, since a stolen refresh token looks like that. At most
one alert goes out per device in 90 days; if sending fails, the sign-in is
still recorded and the next sign-in from that device tries again. Sessions support staff open as a
user are never recorded. The device is what
the client says it is, so someone who copies the person's browser and
system from a new network gets no alert; the alert is a signal, not a
guarantee. Without an email provider, `gregale auth config` shows alerts as
on but none are sent. Change the wording
with the `new_device` email; turn alerts off with:

```sh
gregale auth config shop-auth --new-device-alerts off
```

The Auth app remembers networks and devices as digests per user (a device
is its browser's user agent without version numbers), never as addresses,
and forgets them after 90 days.

### Security events

GoTrue's activity log shows sign-ins, but not what the protections above
did. The Auth app records that itself, so you can tell someone guessing
passwords from a user who forgot theirs:

| Event | When |
| --- | --- |
| `password_failed` | A wrong password |
| `code_failed` | A wrong second-step code (authenticator, SMS or recovery code) |
| `held` | An attempt refused because a budget is spent (`429 too_many_attempts`) |
| `captcha_pass` | A sign-in past a spent account budget because the app checks a CAPTCHA |
| `trusted_pass` | A sign-in, or a message, past a spent budget from a network the account trusts |
| `message_limited` | A message refused because a budget is spent (`429 too_many_messages`) |
| `new_device_alert` | A sign-in from a network and a device the account had not used in 90 days (`emailed` says whether the new-device email went out) |
| `released` | An administrator released the user's holds (`budgets` cleared, `admin_key`) |
| `test_user_signed_in` | A test address signed in with the test code, or an admin key minted a test session (`method`: `email_code`, `phone_code` or `test_session`, with `admin_key`) |

Alike events share one entry with a count: wrong passwords for one account
from one network in one minute, or every attempt one spent budget refused
for one account from one network until it reopened. `captcha_pass` is
recorded only when GoTrue accepted the CAPTCHA and went on to check the
password. An entry names the network (an IPv4 /24 or IPv6 /48),
never the address, and keeps a digest of the first address it saw (the
same address always gives the same digest); it does not count how many
addresses in the network took part. A wrong password for an address no account has
is recorded without a user.

On the dashboard's **Security** tab, search for a kind such as `held` or a
network such as `203.0.113.0/24` (an address, an IPv4 /24 or an IPv6 /48). A user's panel shows their recent events
and, while a budget still holds them, what holds them and until when. From
a terminal:

```sh
printf '%s' "$ADMIN_KEY" | gregale auth activity shop-auth --security --kind held --admin-key-stdin
```

`--user ID` and `--network NET` narrow it, and `--json` prints the entries.
The admin API serves them at `GET /admin/v1/security-events` (scope
`users:read`; `user`, `kind`, `network`, `page`, `per_page`), and
`GET /admin/v1/users/ID` lists `holds`.

To let a held user sign in again at once, release their holds: the user
panel's **Release holds**, or

```sh
gregale auth users release shop-auth ada@example.com
```

(`POST /admin/v1/users/ID/release-holds`, scope `users:write`). It clears
every budget that may hold them: wrong passwords for their email address
and phone number, from every network their security events name, wrong
second-step codes, and messages to them, but never a limit a whole network
shares. The release is recorded as a `released` event with the admin key's
ID. If someone is still guessing,
the next wrong passwords hold the account again.

Entries are kept 30 days after their last event, and go with their user.
Keep them longer or shorter:

```sh
gregale auth config shop-auth --security-log-days 90   # 1-365, or default
```

Recording never slows or fails a sign-in: if the database cannot take an
entry, the Auth app logs `security_event_failed` and carries on. Entries
are written one at a time from a queue in which alike events merge into
one count; if more than 1,000 different entries are waiting, new ones are
dropped and the app logs `security_events_dropped` with how many, at most
once a minute. Address
digests are keyed from the app's JWT secret, so rotating that secret
starts new digests.

### Rate limits

GoTrue's own limits per client address apply too. Tune them with
`GOTRUE_RATE_LIMIT_*` app secrets (for example `GOTRUE_RATE_LIMIT_EMAIL_SENT`,
`GOTRUE_RATE_LIMIT_TOKEN_REFRESH`, `GOTRUE_RATE_LIMIT_VERIFY`,
`GOTRUE_RATE_LIMIT_OTP`), each a number of events per hour (`30`) or events
over a duration (`10/5m`). `GOTRUE_RATE_LIMIT_SMS_SENT` stays at GoTrue's 30
texts an hour, against SMS pumping, and `GOTRUE_RATE_LIMIT_HEADER` is set by
Gregale. These limits are kept in each instance's memory, so they start again
when the app wakes; the budgets above do not.

### Other GoTrue settings

Other `GOTRUE_EXTERNAL_*`, `GOTRUE_MFA_*`, `GOTRUE_PASSWORD_*`,
`GOTRUE_PASSKEY_*`, `GOTRUE_SECURITY_CAPTCHA_*` and `GOTRUE_RATE_LIMIT_*`
settings can still be set as app secrets. Any other `GOTRUE_*` secret stops
startup, because Gregale owns that setting.

## Rotate signing keys

Each ES256 key is its own sealed secret. One key signs; up to three others
only verify, so tokens they signed stay valid. Rotate without signing anyone
out:

```sh
gregale auth keys rotate shop-auth
gregale auth keys list shop-auth
gregale auth keys revoke shop-auth 0A1B2C3D   # the previous key, ten minutes later
```

`rotate` adds a standby key and waits until the restarted app publishes it in
its JWKS. It then waits another 30 seconds, because verifiers refetch the JWKS
for an unknown key at most every 30 seconds: one that fetched just before the
key was published would refuse its tokens until then. Then it makes the key
sign and waits again. The step-by-step commands are `keys create` (standby)
and `keys activate KEY_ID`; leave 30 seconds between the key showing as
verifying and `activate`. The previous key keeps verifying the tokens it
signed, which expire within 600 seconds, so revoke it afterwards. Revoking a
key that signs, or is being made the signer, is refused.

The dashboard's Auth page lists the keys with their state. **Add a standby
key**, wait until it shows as verifying (the page follows the restart), choose
**Make it sign**, then **Revoke** the previous key ten minutes later. The page
offers each step only when the running app is ready for it.

To cut off a leaked key, rotate and revoke the old key at once. Its tokens stop
verifying as soon as the Auth app restarts, and in Gregale's gateway, Data API
and realtime within 5 minutes, when they refresh the JWKS. Signed-in users keep
their sessions: their next refresh returns tokens from the new key.

## Organizations and roles

Every user can create organizations and invite others. The built-in roles are
`owner` (every permission), `admin` (`members:manage`, `org:read`) and `member`
(`org:read`). Declare custom roles and the policies that map actions to
permissions in a JSON file, and apply it on the next deploy:

```json
{
  "roles": { "editor": ["org:read", "doc:write"] },
  "policies": [
    { "action": "read", "resource": "doc", "permission": "org:read" },
    { "action": "write", "resource": "doc", "permission": "doc:write" }
  ]
}
```

```sh
gregale auth create shop-auth --database shop-db --site-url https://shop.example.com --resume --authz authz.json
```

The file is the whole truth: custom roles and policies missing from it are
removed, and removing a role that is still assigned fails the deploy.

Call the organization API with the user's access token
(`Authorization: Bearer <token>`). Browsers may call it from the site and
redirect URL origins.

| Method and path | Effect |
| --- | --- |
| `POST /authz/v1/orgs` `{slug, name}` | Create an organization; the caller becomes its owner |
| `GET /authz/v1/orgs` | The caller's organizations, roles and whether each requires a second factor |
| `PATCH /authz/v1/orgs/{org}` `{mfa_required}` | Require a second factor, or stop (needs `mfa:manage` and an `aal2` session) |
| `GET /authz/v1/orgs/{org}/members` | Members (needs `org:read`); with `members:manage`, whether each has a second factor |
| `PATCH /authz/v1/orgs/{org}/members/{user}` `{role}` | Change a role (needs `members:manage` and every permission of both roles; owners only for `owner`) |
| `DELETE /authz/v1/orgs/{org}/members/{user}` | Remove a member, or leave |
| `POST /authz/v1/orgs/{org}/invitations` `{email, role, expires_in?}` | Invite; returns the token once |
| `GET`/`DELETE /authz/v1/orgs/{org}/invitations[/{id}]` | List or revoke pending invitations |
| `POST /authz/v1/invitations/accept` `{token}` | Join, if the caller's confirmed email was invited |
| `GET /authz/v1/suggested-organizations` | The organization the caller may join by email domain |
| `POST /authz/v1/orgs/{org}/join` | Join it with its domain's role |
| `POST /authz/v1/authorize` `{action, resource}` | `{"allowed": true or false}` |
| `GET /authz/v1/orgs/{org}/audit-log` | The organization's audit log (needs `audit:read`) |

No organization can lose its last owner. A member gives, changes or removes
only roles whose every permission it holds, so `members:manage` never lets
anyone raise themselves or others above their own permissions; the same holds
for the roles of service accounts, domain joining and identity providers. To
let admins hand out a custom role, give `admin` its permissions in the file
(`"admin": ["members:manage", "org:read", "doc:write"]`).

Invitations last seven days by default (300 seconds to 14 days); a user can
create up to 100 organizations, and an organization can hold 500 pending
invitations, one per address. Because invitations email any address, a member
can send at most 50 an hour and an address receives at most 10 a day; beyond
that the API answers 429 `invitation_rate_limited`.

### The active organization in tokens

Turn on organization claims to let your backend read a user's organization
and role from the token it already verifies, without calling the Auth app:

```sh
gregale auth config shop-auth --org-claims on
```

The browser picks the organization a session acts in; the session's next
tokens carry it:

```ts
await auth.organizations.setActive(org.id) // refreshes the session
const active = await auth.organizations.active() // { id, slug, role, permissions } or null
await auth.organizations.setActive(null) // act in none
```

Tokens then hold `org_id`, `org_slug`, `org_role` and `org_permissions` (the
role's permissions, `*` for owners). The backend SDKs return them as
`claims.organization` (Node and Python) and `claims.Organization` (Go), and
row-level security can read `gregale_auth.claims() ->> 'org_id'`. Each session
has its own choice, so two tabs can act in different organizations; ending the
session or deleting the organization clears it.

A token keeps the role it was issued with until it expires, at most ten
minutes later; removing a member or changing their role shows in their next
token. For checks that must be current, such as removing members or changing
billing, use `authorize()`, which reads the membership each time.
`POST /authz/v1/active-organization` `{org}` (or `{"org": null}`) is the API
behind `setActive`; it answers `not_found` for an organization the caller
does not belong to. Tokens issued to third-party OAuth clients never carry
these claims.

### Audit log

Each organization has an audit log its owners can read, and so can roles
you grant `audit:read`:

```ts
const { entries, next } = await auth.organizations.auditLog(org.id, { limit: 50 })
const older = await auth.organizations.auditLog(org.id, { cursor: next })
```

Entries are newest first: `organization.created`, `member.added`,
`member.role_changed` (`data.from`, `data.to`), `member.removed`
(`data.account_deleted` when the user was deleted), `invitation.created`,
`invitation.revoked`, `invitation.accepted`, `domain.added`,
`domain.verified`, `domain.removed`, `sso.connected`, `sso.updated`,
`sso.disconnected`, and `member.signed_in` for current members' sign-ins,
read from the app's sign-in activity. `actor_email` names who made a change
through the organization API; it is null for changes the application made
with the admin key, an identity provider or SCIM. The route is `GET
/authz/v1/orgs/{org}/audit-log?cursor=&limit=` (1 to 100, default 50; pass
the returned `next` as `cursor`). Entries follow `--activity-retention` and
go when the organization is deleted. `gregale auth orgs audit shop-auth acme`
and the dashboard's organization panel show it too.

### Require a second factor

An organization's owner can require its members to sign in with a second
factor. From then on the organization's permissions hold only in sessions
verified with one (assurance level `aal2`):

```ts
await auth.organizations.setMfaRequired(org.id, true)
const members = await auth.members.list(org.id) // mfa_enabled shows who has a second factor
```

Only someone holding `mfa:manage` (owners hold every permission; grant it to
a custom role to share it) can change the setting, and only from an `aal2`
session, in either direction: turning it on cannot lock that person out, and
a session without the second factor cannot turn it off. Check `mfa_enabled`
first: members without a second factor lose access until they add one.

The requirement applies everywhere a permission is checked: `authorize()` in
row-level security and backends, signed storage URLs, workflows, realtime
channels and the organization API. Members below `aal2` stay members and still
see the organization in `GET /authz/v1/orgs`, with `mfa_required: true`; the
organization API and `setActive` refuse them with `403 mfa_required`, so your
pages can send them to verify:

```ts
try {
  await auth.organizations.setActive(org.id)
} catch (err) {
  if (err.code !== 'mfa_required') throw err
  const { next } = await auth.mfa.assuranceLevel()
  if (next === 'aal2') showCodePrompt() // the user has a factor: challenge and verify it here
  else location.assign(auth.hostedAccountUrl()) // no factor yet: add one, then sign in again
}
```

Adding a factor on the account page signs out the user's other sessions that
have not passed a second step (GoTrue does this whenever a factor is
verified), so they sign in again and confirm the new factor. The hosted
invitation page asks for the second factor after sign-in and says when the
organization needs one the user does not have yet.

With organization claims on, tokens below `aal2` leave out such an
organization's `org_*` claims; the token issued when the user verifies a code
carries them. Removing one's last second factor lowers one's sessions to
`aal1` at once, and `authorize()` refuses them from the next check. A token
issued before still says `aal2` until it expires, at most ten minutes later,
so row-level security that reads the `aal` claim instead of calling
`authorize()` sees the change only then. Accepting an invitation through the API
answers `mfa_required: true` when the organization needs a second factor.

Single sign-on counts as one factor: GoTrue cannot see the identity
provider's own second step, so members who sign in through SSO also need a
second factor in your app. The application's operator can change the
requirement for any organization without being a member, for example when
its owners lost their factors:

```sh
gregale auth orgs set shop-auth acme --require-mfa off
```

## Organization single sign-on

Let your business customers sign in through their company's identity
provider (Okta, Microsoft Entra ID, Google Workspace or any SAML 2.0 provider)
and join their organization automatically:

```sh
gregale auth config shop-auth --sso on
printf '%s' "$ADMIN_KEY" | gregale auth sso add shop-auth --metadata-url https://acme.okta.com/app/abc/sso/saml/metadata --domains acme.com --org acme --role member --admin-key-stdin
```

`--sso on` creates the app's SAML signing key once and keeps it, even when
SSO is turned off, so identity providers keep trusting the app. `sso add`
prints what to register with the identity provider: the entity ID
(`https://<auth-host>/auth/v1/sso/saml/metadata`, which also serves the
metadata) and the ACS URL (`https://<auth-host>/auth/v1/sso/saml/acs`). Use
`--metadata-file` for metadata XML instead of a URL.

Users whose email address is in one of `--domains` sign in at
`/ui/sso` (the hosted sign-in page links to it) or with
`auth.signInWithSSO({ domain })` from `@gregale/auth`, which returns the
identity provider's URL to navigate to. With `--org`, they join that
organization with `--role` (default `member`, never `owner`) the first time
they sign in, and the provider's existing users join when you link it.
`gregale auth sso list`, `update` (`--org none` unlinks; members stay) and
`remove` manage providers, as does the **SSO** tab of the dashboard's Auth
page, which uses the same admin key as the users screens. Identity providers live in your database, like
your users.

### Provisioning with SCIM

Let the identity provider add and remove people for you. Create a SCIM token
for a provider and enter it, with the SCIM base URL, in the identity
provider's provisioning settings (Okta: SCIM 2.0 with header auth; Entra ID:
"Non-gallery application", provisioning mode Automatic):

```sh
printf '%s' "$ADMIN_KEY" | gregale auth sso scim-token shop-auth PROVIDER_ID --admin-key-stdin
```

The token is shown once; creating another replaces it, and `--revoke` removes
it. The Auth app then serves `/scim/v2/Users` for that provider's people:

- **Provisioning** records a person; their first SSO sign-in links the record
  to their account by user name or email. A person who already signed in
  through the provider is linked at once.
- **Deprovisioning** (`active: false`, or deleting the person) bans the linked
  account, ends its sessions and removes it from the provider's organization
  (never its last owner). Reactivating lifts the ban and returns the person
  to the organization. A deprovisioned person who has never signed in is
  banned on their first sign-in.
- Lookups by `userName eq` and `externalId eq`, replace (`PUT`) and both Okta
  and Entra ID `PATCH` forms are supported. Groups are not: the provider's
  `--org` and `--role` decide membership.

### Self-service SSO for organizations

Let your business customers set up SSO themselves:

```sh
gregale auth config shop-auth --sso on --org-sso on
```

An organization's owners, and members whose role grants `sso:manage`, then
prove they control an email domain and connect their identity provider from
your application, with `@gregale/auth`:

```ts
const { record } = await auth.orgSSO.domains.add(org.id, 'acme.com')
// Publish record: TXT _gregale-auth.acme.com "gregale-auth-verification=…"
await auth.orgSSO.domains.verify(org.id, 'acme.com')
await auth.orgSSO.providers.add(org.id, { metadataUrl: 'https://acme.okta.com/app/abc/sso/saml/metadata', domains: ['acme.com'], role: 'member' })
const { token, scim_url } = await auth.orgSSO.providers.scimToken(org.id, providerId) // optional SCIM
```

The Auth app looks the TXT record up itself. A domain can be verified by
only one organization, so no organization can send another's people to its
identity provider, and a provider may serve only its organization's verified
domains. Each organization may connect up to three providers, and a provider
never grants the owner role. The same routes are on `/authz/v1/orgs/{org}/domains`
and `/authz/v1/orgs/{org}/sso` for other clients. `--org-sso off` stops new
changes; providers already connected keep working.

An SSO user is a separate account from a password or OAuth account with the
same address. Because an identity provider vouches only for its own domains,
an SSO user can accept an organization invitation only for an address in one
of its provider's domains. A provider an organization connects (or changes)
itself may sign in only people with addresses at its verified domains, and
your sign-up rules (invitation only, waitlist) apply to them; providers you
register with `gregale auth sso` are trusted for any address and exempt.

### Join by email domain

Let people at a company's email domain join its organization without an
invitation, the way Slack and Linear do:

```sh
gregale auth config shop-auth --org-domains on
```

An organization's owners, and members whose role grants `domains:manage`
(or `sso:manage`), verify a domain with the same DNS TXT record as SSO, then
choose how people at it join:

```ts
const { record } = await auth.organizations.domains.add(org.id, 'acme.com')
// Publish record: TXT _gregale-auth.acme.com "gregale-auth-verification=…"
await auth.organizations.domains.verify(org.id, 'acme.com')
await auth.organizations.domains.setJoin(org.id, 'acme.com', { join: 'suggest' }) // or 'automatic', or 'off'
```

With `suggest`, people see the organization and join when they choose; the
hosted account page offers it too:

```ts
const [acme] = await auth.organizations.suggested() // { id, slug, name, domain, role }
await auth.organizations.join(acme.id)
```

With `automatic`, they join as soon as their address is confirmed, at sign-up
or when they change it, and turning `automatic` on adds the people already
there. Both join with the domain's `role` (default `member`, never `owner`).
The routes are `PATCH /authz/v1/orgs/{org}/domains/{domain}` `{join, role?}`,
`GET /authz/v1/suggested-organizations` and `POST /authz/v1/orgs/{org}/join`.

Only proven addresses count:

- The address must be confirmed. While `--autoconfirm` is on, anyone could
  claim any address, so nobody joins by domain; `gregale auth status` says
  so, and the dashboard (or one `auth config` command) refuses both on.
- The domain must match exactly: `eng.acme.com` is not `acme.com`.
- An SSO user's address counts only for a domain their identity provider
  serves.
- Anonymous and banned users never join.

A person joins by domain once: someone who left the organization or was
removed comes back only by invitation. Members stay when a domain is
removed or joining turned off. A domain can be verified by only one
organization, so an address leads to at most one. `gregale auth orgs get`
and the dashboard's organization panel show each domain and how people join.

### Service accounts

Let your customers' own scripts and servers call your API, or the Data API,
as their organization, without a person or a browser:

```sh
gregale auth config shop-auth --service-accounts on
```

A service account belongs to one organization and holds one of its roles,
like a member, but it is not a user: it never signs in, does not count as a
user and is not listed among members. Members whose role grants
`members:manage` manage their organization's accounts, for example on an
"API keys" page in your app; only owners give one the owner role:

```ts
const created = await auth.serviceAccounts.create(org.id, { name: 'CI deploys', role: 'deployer' })
// Show created.client_id and created.client_secret once; only a hash is kept.
await auth.serviceAccounts.addSecret(org.id, created.client_id)          // a second secret, to rotate
await auth.serviceAccounts.revokeSecret(org.id, created.client_id, created.secret.id)
await auth.serviceAccounts.update(org.id, created.client_id, { disabled: true })
```

You manage any organization's accounts with an admin key:

```sh
printf '%s' "$ADMIN_KEY" | gregale auth service-accounts add shop-auth --org acme --name 'CI deploys' --role deployer --admin-key-stdin
gregale auth service-accounts list shop-auth --org acme
```

The customer's backend trades the client ID and secret for an access token
with the OAuth client-credentials grant at `<Auth app>/auth/v1/oauth/token`
(HTTP Basic, or `client_id` and `client_secret` in the form body). An
optional `scope` narrows the token to some of the role's permissions. The
SDKs cache the token until shortly before it expires:

```ts
import { createClientCredentials } from '@gregale/auth/server'
const machine = createClientCredentials({ url: 'https://shop-auth.gregale.app', clientId, clientSecret })
await fetch(api, { headers: { Authorization: `Bearer ${await machine.token()}` } })
```

Go has `auth.NewClientCredentials` and Python `gregale.preview.auth.ClientCredentials`.

The token verifies like a person's (same issuer, audience `authenticated`,
600 seconds) and carries `service_account: true`, the account's ID as `sub`,
its organization in `org_id`, `org_slug`, `org_role` and `org_permissions`,
and `scope` when narrowed. Your API tells it from a person with the
verifiers' `serviceAccount` (`ServiceAccount` in Go, `service_account` in
Python). `authorize()` grants it its role's permissions in its own
organization, in row-level security, storage and the SDKs, and stops at once
when the account is disabled or deleted or its secret revoked; edge-only JWT
checks honour that when the token expires. Policies written for people
(`auth.uid() = owner_id`, `session_active()`) never match it. On the Auth
host the token reaches only `/authz/v1/authorize` and `/authz/v1/storage/sign`.

An organization holds at most 50 service accounts, each with at most two live
secrets; a secret may expire after 1 to 3650 days. An account gets at most 60
tokens a minute, and an address that fails 60 times in a minute is refused
until the next. The organization's audit log records every change. Turning
the setting off stops new tokens; those already issued last until they
expire.

## Authorize anywhere with one function

Name resources `org/<organization id>/<kind>/<name>`. `gregale_auth.authorize`
allows an action only when a policy maps it on that kind of resource to a
permission the caller holds in that organization, and only while the caller's
session is active, so sign-out and bans apply on the next check. Use it in
row-level security through the Data API:

```sql
ALTER TABLE api.docs ENABLE ROW LEVEL SECURITY;
CREATE POLICY docs_read ON api.docs
  USING (gregale_auth.authorize('read', 'org/' || org_id || '/doc/' || id));
```

`gregale_auth.has_permission(org, permission)` checks a permission directly.
Both read only the caller's verified token claims; your other bindings,
including read-only ones, can call them but cannot read the organization tables.

## Email

Application email goes through a provider over HTTPS; tenant egress blocks
SMTP. Choose Gregale's own [email](email.md) (`gregale`, no API key), or your
own Resend or Postmark account.

With `gregale`, the Auth app sends with its workload identity, so no key is
stored. The sender must be on one of your verified email domains, or your
test domain while you try it out:

```sh
gregale email domain create shop.example.com          # add the DNS records it prints, then verify
gregale auth config shop-auth --email-provider gregale --email-from "Shop <auth@shop.example.com>"
```

Choosing `gregale` also binds email to the Auth app (see
`gregale email binding list --app shop-auth`). The emails count toward your
plan's monthly email allowance.

To use your own provider instead:

```sh
printf '%s' "$RESEND_API_KEY" | gregale auth create shop-auth --database shop-db --site-url https://shop.example.com --resume --email-provider resend --email-from "Shop <auth@shop.example.com>" --email-api-key-stdin
```

Use `postmark` with a Postmark server token the same way. Confirmation,
magic-link, password-reset and invitation emails then link back to the Auth
app, and organization invitations are emailed instead of returned to the
inviter. Without a provider, flows that need email fail with
`email_provider_unconfigured`; use OAuth providers, or `--autoconfirm` during
development. Links and codes are never logged.

### Your wording

Each email has a default subject and body that you can replace, in any
language. A template is plain text with placeholders; the Auth app escapes
every value and lays the text out as HTML in the same simple style for every
email, so templates cannot add markup. Separate paragraphs with a blank line.

| Type | Sent when | Placeholders |
| --- | --- | --- |
| `signup` | someone signs up and must confirm their address | `{{app}}` `{{email}}` `{{link}}` `{{code}}` |
| `invite` | you invite someone to create an account | `{{app}}` `{{email}}` `{{link}}` `{{code}}` |
| `magiclink` | someone asks for a sign-in link | `{{app}}` `{{email}}` `{{link}}` `{{code}}` |
| `recovery` | someone resets their password | `{{app}}` `{{email}}` `{{link}}` `{{code}}` |
| `email_change` | someone changes their address (sent to both addresses) | `{{app}}` `{{email}}` `{{new_email}}` `{{link}}` `{{code}}` |
| `code` | a one-time code is needed, such as before a sensitive change | `{{app}}` `{{email}}` `{{code}}` |
| `security_notice` | a password, address, phone, sign-in method or second factor changes | `{{app}}` `{{email}}` `{{event}}` |
| `organization_invitation` | a member invites someone to an organization | `{{app}}` `{{email}}` `{{org}}` `{{link}}` |
| `new_device` | the account signs in from a new network and device ([alerts](#new-device-alerts)) | `{{app}}` `{{email}}` `{{device}}` `{{network}}` `{{time}}` |
| `customer_update` | you send an organization's owners and admins an update ([customer updates](#customer-updates)) | `{{app}}` `{{email}}` `{{org}}` `{{title}}` `{{body}}` |

When an email carries a link or code and your body does not place
`{{link}}` or `{{code}}`, it is added at the end. Subjects take at most 150
characters and cannot contain the link or code; bodies take at most 4,000
bytes. Edit templates on the dashboard's **Emails** tab, or with the admin key
from a terminal:

```sh
gregale auth emails list shop-auth
gregale auth emails set shop-auth signup --subject 'Welcome to {{app}}' --body-file signup.txt
gregale auth emails preview shop-auth signup --send-to you@example.com
gregale auth emails reset shop-auth signup
```

A preview renders with example values and, with `--send-to`, goes out through
your provider; it saves nothing. Saved templates apply to the next email, with
no restart. They are kept in your database, in `gregale_auth.email_templates`.

### Customer updates

To tell a customer organization about something that affected it, such as an
incident that is now fixed, send its owners and admins a `customer_update`
email through your provider:

```sh
curl -X POST https://shop-auth.gregale.app/admin/v1/orgs/$ORG_ID/notify \
  -H "Authorization: Bearer $AUTH_ADMIN_KEY" -H 'Content-Type: application/json' \
  -d '{"title": "Checkout is fixed", "body": "Some checkouts failed between 09:10 and 09:40 UTC. They work again.", "idempotency_key": "incident-42"}'
```

`title` becomes the subject (at most 150 characters, one line) and `body` the
text (at most 4,000 bytes); your `customer_update` template places them. Pass
`roles` (up to 10) to mail other roles instead of `owner` and `admin`. Each
member is mailed once, up to 500 of them, and the reply says how many were.
Retrying with the same `idempotency_key` sends each email with the same
provider key, so providers that honour idempotency keys send nothing twice.
Without a provider the route answers `409 email_provider_unconfigured`.

A key made with `--scopes members:notify` can send these and do nothing else,
which suits a workflow. The `issue-resolved-notify-customers` workflow starter
uses it to mail the organizations [linked to an issue](platform-tenants.md#link-an-issue-to-the-customers-it-hurt)
when the issue is resolved. An Auth app that predates this scope ignores a key
that holds it, so update the app before you make such a key.

## Hosted pages

Send users to `https://<auth-host>/ui/sign-in?redirect_to=<your URL>`. The
pages handle sign-in (password, magic link, enabled OAuth providers, passkeys,
phone and organization SSO when they are on), sign-up,
password reset and invitations, then return to `redirect_to` with the session
in the URL fragment. Only your site URL and paths under `--redirect-urls` are
accepted as targets.

Brand them with your name, accent colour and logo:

```sh
gregale auth config shop-auth --brand-name Shop --brand-color '#4f46e5' --brand-logo-url https://cdn.example.com/logo.svg
```

The name also appears in emails and passkey prompts. The logo loads from its
HTTPS URL; besides the pages' own files, the only images allowed are from that
URL's origin and the inline QR code of an authenticator app.

Read the session with `@gregale/auth`:

```ts
import { createAuthClient } from '@gregale/auth'

const auth = createAuthClient({ url: 'https://shop-auth.gregale.app' })
await auth.sessionFromUrl()
const token = await auth.getAccessToken()
```

### Account page

Link signed-in users to `https://<auth-host>/ui/account?redirect_to=<your URL>`,
or `auth.hostedAccountUrl({ redirectTo })`. The page signs them in again,
including their second step, and lets them:

- change their email address (confirmed by link) and password;
- add or remove an authenticator app or text-message codes and create
  recovery codes, as far as `--mfa`, `--mfa-phone` and `--recovery-codes`
  allow (turning one on signs out every session that has not passed a second
  step, which may include your app in the same browser);
- add and remove passkeys;
- link and unlink sign-in providers when identity linking is on;
- revoke apps they allowed through the OAuth server;
- see where they are signed in (device, IP address and last activity) and
  sign out any of those sessions, or all but the page's own;
- delete their account, if you allow it (below).

The page keeps its session only in the tab and ends it when the person
returns or closes the tab. People whose organization signs them in (SSO)
cannot change their email address or password here.

Your own pages can do the same with `@gregale/auth`:

```ts
const sessions = await auth.sessions.list() // { id, user_agent, ip, last_active_at, current, … }
await auth.sessions.revoke(sessions[1].id)
await auth.signOut({ scope: 'others' }) // every session but this one
```

### Let people delete their accounts

Self-service deletion is off until you turn it on:

```sh
gregale auth config shop-auth --self-deletion on
```

Then the account page offers it, and `await auth.deleteAccount()` does it
from your own pages. Either way the person needs a sign-in from the last ten
minutes, including their second step if they have one; otherwise the call
fails with `reauthentication_required`. Anonymous users can always delete
themselves, since they cannot sign in again. Deletion follows the same rules
as yours from the dashboard: the only owner of an organization that has other
members is refused (`last_owner`, naming the organizations), and
organizations whose only member they were are deleted with them. With
lifecycle events on, `auth.user.deleted` tells your app to remove the
person's data.

## In React

`@gregale/auth/react` (React 18 or later) signs people in inside your own
pages instead of sending them to the hosted ones:

```tsx
import { createAuthClient, resource } from '@gregale/auth'
import { AuthProvider, Authorized, OrganizationSwitcher, SignedIn, SignedOut, SignIn, UserMenu } from '@gregale/auth/react'

const auth = createAuthClient({ url: 'https://shop-auth.gregale.app' })

<AuthProvider client={auth}>
  <SignedOut><SignIn providers={['google']} magicLink passkeys /></SignedOut>
  <SignedIn>
    <OrganizationSwitcher /> <UserMenu />
    <Authorized action="write" resource={resource(org.id, 'doc', 42)} fallback={<ReadOnly />}><Editor /></Authorized>
  </SignedIn>
</AuthProvider>
```

`AuthProvider` reads the stored session, completes a redirect from the hosted
pages, a magic link or OAuth, and re-renders when the session changes.
`SignIn` offers what you list (OAuth providers, which must be on in the Auth
app, a sign-in link, passkeys, and email and password with sign-up unless
`password={false}` or `signUp={false}`); `redirectTo` and every OAuth return
must be your site URL or under `--redirect-urls`. A user with a verified
authenticator app or phone stays signed out until `SignIn` has taken the
second step, like on the hosted pages; turn that off with
`requireSecondStep={false}`. `OrganizationSwitcher` needs `--org-claims on`.

The hooks are `useAuth` (status, session, user, active organization),
`useSession`, `useUser`, `useActiveOrganization`, `useAuthorized(action,
resource)` and `useAuthClient`; `SignInButton` and `SignOutButton` go to the
hosted sign-in page and sign out. Components render plain HTML with
`gregale-auth-*` class names to style; `authErrorMessage(err)` gives the same
sentences for your own forms. `Authorized` and `useAuthorized` decide what to
show; enforce access in your backend or row-level security.

## In mobile apps

Native clients live in `sdk/swift` (iOS 15+, macOS 12+) and `sdk/kotlin`
(Android 8+ and the JVM). They are not published to Swift Package Manager or
Maven yet: add a checkout's `sdk/swift` as a local Swift package, and
include `sdk/kotlin` as a Gradle composite build
(`includeBuild("path/to/sdk/kotlin")` in settings.gradle.kts, then depend on
`dev.gregale:auth` and `dev.gregale:auth-android`). They sign in with a password, an emailed or texted
code, an ID token from Sign in with Apple or Google, or in the system browser
(OAuth with PKCE, or the hosted sign-in page with passkeys and SSO). They keep
the session in the Keychain or the Android Keystore, refresh it one request
at a time, and cover second factors, organizations, `authorize` and account
deletion like `@gregale/auth`.

Browser sign-ins and emailed links return to an HTTPS universal link or
Android App Link of your app; the Auth app accepts only HTTPS redirect URLs:

```sh
gregale auth config shop-auth --redirect-urls https://shop.example.com/auth/callback
```

```swift
let auth = try AuthClient(url: URL(string: "https://shop-auth.gregale.app")!)
try await auth.signInWithBrowser(provider: "github", callback: URL(string: "https://shop.example.com/auth/callback")!)
```

```kotlin
val auth = AuthClient("https://shop-auth.gregale.app", KeystoreSessionStore(context, "https://shop-auth.gregale.app"))
auth.startBrowserSignIn(activity, redirectTo = "https://shop.example.com/auth/callback", provider = "github")
// In the activity the App Link opens:
auth.completeBrowserSignIn(intent)
```

For Sign in with Apple or Google on the device, enable the provider with your
app's bundle ID or client ID and pass the identity token to
`signInWithIdToken`. Passkeys on the device are not wrapped natively yet; the
hosted sign-in page in the browser sheet offers them.

## Files, realtime channels and workflows

Each check names a resource in an organization and goes through the same
policies.

**Files.** Bind a bucket to the Auth app, then declare who may read or write:

```sh
gregale add bucket uploads --app shop-auth --permission read_write
```

```json
{ "policies": [
  { "action": "storage:read", "resource": "uploads", "permission": "org:read" },
  { "action": "storage:write", "resource": "uploads", "permission": "doc:write" },
  { "action": "storage:delete", "resource": "uploads", "permission": "doc:write" }
] }
```

`POST /authz/v1/storage/sign` with `{"bucket": "uploads", "key": "org/<org id>/reports/q3.pdf", "operation": "read"}`
returns a URL valid for 60 seconds (`GET` for `read`, `PUT` for `write`,
`DELETE` for `delete`). Each operation is its own action, so a role that may
upload removes files only when a `storage:delete` policy grants it. Keys must start
with `org/<org id>/`; the bucket name is the policy resource. A `write` names
the object's `size` in bytes, and may name its `content_type`; the URL is
signed for exactly those, the response lists them under `headers`, and the
upload must send them. Uploads are at most 100 MiB unless the app sets
`AUTH_STORAGE_MAX_UPLOAD_BYTES` (up to 5 GiB); a larger `size` answers
`413 object_too_large`.

Listing a bucket is not signed for clients: keep the keys you hand out in your
own tables. Deleting an account (or an anonymous user's retention) does not
remove its files; delete them from your backend when the
`auth.user.deleted` [lifecycle event](#lifecycle-events) arrives.

**Realtime.** Create the endpoint through the Auth app; clients connect with
their Auth access token:

```sh
gregale realtime create shop --auth shop-auth --allowed-origin https://shop.example.com
```

Name channels `org:<org id>:<kind>:<name>`, for example `org:…:room:lobby`, and
add a policy such as `{"action": "realtime:read", "resource": "room", "permission": "org:read"}`.
Setting presence state and sending signals is a separate action, `realtime:presence`:
add `{"action": "realtime:presence", "resource": "room", "permission": "org:read"}`
for channels where members may announce state or signal each other.
Retained WebSocket and SSE channel grants have a 30-second lifetime. A ban,
deletion, global sign-out or membership change is enforced when that check next
runs. Expired grants block further channel output until the check succeeds.
Idle WebSocket cleanup also includes the history poll interval and callback
deadline. A definitive denial removes the subscription; a callback outage ends
the connection so the client can reconnect. Already delivered data cannot be
recalled. Active subscriptions can keep the Auth app awake through these checks.

The callback checks the token's specific `session_id`, its user and the channel
policy. Signing out one session revokes its retained channels on their next
refresh even if another device remains signed in. Retained WebSockets and SSE
also reverify their JWTs; tokens must include `exp`, and clients reconnect with a
refreshed token after expiry. Signing-key changes follow the existing JWKS cache
contract. Principal access controls remain available for explicit revocation.
Legacy management subscriptions, inbox/direct-message session authorization and
subscription tickets keep their existing access-control contracts.

Existing Auth apps need a redeploy from the updated template for session-specific
checks. Deploy the realtime daemon first, update the Auth app, then reconnect
clients; the updated Auth callback rejects callers that omit the session ID.
Do not set connect, message or disconnect callback paths on this endpoint; its
callback URL is the Auth app.

**Workflows.** Let users start workflows they are allowed to:

```sh
gregale auth create shop-auth --database shop-db --site-url https://shop.example.com --resume --workflows
```

This mints a key that can only publish events and seals it in the Auth app.
`POST /authz/v1/workflows/{name}/start` with `{"org": "<org id>", "input": {...}, "idempotency_key": "req-1"}`
checks `workflow:start` on `org/<org id>/workflow/<name>` and publishes an
`auth.workflow.start` event with `data.workflow`, `data.org_id`, `data.user_id`
and `data.input`. Subscribe your workflow to that event type from the Auth
app's source (`app.<auth app id>`). Only the Auth app can publish from that
source, so a subscriber can trust the permission check behind it. Repeating a start with the same
`idempotency_key` in the same organization returns the original receipt; the same key in another
organization starts a run there. Auth apps deployed before keys were scoped to an organization
used a different key, so a start retried across the redeploy that brings this change starts a
second run: let in-flight starts finish before redeploying.

## Lifecycle events

Turn on lifecycle events to react to users in a workflow or event worker, for
example to send a welcome email after confirmation or to clean up after a
deletion:

```sh
gregale auth config shop-auth --events on
```

The Auth app then publishes these events from its source (`app.<auth app id>`):

| Type | When | `data` besides `user_id` |
| --- | --- | --- |
| `auth.user.created` | A user signs up, is invited, imported or created | `provider`, `anonymous` |
| `auth.user.confirmed` | A user confirms their email address or phone number | `channel` (`email` or `phone`) |
| `auth.user.signed_in` | A new session starts (password, magic link, OAuth, sign-up), or support staff open one as the user | `session_id`, `aal`, and `impersonated_by` (`admin:<key ID>`) for a session opened with [impersonation](#open-the-app-as-a-user-impersonation) |
| `auth.user.banned` | A ban starts | `until` |
| `auth.user.unbanned` | A ban is lifted | |
| `auth.user.deleted` | A user is deleted | |
| `auth.user.locked` | Wrong passwords for the account, or wrong second-step codes, from anywhere spend its budget, so sign-ins are held (once per hold; one address's holds raise none) | `budget` (`password_account` or `second_step`), `until` |
| `auth.user.new_device` | A sign-in from a network and a device the account had not used in 90 days (whether or not the new-device email is on; once per device kind in 90 days, and once more if you turn the email on) | `device`, such as `Firefox on macOS` |

Events carry the user ID and these facts only, never an address, a phone number or metadata,
because Gregale stores published events. Look the user up in your own
`auth.users` table when you need more. Triggers record each change in the same
transaction, and the Auth app publishes after the request that caused it, so
publishing never wakes a parked app or keeps your database awake. Delivery is
at least once: each event's key is unique, and failures are retried with
backoff for up to three days. Events count towards your plan's event limits
like any other. `--events on` mints the same `events:publish`-only key that
`--workflows` uses, if the app has none. `--events off` stops recording and
drops undelivered events.

With `--link-customers on` the app also publishes `auth.organization.created`
and `auth.organization.deleted`, whose `data` is the organization's `org_id`
and `slug` only (no `user_id`). Turning them on queues a created event for
every existing organization once.

## Manage users and import them

Create an admin key, then open **Manage application Auth users** on the app's
dashboard page and paste it:

```sh
gregale auth admin-key create shop-auth
```

The key is shown once; the Auth app stores only its SHA-256. A key expires after
365 days unless you pass `--expires-in DAYS` (1 to 3650) or `--no-expiry`, and
can do everything unless you narrow it with `--scopes`:

| Scope | Allows |
| --- | --- |
| `users:read` | Listing and reading users, organizations, sign-up requests and activity |
| `users:write` | Changing them too: import, claims, sign-out, bans, deletion, sign-up approval, organization changes |
| `impersonate` | Opening a session as a user, and listing or ending those sessions |
| `sso` | Identity providers and SCIM tokens |
| `oauth-clients` | OAuth server clients |
| `service-accounts` | Organizations' service accounts |
| `emails` | Email templates |
| `members:notify` | Mailing an organization's owners and admins a customer update (`POST /admin/v1/orgs/{id}/notify`), nothing else |

```sh
gregale auth admin-key create shop-auth --scopes users:read --expires-in 30
```

A key used past its expiry answers `401 admin_key_expired`; one used outside its
scopes answers `403 admin_key_scope`. Keys made before scopes existed keep every
scope and never expire; replace them with `create` and `revoke`. The dashboard page
sends the key only to your Auth app and keeps it in the browser tab until you
close it or choose **Forget key**. User records go from your Auth app to your
browser and never through Gregale. From the page you can search users, see their
organizations and active sessions, sign a user out everywhere, ban or unban
them (a ban also ends their sessions), and delete them, and browse
organizations with their members and pending invitations. Deleting the last
owner of an organization that has other members is refused; organizations
whose only member was the deleted user are removed with them.

The same actions work from a terminal with the key, which the CLI prompts for
or reads with `--admin-key-stdin`. Name a user by ID or email address, and an
organization by ID or slug. A ban lasts hours (`24h`), days (`7d`) or
`forever`. Deleting asks you to type `delete user`; with `--admin-key-stdin`,
pass `--yes` instead. User records go straight from your Auth app to your
terminal:

```sh
gregale auth users list shop-auth --search example.com
gregale auth users get shop-auth ada@example.com
gregale auth users sign-out shop-auth ada@example.com
gregale auth users release shop-auth ada@example.com   # lift sign-in holds
gregale auth users ban shop-auth ada@example.com --for 7d
gregale auth users unban shop-auth ada@example.com
gregale auth users claims shop-auth ada@example.com --set plan=pro
gregale auth users delete shop-auth ada@example.com
gregale auth orgs list shop-auth
gregale auth orgs get shop-auth acme
gregale auth orgs set shop-auth acme --require-mfa on
```

The **Activity** tab lists GoTrue's audit log newest first: sign-ins,
sign-ups, password resets and changes, and administrator actions such as bans
and deletions, which are reported against the affected user. A user's panel
shows their ten most recent entries. Search for an event such as `login`, or
part of an email address. From a terminal:

```sh
printf '%s' "$ADMIN_KEY" | gregale auth activity shop-auth --search login --admin-key-stdin
```

GoTrue v2.197.0 does not record client IP addresses in this log. **Export CSV**
on the Activity tab downloads up to 10,000 entries matching the search; the file
is built in your browser from the Auth app's responses.

GoTrue never prunes this log, so it grows in your database. Keep it for a
number of days instead:

```sh
gregale auth config shop-auth --activity-retention 90
```

The Auth app deletes older entries in batches after requests, at most every six
hours, so pruning never wakes it or your database.

`gregale auth admin-key list shop-auth` shows key IDs with their scopes and expiry, and
`gregale auth admin-key revoke shop-auth ID` removes one. Both restart the Auth
app so running instances load the change.

To move users from another system, write one JSON object per line (or a JSON
array):

```json
{"id": "3c4d5e6f-7a8b-4c9d-8e0f-1a2b3c4d5e6f", "email": "ada@example.com", "password_hash": "$2b$10$…", "email_confirmed": true, "user_metadata": {"name": "Ada"}}
```

```sh
gregale auth import shop-auth --file users.jsonl --dry-run
printf '%s' "$ADMIN_KEY" | gregale auth import shop-auth --file users.jsonl --admin-key-stdin
```

`password_hash` accepts bcrypt (`$2a$`, `$2b$`, `$2y$`), argon2 (`$argon2i`,
`$argon2id`) and Firebase scrypt (`$fbscrypt$`) hashes, so users keep their
passwords; users without one sign in with a magic link, OAuth or a password
reset. Keeping `id` keeps foreign keys in your tables valid. Plain-text
passwords are refused. Re-running a file is safe: users that already exist are
reported as `email_exists` (or `phone_exists`). A user may have `phone` (E.164,
such as `+12025550123`) and `phone_confirmed` instead of, or as well as, an
email.

### From Auth0, Clerk or Cognito

`--from` reads a provider's own export, so you don't convert it yourself:

| `--from` | File | Passwords |
| --- | --- | --- |
| `auth0` | the bulk user export (JSON Lines or a JSON array) | bcrypt, from Auth0's password hash export (a support request), passed with `--hashes` |
| `clerk` | the dashboard user export (CSV) | `bcrypt` and `argon2` digests |
| `cognito` | `aws cognito-idp list-users` output, as printed or several pages as JSON Lines | none: Cognito does not export them |

```sh
gregale auth import shop-auth --from clerk --file clerk-users.csv --dry-run
printf '%s' "$ADMIN_KEY" | gregale auth import shop-auth --from auth0 --file users.ndjson --hashes hashes.ndjson --admin-key-stdin
```

- **IDs.** Each user gets an ID derived from the old one (a UUIDv5 of
  `<provider>:<old id>`), so a re-run gives the same IDs. Cognito's `sub` is
  already a UUID and is kept. The old ID is kept in `app_metadata.legacy_id`,
  with `app_metadata.legacy_provider`.
- **Mapping file.** A real import writes `provider,legacy_id,id,email,phone`
  for every user it holds afterwards to `FILE.gregale-ids.csv`, or to
  `--map-out`. A skipped user is left out: one whose email already belongs to
  another user keeps that user's ID. Use it to update the user IDs in your
  own tables.
- **Exit status.** The command exits 1 when a record could not be imported.
  Users already here (`email_exists`, `phone_exists`, `already_imported` on a
  re-run) and users the export marks blocked or disabled do not count.
  `incomplete_import` is a user an earlier run created without its legacy
  password, authenticator or social identities: delete that user and
  import the file again.
- **Profile fields.** Auth0 `user_metadata` and profile fields, Clerk names,
  username and `unsafe_metadata`, and Cognito standard and `custom:`
  attributes (without the prefix) go to `user_metadata`. Auth0
  `app_metadata` and Clerk `public_metadata` go to `app_metadata`. Cognito
  users can change their own custom attributes unless the app client is set
  up not to, so they are not kept where your app trusts them; move any you
  rely on to `app_metadata` with `gregale auth users claims`.
- **Skipped.** Blocked Auth0 users and disabled Cognito users are skipped.
- **Authenticator apps.** Clerk's `totp_secret` becomes a verified
  authenticator-app factor, so those users keep their second step. Cognito
  never exports these secrets.
- **Social sign-ins.** Google, GitHub, Apple and Facebook sign-ins from
  Auth0 and Cognito are linked, so the user's next sign-in with that
  provider finds their account. Turn the provider on first
  (`gregale auth providers enable`), with your own client ID for it.
- **Left out, and listed by `--dry-run`:**
  - password hashes in other formats, whose users reset their password;
  - other sign-in providers, such as enterprise connections;
  - Clerk `private_metadata`.

A file in Gregale's own format can carry these as `"totp_secret": "JBSWY3DPEHPK3PXP"`
and `"identities": [{"provider": "google", "provider_id": "1093…", "email": "ada@example.com"}]`
(at most 10; providers `apple`, `discord`, `facebook`, `github`, `gitlab`,
`google`). A sign-in can belong to one user only: a user whose sign-in
already belongs to another is skipped as `identity_exists`. A user reported
as `extras_not_stored` was created but its authenticator, sign-ins or old
password could not be saved, nor the user removed: delete it with
`gregale auth users delete` and import it again.

Clerk's PBKDF2, SHA-256 and MD5 digests, and Firebase scrypt, are kept.
Firebase scrypt becomes a hash GoTrue verifies. The others are checked at
the user's first password sign-in, and then stored as bcrypt. A file in
Gregale's own format can carry such a digest as
`"legacy_password": {"hasher": "pbkdf2_sha256", "digest": "pbkdf2_sha256$…"}`
instead of `password_hash`.

The supported hashers are:

- `pbkdf2_sha256` (Clerk), `pbkdf2_sha256_django` and `pbkdf2_sha512`;
- `sha256`, `sha512` and `md5` (unsalted);
- `sha256_salted` and `sha512_salted` (`salt$hex`);
- `scrypt` (`$scrypt$n=…,r=…,p=…$salt$hash`).

### From Supabase

`gregale data-api move supabase` writes the project's Auth users to a JSON
Lines file (see [Move from Supabase](data-api-reference.md#move-from-supabase-or-another-postgres)).
Import it with `--from supabase`:

```sh
gregale auth import shop-auth --from supabase --file gregale-move-shop-data-default-users.jsonl --dry-run
```

Users keep their Supabase IDs and bcrypt hashes, so rows keyed by
`auth.uid()` still match and passwords keep working. Deleted, anonymous and
currently banned users are left out. Without the move, export the same shape
yourself: one JSON object per user with `id`, `email`, `encrypted_password`,
`email_confirmed_at`, `phone`, `phone_confirmed_at`, `raw_user_meta_data`,
`raw_app_meta_data`, `is_anonymous`, `deleted_at`, `banned_until` and
`identities` (`provider`, `provider_id`, `email`).

### Old passwords for Cognito and Auth0 users

Cognito never exports password hashes, and Auth0 needs a support request.
Instead, the Auth app can check a user's password with the old provider the
first time they sign in, until a date you choose:

```sh
gregale auth legacy set shop-auth --provider cognito --region us-east-1 --client-id 1a2b3c --until 2027-03-01
printf '%s' "$AUTH0_SECRET" | gregale auth legacy set shop-auth --provider auth0 --domain shop.us.auth0.com --client-id abc --client-secret-stdin --until 2027-03-01
gregale auth legacy show shop-auth
gregale auth legacy off shop-auth
```

- **When it applies.** Only for an imported user who has no password yet,
  and only after the Auth app has refused the password. The usual failed
  sign-in limits apply. After 3 wrong passwords for one user in 15 minutes,
  no more are sent to the old provider for them, so its own lockout is not
  triggered on their account there.
- **Load.** Each Auth app instance checks 2 imported digests at once (one
  per client address; a second from the same address waits its turn) and
  sends 8 checks to the old provider at once. A sign-in past that, or one
  the old provider could not answer (throttled or down), answers
  `429 over_request_rate_limit` and is not counted as a failure; try again.
- **What counts.** A match is stored as the user's password. A sign-in that
  the old provider would have finished with a second factor or a new
  password does not count.
- **Cognito.** Allow `ALLOW_USER_PASSWORD_AUTH` for the app client.
- **Auth0.** Allow the Password grant for the application, and turn on
  "Trust Token Endpoint IP Header", so Auth0's attack protection sees the
  user's address rather than the Auth app's. Only users of the database
  connection you name are checked; users of another connection reset their
  password.
- **The cutoff.** It is at most a year ahead. After it, users who never
  signed in reset their password.
- **Password policy.** A password your app's policy refuses is not stored,
  and that user resets their password too.
- **Apps with a CAPTCHA.** The first sign-in signs the user in directly when
  their email is confirmed. Otherwise the answer is `password_upgraded`:
  the password is now stored, and the user signs in once more.

At the cutoff, email a reset link to everyone who has not signed in since:

```sh
gregale auth legacy send-resets shop-auth --dry-run
printf '%s' "$ADMIN_KEY" | gregale auth legacy send-resets shop-auth --admin-key-stdin
```

- **Who gets one.** Imported users with no password and an email address.
  `--provider` limits it to one source.
- **How it is sent.** Through your email provider with your `recovery`
  template, in batches of 50. Each user is emailed once: running the command
  again after a stop, or after fixing failed addresses, reaches only the
  users not emailed yet.
- **Afterwards.** Once every email went out, the command stops checking
  passwords with the old provider, unless you pass `--keep-legacy`. The
  check stays on while some emails failed (a later run sends them), while
  imported users have only a phone number, and when `--provider` picked one
  source. Turn it off yourself then with `gregale auth legacy off`.
- **Social sign-ins.** Users who only ever signed in with Google, GitHub or
  another social provider at the old service had no password there, so they
  get no reset link; they sign in with that provider as before.

### Organizations from Auth0 or Clerk

Import users first, then their organizations:

```sh
gregale auth import-orgs shop-auth --from clerk --file clerk-orgs.json --dry-run
printf '%s' "$ADMIN_KEY" | gregale auth import-orgs shop-auth --from clerk --file clerk-orgs.json --admin-key-stdin
```

The file is a JSON array, or JSON Lines, of organizations as each
provider's API returns them, with each organization's members added:

- **Auth0.** Organizations from `GET /api/v2/organizations`, each with a
  `members` array from `GET /api/v2/organizations/{id}/members`. Each
  member's `roles` come from `GET /api/v2/organizations/{id}/members/{user}/roles`.
- **Clerk.** Organizations from `GET /v1/organizations`, a `{"data": [...]}`
  page is fine, each with a `memberships` array from
  `GET /v1/organizations/{id}/memberships`.

How the import maps them:

- **IDs.** Each organization gets an ID derived from its old one, like
  users, and the mapping is written to `FILE.gregale-ids.csv`.
- **Slugs.** A slug comes from Auth0's `name` or Clerk's `slug`. A slug
  another organization already has is reported as `slug_taken`.
- **Roles.** Roles become role names: `org:admin` becomes `admin`, and
  `Billing Lead` becomes `billing_lead`. `--dry-run` lists the roles used.
  Define any your app lacks in its authorization config first. A role the
  app does not define becomes `member`, and is counted.
- **Size.** An organization brings at most 500 members, the team page's
  limit; a larger one is skipped as `too_many_members`.
- **Owners.** Every organization needs an owner. Clerk's admins become
  owners; for Auth0, name the role whose members become owners with
  `--owner-role ROLE`. Organizations left without an owner are listed.
- **Re-running.** Running the command again is safe: it adds only the
  members still missing, such as users imported since.

## Current limits

- Auth runs on Hobby and above: it needs a managed PostgreSQL database, and
  the Free plan includes none.
- Your first Auth app doesn't count against your plan's deployed apps; a
  second one does. Its running time is billed and counts toward the plan's
  GB-RAM-hours like any app.
- Custom domains are not supported for Auth apps. The issuer, OAuth
  callbacks and passkeys are fixed to the app's Gregale address when it is
  made, so a domain added later would serve tokens that name the old
  address. `gregale auth status` warns when the two differ.
- An Auth app holds at most 4 signing keys.
- An Auth app holds at most 1,000 OAuth clients (`403 oauth_client_limit`).
  With self-registration on, one client address (an IPv4 address or IPv6
  /64) may register 10 clients an hour (`429 too_many_registrations`), and
  registration pauses while 500 self-registered clients nobody has used
  exist (`429 too_many_unused_clients`), so clients your users use and those
  you register with an admin key always keep 500 places. A self-registered
  client with no consent, session or approved authorization, and no
  authorization in the last 24 hours, is deleted 24 hours after it
  registered; it registers again. Refusals carry the limit, the count and
  this page's address. If a flood keeps registration paused, register
  clients yourself with `gregale auth oauth-clients` or turn
  self-registration off.
- Failed sign-in and second-step budgets count an IPv6 client by its /64.
- An account trusts the networks it signed in from in the last 30 days
  (see [Wrong passwords and codes](#wrong-passwords-and-codes)).
- One recipient gets at most 5 sign-in messages an hour unless you change
  it (at most 50); a network limit (at most 1,000) is off unless you set
  one (`429 too_many_messages`).
- A network more than 20 accounts signed in from in 30 days is trusted for
  none of them.
- `/settings/v1/admin-keys/<ID>` answers 60 lookups an hour per client
  address.
- The dashboard page reaches the Auth app at its canonical address. If you
  serve the dashboard from another origin than the Gregale API URL that
  `gregale auth create` used, the Auth app refuses the page's requests.

## The `auth` credential mode

Application Auth uses the separately qualified `auth` managed Postgres
credential mode: direct connections, for serving and release tasks. GoTrue
enables row-level security on every table it creates, so the auth login acts as
a dedicated non-login owner of only the `auth` and `gregale_auth` schemas. That
owner never joins the customer schema owner and has no database `CREATE`,
temporary-object or customer-schema access. Issuance fails closed when an
`auth` schema already belongs to another role. Neon advertises the mode only
when the backend sets `auth_enabled: true` and passes fresh qualification
including the `auth_credentials_probe`.
