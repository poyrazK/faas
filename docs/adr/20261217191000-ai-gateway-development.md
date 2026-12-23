# ADR-20261217191000 · AI gateway development and CI

Status · implemented for dark testing only

## Rollout and rollback

Keep `ai_gateway_dev_credentials_and_ci` off in apid and outboundd. Its catalog switch and
fallback are both false. Apply the additive migration before testing. In a
private test installation, allow the same test account on `ai_gateway` and
`ai_gateway_dev_credentials_and_ci`. Model comparisons have a separate switch.
Issuance needs the existing AI public listener, TLS, and credential sealing. No DNS, listener,
entitlement, dashboard or CI rollout is part of this change. The five routes
are private and omitted from the anonymous and SDK specifications.

Disable `ai_gateway_dev_credentials_and_ci` to stop issuance, checks and new calls once the snapshots
refresh. In-flight reservations may still settle. Keep the ledger for
attribution. Tokens have separate digests and cannot be used through older
binaries. If restarting a pilot, revoke any still-live tokens that should
stay disabled before returning account access. A BYOK integration persists
until the customer removes it. Removing the binding invalidates access.
Downgrading the schema deletes the ledger and is unnecessary for rollback.

## Credentials and environments

Use Python 3.10+ from a trusted checkout. Set `FAAS_TOKEN` with MFA and
deploy-write access for issuance, revocation and approvals. Read access
suffices for status and verification. The sample runner uses Gregale's
API and AI hostnames. Do not put credentials in the repository. Use a new
file under a private directory outside the checkout.

```sh
python3 scripts/ai_gateway_dev.py --app demo issue --name local \
  --integration "$INTEGRATION_ID" --environment development \
  --model gpt-4o-mini --budget 10000 --hours 1 --token-out "$PRIVATE_DIR/ai-token"
python3 scripts/ai_gateway_dev.py --app demo status
python3 scripts/ai_gateway_dev.py --app demo revoke "$TOKEN_ID"
```

The API under `/v1/apps/{slug}/ai-development` supports GET status, POST
`/tokens`, DELETE `/tokens/{token}`, PUT `/suites` and POST `/checks`.
A bearer is shown once. Send it to `https://ai.gregale.dev/i/{integration_id}`
with `X-Gregale-AI-Environment` matching the credential. Use a bound,
customer-sealed AI integration. Environments label and isolate external
gateway calls. They confer no deployment or app runtime access. Use an
explicit output limit and one priced text generation. Supported paths are
OpenAI chat completions, Anthropic messages and Gemini generateContent.
Routes, tools, provider moderation, batches, provider state and retries are
excluded. Normal app bindings, request policies and spending limits apply.

Paid accounts may select one to eight exact models, up to 168 hours and
1,000,000 millicents ($10) per token. Limit each scope to 1,000 reservations
and each app to 20 live tokens. A preview needs its own app, binding,
`--environment preview --approve-preview` and at most 24 hours. Its first
budget is shared by replacements until close. Expiry is clamped to the
preview lifetime. Closing invalidates every credential for that revision,
including after reopen. Development and production tokens cannot name a
preview. Positive authorization is uncached. Each credential partitions the
opt-in response cache. Development calls bypass content logs, semantic
cache, trace export and online sampling. The app's status lists up to 100
tokens and 100 recent calls with IDs, costs and status, without content.
Ordinary provider and app accounting still applies.

The PostgreSQL account lock serializes reservations including concurrent
requests. Estimates count input bytes plus framing and the output cap.
Settle against metered usage rounded up, zero on a cache hit. Uncertain
spend or lost settlement keeps a conservative reservation. Costs use
gateway prices. Provider invoices can differ.
A null status means pending. Investigate persistent pending calls before
raising limits. Check a clean account by matching `X-Gregale-AI-Call` and
token ID to status, revoking the token and retrying. Verify a second app
has no corresponding call and a closed preview cannot reuse its token.

## Reviewed checks

Review synthetic cases in Git. Never copy captures or provider credentials
into fixtures. Approval pins SHA-256 over the exact bytes per app, suite
and integer version. A changed file requires a new reviewed version.
The platform stores only the manifest. The trusted runner checks that digest
before comparing one to ten exact-text or JSON-field assertions.

```sh
suite=examples/ai-development/suite.json
python3 scripts/ai_gateway_dev.py --app demo approve "$suite"
python3 scripts/ai_gateway_dev.py --app demo check "$suite" examples/ai-development/candidate.json
```

The default comparison checks supplied fixture answers and estimated costs.
It does not execute PR code or generate new responses. Treat these results as
fixture regressions only. A recorded tool result is plain input text. For a
fork, a maintainer can dispatch the inert workflow example from the trusted
default branch. It reads only a bounded JSON blob from the PR. Install it
only for the pilot, with `GREGALE_AI_DEV_CREDENTIALS_AND_CI=true`, `GREGALE_AI_APP` and a
read-scoped `GREGALE_AI_CHECK_READ`. Never expose provider or write credentials
to an untrusted job. The step summary contains only assertion counts, revision,
change type and cost difference. To post the same report explicitly, pass
`--post-pr NUMBER` and supply `GITHUB_REPOSITORY` and a comment-capable `GH_TOKEN`
in a trusted job. Exit codes are 0 for pass, 1 for a failed assertion and
2 for an invalid or inconclusive check.

Paid comparisons require a separate trusted job, a reviewed candidate such
as `{"change":"prompt","model":"gpt-4o-mini","prompt":"Return JSON."}`,
`--paid`, `GREGALE_AI_INTEGRATION`, `GREGALE_AI_TOKEN` and
`GREGALE_AI_ENVIRONMENT` set to development or preview. Only the candidate
uses the OpenAI chat endpoint. Limit each case to 256 output tokens.
Compare the settled cost against the recorded baseline. No tools run.

## Free BYOK pilot

For first use, replace `--integration "$INTEGRATION_ID"` with `--byok` and
set `OPENAI_API_KEY` in the trusted shell. The API seals it into a new
fixed-origin OpenAI integration with a narrow POST binding. Use that
integration ID for rotation. Free accounts only get gpt-4o-mini, 4 KiB
requests, 256 output tokens, 24-hour credentials and no production access.
Count at most ten reservations and 10,000 millicents ($0.10) across the
account for the pilot, including earlier apps and revoked tokens. The user
pays their provider. This does not change plan entitlements.

Measure the invited cohort before extending it. The status endpoint shows
first successful uncached call and current paid-plan adoption after issuance.
This aggregate query tracks support load as account tickets opened since
joining. It includes unrelated tickets and excludes organization tickets.
It does not read conversation content.

```sql
WITH pilot AS (
  SELECT account_id, min(created_at) AS joined
  FROM outbound_ai_dev_tokens WHERE pilot GROUP BY account_id
), usage AS (
  SELECT t.account_id, min(c.created_at) AS first_success
  FROM outbound_ai_dev_tokens t JOIN outbound_ai_dev_calls c ON c.token_id = t.id
  WHERE t.pilot AND c.status BETWEEN 200 AND 299 AND NOT c.cached
  GROUP BY t.account_id
)
SELECT count(*) AS issued, count(u.first_success) AS activated,
       count(*) FILTER (WHERE a.plan <> 'free') AS currently_upgraded,
       sum((SELECT count(*) FROM support_tickets s
            WHERE s.account_id = p.account_id AND s.created_at >= p.joined)) AS tickets
FROM pilot p JOIN accounts a ON a.id = p.account_id
LEFT JOIN usage u ON u.account_id = p.account_id;
```

## Amendment 1 (2026-12-21): CLI commands

`gregale ai dev` wraps the five operations for the app named with `--app`,
beside `scripts/ai_gateway_dev.py`: `status`, `issue`, `revoke
<credential-id>`, `approve` and `check`.

- `issue` prints the credential once. With `--token-out <file>` it writes
  the credential to a new file with mode 0600 instead, leaves it out of the
  output (JSON included), refuses to replace an existing file, and revokes
  the credential when the file cannot be written.
- `approve` and `check` take the fixture file (`--file`, hashed locally with
  SHA-256) or its digest (`--digest`).
- The Free pilot's first-time setup with a new OpenAI key (`authorization`)
  is not in the CLI; use the API.

The commands add no capability and no flag check of their own: with
`ai_gateway_dev_credentials_and_ci` off the API still answers 404. They are
listed in `gregale help` and the generated CLI reference, marked "internal
opt-in". The five routes stay out of the anonymous and SDK specifications.

## Amendment 2 (2026-12-23): beta

The feature is beta for paid plans, its flag defaults to on and its routes are public. The Free pilot stays off. This replaces the release boundary above; see
[ADR-20261223120000](20261223120000-ai-evaluation-beta.md) for the evidence and the rollout.
