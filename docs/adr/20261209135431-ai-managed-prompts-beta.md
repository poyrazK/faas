# ADR-20261209135431: Managed prompts join beta; the AI token host is set by the manifest

- **Status:** accepted (owner decision 2026-12-09). On 2026-12-09 the operator
  set the `ai_prompts` platform flag's default to on (version 2), before this
  change merged, as was done for `ai_gateway`. Amendment 1 (2026-12-18)
  moves access tokens to beta.
- **Date:** 2026-12-09
- **Amends:** ADR-20261208115402 (decision 2: `ai-prompts` stays preview),
  ADR-1431 (how the public token host is turned on), the tier of row 178 in
  `docs/ga-capability-inventory.md`
- **Related:** ADR-20261114180740 (managed prompts), ADR-998 (AI gateway
  rollout), ADR-20261023115741 (capability flags)

## Context

ADR-20261208115402 moved the AI gateway to beta and kept managed prompts
(`ai-prompts`) and access tokens (`ai-access-tokens`) in preview until each
had a production run.

Managed prompts on production, 2026-12-09, owner account, rc.401:

- `ai_prompts` allowed for that account (`gregalectl flags allow`, version 1).
- `TestAIManagedPrompts` passed 9 of 9 steps: create an integration, push,
  identical push unchanged, second version, diff, render, promote and roll
  back, delete.
- A test app called a prompt by name (`POST $GREGALE_OUTBOUND_URL/p/{name}`)
  on Gemini `gemini-3.5-flash-lite`: 5 plain calls and 1 streamed call, all
  `200`, each carrying `X-Gregale-AI-Prompt-Version: 1` and a call ID.
  `gregale ai prompts stats` counted 6 calls, 0 errors, 463 ms mean time to
  first byte and USD 0.00019; `gregale ai usage` matched (132 input and 61
  output tokens). The app, integration and prompt were deleted afterwards.

Access tokens need the public host `ai.gregale.dev`. Turning it on took three
hand steps on the control plane: `public_listen_addr` in the operator-owned
`/etc/faas/outboundd.toml`, the inventory variable
`faas_ai_gateway_public_enabled` (which the manifest could not set), and the
host's Cloudflare record. Production has none of them.

## Decision

1. **Beta** for `ai-prompts` on Hobby, Pro and Scale. Its catalog maturity
   becomes `beta`, the docs drop the preview marker, and the
   `outbound_ai_prompt_*` and `outbound_ai_prompts_unavailable` error codes
   are published. The `TestAIManagedPrompts/prompts_enabled` known failure is
   removed.
2. **The manifest turns on the token host.** `ai_gateway: {public_host: true}`
   renders `faas_ai_gateway_public_enabled` on the control plane. That one
   switch adds the host to the control plane's Caddy, opens outboundd's
   loopback listener through `FAAS_OUTBOUNDD_PUBLIC_LISTEN_ADDR` (a drop-in,
   no edit to `outboundd.toml`) and makes apid list AI access tokens. The
   manifest refuses it outside the `cloudflare` DNS mode. The override is
   checked to be a loopback address, as the TOML value is.
3. **Access tokens stay preview** until the host is on in production and a
   token call from outside Gregale has passed. A later amendment moves them.

## Rollout

1. Merge; the catalog flip ships with the next release.
2. The operator sets the `ai_prompts` flag's default to on (`gregalectl
   flags`, owner step-up), as for the `ai_gateway` flag.
3. For tokens: create the proxied Cloudflare record for `ai.gregale.dev`,
   uncomment `ai_gateway` in `deploy/manifest/production/ovh-live.template.yaml`,
   converge the control plane, then run a token call from outside.

## Consequences

- Every paid account with the AI gateway can push and call managed prompts.
  The prompt limits are unchanged.
- **Rollback.** Revoking the `ai_prompts` default (or an account `deny` rule)
  hides the prompt routes; prompts and versions are kept.
- Closing the token host is a manifest change and a converge. A
  `public_listen_addr` set by hand in `outboundd.toml` stays open until it is
  removed too.

## Amendment 1 (2026-12-18): access tokens join beta

Decision 3 kept `ai-access-tokens` in preview until the token host was on in
production and a token call from outside Gregale had passed. Both are done:

- The proxied Cloudflare record `ai.gregale.dev` (a CNAME to
  `api.gregale.dev`) exists since 2026-12-16, and the production manifest sets
  `ai_gateway.public_host`. The release converged on 2026-12-16: the
  control plane's outboundd listens on `127.0.0.1:8097` through the drop-in,
  and Caddy serves the host. A call to `https://ai.gregale.dev` without a
  token is refused `401 outbound_access_token_invalid`.
- On 2026-12-18 the operator allowed the `ai_access_tokens` flag for the
  owner account (version 2), and `TestAIAccessTokens` passed 11 of 11 steps
  on production, from outside Gregale. A token created for an app called
  `https://ai.gregale.dev/i/<integration>/v1/chat/completions`; the provider
  saw the stored key, not the token, and the caller's output ceiling. A call
  with no token and one with an unknown token were refused `401`. `gregale ai
  usage` counted the call as the app's. A revoked token was refused within
  about 30 seconds. The journey's first run found two bugs in the test itself
  (an unknown token one character short of the format, and usage matched by
  app name, not app ID), fixed in this change.

**Decision.** `ai-access-tokens` becomes `beta` on Hobby, Pro and Scale. The
docs drop the preview marker, the `outbound_access_token_*` and
`outbound_ai_access_token_*` error codes are published, and the
`TestAIAccessTokens/ai_access_tokens_enabled` known failure is removed. The
operator sets the `ai_access_tokens` flag's default to on (owner step-up), as
for `ai_gateway` and `ai_prompts`.

**Rollback.** Revoking the flag's default (or an account `deny` rule) hides
token routes and refuses token calls; tokens are kept. Closing the host is
the manifest change and converge described above.
