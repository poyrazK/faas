# ADR-20261218004500 · AI agent regression checks

Status · dark development, 18 December 2026

## Scope

`ai_gateway_agent_rehearsals` and its fallback are false. The private helper
requires a separate local `GREGALE_AI_AGENT_REHEARSALS=true` opt-in. Running the
offline checks needs no gateway, account, credentials or live tools.
The API extension requires existing [task canaries](20261217234800-ai-task-rollouts.md)
and their account and scope checks. No other gateway extension is required.
No schema migration, hosted runner, CI workflow or automatic promotion is added.

## Synthetic check

From the backend root, build a trusted copy of `cmd/ai-agent-check` on
your PATH. Run the following commands only for the local test process.

```sh
bin=$(mktemp -d)
go build -o "$bin/ai-agent-check" ./cmd/ai-agent-check
export PATH="$bin:$PATH"
cd examples/ai-agent-check
GREGALE_AI_AGENT_REHEARSALS=true ai-agent-check check fixture.json traces.json
GREGALE_AI_AGENT_REHEARSALS=true ai-agent-check check fixture.json duplicate.json
```

The first example acknowledges a timed-out write by retrying with the
same idempotency key. It also checks escalation for a missing order.
The second exits nonzero at step three with `duplicate_write`. No refund
is sent. The version 1 fixture specifies one read and one write per case,
exact string arguments, a step limit, a timeout after the first write,
and a terminal outcome of `resolved` or `escalated`. A missing trace or
unmodeled tool is inconclusive and exits nonzero. A wrong amount, write
before lookup, unsupported retry or unconfirmed success fails. Outputs
contain case identifiers, simulated write counts, step numbers and reason
codes. Use synthetic inputs and approved, non-sensitive identifiers.

For CI, keep the manifest, fixture and observer in the project's reviewed
test directory. Have each revision produce its own `traces.json` from a
trusted deterministic adapter or use the example's recorded traces.
Run [Gregale scenario rehearsal](../scenario-tests-rehearse.md) with both
commits available locally and the trusted helper on PATH.

```sh
GREGALE_AI_AGENT_REHEARSALS=true gregale test rehearse --base main --candidate HEAD \
  --manifest gregale-test.yaml --scenario agent-refunds --engine simulated \
  --report rehearsal.json
```

The helper writes `agent.check` to the runner's behavior output. The
runner fingerprints the fixture, observer, schema and recipe and runs both
revisions. Both must pass. The observer sees application-reported traces.
The ledger is simulated. The check cannot verify unreported side effects
or establish how a live model would act. Local scenario commands run with
host permissions. Only run trusted revisions in a clean environment.
Keep the signing seed outside the checkout and execution environment.

## Binding evidence

1. In a controlled test environment, pin an Ed25519 public key and approved
   rehearsal identities per app on apid. `FAAS_AI_AGENT_CHECK_POLICIES` is
   a JSON object keyed by app UUID. Each value contains `public_key`
   (standard base64 of the 32-byte public key), `recipe_sha256` from the
   approved report and `fixture_sha256` and `contract_sha256` from its
   `candidate_runs[0].behavior`. Review the trusted files before approval.
   The fixture value fingerprints the complete fixture set. Never accept
   policy values supplied in a launch request. Missing policy blocks checked launches.
2. With the platform switch enabled for the pilot account, use **Get revisions
   for CI** in the canary form or POST the launch config without evidence to
   `/v1/apps/{slug}/ai-rollouts/agent-pins` with MFA and read scope. Save the
   result as `pins.json`. A successful build linked to the live deployment
   and its full source commit are required.
3. In a separate trusted signing job, accept an authenticated rehearsal
   artifact from that workflow only. Run
   `GREGALE_AI_AGENT_REHEARSALS=true ai-agent-check sign rehearsal.json pins.json seed-file`.
   The file contains a standard base64 Ed25519 seed. Protect it using the
   CI secret store. The signer checks the candidate commit, simulated
   trials, comparison, cleanup, age and passing observation. Trust in the
   CI job covers artifact origin and the association with the supplied
   pins. The offline simulator never executes the pinned provider routes.
4. Paste the receipt into the canary form. The private launch API requires
   `agent_receipt` when enabled and rejects legacy operator-attested `ci`.
   MFA, deploy-write and explicit exposure approval remain required.
   Launch checks the signature, app, task, success rule, approved digests,
   full commit, build, deployment, prompt version and both route revisions.
   The rehearsal must be at most 24 hours old. Only the run ID is returned.
   The private rollout JSON retains the receipt under existing retention.
5. Review and manual promotion recheck signed evidence for these canaries.
   Evidence expires 16 days after rehearsal to cover enrollment and the
   outcome deadline. A changed trust policy or stale evidence blocks
   promotion. Disabling the flag hides discovery, pins and run IDs, and
   blocks promotion of checked studies. Stop remains available. Disablement
   restores the standard task canary launch checks. Existing traffic
   assignments keep their original routes. Stop any active pilot before retiring the switch.
