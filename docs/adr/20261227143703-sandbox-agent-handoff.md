# ADR-20261227143703 · Hand a Claude Code task to a sandbox and back

- **Status:** proposed (owner decisions 2026-12-27, see the end); slice 1 merged, off; slice 3 in progress (amendment 1)
- **Date:** 2026-12-27
- **Builds on:** ADR-20261218140941 (workspace sync), ADR-20261122132055
  (persistent sessions), ADR-20261027090013 (sandbox sessions)
- **Amends:** ADR-20261027090013 §5 (what counts as activity), slice 3 only

## Context

Workspace sync moves a project's files, and its Git history up to the local
HEAD, into a sandbox. The agent's conversation stays behind, so an agent in the
sandbox starts without knowing what was asked, tried or decided. Commits made
in the sandbox do not come back either; only their files do.

People ask agent vendors for this: anthropics/claude-code#31992 (28 votes),
#11455 (29), #66373 (15) and openai/codex#19657 (6), read 2026-12-27. That is
modest demand.

## What was tested (2026-12-27)

Claude Code 2.1.358 on macOS, and 2.1.302 in a production `claude-code` sandbox
with no network. "Fake API" is a local server that records what Claude Code
sends, so those tests used no login and no model.

| Case | Result |
|---|---|
| Copy the conversation file to the sandbox, resume there (fake API) | Works. The whole history is sent, and a file written locally is read at its new path |
| Bring the file back, resume on the Mac (fake API) | Works, with the turns added in the sandbox |
| Newer version to older and back | Works for this one pair |
| Changed directory | Claude Code tells the model itself: `Primary working directory: NEW (was OLD)`. No path rewriting is needed |
| File after a turn in the sandbox | Only appended to: the bytes sent are an exact prefix of the bytes returned |
| File cut after a tool call, or in the middle of a line | Resumes |
| Same file under a new session ID | Resumes |
| No file | `No conversation found`, exit 1 |
| Real model, moved between two local directories | Works, also with a signed thinking block. Same account and version only |
| Command left running with nobody connected | **Stops.** 4 one-second ticks in 94 s, session `frozen` |
| Same, with `logs --follow` connected | 45 ticks in 44 s |

Not tested: resuming under a different Anthropic account, the interactive
screens (sign-in, folder trust) before a resume, subagent files, Codex.

A conversation is `~/.claude/projects/<dir>/<session>.jsonl`, where `<dir>` is
the absolute path with every character outside `A-Za-z0-9` replaced by `-`.
Beside it, `<session>/` may hold `subagents/` and `tool-results/`. On one heavy
user's machine, 424 conversations had a median of 6 MB, p90 72 MB, p99 227 MB
and a maximum of 399 MB.

## Decision

### Commands

```sh
gregale sandbox handoff .              # send files, Git and conversation; open Claude Code there
gregale sandbox handoff attach ID      # reconnect
gregale sandbox handoff back ID .      # bring files, commits and conversation home
```

`handoff` does, in order: pick the conversation, ask for consent, create the
session, sync, place the conversation, run `claude --resume ID` in a terminal.
It composes `session sync` and `session open`. Slices 1 and 2 need no guest,
vmmd or API change.

- **Which conversation.** `--conversation ID`, else `CLAUDE_CODE_SESSION_ID`
  when run from inside Claude Code, else the directory's newest. The CLI shows
  its last prompt and age before it asks.
- **Which session.** Persistent where the plan has them. Free has none and gets
  an ephemeral session, which ends after 10 minutes without calls and after 30
  minutes in any case. The CLI says so first.
- **What a persistent session keeps.** A normal pause and resume keeps the
  conversation and the Claude login. Both are in the sandbox user's home
  directory, though, and only `/workspace` is backed up. When the VM or its node
  is lost, the session boots cold from that backup without them. `attach` looks
  for the conversation before it starts Claude Code, and when it is gone offers
  to send this computer's copy again, if that still begins with the bytes sent.
  Turns made in the sandbox are lost then. Keeping a second copy in
  `/workspace` would save them, but the agent could commit it with the project.
- **How long a terminal lives.** The per-command limit stops it, even in the
  middle of a turn: 5 minutes on Free and Hobby, 30 on Pro, 60 on Scale, with
  signing in included. The CLI prints the limit when it starts the terminal and
  says when that was why it ended; `attach` resumes the conversation. This is
  too short for real work on Free and Hobby, so on those plans slices 1 and 2
  are for trials only. Slice 3 runs Claude Code without that limit.

### Moving the conversation

- The CLI copies the file up to its last complete line. A local Claude Code
  that is still running keeps writing its own file; the CLI warns that turns
  made after the handoff will diverge.
- The copy travels through `/workspace` under a root-level `.gregale-sync-*`
  name, which sync always skips. A command moves it to the sandbox user's
  `~/.claude/projects/` with mode `0600` and removes the staging file.
- It is sent byte for byte. Rewriting paths is unnecessary and would break the
  prefix check below.
- The size, the last complete line and the target path are checked before the
  CLI asks for consent or starts a session.
- `subagents/` and `tool-results/` are not sent. The conversation refers to
  saved tool results by local path, so the agent may have to run a tool again.
- At most 256 MB, a new limit in `pkg/api/limits.go`. A larger one is refused
  with its size and the advice to compact or start fresh; files can still sync.

### Bringing it back

The CLI records the session, conversation ID, byte length and SHA-256 of what
it sent.

- **No new prompt on this computer:** the returned file must start with exactly
  those bytes. It replaces the local one by rename, and the old one goes to the
  sync trash for 7 days.
  - The local file is often longer than what was sent. Claude Code adds records
    when it exits, and a handoff run from inside Claude Code is itself a command
    whose result, and the rest of that turn, are written after the copy.
  - So a longer local file counts as unchanged if it still starts with the sent
    bytes and every last-prompt record after them repeats the last prompt sent.
    What the local agent wrote to finish that turn is then only in the trash,
    and the CLI says so.
  - Typing the same prompt again on both sides would be missed by this rule. The
    7 days in the trash cover it. Slice 2 must test the rule on real files from
    both ways of starting a handoff.
- **Both sides continued:** the local file has a new prompt. Nothing is merged. The sandbox's conversation is
  saved beside the local one under a new ID, and both IDs are printed.
- **The sandbox's file lacks the prefix:** saved under a new ID, with a warning.

**Commits** come back as a Git bundle of what the sandbox added since the last
HEAD sync, at most 32 MiB like the upward one. It is fetched into a new branch,
`gregale/<session>`. The checked-out branch, index and remotes are not touched.
Files follow the existing sync and conflict rules. Opening a pull request stays
the user's step.

### Secrets and trust

- **Consent.** A conversation holds more than the chat: command output, file
  contents, and the user's global `CLAUDE.md` and memory index. (Checked on a
  real conversation file: the global instructions appear on 37 lines.)
  `handoff` lists this and asks. Without a terminal it needs
  `--send-conversation`. `gregale.yaml` cannot grant consent, so a cloned
  repository cannot either.
- **Logins never move.** The CLI copies the one named file, never
  `~/.claude`, `.credentials.json`, `~/.claude.json`, settings or the keychain.
  The user signs in inside the sandbox, as `session open` does today. A brokered
  model key (ADR-20261224200000 §5) can replace that once it is on.
- **What comes back is untrusted.** Web pages and packages in the sandbox can
  have shaped it. The CLI checks that it is JSON Lines within the size limit
  with the expected session ID, and writes only to a path it computed itself.
  The file also carries permission-mode records, so the printed resume command
  sets `--permission-mode default`. Slice 2 must test that this wins over a
  sandbox that ran with permissions bypassed.
- Gregale keeps no copy outside the session and its own pause captures and
  checkpoints. Conversation content is never logged.

### Working while the laptop is closed

This does not work today. vmmd quiet-pauses a session about 2 s after its last
call, agentd freezes it at 30 s, and an ephemeral one ends at 10 minutes. A
running command is not a call. Without a connection the agent stops mid-turn.

Slice 3 adds `keep_awake` to a background command: while it runs, vmmd counts
it as a call in flight, and the session neither pauses nor freezes.

- It is off by default, because awake seconds are billed. The CLI shows the
  hourly price before it starts one.
- It ends with the command, at the session's own limit, or at its spend limit.
  The per-command limit (`SandboxExecTimeoutMaxSec`: 5 minutes on Free and
  Hobby, 30 on Pro, 60 on Scale) does not apply to it. The session's limit is 1
  day on Hobby, 3 on Pro and 7 on Scale (`SandboxPersistentRunMaxSec`), and 30
  minutes on Free (`SandboxMaxLifetimeSec`, an ephemeral session).
- A spend limit is required: a `keep_awake` command without one is refused.
  Slice 3 decides whether an existing limit can carry it or a new one is needed.
- It must survive a vmmd restart, so the flag belongs to the command in the
  guest and vmmd reads it back on reattach.
- Every other command keeps the per-command limit, and so does the handoff
  terminal of slices 1 and 2.

Holding a call open from agentd, instead of a flag in vmmd, would avoid a guest
change but tie every unattended agent to agentd restarts.

### When Claude Code changes its format

The file format is not a public interface. Three guards:

- Gregale reads only line boundaries, the session ID and the last prompt.
- A CI test runs the fake-API round trip between the version pinned in
  `images/agent-base` and the newest release, in both directions.
- If the resume fails, `handoff` says so and leaves the synced session open. A
  failed handoff never changes local files.

## Slices

1. **Send.** `handoff` and `attach`, consent, size limit, the CI round trip.
   Off behind a flag until tried on production.
2. **Bring back.** Conversation, commits to a branch, the permission-mode test,
   a journey.
3. **Unattended.** `keep_awake`, in vmmd, guest-init and the API. Needs
   `test-metal` and `leakcheck`.
4. **Codex**, after the same tests on its files.

## Consequences

- Until slice 3 the terminal must stay connected. The docs must say so, because
  "hand off" suggests the opposite.
- A lost VM costs the turns made in the sandbox since the handoff. Their file
  changes survive up to the last backup of `/workspace`, at most 10 minutes old.
- Workspace sync keeps its rule that paths outside `/workspace` do not sync;
  the conversation is one explicit exception made by the CLI.
- Rejected: syncing all of `~/.claude` (it holds logins and other projects'
  conversations), and sending a summary instead of the conversation (it loses
  detail, though it remains the fallback above the size limit).

## Owner decisions (2026-12-27)

1. **Announcement.** Build in slice order; announce only when the agent keeps
   working with nobody connected (slice 3).
2. **Time limit.** A `keep_awake` command may run up to the session's own limit,
   and a spend limit is required.

## Amendment 1 (2026-12-28): how `keep_awake` works

1. **Who decides.** The guest does. `exec` with `background` takes `keep_awake`,
   and guest-init keeps the flag with the command. vmmd holds the session awake
   and asks the guest with a new host-only operation, `awake_wait`, which
   answers when no such command counts any more, or after 60 seconds. While the
   hold lasts, vmmd reports it to agentd as a call in flight and fences the
   quiet pause and the freeze.
2. **No gap.** vmmd takes the hold before the call that started the command
   ends. It asks again after every later call while such a command runs, after
   a restore, and after a vmmd restart that adopted the session. A guest that
   is busy or does not answer is asked again for 10 minutes; only one that does
   not know the operation is taken to have no such command.
3. **It does not refuse a pause.** A pause someone asked for, the run limit, an
   evacuation and a blocked account's pause all go ahead. The capture keeps the
   command, and it goes on, and counts again, after the resume. (A call does
   refuse a pause, except a blocked account's.)
4. **Quiet commands.** An interactive Claude Code never exits: it waits at its
   prompt, and would be billed there until its limit. `keep_awake_quiet_ms`
   stops counting a command that has neither printed nor been sent input for
   that long. Claude Code prints all the time while it works. The session then
   pauses as an idle one does, with the command stopped where it was. It does
   not go on by itself: a later call resumes the session, and the command
   counts again if it has printed or been sent input by then, which `attach`
   does. So a command that is silent while it works must not get a quiet time
   shorter than its silences. 0 counts it until it exits.
5. **A fork's copy does not count.** Every fork is billed on its own, and nobody
   agreed to keep it awake. The same holds for a session started from a
   checkpoint. The guest drops the flags when it is told it is a fork, and vmmd
   does not ask a fork it starts.
6. **Limits.** guest-init accepts a timeout of up to 7 days for such a command,
   the longest run limit of any plan; the gateway applies the plan's own.
   The timeout is on the guest's monotonic clock, which stands still while the
   VM is paused, so it limits time that can be billed.
7. **The spend limit is that timeout.** No existing limit fits: the account's
   spend cap refuses new sessions but does not size one run. A session's
   running time is billed for the memory its VM uses plus 8 MB, at one published
   rate, and the VM's cgroup caps that memory (`api.AppVMMemoryMaxMB`). So a
   limit in cents divided by the price at that cap is a running time, and it
   needs no meter of its own. The caller must give one.
   Included GB-hours are ignored, so the real charge is at most the limit for
   the time the command ran.
8. **Old parts.** A guest-init from before this refuses the unknown field, so
   the call fails and nothing runs unattended by mistake. Nothing offers the
   field to customers until gatewayd-internal does, behind its own switch.

9. **The API.** `keep_awake: {spend_limit_cents, quiet_ms}` on `exec`. apid
   signs the plan's run limit and the hourly price into the session's token
   only while `FAAS_SANDBOX_KEEP_AWAKE` is 1, and the gateway refuses the field
   without them. `timeout_ms` may shorten the run and never lengthens it.
10. **The CLI.** `session exec --background --keep-awake --spend-limit USD`, and
    `handoff --spend-limit USD`, which also sets a quiet time of five minutes.
    Both print the hourly price first. The limit belongs to one start of Claude
    Code: `attach` does not renew it by itself, and takes `--spend-limit` when
    it has to start Claude Code again, and says when a limit ended the last
    one. The option needs a persistent session: an ephemeral one is deleted
    with the work in it soon after Claude stops. Without the option a handoff
    works as before.

Built in two steps: guest-init and vmmd first, then the API, the limit, the CLI
and `handoff`.

## Amendment 2 (2026-12-28): how the conversation comes back

`gregale sandbox handoff pull ID` brings the files, with the sync's pull rules,
and the conversation. Neither waits for the other. Commits come in a later
step. Tested with Claude Code 2.1.302 (the sandbox's) and 2.1.358, and on 150
real conversation files, each cut at 30 random places.

1. **Who went on here.** The rule above reads only the `last-prompt` records.
   On the real files that missed 61 of 1,976 cuts with a prompt after them (the
   same prompt typed twice), and reported 99 without one, because Claude Code
   writes the record late. The CLI therefore looks for the prompts themselves:
   `user` records and queued prompts that a person typed. The `last-prompt`
   record is a second sign, for a format that changed, and does not count when
   it names the last prompt sent; alone it would still have caught 1,902 of
   1,964 cuts. Together they reported 4 of 1,336 cuts without a prompt, which
   costs only a copy.
2. **A copy under a new ID is the same bytes.** Claude Code takes the ID from
   the file's name, writes new records with it and leaves the first file alone.
   Nothing in the file is rewritten, so later pulls still compare by prefix.
3. **What the next pull compares with.** After each pull the record holds the
   bytes and the file that came back. A copy becomes the file later pulls go on
   in, so pulling twice does not make two copies.
4. **When a copy is made** though nobody typed here: the conversation is open in
   the Claude Code the command runs in, it belongs to another directory, or
   this computer's file no longer begins with what was sent.
5. **Permission mode.** A plain `--resume` of a conversation that ran with
   permissions bypassed does not bypass them again, but Claude Code can start in
   auto mode, which does not ask either. `--permission-mode default` starts it
   in the mode that asks, so the printed command always has it.
6. **What is checked.** The size, that every line is a JSON object, and that the
   part after the sent bytes belongs to the conversation. The replaced file
   goes to the sync trash, and `sandbox session undo` restores it.

## Amendment 3 (2026-12-29): how the commits come back

1. **What comes.** The commits of the branch checked out in the sandbox, beyond
   the HEAD the last sync left there. Commits only other branches hold are
   counted, named and stay.
2. **Where they go.** `gregale/<session>`, which a later pull moves on. A branch
   that is checked out, or whose commits the sandbox's no longer continue (an
   amend there, a commit here), is left as it is, and the commits go to
   `gregale/<session>-<commit>`. Commits the checked-out branch already holds
   make no branch.
3. **The files come too.** The sync has already put the committed changes in the
   working tree, where they show as uncommitted. If the new branch continues the
   checked-out one, the CLI prints the `git reset` that takes the commits over
   and leaves the files alone. It does not run it.
4. **What is checked.** The size on both sides, and by Git the objects
   (`fetch.fsckObjects`) and that their history is complete. They are fetched to
   a temporary ref first.
5. **No shared history.** A sandbox whose repository did not start from this one
   (no reachable origin until amendment 4, or `git init` there) keeps its commits, and the CLI says
   so. The files come back.
6. **Failures** do not stop the files or the conversation, but the command exits
   with an error.

## Amendment 4 (2026-12-29): repositories the sandbox cannot fetch

The sandbox fetches origin without credentials, so a private repository, or one
without an origin, arrived as plain files and its commits could not come back
(amendment 3, item 5).

1. **What is sent.** When the fetch is not possible, the CLI packs the local
   HEAD, without its parents, and the sandbox checks it out as a shallow
   repository. The sync then sends only what differs. Commits made there
   continue a commit this repository has, so amendment 3 applies unchanged.
2. **No older history.** It can hold secrets that were removed since, and it can
   be large. The agent sees one commit, as it does after a fetch from origin.
3. **Ignored files stay here.** If the commit holds a file the sync would skip,
   the commit is not sent, only the files, and the CLI names the file. Leaving
   the file out of the pack would make it look deleted in the sandbox.
4. **Limits.** 256 MB packed (`SandboxHandoffSnapshotMaxBytes`). Over it, only
   the files are sent, and the CLI says that commits will not come back.
5. **Handoff only.** `session sync` behaves as before.
6. **Rejected:** sending a Git credential to the sandbox. The agent there would
   hold access to the repository, and perhaps to others.

Not covered: a directory inside a repository (until amendment 5), and
`--git=false`.

## Amendment 5 (2026-12-31): a folder inside a repository

Claude Code is often started in a folder of a larger repository. Its files
arrived there without history, and commits could not come back.

1. **The whole repository goes**, and Claude Code opens in the same folder of it
   in the sandbox. The record keeps the way from one to the other (`inside`), so
   the conversation stays with the folder and files and commits go to the top.
2. **The confirmation says so**, and names `--git=false`, which sends the folder
   alone as before.
3. **When only the folder goes:** the repository tracks nothing in it, ignores
   it, or has the home directory as its top. Sending everything around it is
   then not what the user means.
4. `session sync` and `sandbox dev` still sync only the directory they are
   given.
