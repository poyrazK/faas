# ADR-20261223080000 · A run can continue a finished one

- **Status:** proposed
- **Date:** 2026-12-23
- **Extends:** ADR-20261027090010 (agent runs), ADR-20261027090016 amendment 5 (taint)

## Context

An agent run gets a fresh microVM that is destroyed when the run ends. Whatever
it did but did not deliver is lost: a run that times out at 90%, or a user who wants
one more change, pays for the whole run again. ADR-20261027090010 left sessions out
because they need persistent disks, reattach and longer caps.

## Decision

1. **Continuing is a new run**, not a longer one. `continue_from` names a finished
   run of the same agent and `prompt` says what to do next. The new run has its own
   VM, budget, timeline, timeout and place in the queue. At-most-once stays: nothing
   replays the earlier run.
2. **Files, not a VM.** `keep_workspace` on an agent version, off by default, has
   guest-init archive `/work`, the checkout as edited and the preset harness's
   session files once the harness has exited, however the run ended. A memory
   snapshot would carry stale connections and a CPU and Firecracker version, and
   would cost the run's whole RAM.
3. **The preset resumes its own conversation.** `presets.json` gains `continue`, the
   harness's resume command, and `session_paths`. Gregale still builds no agent
   loop. A seller's own command or image gets the files and
   `GREGALE_CONTINUED_FROM`. Session files alone are not a conversation (OpenCode
   creates its database before any session), so the preset resumes one only if the
   earlier run called a model or had itself resumed one. Otherwise the follow-up
   gets the prompt template again.
4. **The existing path carries it.** The archive is a new guest frame, relayed by
   vmmd and schedd as an output stream named `workspace`, spooled and
   checked by agentd, and stored as an input image. The follow-up gets it on the input
   drive in place of a checkout, so preset snapshots need no new drive and no gRPC
   message changes. Nothing outside a VM opens the archive.
5. **The follow-up inherits** version, tenant, checkout and GitHub target, so a
   request cannot move one tenant's files to another. It inherits taint too: the
   workspace may repeat what an outsider wrote. The repository is not fetched
   again, so a GitHub installation removed since does not stop the follow-up from
   starting; a GitHub delivery target still needs one.
6. **Kept for 7 days**, up to a count per plan, oldest expired first. agentd deletes
   the object and then its row. A workspace that a queued or running follow-up
   needs is not deleted. The row has no foreign key, so removing an account
   cannot leave an object nobody knows about. Turning the switch off stops
   saving and restoring, not deleting.
7. **The workspace replaces what the image ships** in `/work` and the checkout, so a
   file the earlier run deleted stays deleted. Files whose names are not UTF-8 are
   left out, as in a checkout.

| Limit (`pkg/api/limits.go`) | Free / Hobby / Pro / Scale |
|---|---|
| `AgentRunWorkspaceMaxBytes` | 0 / 64 / 128 / 128 MiB compressed |
| `AgentRunWorkspacesKept` | 0 / 10 / 50 / 200 |
| `AgentRunWorkspaceRetentionDays` | 7 |
| `AgentRunWorkspaceSaveSec` | 20 |
| `AgentRunWorkspaceRestoreSec` | 60 |

The size counts only what changed since the run's commit (ADR-20261224211500
amendment 3).

## Rollout

Deploy every agentd, schedd, vmmd and agent guest first, then set
`FAAS_AGENTD_RUN_WORKSPACES=1` (`faas_agentd_run_workspaces`), then turn on the `agent_run_workspaces` platform
flag. An older schedd or vmmd drops the request's `keep_workspace`, so nothing is kept;
an older guest refuses the request, which is why agentd has its own switch.

## Consequences

- The run finishes after its workspace is stored, which adds up to 20 s of
  archiving and 60 s of upload at the limits. vmmd allows that time, and 60 s for
  a restore, on top of the run's own.
- The archive crosses schedd on the control plane, at most 128 MiB a run.
- An agent node that ran a follow-up may hold the archive in its artifact cache
  after the store's copy is deleted, until the cache evicts it, as for checkouts.
- A harness update must keep `continue` and `session_paths` working.
  `TestMetalAgentRunWorkspace` runs all three pinned versions in two VMs each,
  against a stand-in model server; `TestMetalAgentRunContinues` covers the path
  from the API to the VM and back. Both passed on 2026-12-24 with production's
  Firecracker and guest kernel versions.
- Runs with an agent context keep no workspace: their working directory is an
  overlay over the context's drives.

## Amendment 1 (2026-12-31): files of a run that did not succeed

A continued run returns only the files in `output/` that it writes or changes
(ADR-20261224213000 amendment 3). After a run that failed or timed out this lost
files: a finished report was not delivered with the failed run, and the next run,
which rightly left it alone, did not return it either.

- When the earlier run did not succeed, the new one also returns the files it leaves
  as they were. They come after its own and only as far as the limits allow, so they
  never fail it. The same holds for a rewind of such a run.
- A run that was stopped may have left half a file. The prompt of a preset's agent says
  that those files are returned, and to finish or delete them. An agent with its own
  command is not told.
- The run's log names the files that did not fit.
- A file that an even earlier run had delivered can be delivered again.
- Not for a conversation's turn: its workspace holds the files of every turn.
- agentd tells the guest in the environment (`GREGALE_RETURN_KEPT_OUTPUTS=1`), because
  an older guest refuses a request field it does not know. It ignores this, and returns
  what it did before.

## Rejected

- **Keeping the VM paused for a while.** It holds RAM or a snapshot per run for
  every run, most of which are never continued.
- **Always on.** The archive can hold whatever the agent wrote, secrets included,
  so the seller decides.
- **Automatic retry of failed runs from the workspace.** It needs rules for what
  is safe to repeat; it can be built on this.
