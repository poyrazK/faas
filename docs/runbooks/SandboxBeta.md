# Sandbox beta: letting an account in and out

This runbook adds one account to the sandbox beta, or takes it out. Since the
open beta (ADR-20261222150000) the `agents` flag is on by default, so the
script matters for an account a rule keeps out, for the `stored_workflows`
flag, and for taking an account out.
Sandbox sessions, their SDK download and the agent API all belong to the
`agents` product capability (ADR-20261027090013, ADR-20261023115741). The
capability is not released by default, so an account the flag is off for
sees no sandbox route: they answer 404. Sandbox pipelines are saved as stored
workflows, so the beta also needs the `stored_workflows` flag.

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

1. The beta guide, `docs/sandbox-beta.md`. It is a private page
   (`unpublished` in `docs/customer-pages.json`), so send its text; there is
   no public URL.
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
