# ADR-20261224211500 · A run can be rewound to any of its model calls

- **Status:** proposed; built, off
- **Date:** 2026-12-24
- **Extends:** ADR-20261223080000 (a run can continue a finished one),
  ADR-20261222121500 (timeline)

## Context

`continue_from` starts a new run from what a finished run left at its end. A
run that took a wrong turn at step 5 of 40 can only be continued from step 40,
wrong turn included, or be started and paid for again from nothing. People want
to go back to step 5, say something else, and go on from there.

Restoring is already built: a new VM takes files and a harness session from an
archive, and the preset resumes its own conversation with a new prompt. What is
missing is the state at each step; today it is saved once, after the harness
has exited.

## Decision

1. **A step is a model call.** Before a model call leaves the VM, the tools
   whose results it carries have finished, and the harness has written those
   results to its session. A rewind to step N restores the files and the
   conversation from just before call N was answered. That answer and
   everything after it is gone, and the new prompt is the next message.
   Only calls of the main conversation can be gone back to (amendment 1).
2. **Rewinding is continuing from a step.** `continue_from` takes an optional
   `from_step`. It is a new run with its own VM, budget and timeline, under
   every rule of ADR-20261223080000 (version, tenant, checkout, GitHub target
   and taint are inherited; the earlier run must have ended). The earlier run
   does not change, so one step can be tried with several prompts.
3. **guest-init takes the checkpoint.** It already relays the harness's model
   traffic from loopback. For a version with checkpoints on it reads the
   requests on that path, and for each model call it holds the request, freezes
   the harness's cgroup, copies what changed, thaws and forwards. Nothing waits
   for the host, and no harness needs a hook. The copy goes to a directory only
   root can read.
4. **Only changes are copied.** guest-init keeps each file's inode, size, mode,
   mtime and ctime. Checkpoint 0 is the whole workspace, made before the harness
   starts; each later one is the files that differ and the names that are gone.
   All are workspace archives. Going back to step N restores the archives of 0 to
   N, one after another on the input drive, so together they must fit it
   (256 MiB). A guest that does not know several archives refuses the request.
5. **Upload happens in the background**, over the run's connection as a new
   frame, and through vmmd, schedd and agentd to the artifact store as the
   workspace does. A checkpoint counts once it is stored; a run whose node dies
   keeps those that were. Hosts still open no archive.
6. **The timeline names the steps.** guest-init sends the step number in a
   header that outboundd removes, and records as `step` in the `model_call`
   event. The run lists the steps that can be rewound to. The number comes from the guest, so
   it only labels: `from_step` is looked up among the run's own checkpoints.
7. **Every step is kept, up to a size cap** (owner, 2026-12-25: 64 MiB on Hobby,
   128 MiB on Pro and Scale). At the cap a run
   goes on without further checkpoints, and says so. The workspace saved at the
   end is separate, so continuing from the end still works. A run's checkpoints
   expire together, 7 days after its first, and an account keeps those of its
   newest `AgentRunWorkspacesKept` runs (10 / 50 / 200).
8. **Off by default**: `checkpoints: true` on a version, which needs
   `keep_workspace` and a preset harness with its own command. A platform flag
   and an agentd switch gate it, in ADR-20261223080000's rollout order.
9. **What a rewind cannot undo is shown first.** Tool calls, messages, pushes
   and database writes made after the step have happened. The CLI lists the
   earlier run's `tool_finished` events after the step and asks before it
   starts; the API returns their count on the new run.

| Limit (proposed, `pkg/api/limits.go`) | Free / Hobby / Pro / Scale |
|---|---|
| `AgentRunCheckpointsMaxBytes`, compressed, per run | 0 / 64 / 128 / 128 MiB |
| `AgentRunCheckpointsMax`, per run | 500 |
| `AgentRunCheckpointFreezeMaxMillis` | 2,000; past it the run takes no more checkpoints |

## Storage (build order step 2)

- **agentd stores each checkpoint as it arrives**, in the background and in order,
  under `agents/checkpoints/<account>/<run>/<step>.tar.gz`. No VM can be given that
  key. The row in `agent_run_checkpoints` is written first, so an upload cut
  short is still deleted. The first checkpoint that cannot be stored ends them:
  a later one would lack its changes. Neither that nor a slow upload changes the
  run's outcome; the run waits up to a minute for the last ones before it finishes,
  and `agent_run_workspaces.checkpoints_stopped` says why they ended.
- **A step can be gone back to** only when every checkpoint up to it is stored
  and unexpired. Admission checks that, and `from_step` on the continuation keeps
  them until the new run has ended.
- **The input image is made on first use.** agentd checks each archive against
  its digest, writes them one after another as
  `agents/inputs/rewinds/<account>/<run>/<step>.img`, and records it on the step.
  The next run that goes back there reuses it, and it is deleted with the step.
  schedd and vmmd accept such a key only for a request with `layers`.
- **A step has a conversation** from the second model call on, or when the run
  itself resumed one. Going back to an earlier step starts the harness afresh with
  the new prompt.
- **Switch.** `FAAS_AGENTD_RUN_CHECKPOINTS=1`, with `FAAS_AGENTD_RUN_WORKSPACES=1`,
  after every node's schedd, vmmd and guest-init know the request field.
- **Worst case per account**, if every run fills its cap: 0.7 GB on Hobby, 6.7 GB
  on Pro, 27 GB on Scale, for at most 7 days, plus an image for each step gone back to.
- **A conversation's turns take no checkpoints** (ADR-20261224213000), whatever
  their version says: deleting a conversation must delete all that its turns
  kept. The turn that fixes a refused result (ADR-20261224190100) is part of its
  run, so its model calls are steps like the others.
- **A lost run that starts again** (ADR-20261224110000) offers the steps of its last
  attempt only. The restart expires the lost attempt's, and each attempt has rows and
  objects of its own, so an upload the lost one still finishes changes nothing.
- **A run handed to another agentd** (ADR-20261225190100) goes on taking checkpoints. The one
  that stops first stores what arrived, for up to 5 s. If one was half sent or is not
  stored by then, the run takes no more.

## Checked on metal

`TestMetalAgentRunRewind` (2026-12-24, production's Firecracker 1.17.0 and guest
kernel 6.18.69, on nested virtualization, a shared and loaded host) has each
pinned harness write eight files, one per model call, through guest-init's relay
to a stand-in model server on the host. New VMs then go back to each of seven
steps with a new prompt.

- **All 21 rewinds pass** for Codex, OpenCode and Claude Code: exactly the files and
  tool results of that step, plus the new prompt, and nothing from later steps.
- **20,000 files, 10 changed per step:** a model call takes about 70 to 90 ms longer
  (median of two runs), 127 ms at worst. The first call after the files were
  written took 0.7 to 1.0 s longer.
- **Claude Code writes its session only after it has sent the next call.**
  Without a wait, four of its seven steps held a step's files but not its result.
  `session_result_key` in `presets.json` names the JSON key of a finished tool
  call; guest-init holds the call until the session has every ID the call has, for
  up to `AgentRunCheckpointSessionMaxMillis` (1 s). Past that the call gets no
  checkpoint, and its changes are in the next one.

`TestMetalAgentRunRewindsThroughStorage` (2026-12-24, same host) takes the whole
path: agentd, schedd, vmmd and storage, with a stand-in for Claude Code that makes
four model calls. Going back to steps 2 and 3, to step 3 again, and to a step of a
rewound run each gave exactly that step's files and session, about 3 to 4 s after
the run was asked for.

Since 2026-12-25 it goes through the public API, and also checks the listed steps, the
step numbers in the timeline and `tool_calls_after_step`. It found that a call made
just as the last one ended got no checkpoint; such a call now waits up to 100 ms.

Not covered: a real model. Parallel model calls are in amendment 1.

## Consequences

- Each step waits for a scan of the workspace and a copy of what changed: about
  0.1 s with 20,000 files.
- A step that writes very many files, such as a large dependency install, can
  pass the 2 s freeze limit. The run then goes on without further checkpoints;
  steps before it can still be rewound to.
- The copies take disk space inside the VM until they are stored.
- Files a background process is writing at the moment of the call are copied as
  they are then, and the process itself is not restored. Codex's `exec` tool
  hands control back after 30 s with its command still running, so this
  happens in ordinary runs.
- What a workspace leaves out stays left out: system packages, caches, other
  processes, files outside `/work`, the checkout and the session directories.
- A harness update must also keep its session files usable in mid-run.
  `TestMetalAgentRunRewind` checks that for each pinned version.
- An earlier step may predate the untrusted content a run read, but its rewind
  starts tainted anyway. Working out when a step was still clean is left for
  later.

## Build order

1. **Built, off.** guest-init: relay that reads requests, freezer cgroup, change
   scan, archive format, restore. Metal test through the real request path.
2. **Built, off.** Frames through vmmd, schedd and agentd; storage, limits,
   pruning, and starting a run from a step (`Admission.FromStep`).
3. **Built, off.** `checkpoints` and `from_step` in the API, the platform flag
   `agent_run_checkpoints`, `step` in the timeline, CLI and docs.

## API and CLI (build order step 3)

- **Reading a run** gives `checkpoints`: the steps it can be taken back to, when they
  expire, and why it stopped taking more. Only steps whose whole chain is stored
  are listed, so each of them is accepted.
- **The new run** has `continued_from_step` and `tool_calls_after_step`. The count is
  read from the earlier run's timeline: `tool_finished` events since the step (amendment
  1). It is left out, not zero, when that timeline has no such call or dropped events.
- **`X-Gregale-Agent-Run-Step`** carries the number from guest-init. It replaces one the
  harness sets, and outboundd removes it on every relay connection.
- **CLI:** `gregale agent run steps` and `gregale agent run rewind`. The second asks only
  when there are tool calls to show or the timeline cannot tell; `--yes` skips it.
- **Refused:** `checkpoints` without `keep_workspace` or with an own command, and either
  field while the flag is off. `checkpoints` in gregale.yaml follows the same rules, and
  `gregale agent pull` writes it. Dev, test and replay runs drop it with `keep_workspace`.
- **Rollout:** outboundd first, then the order of ADR-20261223080000, then the flag. An
  older outboundd passes the header on to the provider.
  An older guest refuses a request with a field it does not know, and the run fails: a
  release that adds one, as amendment 1 adds `conversation_headers`, goes out with
  `FAAS_AGENTD_RUN_CHECKPOINTS` off until every node has its guest.

## Open questions

- Changing an earlier prompt instead of adding a message means editing each
  harness's session format. Not planned.

## Amendment 1 (2026-12-27): runs with subagents

Subagents call the model in parallel. Until now a call made while another was open got
no checkpoint, and so a run with subagents had few steps or none; and a call that
happened to be alone got one even if it was a subagent's.

**What the harnesses do.** The three pinned versions worked with two subagents at once,
against a stand-in model. The files and `session_paths` were copied at each of the 56
model calls, and the harness resumed from each copy:

- All 56 resumed the **main** conversation, never a subagent's. Claude Code keeps
  subagent sessions in a directory of their own, and Codex and OpenCode record a
  session's parent.
- A subagent call without a result is shown to the main agent as interrupted (Claude
  Code, OpenCode) or its wait as aborted (Codex). Claude Code also names its unfinished
  background subagents. OpenCode's and Claude Code's subagents do not go on by themselves.
- A **second harness that the agent starts itself**, such as `opencode run` in a shell,
  has an equal session. A copy made during its calls resumed that one instead. Copies
  made at the main conversation's own calls resumed the right one.

**Decision.** Only calls of the main conversation get a checkpoint, however many others
are open.

- `conversation_headers` in `presets.json` names the request headers that say which
  conversation a call belongs to. The run's first model call names the main one.
  A harness that stops sending them has every call treated as the main one's.
- Every model call is still numbered, so the timeline and `from_step` agree. A
  subagent's calls are missing from `checkpoints.steps`, like any without a checkpoint,
  and take none of the run's 500 or of its size.
- The whole harness is frozen for the copy, subagents too, so their files are as they
  were at one moment.
- `AgentRunCheckpointOverlapMaxMillis` is gone, and so is the wait it bounded.
- **Tool calls after a step** are those that finished since its checkpoint began, so also
  those of a subagent while the main call was held or open. A `model_call` event is
  written when the call ends; its `step_ms` says how long before that the checkpoint
  began. guest-init sends the time it held the call in `X-Gregale-Agent-Run-Step`
  (`5;120`), and outboundd adds its own, so no two clocks are compared. The time to send
  the call to the host and to write the event, some milliseconds, is not counted. When
  the step's own event or its time is missing, the count is left out and the CLI says
  that the timeline is incomplete.

`TestMetalAgentRunRewind` now also goes back to every step of a run with two subagents,
for each preset: all 21 pass (2026-12-27, the same host), with the files the subagents
had written by then. Without subagents nothing changed: 83 ms for each call on 20,000
files, median.

## Amendment 2 (2026-12-31): first runs on real repositories

Measured on production (rc.425, Claude Code):

- A checkpoint holds a model call for about 0.1 s in a mid-size repository (16 MB
  compressed, 35 steps), and up to 0.28 s with 102,000 files in the workspace. Later steps
  take 50-120 KB each.
- **The start was stored twice.** A file changed within 20 ms of a scan counts as changed
  at the next one too, and the checkout is written right before the first scan. guest-init
  now waits those 20 ms first.
- A repository of 83,797 files, 125 MiB compressed, passes the cap at checkpoint 0: such a
  run has no steps, and keeps no workspace to continue from either (amendment 3).

## Amendment 3 (2026-12-31): only what changed since the commit

**A run that starts from a commit saves only what changed since**, in checkpoint 0 and
in the workspace it leaves. The size of the repository no longer counts toward
`AgentRunCheckpointsMaxBytes` and `AgentRunWorkspaceMaxBytes`, only the run's changes do.

- **guest-init** scans the checkout right after unpacking it. Checkpoint 0 and the final
  workspace are what differs from that scan, with files the run deleted recorded as
  removed. Unpacked files get the times in the commit's archive, so a restore gives them
  the same ones and build tools do not see every source file as new. A directory the run did
  not change gets the time of the restore.
- **The commit's archive is already stored**, as the input image the run got
  (`agents/inputs/images/<account>/<sha256>.img`). agentd writes it in front of the
  changes when it makes the next run's input image, and `checkout_bytes` in the request
  says how long it is. The next guest unpacks it, scans it, then applies the changes. So a
  rewound or continued run saves only its changes too, for as long a chain as wanted.
- **Archive and changes share the input drive's 256 MiB.** agentd lowers both caps when a
  commit leaves less room than that: a 200 MiB commit leaves 56 MiB for changes.
- **When the image is made.** A step's when a run first goes back there, as before. A
  workspace's when a run first continues it: `agents/checkpoints/<account>/<run>/workspace.tar.gz` holds
  the changes, `image_*` in its row names the image. Copying a whole commit at the end of
  every run would hold up its result, and lose the workspace when the store is slow. So a run
  that continues one, and each turn of a conversation, waits for that copy instead.
- **Nothing deletes a commit's archive.** Uploaded files with the same bytes share its image,
  so agentd marks a commit's image (`agents/inputs/commits/<account>/<sha256>`) and the
  sweep of uploads leaves marked images alone. A retention sweep for commits, when it comes,
  must spare those named by `agent_run_checkpoints.checkout_sha256` and by
  `agent_run_workspaces.checkout_sha256`. Without the archive the new run fails with
  `workspace_unavailable` before it boots.
- **A replica that stops** while it stores a finished run's workspace gives the workspace up
  and still records the run's end, within 15 seconds.
- **Runs on uploaded files** (a dev run's or a customer's) save everything as before:
  those files expire on their own terms, or are deleted when their owner asks.
- **Switch.** `FAAS_AGENTD_SAVE_SINCE_CHECKOUT=1` (`faas_agentd_save_since_checkout`), off by
  default. The run that goes on from such files has `checkout_bytes` in its request, which an
  older guest refuses, so it goes on only after every node's schedd, vmmd and guest know that
  field. Turning it off has new runs save everything again; files saved before stay usable on
  nodes that know the field. Going back to a release without it makes them unusable until they
  expire.
- **Old and new components.** agentd asks through the environment variable
  `GREGALE_SAVE_SINCE_CHECKOUT`, not a request field, so an older guest is not broken by it:
  it saves everything and does not say `from_checkout`. An older vmmd or schedd would refuse
  that field, which is why the guest goes out last, as always. The first entry of such
  an archive is one that an older guest refuses, so after a rollback a rewind fails
  instead of starting with files missing.

## Rejected

- **Subagent calls as steps.** The new prompt goes to the main agent, which is then in
  the middle of waiting. Its own next call holds the same files.
- **Memory snapshots per step.** They carry stale connections and a CPU and
  Firecracker version, and cost the run's RAM each time.
- **Harness hooks** (Claude Code's `PostToolUse` and its own checkpoints).
  Each harness has different ones or none, and the agent can change them.
- **A trigger in vmmd or outboundd.** They see the call only once it has left
  the VM, so holding it needs a round trip per step.
- **Replaying the recorded timeline.** It does not restore files, and content is
  recorded only on opt-in, redacted.
- **A cap above 128 MiB.** It would store a full copy of the repository for every run, and
  the largest checkouts would still not fit beside the run's changes.
- **Fetching the commit from GitHub again** for a rewind. It fails once the GitHub App is
  removed, and the archive's bytes are not guaranteed to be the same.
- **New full copies along the way**, to keep restores short. The input drive bounds
  a run's checkpoints already, and small archives restore quickly.
- **Keeping only the last N steps.** The wrong turn is often early.

## Amendment 4 (2027-01-01): a step is suggested, and two runs are compared

Choosing a step meant reading the whole timeline, and nothing said whether the
second run did better.

- **Both are read from what the API already returns**, in `pkg/agentrewind`, by
  the CLI and the MCP server. Nothing is stored, and no model is asked.
- **The suggestion** is for a run that did not succeed or failed its outcome
  checks. In order: where a loop began that the run ended in, read from `loop` on
  the last `model_call` of its conversation; the last step when
  the gateway refused the run's last calls for a limit that a new run meets too;
  the first failure, since it last worked, of the tool that failed last and never
  worked again; the last step. The step is the one whose answer asked for the
  call, or the last one kept before it. It is a place to start looking: a wrong
  decision whose tools all worked is not found. A timeline that is gone or full
  lacks the run's end, so it gives none.
- **The comparison** has both runs' outcome, time and spend, the differing values
  of `result.json`, output files by hash and changed paths by content and mode.
  For a rewind it adds what the earlier run used from the step on, which is what
  the later one did again, and leaves it out when the timeline is incomplete or
  does not time the step. For step 0 it is the run's own totals.
- **Over MCP** a run can be taken back: `gregale_list_agent_run_steps` lists the
  tool calls that are not undone, `gregale_start_agent_run` takes `from_step`, and
  `gregale_compare_agent_runs` compares. Starting needs what it needed before:
  writes on, `deploy:write` and the whole account.
