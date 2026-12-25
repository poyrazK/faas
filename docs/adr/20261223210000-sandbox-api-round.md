# ADR-20261223210000 · Sandbox preview user data, end reasons and usage by label

- **Status:** accepted (owner picked the work 2026-12-23)
- **Date:** 2026-12-23
- **Amends:** ADR-20261027090013 §11 (preview tokens) and §4 (session view);
  ADR-20261214155209 (sandbox usage).

## Context

A comparison with Modal's sandboxes showed three gaps a customer meets early:

- An app behind a private preview port knows that its caller holds a valid
  token, but not who they are. Every product that shows a sandbox to its own
  users has to build a login inside the sandbox.
- `outcome.code` says why a session ended, but the codes were written down
  nowhere, and a client had to know each one to tell a failure from a limit.
- Usage is shown per session and per account. A team that labels its sessions
  cannot see what each label costs.

## Decision

### 1. User data in preview tokens

- `POST /v1/sandboxes/{id}/ports/{port}/tokens {user_data?, ttl_seconds?}`
  (scope `sandboxes:write`) mints a preview token for a private, exposed port
  of a live session. It answers `{port, url, token, open_url, expires_at}`.
- `user_data` is a JSON object of at most `SandboxPreviewUserDataMaxBytes`
  (512), measured compact and with every non-ASCII character escaped, so it is
  a valid header value. It rides in the token's claims (`u`).
- The preview gateway sets `Gregale-Preview-User-Data` from the verified
  claims, after it has removed every `gregale-*` header the caller sent. A
  token without user data, and a public port, give no header.
- The preview token's length bound rises from 1024 to 2048 bytes, which still
  fits a cookie. Signing refuses a longer one.
- The token is signed and not encrypted, and lasts at most
  `SandboxPreviewTokenTTLSec`. Unexposing the port ends every token for it;
  there is no per-token revocation.
- The audit entry `sandbox.port.token_created` says that user data was given,
  never what it was.
- **Version skew:** a gateway from before this change refuses a token over
  1024 bytes and passes a shorter one without the header. The app then sees an
  unknown user, so skew never shows the wrong one.

### 2. Published end reasons

- `Sandbox.ended_in_error` is a boolean on an ended session, absent before.
  It is true exactly when `state` is `failed`. Closes, expiries and limits
  (key revoked, budget or allowance used up, closed by an operator) are not
  errors.
- `api.SandboxEndReasons` lists every code with its state and meaning, and
  `docs/sandbox-migration.md` publishes it. A test scans agentd, the store and
  the SQL for codes and fails when one is missing from either.
- A published code keeps its name and state. New codes may be added.
- The `sandbox.ended` event is unchanged: its `state` already answers the
  same question.

### 3. Usage by label

- `GET /v1/sandbox-usage?group_by=&from=&to=` (scope `sandboxes:read`) totals
  the account's billed sandbox running time in a window of at most 31 days,
  and groups it by one label's value.
- It reads the `usage_minutes` rows of `meter_kind` `sandbox`, which the
  invoice uses, so the totals match billing. Use before billing went live is
  not included.
- `value_millicents` prices use at the overage rate. The included GB-hours
  belong to the whole account; splitting them between labels would invent a
  number no invoice shows.
- At most `SandboxUsageGroupsMax` (1000) values are listed, most use first.
  Totals cover the rest and `groups_omitted` counts them.
- Grouping uses the session's current labels.

## Alternatives rejected

- **A JWT for the app to verify.** It needs a published key and a library in
  every sandbox. The gateway already sits in front of the port.
- **`ended_in_error` inside `outcome`.** A paused session's `outcome` is about
  a refused resume, so the field would be ambiguous there.
- **Splitting the plan's included GB-hours by label.** See §3.
- **Hourly buckets.** Asking for a narrower window gives the same answer until
  someone needs a chart.

## Consequences

- No migration. The three parts are additive and need apid and
  gatewayd-internal; vmmd, schedd, agentd and the guest are unchanged.
- An app must trust the header only on requests through the preview URL. Code
  in the sandbox, `port-forward` and public TCP ports reach it directly.
