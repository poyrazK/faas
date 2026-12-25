# Sandbox beta: letting an account in and out

This runbook opens the sandbox beta, and adds one account to it or takes one
out. Sandbox sessions, their SDK download and the agent API all belong to the
`agents` product capability (ADR-20261027090013, ADR-20261023115741). An
account the `agents` flag is off for sees no sandbox route: they answer 404.
Sandbox pipelines are saved as stored workflows, so they also need the
`stored_workflows` flag.

In the open beta (ADR-20261222150000) `agents` is on by default for every
plan, and `stored_workflows` is on for Hobby, Pro and Scale. A Free account
has no sandbox jobs, so it has no pipelines either. After the opening, the
script matters for an account a rule keeps out and for taking an account out.

## Opening the beta

Run this once, after the release that carries #9229 and #9234 is live and the
sandbox journeys pass on it (`scripts/e2e-journeys.sh --tier full --run
'TestSandboxes'`). Both changes need an operator login with a recent step-up
(`gregalectl auth step-up`).

1. Turn `agents` on by default:

   ```sh
   gregalectl flags default --key agents --value true --reason "sandbox open beta" --yes
   ```

   This releases the whole capability on every plan: sandbox sessions, hosted
   agent runs, agent triggers and desktop runs. The sub-feature flags
   (`agent_contexts`, `sandbox_checkpoints`, `sandbox_named_volumes`,
   `sandbox_tools`) keep their own state, so do not use `--capability agents`.

2. Release `stored_workflows` to the paid plans. Read the current definition
   with `gregalectl flags show --key stored_workflows`, add a plan rule after
   its rules and write it back:

   ```sh
   gregalectl flags set --key stored_workflows --reason "sandbox open beta" --yes --file - <<'JSON'
   {"enabled": true, "default": false, "rules": [
     {"id": "accounts", "accounts": ["<uuids the flag already lists>"], "value": true},
     {"id": "paid-plans", "plans": ["hobby", "pro", "scale"], "value": true}
   ]}
   JSON
   ```

   This releases every stored workflow to those plans, not only pipelines.

3. Check with a Free account that no account rule names:
   `gregale sandbox session create --json` opens a session, and
   `gregale feature list` shows the capability as a beta. On a Hobby account,
   `gregale workflow stored list --app <app>` answers instead of 404.

To close the beta to Free again without touching the paid plans, add a rule
`{"id": "free-off", "plans": ["free"], "value": false}` to `agents` ahead of
its other rules. `gregalectl flags default --key agents --value false` closes
it for every account no rule names. Neither ends running sessions; see
"Taking an account out".

`scripts/sandbox-beta-account.sh` runs each step below through `gregalectl`,
so apid's MFA step-up, operator allowlist and audit apply as for any flag
change. Run it where you run `gregalectl` with operator credentials.

## Before you start

- **Release.** The sandbox SDK download (`gregale sandbox sdk download`) needs
  a release built after #8952. On an older release the download answers
  `sandbox_unsupported`; send the package files by hand instead
  (`make sandbox-sdk-pack`).
- **Account.** Find its UUID from the person's email:
  `gregalectl accounts find <email>`.
- **Plan.** Any. A Free account holds one plain ephemeral session
  (ADR-20261222150000); the paid features answer 403 `agent_limit` on it.
  Changing the plan is the customer's choice; do not change it for them.

## Letting an account in

```sh
scripts/sandbox-beta-account.sh check  --account-id <uuid>
scripts/sandbox-beta-account.sh enable --account-id <uuid> --yes
```

`check` prints the plan, the account status and the flag decisions.
`enable` refuses a non-active account, runs
`gregalectl flags allow` for `agents` and `stored_workflows`, and fails unless
both decisions then read on. For an account let in before `enable` set both
flags, run it again. `--reason` overrides the audit reason (default `sandbox beta`).

Then send the account:

1. The beta guide: <https://gregale.dev/docs/sandbox-beta>.
2. How to get the packages: `gregale sandbox sdk download --kind npm` or
   `--kind python`.
3. How to make a key: `gregale key create sandbox --scopes sandboxes:write`.

The `agents` flag also releases the agent API (`/v1/agents`, `/v1/agent-runs`),
and `stored_workflows` releases every stored workflow, not only pipelines.
Checkpoints and named volumes are separate flags (`sandbox_checkpoints`,
`sandbox_named_volumes`) and stay off in the beta; `check` shows them.

## Checking it worked

As the account, or with a key the account made:

```sh
gregale sandbox session create --json     # a session opens
gregale sandbox sdk list                   # the version and files
```

A 404 on either means the flag is not on for the account (or for the
organization it acts under): `gregalectl flags inspect --key agents
--account-id <uuid> --org-id <org-uuid>` names the rule that decided. If only
`gregale workflow stored` commands answer 404, inspect `stored_workflows`.

## Taking an account out

```sh
scripts/sandbox-beta-account.sh disable --account-id <uuid> --yes
```

`disable` runs `gregalectl flags revoke` for `agents` and `stored_workflows`,
which removes the account from their explicit allow and deny lists, and fails
if another rule (an organization, plan or rollout rule) still releases either
flag to it. If the account had stored workflows before the beta, allow that
flag again afterwards.

Revoking `stored_workflows` hides its routes only. A workflow with a schedule
or an event trigger is not paused by it, so ask the account to run
`gregale workflow stored pause` on those first.

Revoking `agents` hides the sandbox routes. It does not end sessions:

- Ephemeral sessions end on their own, within their idle expiry (600 s
  without a call) or their plan lifetime.
- Persistent sessions stay paused until their lifetime ends, and a paused
  session keeps its stored bytes, which count toward the account's sandbox
  storage.

Suspending an account, placing an abuse hold on it or deleting it does end
them, within about 30 seconds (ADR-20261224160500): queued and ephemeral
sessions close with `account_suspended`, `account_abuse_hold` or
`account_deleted`, and persistent ones pause and keep their stored bytes. The
pause ends the calls still running in them.

So before `disable`, ask the account to close what it keeps:
`gregale sandbox session list --paused`, then
`gregale sandbox session delete <id>` for each. If the account is gone or
does not answer, close every session it has, paused ones included:

```sh
gregalectl accounts close-sandboxes --account-id <uuid> --note "<why>" --yes
```

It needs an operator login with MFA and a recent step-up, like the other
`gregalectl accounts` changes. Queued sessions close at once; agentd ends
running ones and the lease sweep ends paused ones soon after. Each ends with
the outcome `operator_closed` and the message "a Gregale operator closed this sandbox";
the note goes only to the audit log (`sandbox.closed` events). The command
does not delete the account's checkpoints or named volumes.

## Rolling back

`enable` and `disable` change one rule on each of the two flags. For each,
`gregalectl flags history --key <flag>` lists the versions, and `gregalectl
flags rollback --key <flag> --version <n>` returns the flag to one.
