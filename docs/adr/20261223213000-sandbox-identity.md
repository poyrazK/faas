# ADR-20261223213000 · OIDC identities for sandbox sessions

- **Status:** accepted (owner picked the subject and the access model 2026-12-23)
- **Date:** 2026-12-23
- **Amends:** ADR-20261027090013 (sandbox sessions), ADR-1141 (workload
  identity). Uses the in-sandbox CLI channel.

## Context

An app can exchange a short-lived Gregale token for a cloud role, so it holds
no cloud key. A sandbox could not: code in it that needs AWS or GCP had to be
given a long-lived key, or a brokered credential for a plain HTTP API.

## Decision

### 1. The caller names the identity

- `POST /v1/sandboxes {"identity": "ci-runner"}` (CLI: `--identity ci-runner`)
  gives the session an identity: 3-40 lowercase letters, digits and hyphens.
- Its tokens carry `sub` = `account:<account_id>:sandbox:<identity>` and the
  claims `account_id`, `sandbox_id` and `sandbox_identity`. The subject is the
  same for every session of that name, so a trust policy is written once.
- The name is not declared anywhere first. The trust policy at the cloud is
  what gives it meaning.

### 2. A scope of its own

- `sandboxes:identity` is needed, besides `sandboxes:write`, to create a
  session with an identity and to enter one: connect, run, open ports, check
  out code, change its network. `admin` and a signed-in user have it. Existing
  `sandboxes:write` keys gain nothing.
- Closing, pausing and listing need only the ordinary sandbox scopes.
- Keys limited to an app, a project, a platform tenant or an organization role
  cannot use identities. Paid plans only (`SandboxIdentity`).
- The API key scope vocabulary moves to v9.

### 3. Minting

- Code in the session runs `gregale identity-token --audience AUD`, which
  prints the token. guest-init sends the audience over the vsock channel of
  the in-sandbox CLI; it cannot name a session or an identity.
- vmmd takes the session from the channel and the identity from the database
  on every request. The session must be live on that node and instance, the
  switch on, and the account in good standing. Closing the session or turning
  the switch off stops new tokens at once.
- vmmd signs with the workload identity key. A token lasts at most five
  minutes and cannot be revoked before that.
- Audiences that start with `gregale:` are refused, and Gregale's own
  verifiers also refuse a token without `app_id`. A sandbox token is never an
  app's identity.

### 4. No copies

- Only ephemeral sessions can have an identity. Such a session cannot be
  forked, checkpointed or published as a tool: the copy would hold the
  processes' memory, and starting it needs only `sandboxes:write`.

### 5. Switch

- `sandbox_identity_enabled` is a runtime setting, default off. Turn it on
  only when every apid and vmmd runs this release: an older apid does not
  check the scope on a session that has an identity.

## Alternatives rejected

- **Subject from the session ID.** It changes with every session, so no trust
  policy could name it.
- **Subject from the template or a label.** `sandboxes:write` can change both.
- **A token injected at create.** It would expire within minutes, and would
  need a second channel to renew.
- **The apps' loopback HTTP endpoint.** Any page or package that can make a
  request to loopback could read a token. The CLI channel is the same one that
  already binds a session.

## Consequences

- Whoever can change the template, image or snapshot the session starts from
  runs code with its identity. Restrict those as you restrict the scope.
- Everything that runs in the session can mint its tokens, an agent included.
- The session's network mode must reach the cloud's token service. The
  `registries` mode does not.
- The database stores the name; it is not a secret and appears in the session
  view.
