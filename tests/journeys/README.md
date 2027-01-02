# Customer journey suite

Black-box end-to-end tests of a **deployed** Gregale. Each journey does what
a customer does — `gregale deploy`, `curl` the app, read logs, set secrets,
park and wake, roll back — and asserts on the CLI's JSON output and the
app's public responses. No Postgres, KVM, daemon build or test-node lock is
involved, so a run needs only Go, Python 3 and network access.

It complements the in-repo gates (`make test`, `make e2e`, `make test-metal`):
those prove a change inside the platform; this proves the deployed product
works for a customer. It cannot see internals (parked RAM, leaked devices,
snapshot sizes) — those stay in the metal tests.

## Run it

```sh
scripts/e2e-journeys.sh                    # smoke tier against https://api.gregale.dev
scripts/e2e-journeys.sh --tier full        # every journey
scripts/e2e-journeys.sh --run 'TestReleaseAndRollback|TestScaleToZero'
scripts/e2e-journeys.sh --list             # journey names
make e2e-journeys TIER=full RUN=TestTemplateDeploys
```

- **CLI**: by default the script downloads the newest `v*` release CLI for
  this OS with `gh` (cached under `~/.cache/gregale-e2e`, checksum-verified).
  Use the release the target runs: `--cli-version v0.1.18-rc.296`, or
  `--cli PATH` for a local build.
- **Account**: by default the CLI's own `gregale login` (kept in the OS
  keychain; the suite never reads it). `GREGALE_E2E_TOKEN` or `--token-file`
  use an API key instead, with the CLI isolated in a private `HOME`.
  Journeys that manage a company organization (`TestProtectedEnvironmentApprovals`,
  the hosted MCP journey) need that key to be a sign-in key: a key minted
  with `gregale keys create` cannot act on a company organization's routes.
  Journeys that depend on a plan's limits (on Free,
  `TestJSFrameworkSourceDeploys` must serve Next.js from its standalone
  tree) need an account on that plan. An operator mints a short-lived key
  of the internal Free or Hobby fixture account on the control plane with
  `gregalectl journey-fixture mint-token --plan free --yes
  --reason=journey_fixture` and revokes it afterwards with `revoke-token`.
  The Hobby fixture is complimentary (spend cap $0), so it is never billed
  and stops at Hobby's included amounts. The `free-plan-journeys` workflow does this daily for
  `TestJSFrameworkSourceDeploys` and also requires
  `nextjs_standalone=true`, and on Hobby for `TestSandboxJobs`,
  `TestSandboxTools` and `TestSandboxSync`, where the fixture needs the `agents` and `sandbox_tools`
  capabilities (`docs/runbooks/SandboxBeta.md`).
- **Session** (optional): steps only a person may take, such as approving an
  agent's request, need a signed-in dashboard session. Set
  `GREGALE_E2E_SESSION` to the value of the browser's `__Host-faas_sid`
  cookie for the same account; without it those steps skip.
- **Authenticator** (optional): `TestEnvExec/exec_runs` opens values with
  the account's authenticator code. Set `GREGALE_E2E_TOTP_SECRET` to the
  base32 secret the test account enrolled with; the journey computes the
  current code. Without it only the checks that send no code run, so the
  account's code attempts are never spent; with it, a wrong code is
  followed by a correct one, which resets the count.
- **Second account** (optional): `TestAppNameTakenByAnotherAccount` needs
  an API key of a different account in `GREGALE_E2E_OTHER_TOKEN`. That
  account holds a name for the journey; the journey deletes and purges it
  afterwards, and the sweeper also clears that account's stale journey apps.
  It needs a CLI from a release that includes suffixed names (#7945).
  Without the key the journey skips. `TestProtectedEnvironmentApprovals`
  also uses it as a company organization's developer, and only a sign-in
  key acts as its person on organization routes (ADR-20261129100000
  amendment 1): run `gregale login --insecure-storage` as the second account
  with a private `HOME` and use the token file it writes. `TestSandboxTools`
  grants that account a tool priced at $0.01 and calls it once: the charge
  stays on the first account's open sandbox tool statement for the month and
  is never invoiced. Both accounts need the `sandbox-tools` capability.
- **Outreach draft** (optional): `TestCustomerOutreach/approved_draft_is_sent`
  approves the draft named in `GREGALE_E2E_OUTREACH_MESSAGE` (from
  `gregale api tenant outreach list --status draft`) and waits until it is
  sent. **This mails the customer's owners and admins**, so name a draft for
  a customer of your own. Without it the step skips and no email is sent.
- **Blocked name** (optional): `TestAppNameBlocked` needs
  `GREGALE_E2E_BLOCKED_NAME`, an exact entry of the target's
  `app_name_blocklist` that no other entry's `*` pattern extends (so
  `<name>-<suffix>` is allowed) and that the journey account does not own.
  It needs a CLI from a release that includes the blocklist. Without the
  variable the journey skips.
- **Desktop run model** (optional): `TestSandboxDesktopRuns/real_model` has a
  real model drive a desktop when `GREGALE_E2E_DESKTOP_RUN_INTEGRATION` names an
  Anthropic or OpenAI integration of the account with a real key
  (`GREGALE_E2E_DESKTOP_RUN_MODEL`, default `claude-sonnet-5-5`). The provider
  bills those few calls. The rest of the journey uses a scripted model.
- **Browser run model** (optional): `TestSandboxBrowserRunSites` has a real
  model do ten errands on public practice sites when
  `GREGALE_E2E_BROWSER_RUN_INTEGRATION` names an Anthropic or OpenAI
  integration of the account with a real key
  (`GREGALE_E2E_BROWSER_RUN_MODEL`, default `claude-sonnet-5-5`;
  `GREGALE_E2E_BROWSER_RUN_VIEW`, `text` or `screenshots`;
  `GREGALE_E2E_BROWSER_RUN_TASKS`, `basic` or `hard`). The provider bills
  up to 30 calls per errand, 50 per hard one.
- **Web agent model** (optional): `TestWebAgent/real_model_uses_a_page_tool`
  has a real model answer when `GREGALE_E2E_WEB_AGENT_INTEGRATION` names an
  Anthropic integration of the account with a real key. The provider bills two
  short calls. The rest of the journey uses a stand-in key.
- **Agent run model** (optional): `TestAgentRunResults/real_model` has Claude
  Code open a page and correct a refused result when
  `GREGALE_E2E_AGENT_RUN_INTEGRATION` names an Anthropic integration of the
  account with a real key. The provider bills about $0.15; the run is capped at
  $0.40. The rest of the journey uses no model. `TestAgentRunRewind` uses the same
  integration for four short runs, each capped at $0.40; without it only its
  refusals run. `TestAgentRunFanout/a_judge_picks` uses it for one short run with
  the same cap.
- **Agent starter model** (optional): `TestAgentStarter` deploys the
  `pr-reviewer` starter when `GREGALE_E2E_AGENT_STARTER_INTEGRATION` names an
  OpenAI integration of the account with a real key. The provider bills two
  short runs. Without the variable the journey skips.
  `TestAgentTypeScriptStarter` deploys the `agent-node` starter with the
  Anthropic integration of `GREGALE_E2E_AGENT_RUN_INTEGRATION`, for three short
  runs, each capped at $0.10. It also needs Node 22.18 or later with npm.
- **Output**: live PASS/FAIL/SKIP lines, then a summary, every failure with
  its log, and `metric` lines (e.g. cold-wake time). The raw `go test -json`
  stream and `report.md` land in `.e2e-journeys/<timestamp>/` (gitignored).

### Hosted PostgreSQL app rehearsal qualification

Use a dedicated staging account on a native Firecracker installation with
`FAAS_POSTGRES_APP_REHEARSAL=1` on APID. Point the journey and the matching CLI
at that staging installation.

```sh
GREGALE_E2E_POSTGRES_REHEARSAL_TARGET="$STAGING_API" \
  scripts/e2e-journeys.sh --api "$STAGING_API" --tier full --cli "$GREGALE_BIN" \
  --run '^TestManagedPostgresAppRehearsal$'
```

The journey proves that the guest sees the selected restore point through a
read-only binding, excludes the source app's configuration, and reports
completed cleanup for both a passing check and a checksum failure. It reads
the source afterward to confirm that the writes there still exist.

### Hosted FastAPI release journey

`TestHostedFastAPIRelease` exercises the candidate API, gateway, dashboard and
hosted management MCP together. Use a dedicated Pro or Scale staging account
and an exclusive private GitHub fixture repository connected through that
installation. Use a matching CLI and GitHub Action revision that include the
staged production action and smoke result reporting.

In the fixture repository, copy `Dockerfile`, `main.py`, `requirements.txt`
and `version.txt` from [the FastAPI fixture](testdata/fastapi-release). Seed the
dedicated fixture app with an open HTTP release and use `main` as the repo's
default branch. Set the candidate API and app domain for the CLI, then run
these commands from the fixture checkout before committing the workflow:

```sh
export FAAS_API="$STAGING_API" FAAS_APPS_DOMAIN="$STAGING_APPS_DOMAIN"
gregale deploy --name "$APP" --path . --healthcheck-path /ready --no-require-authn --wait --yes
gregale github setup "$APP" --repo "$REPO" --preview \
  --verify-production /ready --after-production-verified --pinned-sha "$ACTION_SHA"
python3 /absolute/path/to/gregale/tests/journeys/testdata/fastapi-release/prepare_workflow.py \
  .github/workflows/gregale.yml --api "$STAGING_API" --apps-domain "$STAGING_APPS_DOMAIN" --app "$APP"
```

Commit the generated workflow and `gregale-fastapi-release-fixture.json` on
`main`. The helper points the Action and its smoke reporter at the staging
installation. It injects an intentional failure into the first smoke job
attempt so the rerun can exercise recovery without making FastAPI unhealthy.
Keep automatic promotion disabled and use a fixture without manual production
or GitHub approvals. Run one journey at a time per fixture.

Supply the staging owner's API key via `--token-file`, their signed-in staging
dashboard session via `GREGALE_E2E_SESSION`, and a GitHub login with repository
write and Actions rerun access. Install Playwright with Chromium and set
`GREGALE_E2E_PLAYWRIGHT_MODULE` to the absolute module directory.
`GREGALE_E2E_CHROMIUM` can point to a compatible local Chromium executable.
Set `GREGALE_E2E_FASTAPI_RELEASE_DEPLOY_DOMAIN` when deployment preview hosts
use a different domain from the staging apps.

```sh
GREGALE_E2E_FASTAPI_RELEASE_REPO="$REPO" \
GREGALE_E2E_FASTAPI_RELEASE_APP="$APP" \
GREGALE_E2E_FASTAPI_RELEASE_DASHBOARD="$STAGING_DASHBOARD" \
GREGALE_E2E_PLAYWRIGHT_MODULE=/absolute/path/to/node_modules/playwright \
scripts/e2e-journeys.sh --tier full --api "$STAGING_API" \
  --apps-domain "$STAGING_APPS_DOMAIN" --cli /absolute/path/to/matching/gregale \
  --token-file /private/path/to/staging-owner-token \
  --run '^TestHostedFastAPIRelease$' --sweep-hours 0
```

The test protects the dedicated fixture app while testing its inherited
private PR preview gate. It opens the exact deployment with a temporary
browser grant, verifies its response header and version, then revokes the
grant and restores open access before the merge. The merge must stage the
exact production candidate at 0% traffic. After the guarded promotion,
the canonical gateway must attribute HTTP 200 to that deployment. GitHub
must fail the first smoke attempt and pass its rerun. A new hosted MCP
session, the CLI and the dashboard must agree on both job links.

Cleanup closes the test PR if necessary, deletes the test branch and the discovered preview,
revokes the short-lived browser grant and agent key, and restores the
fixture's open access on failure. The merged fixture commit and its final
production release are available as the starting point for the next run.
The report logs deployment IDs and GitHub job URLs.

### Published-tool lifecycle preview

`TestMCPToolLifecycle` is excluded unless explicitly enabled. Run it against a
dedicated staging account whose native API, trusted CLI worker and hosted bridge
carry the tool-publication, grant and invocation changes. The bridge must offer
`registry,invoke`, accept personal agent keys, and enable
`--allow-tool-invocation`. Use an unscoped personal owner token; CLI-login mode
cannot supply the owner credential needed for native evidence reads.

```sh
scripts/e2e-journeys.sh --tier full --mcp-tool-lifecycle \
  --api https://api.staging.example \
  --mcp-url https://api.staging.example/mcp \
  --cli /absolute/path/to/matching/gregale \
  --token-file /private/path/to/staging-owner-token \
  --run '^TestMCPToolLifecycle$' --max-apps 1 --max-deploys 1 \
  --sweep-hours 0 --out /tmp/gregale-tool-lifecycle
```

The opt-in requires full tier and an explicitly selected API. The owner token
travels only to the native API/local CLI. The hosted bridge receives a newly
minted `agent,apps:read` key with no deployment scope. A missing preview route,
permission or offered tool fails this enabled journey rather than reporting a
successful acceptance run through a skip.

The journey retrieves the agent-visible Node starter, materializes and edits it
locally, reviews publication through management MCP, and applies once. Gregale's
normal builder, pinning, behavioral-fixture and promotion workflow performs the
deployment. A fresh owner CLI process must recover the same native publication.
It then grants two exact tools and checks single-tool catalog projections.
Both MCP protocol versions lose a successful invoke reply at the client boundary,
recover through a fresh session, and repeat the same UUID. A runtime observer
must still report one call, the retained result must match its digest, and native
dispatch must refuse a second permission. It also starts a waiting tool, observes
the call before cancelling, and checks that cancellation preserves the recorded
effect. Grant revocation must hide results and prevent a new call; key revocation
must also block a separate still-granted tool.

One ephemeral app uses an explicit effective `max_instances: 1`. Its bounded,
synthetic nonce counter detects replay and runtime replacement during each proof;
it is not a general durable effect ledger. Publication fixtures and live calls
can incur normal build/runtime charges. There is no automatic publication or
invocation retry. Cleanup revokes both grants and the agent key and deletes the
app. Native retained publication, grant and invocation identities still consume
their existing account quotas after cleanup.

To exercise hosted source publication, replace `--mcp-tool-lifecycle` with
`--mcp-hosted-tool-lifecycle` in the command above. The bridge must additionally
enable `--allow-tool-publishing` and offer `build-tools` (normally
`core,build-tools,registry,invoke`). This variant retrieves every Node starter file
through hosted MCP, edits only the local test workspace, uploads the reviewed
archive and publishes using a separately minted `agent,deploy:write` key. The
owner credential never goes to the bridge. A fresh hosted session reads the
native durable publication receipt; the separate invocation-only agent receives
exact grants and runs the same lost-reply, cancellation and revocation checks.
Cleanup also revokes the publishing key. Unstarted reviews are ephemeral; this
session-recovery check does not restart the deployed bridge or resume a worker.

An ordinary `go test ./tests/journeys` proves harness contracts only. The fixture
can also be checked with
`node --test tests/journeys/testdata/mcp-tool-lifecycle/journey-tools.test.mjs`.
With a matching local CLI,
`GREGALE_JOURNEY_TEST_CLI=/absolute/path/to/gregale go test ./tests/journeys -run '^TestHarnessMCP'`
also checks real stdio and hosted template retrieval, source adaptation and
archive preparation against local credential fixtures, without a platform request. None of these local checks is evidence that staging acceptance ran.

### Private tool lifecycle preview

`TestMCPPrivateToolLifecycle` is separately opt-in. It requires the matching
native API with `FAAS_MCP_PRIVATE_TOOL_INVOCATION=1`, a hosted bridge offering
`registry,invoke` with `--allow-tool-invocation --allow-private-tool-invocation`,
and the matching local CLI. Use a dedicated staging account and an unscoped
personal owner token. Private and open lifecycle selections cannot be combined.

```sh
scripts/e2e-journeys.sh --tier full --mcp-private-tool-lifecycle \
  --api https://api.staging.example \
  --mcp-url https://api.staging.example/mcp \
  --cli /absolute/path/to/matching/gregale \
  --token-file /private/path/to/staging-owner-token \
  --run '^TestMCPPrivateToolLifecycle$' --max-apps 1 --max-deploys 1 \
  --sweep-hours 0 --out /tmp/gregale-private-tool-lifecycle
```

The owner publishes one authenticated Node tool through the existing local
verified workflow. A fresh ES256 signing key stays on the journey host; only
its public JWKS enters the reviewed source. The app's normal JWT middleware
verifies signature, issuer, audience, expiry and scopes against that pinned
public key set. This synthetic issuer does not exercise external provider
discovery, login, key retrieval or refresh. The owner supplies the synthetic
application token to the local publisher environment and saves it through the
normal secret entry flow using stdin. Tokens are never placed in command-line
arguments, source archives or hosted MCP arguments. The bridge receives only a
separate `agent,apps:read` key. A separate owner-only JWT scope protects the
fixture's catalog-mutation endpoint.

The journey verifies exact opaque credential bindings and single-tool discovery,
then loses an invoke reply and recovers without another app call through both
MCP protocol versions. Selected synthetic tool calls reflect the application
token so native result redaction is checked before journal and MCP receipt
release. Native public dispatch/outcome routes must refuse private transitions.
It also checks cancellation without rollback, grant expiry, changed bindings,
credential rotation hiding old receipts and preventing new starts, and successful
execution after a newly reviewed grant. Finally, a real catalog mutation must
produce `not_started` without native dispatch; grant and key revocation must
prevent new execution while preserving owner history. Both bridge and native
execute paths are checked for refused grants.

The normal one-app/single-instance bounds, runtime nonce counter limitations,
costs and cleanup rules above apply. All created grants (including expired and
rotated bindings) and the agent key are revoked; deleting the app removes its
sealed test credential. The normal `--keep` failure-debugging option can retain
the app. Transport loss is injected at the client boundary; this journey does
not restart API or bridge processes or certify real-provider behavior.

Local checks can validate preparation and the generated fixture without a
deployed target:

```sh
GREGALE_JOURNEY_TEST_CLI=/absolute/path/to/gregale \
  go test ./tests/journeys -run '^TestHarnessMCPPrivate'
```

To also exercise the materialized fixture's authenticated HTTP behavior locally,
set `GREGALE_JOURNEY_NODE_MODULES` to an absolute directory containing the Node
starter's pinned dependencies. These checks use a fake native API and the real
CLI; they are not evidence that deployed staging acceptance ran.

### Parallelism

Every journey runs in parallel (`go test -parallel 32`); two limits keep
that safe on a shared production fleet:

- **App slots.** Before the first app is created the suite reads the
  account's deployed-app limit and current count, and holds at most that
  many test apps at once (`--max-apps` caps it lower). A journey waits for a
  slot instead of failing on `plan_limit_apps`. A journey
  that already holds a slot may wait for another; when every slot is held by
  a journey that is itself waiting, one of them fails and says so instead of
  all of them hanging.
- **Deploy slots.** At most four deploys run at once (`--max-deploys`). The
  probe app's sources are fixed, so after the first run every deploy is a
  build-cache hit that skips the builder VM; a cache-miss build reserves a
  20 GiB builder drive, so lower the limit after changing
  `testdata/probe-node`. A deploy aborted for capacity (RAM admission
  ceiling, builder drive space, `failure_class=infra`) is retried once and
  listed under **warnings** in the report.

Read-only journeys share one probe app (`sharedProbe`); journeys that change
an app (secrets, park, maintenance, releases, delete) deploy their own
(`deployProbe`). Only the safe-rollout journey waits for the default safe
ladder (about 20 minutes on a low-traffic app); every other redeploy uses
`--rollout immediate`.

Even a cache-hit deploy takes about 3 minutes on production (image stage,
security scan, snapshot), so smoke takes about 10 minutes and full about 30,
bound by the safe-rollout journey.

## Journeys

`COVERAGE.md` maps every GA capability in `docs/ga-capability-inventory.md`
to the journeys and steps that test it, and lists what is not covered.
`scripts/e2e-journeys.sh --list` prints the journeys; `--github-repo`
enables `TestGitHubDeploys`, `TestPreviewDatabases` and
`TestAgentContextGitSync` against a fixture
repository the account's GitHub App installation can see (e.g.
`poyrazK/gregale-e2e-fixture`).
`GREGALE_E2E_NATIVE_MASKED_PREVIEWS=1` also enables
`TestMaskedPreviewDatabases` in the full tier on a fixture with native
PostgreSQL. It restores a masked fixture row, pushes another PR commit,
and verifies database reuse and teardown.
`--github-functions-repo` enables `TestFunctionsProjectFromGitHub`, which
deploys a functions project from a second, dedicated fixture repository and
rewrites its `gregale.yaml` and `functions/` on `main`; it also skips until
the account has the `repository-functions` capability.

To run `TestGitHubDeploysSharedInstallation`, independently connect that same
GitHub installation in a second Gregale fixture account and set
`GREGALE_E2E_GITHUB_SECOND_TOKEN` to its API token. The journey binds a separate
app in each account and verifies that one fixture push deploys both. It skips
when the second credential is absent. Use disposable fixture accounts and a
dedicated repository; the journey changes its `version.txt` on `main`.

### Private-registry image runs

`TestImageRunsPrivateRegistry` runs a private image with `gregale run
--registry-username … --registry-password-stdin` and with `--docker-config`,
and checks that the same image does not run without a credential. It skips
unless all three are set:

- `GREGALE_E2E_PRIVATE_IMAGE`: an image only the token can pull, on a
  registry other than Docker Hub (for example
  `ghcr.io/<org>/<private-repo>:tag`); it needs `sh` and `echo`.
- `GREGALE_E2E_PRIVATE_IMAGE_USER` and `GREGALE_E2E_PRIVATE_IMAGE_PASSWORD`:
  the registry user and a read-only token for it.

`TestRunsFreePlan`, `TestSandboxFreePlan` and `TestWebAgentFreePlan` run only
on a Free account; the `free-plan-journeys` workflow runs them daily on the
Free fixture. `TestWebAgentFreePlan` skips while `ai_gateway_free_agents` is
off for the account. It uses a stand-in Anthropic key; set
`GREGALE_E2E_ANTHROPIC_KEY_FILE` to a file holding a real one to also get an
answer from Claude, which Anthropic bills.

### Secret sync

`TestSecretSync` edits a Doppler config and checks that the changes reach an
app. It skips unless all three are set:

- `GREGALE_E2E_DOPPLER_SOURCE`: a config made only for tests, as
  `doppler:<project>/<config>`.
- `GREGALE_E2E_DOPPLER_TOKEN`: a **read** service token (`dp.st.…`) for that
  config. This is the only token Gregale gets.
- `GREGALE_E2E_DOPPLER_WRITE_TOKEN`: a **read/write** service token for the
  same config, used by the journey to change values in Doppler.

Each run writes and deletes only its own `E2E_SYNC_<run>_*` keys, so runs can
share the config. The journey signs the webhook call itself; no webhook has to
be set up in Doppler. It waits for one scheduled run, about 5 minutes.

`TestSecretSyncOnePassword` reads one 1Password item into a secret group. It
skips unless both are set:

- `GREGALE_E2E_ONEPASSWORD_SOURCE`: `op://<vault>/<item>`, an item with at
  least one labelled field that has a value.
- `GREGALE_E2E_ONEPASSWORD_TOKEN`: a service account token (`ops_…`) with read
  access to that one vault.

Each uses one of the plan's secret syncs (Hobby has 2); Free has none.

### Real AI provider

`TestAIEvaluationRealProvider` runs a model comparison and a task canary
against Gemini instead of the suite's stand-in. It skips unless
`GREGALE_E2E_GEMINI_KEY_FILE` names a file holding a Gemini API key. A run
makes about ten short calls and costs well under a cent. The key is stored in
two integrations of the test account, which the journey deletes at the end.

### Payment journeys

`TestBillingCheckout` and `TestBillingSubscription` change a subscription,
so they never use the suite's main account, and they run only where
billing is live (the Polar sandbox before public billing); while a
target's billing is off they skip. Each uses a fixture account on that
target, named by a full-access API key:

- `GREGALE_E2E_BILLING_FREE_TOKEN`: a Free account. The checkout journey
  asks for Hobby and checks that the CLI hands off to the provider's
  hosted checkout and that nothing changes before payment. Set
  `GREGALE_E2E_BILLING_CHECKOUT_WAIT=15m` to pay it: the journey logs the
  checkout URL, a person pays with a test card (a 3DS card exercises the
  bank challenge), and the journey checks that the webhooks move the
  account to Hobby and invoice the order. The account is then paid, so the
  next checkout needs a fresh Free account.
- `GREGALE_E2E_BILLING_TOKEN`: an account with a paid subscription, such
  as the one a paid checkout run leaves. The subscription journey reads
  status, invoices and the card or portal; sets the spend cap and restores
  it; cancels the subscription and keeps it; and on Pro or Scale schedules
  a downgrade and undoes it. It charges nothing new and leaves the
  subscription renewing on its plan; a run that stops halfway keeps the
  subscription in its cleanup.

### Selling for money

`TestPaidAPISeller` sells an API on the suite's main account and moves test
money in a Stripe account you own:

- `GREGALE_E2E_STRIPE_TEST_KEY`: a Stripe test-mode key (`sk_test_` or
  `rk_test_`; a live key is refused). A restricted key needs write access to
  Customers, Checkout Sessions, PaymentMethods, Invoices, Refunds and the
  Customer portal, and read access to SetupIntents and PaymentIntents.
- `GREGALE_E2E_STRIPE_CHECKOUT_WAIT=15m`: wait for a person to save a test
  card on the hosted Checkout the journey logs. Without it the journey saves
  the card through Stripe's API and creates the consumer itself.

A Gregale account has one Stripe connection. The journey fails rather than
replace one that exists, and disconnects its own when it ends. Its Stripe
customer, invoice and refund stay in the test account.

## Known bugs, history and trends

- `known_failures.json` lists steps that fail on a known platform bug. Such a
  step reports **KNOWN** and does not fail the run; when it passes, the report
  says so, so the entry can be removed once the fix is confirmed. Add an entry
  only for a bug that is understood and tracked.
- Every run writes `summary.json` next to its report. The reporter compares
  the run with the newest earlier summary in the same parent directory:
  newly failing and now-passing steps, steps 50% (and 30 s) slower, metric
  changes (wake p50/p95, clock skew, deploy stage times), and steps that both
  passed and failed in the last five runs (flaky).

## Scheduled runs (this Mac, no CI)

```sh
scripts/e2e-journeys-schedule.sh install --hour 3   # LaunchAgent, checks hourly
scripts/e2e-journeys-schedule.sh status
scripts/e2e-journeys-schedule.sh uninstall
```

Each hourly check runs a smoke pass with the matching CLI when a new `v*`
release appears (production deploys every release) and otherwise one full
pass a day after `--hour`. Runs never overlap. Reports go to
`~/.local/state/gregale-e2e/runs/`, and a macOS notification names any run
with a failure not in `known_failures.json`.

## Safety

- Every app is named `e2ej-<run>-<name>`; `<run>` encodes the start minute.
  Each journey deletes its apps when it ends, pass or fail
  (`--keep` keeps a failed journey's apps for debugging).
- Before a run, apps from runs older than `--sweep-hours` (default 3) are
  deleted. Only slugs that parse as `e2ej-<run>-<name>` are touched, so
  hand-made apps on the same account are safe.
- API keys the account journey mints are labelled `e2ej-<run>-key`, scoped
  to `apps:read`, and revoked before the journey ends.
- Key plaintexts and the token are redacted from all test output.

## Writing a journey

A journey is a `Test…` function that starts with
`tg := needs(t, tierSmoke|tierFull, needsAccount)` and `t.Parallel()`.
Ordered steps use a story, so a broken step marks the rest
`blocked: step "x" failed` instead of failing them all:

```go
func TestMyFeature(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	slug, base := tg.deployProbe(t, "myfeature") // own app, v1, deleted at the end
	// or: slug, base := tg.sharedProbe(t)        // read-only use of the shared app
	s := newStory(t)
	s.step("change", func(t *testing.T) {        // later steps depend on it
		tg.ok(t, time.Minute, "app", slug, "--some-flag")   // fails on non-zero exit
	})
	s.check("observe", func(t *testing.T) {      // failure does not block later steps
		doc := object(t, tg.ok(t, time.Minute, "app", slug).stdout) // CLI JSON
		if str(doc, "nested.field") != "want" { t.Fatalf("…: %s", compact(doc)) }
		eventually(t, "app reflects it", 2*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(base + "/")
			return r.status == 200, r.String()
		})
	})
}
```

Add routes to `testdata/probe-node/server.js` when a journey needs the app
to prove something (that changes the source digest, so the next run builds
once). Redeploys outside the safe-release journey should pass
`--rollout immediate`. `go test ./tests/journeys` with no target runs only
the harness's own unit tests; `python3 -I tests/journeys/report_test.py`
tests the reporter.

The shared-installation journey also requires two distinct account checks on
the same commit and automatic PR previews in both accounts, without a manual
preview fallback. `GREGALE_E2E_GITHUB_FIRST_SESSION` optionally enables the
browser-only account disconnect step for the first disposable fixture account;
it then checks that a later push still deploys the second account, the first
keeps its running version, and both account identities remain unchanged. This
step removes that fixture account's connection and requires reconnecting it
before the next run. Supply only a dedicated staging session, never a live
customer's session. Without live fixtures, the journey skips; local HTTP and
PostgreSQL acceptance tests cover CSRF, verification, account-only disconnect,
unchanged credentials in the other account, and exclusive GitHub login.

The SDK project journey additionally needs `GREGALE_E2E_NODE_SDK` pointing to a
built Node SDK `dist/index.js` and an explicit `GREGALE_E2E_TOKEN`. Run
`--run TestSDKReviewedProject --tier full` against an installation that supports
managed PostgreSQL and cached-plan submission receipts. It creates two apps and
a database, resumes a hard-stopped apply in another process, checks a public API
read, and cleans up its resources. CLI-login-only runs skip this SDK journey.

`TestDataAPIAgentsAndSearch` needs the AI gateway for its embedding steps. On a
target where it is off, `GREGALE_E2E_DATA_API_NO_AI=1` skips the three steps that
need an AI integration (binding one, the search backfill and search by text)
and runs the rest: MCP data tools, query insights, the drain schedule,
scheduled jobs, row history and signed file links.

`TestDataAPISwitching` (full tier) starts a throwaway PostgreSQL on the runner
as the old host, so it needs the PostgreSQL server and client programs
(`initdb`, `pg_ctl`, `psql`, `pg_dump`, `pg_restore`) on `PATH`, or their
directory in `GREGALE_E2E_PG_BIN` (for example
`/opt/homebrew/opt/postgresql@16/bin`). It skips without them. The old host
listens on loopback only and its URL never leaves the runner.

## First-hour acceptance

The opt-in `TestFirstHourCLI` uses one new private app for response verification,
a source edit, interruption/resume, startup-failure recovery and checked cleanup.
Run it with `scripts/first-hour/acceptance.py`; it is not selected by ordinary
smoke/full runs. See [the acceptance and baseline guide](../../docs/first-hour-acceptance.md).

## Realtime load

The opt-in `TestRealtimeLoad` (ADR-20261123074615) holds
`GREGALE_E2E_REALTIME_LOAD` connections (`1` means 500; at most 500, under the edge's 512 open connections per client address) on
one endpoint of a new app, idles them for 90 seconds, then measures a
principal send to every connection of one principal and a channel publish to
connections the backend subscribed. Every connection must stay open, every
message must arrive, and the delivery p99 must stay within 2 seconds. Set
`GREGALE_E2E_REALTIME_LOAD_OUT` to a path to write the measurements as JSON:

```sh
GREGALE_E2E_REALTIME_LOAD=1 GREGALE_E2E_REALTIME_LOAD_OUT=/tmp/realtime-load.json \
  scripts/e2e-journeys.sh --tier full --run '^TestRealtimeLoad$'
```

## Data API load

The opt-in `TestDataAPILoad` (ADR-20261209125254) loads a new Data API with
a rate limit of 10 requests a second and a burst of 20. Four signed-in users
at 8 requests a second and anonymous readers at 8 a second run for two
minutes with no failures, and every accepted write must be stored. One user
at 30 a second for 30 seconds must get `429` with `Retry-After` and no more
than the bucket allows. 24 users calling a three-second function for 60
seconds must get `503 data_api_overloaded` with `Retry-After`, and reads must
be served again within 30 seconds. Then it imports 1,000,000 CSV rows and
checks the count and sum, and checks that `data-api usage` reports exactly
the requests sent. Last, 4, 8, 16 and 32 closed-loop readers run for ten
seconds each with engine batching on and then off, to record what one
instance serves. The probe app is the users' OIDC issuer. Run it on
production only with the owner's approval. Set `GREGALE_E2E_DATA_API_LOAD_OUT`
to a path to write the measurements as JSON:

```sh
GREGALE_E2E_DATA_API_LOAD=1 GREGALE_E2E_DATA_API_LOAD_OUT=/tmp/data-api-load.json \
  scripts/e2e-journeys.sh --tier full --run '^TestDataAPILoad$'
```

## Flags and analytics load

The opt-in `TestFlagsAnalyticsLoad` (ADR-20261210122852, the beta's
production load run) deploys the flags probe on a new project, lets it scale
to 20 instances and sends `/checkout` from 64 workers for three minutes,
changing the rollout halfway: no request may answer 5xx, and every instance
must serve the new configuration version within 90 seconds. It then sends
full `POST /v1/events` batches at the ingest key's rate for a minute and at
400 a second for 5 seconds (429 with `Retry-After`), and compares the event
series and export with the events the API accepted. `quota_drops` runs only
on an account with at most 150,000 events left in its month (a Hobby
account): it fills the quota and checks that a further batch is dropped,
counted and never exported. Production runs need the owner's approval first;
the runbook is `docs/ops/flags-analytics-load-runbook.md`.

```sh
GREGALE_E2E_FLAGS_LOAD=1 GREGALE_E2E_FLAGS_LOAD_OUT=/tmp/flags-load.json \
  scripts/e2e-journeys.sh --tier full --run '^TestFlagsAnalyticsLoad$'
```
