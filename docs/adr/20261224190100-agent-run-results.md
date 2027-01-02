# Agent runs: checked results, GitHub results and clear budget stops

Date: 2026-12-24
Status: Proposed (owner asked for it 2026-12-24)
Amends: ADR-20261027090010 (agent runs), ADR-20261223120000 (agents as code)

## Context

A run hands over `result.json` and files. Three things were missing for a
customer who builds on that:

- Nothing checks the result. A workflow step or a delivery finds out later that
  a field is missing, and the model's work is lost.
- The only GitHub result is one comment. A review belongs on the lines it is
  about, a gate needs a check, and a fix needs a pull request.
- A run that reaches its spend cap ends as a failed harness, a timeout or a
  missing result. Nothing says that money was the reason.

## Decision

### 1. A result schema, and one turn to repair

A version may have `result_schema`, a JSON Schema of at most
`AgentResultSchemaMaxBytes`, compiled by the same code as workflow steps.

- The run gets it as `/input/result_schema.json`, and a preset's prompt says so.
- agentd checks every succeeded run's result. A mismatch ends the run `failed`
  with `result_schema_mismatch` and the reason. This needs no switch.
- With the request field `repair`, guest-init checks it first. If it does not
  match and at least `AgentResultRepairMinSec` is left, the harness gets one
  more turn in the same conversation with the reason. It uses the preset's
  `continue` command and the run's own time, spend cap and machine.
- The time left is counted from the version's own timeout. Time added while a
  person decided an approval does not count, because the guest does not know it.
- There is one repair turn, never more. A seller's own command gets none:
  Gregale does not know how to resume it.

### 2. GitHub results

Three delivery types, each reading one object of `result.json`:

| Type | Field | Writes |
|---|---|---|
| `github_review` | `review` | A review of the pull request with inline comments |
| `github_check` | `check` | A check on the run's commit: `success`, `failure` or `neutral` |
| `github_pull_request` | `pull_request` | A pull request with the run's changes |

- **A review never approves or requests changes.** Comments on lines that are
  not in the diff move to the review's text. When GitHub refuses the placement,
  all of them do.
- **A check is one per agent and commit.** A later run updates it.
- **Changes come from the guest.** The checkout has no Git history, so
  guest-init records each unpacked file's digest and compares afterwards
  (request field `changes`). It leaves out new files that `.gitignore` names. A
  kept workspace carries the record to the run that continues it.
- **githubd writes the branch.** Every pull request gets a new branch,
  `gregale/agent/<agent>-<run id>`. githubd never moves a branch that exists. It
  targets the run's pull request branch, or the default branch without one.
- **Refused:** changes to `.github/workflows`, a pull request from a fork, a
  closed one, and one that an agent opened. The last stops an agent that is
  started by pull requests from starting itself for ever.
- Every write first looks for what an earlier attempt wrote, as comments do.
- Files that are not text are uploaded one write each, so a pull request holds
  at most `AgentGitHubBinaryFilesMax` (60) of them. GitHub allows about 80 such
  writes a minute.
- A file or link that takes the place of a directory, or the other way round, is
  written after the deletions, in a second tree.
- Limits are in `pkg/api/limits.go` (`AgentGitHub*`, `AgentRepositoryChanges*`).
  Changes over the limit fail the delivery; they are never cut.

**A pushed branch runs the repository's CI with its secrets**, before anyone
reviews it. That is why this type is something a version declares, and why
workflow files are refused. Other files that CI runs, such as build scripts,
can still be changed. A repository that starts agents from untrusted text
should require approval for its CI or not use this type.

### 3. Budget stops

outboundd records when it refuses a run's model call for the cap, and clears it
when a later call fits. If the last call was refused and the run failed or timed
out, its outcome is `budget_exhausted`, with the cap and the spend. The state
does not change, and an outcome the platform caused is kept.

`ai_budget_millicents` on a new run replaces the version's cap for that run.
With `continue_from`, a run that kept its workspace goes on from where the money
ran out.

For an agent sold to customers (ADR-20261222164500), only the seller can set it.
It does not change what the run may charge: that maximum still comes from the
version's cap, so a customer never pays more than the offer showed.

### Amendment 1 (2027-01-01): any failed model call

Only a run's own cap, its mission and its loop limit were named. After any other
refusal or provider error the harness exited with an error and the run ended
without an outcome. A fan-out called that "unknown", told the next try nothing
and started it into the same refusal. The fan-out benchmark met this with an
app's daily token limit.

- outboundd keeps why a run's latest metered model call failed, beside its spend,
  and clears it when another one is admitted or answered, or the run starts again
  on another machine. A free call, such as counting tokens, changes nothing. Cap,
  mission and loop keep their own explanations and win over this one, unless the
  failed call began after the cap's or the mission's refusal.
- A call that fails because the run ended or stopped waiting is not recorded.
- Two codes, with a message. `model_refused`: another run now would meet the same:
  401, 402, 403, 404, an account without credit (also when the provider answers
  that with a 400 or a 429), a disabled integration or gateway, or a refusal of
  the gateway that it tells SDKs not to retry. `model_call_failed`: it may have
  passed, or depends on what the agent sent (400, 413, 429, 5xx, blocked content)
  or on a limit of the run's own trace.
- The message is the gateway's own title and code, or the provider's HTTP status
  and the name of its error. A provider's text is left out, since it may repeat
  the prompt.
- An `escalate` fan-out starts no further try once `model_refused` ended a try of
  every preset still to come. Another preset may call another provider.
- A run that only exited with an error names its exit code to the next try.
- Both codes judge the agent, as before: a version can name a wrong model, and a
  rollout should then go back. Prompt fixes ignore `model_refused`, and do not
  judge a replay that ends with it.
- An error inside a streamed answer that began with 200 is not seen.

Release apid before agentd and outboundd: an older apid takes an outcome it does
not know for Gregale's fault and does not charge the run.

## Limits of this change

- A run that fails writes no check. A required check then stays missing, which
  blocks the merge, rather than reporting a result the agent did not give.
- A run that continues one from before this change has no record to compare
  with, so its pull request fails with `changes_unavailable`.
- Runs with an agent context cannot open pull requests.

## Order of release

1. Migration, then githubd, then apid and agentd. An agentd ahead of githubd
   retries on `Unimplemented`.
2. Guests and hosts refuse unknown request fields. Set
   `FAAS_AGENTD_RUN_RESULTS=1` (ansible `faas_agentd_run_results`, off) only
   after every agent node runs this release. Until then results are checked
   without a repair turn, and pull requests fail with `changes_unavailable`.
3. The GitHub App needs **Pull requests: write** for reviews and **Contents:
   write** as well for pull requests. Each installation's owner must accept a
   new permission. Until then the delivery fails and names the permission.
