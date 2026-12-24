# ADR-20261224190000 · A run can be rewound to any of its model calls

- **Status:** proposed; the approach is checked on metal, nothing is built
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
7. **Every step is kept, up to a size cap** (proposed; the owner has not confirmed it). At the cap a run
   goes on without further checkpoints, and says so. The workspace saved at the
   end is separate, so continuing from the end still works. Checkpoints expire
   with the workspace, after 7 days.
8. **Off by default**: `checkpoints: true` on a version, which needs
   `keep_workspace` and a preset harness with its own command. A platform flag
   and an agentd switch gate it, in ADR-20261223080000's rollout order.
9. **What a rewind cannot undo is shown first.** Tool calls, messages, pushes
   and database writes made after the step have happened. The CLI lists the
   earlier run's `tool_finished` events after the step and asks before it
   starts; the API returns their count on the new run.

| Limit (proposed, `pkg/api/limits.go`) | Free / Hobby / Pro / Scale |
|---|---|
| `AgentRunCheckpointsMaxBytes`, compressed, per run | 0 / 128 / 256 / 256 MiB |
| `AgentRunCheckpointsMax`, per run | 500 |
| `AgentRunCheckpointFreezeMaxMillis` | 2,000; past it the run takes no more checkpoints |

## Checked on metal

`TestMetalAgentRunRewind` (2026-12-24, production's Firecracker 1.17.0 and guest
kernel 6.18.69, on nested virtualization) has each pinned harness write one file
per step against a stand-in model server. The server stops the harness at every
call, copies its files and session, and lets it go on. New VMs then resume from
calls 2 and 3 with a new prompt.

- **Codex, OpenCode and Claude Code all pass.** Each resumed with exactly the files
  and tool results of that call, plus the new prompt, and nothing from later
  steps. OpenCode's live database was usable from every copy tried.
- **Small workspace:** 1 to 3 ms to stop the harness and 1 to 4 ms to copy.
- **20,000 files, 10 changed per step:** 81 ms median and 106 ms worst to find and
  copy the changes, against 1,962 ms for a full copy. That is Python's walk, and
  why a full copy never happens while the harness is frozen.

Not covered: the relay trigger (the stand-in server did its job), the cgroup
freezer (it used SIGSTOP), changes-only archives and their restore, upload,
parallel model calls, and a real model.

## Consequences

- Each step waits for a scan of the workspace and a copy of what changed: about
  0.1 s with 20,000 files.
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

1. guest-init: relay that reads requests, freezer cgroup, change scan, archive
   format, restore. Metal test through the real request path.
2. Frames through vmmd, schedd and agentd; storage, limits, pruning.
3. `from_step` in the API, `step` in the timeline, CLI and docs.

## Open questions

- A harness that runs subagents makes model calls in parallel, and "the last
  session" may then be a subagent's. A call made while another is open is counted
  as a step but gets no checkpoint; what it changed is in the next one.
- Changing an earlier prompt instead of adding a message means editing each
  harness's session format. Not planned.

## Rejected

- **Memory snapshots per step.** They carry stale connections and a CPU and
  Firecracker version, and cost the run's RAM each time.
- **Harness hooks** (Claude Code's `PostToolUse` and its own checkpoints).
  Each harness has different ones or none, and the agent can change them.
- **A trigger in vmmd or outboundd.** They see the call only once it has left
  the VM, so holding it needs a round trip per step.
- **Replaying the recorded timeline.** It does not restore files, and content is
  recorded only on opt-in, redacted.
- **New full copies along the way**, to keep restores short. The input drive bounds
  a run's checkpoints already, and small archives restore quickly.
- **Keeping only the last N steps.** The wrong turn is often early.
