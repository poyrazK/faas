# ADR-20261224213000 · Conversations with hosted agents

- **Status:** accepted (owner decisions 2026-12-24), dark until released and switched on
- **Date:** 2026-12-24
- **Extends:** ADR-20261027090010 (agent runs), ADR-20261223080000 (continue a run)

## Context

A hosted agent answers one prompt per run. A product built on it, such as a support or
coding assistant, needs a back and forth: several messages, one history, replies that
appear while the agent works. `continue_from` gives the mechanism, but leaves the
caller to track the newest run, wait for it to end, queue what the user types
meanwhile, find the answer in a log, and handle a workspace that was not kept.

## Decision

Owner decisions: live text **and** a saved reply; a **fresh VM for every turn**; kept
for **30 days** after the last message; callers are backends **and browsers**.

1. **A conversation sits above runs.** It belongs to one agent and at most one tenant.
   Each message from the user is one turn, and each turn is one ordinary agent run with
   its own VM, budget, timeout, timeline and place in the queue. Nothing new runs in a
   VM, and limits, billing and approvals apply as they do to runs.
2. **One turn at a time.** A message sent while a turn runs waits, up to
   `AgentConversationQueuedMax`. `stop` cancels the running turn and the messages
   waiting behind it; the conversation goes on. A message that is refused when it is
   sent is not saved. One refused later, when its turn comes, fails with the reason.
3. **The transcript is the truth, the workspace is a cache.** A turn continues the
   newest earlier turn whose workspace is kept, so the harness resumes its own session.
   Messages that session does not hold are put in front of the new one, as JSON lines
   and within `AgentConversationHistoryMaxBytes`: the turns after a failed VM, or all of
   them when no workspace is left or the harness cannot resume. So an expired or
   missing workspace costs files, never the conversation (compare ADR-005).
4. **Every turn ends with one saved reply**, written in the transaction that ends the
   run, on every path that ends one. Its state is the run's. The text is, in order:
   the string `reply` in the run's `result.json`; `result` in the JSON object Claude
   Code prints; otherwise standard output. Standard error is never part of it.
   Credentials are redacted as in run content, and a long reply keeps its end.
5. **The next turn starts in its own transaction.** Admission takes the account lock
   before any run; ending a run already holds the run. Doing both at once deadlocks with
   a cancel. agentd starts the next turn right after a run ends, and its sweep starts
   any that was missed.
6. **The version is fixed when the conversation starts**, so a release does not change
   an agent in the middle of a conversation. New conversations use the new version.
7. **Taint is sticky.** Once a turn has read untrusted content, every later turn starts
   tainted, whether it got the workspace or only the transcript.
8. **Files.** Conversation turns keep their workspace whatever the version's
   `keep_workspace` says, but only the newest per conversation. These have their own
   count per plan (`AgentConversationWorkspacesKept`) and do not push out the account's
   kept runs. Past the count, the longest idle conversation goes on from its transcript.
9. **Deleting removes the content.** A deleted conversation is gone from the API at
   once. agentd then removes its messages and, from its runs, the prompts, inputs,
   outputs, output files, logs and timelines. The runs stay as rows with their usage,
   because bills refer to them. Expiry does the same. What an agent with memory
   learned in it goes with a deleted conversation, not with an expired one
   (ADR-20261224201500 §8).
10. **Browsers get a token for one conversation**: random, stored as a hash, limited in
    time, in messages and to named web origins. It reads, sends, streams and stops under
    `/v1/agent-chat`, and does nothing else. A backend creates the conversation and the
    token, and can revoke it, which also ends its open streams. What a page sends is
    untrusted (rule 7). Pages see no run IDs, agent names, or the account's own limits.
    The origin check stops other sites, not a stolen token; the message count bounds
    what one can cost. These paths carry no account key, so the handler, not the
    capability gate, checks that conversations are released to the token's account.
11. **Live text** comes from the model gateway, which already reads the streams, and not
    from the harness, whose output differs by preset. It is saved every 300 ms, redacted,
    from calls that declare tools and contain the turn's message, so title and summary
    calls stay out. It is a preview: the saved reply replaces it.

| Limit (`pkg/api/limits.go`) | Free / Hobby / Pro / Scale |
|---|---|
| `AgentConversationsPerAccount` | 0 / 100 / 1,000 / 10,000 |
| `AgentConversationStreamsPerAccount`, per apid | 0 / 25 / 100 / 300 |
| `AgentConversationWorkspacesKept` | 0 / 20 / 200 / 1,000 |
| `AgentConversationMessagesMax` | 2,000 per conversation |
| `AgentConversationQueuedMax` | 10 |
| `AgentConversationMessageMaxBytes` | 32 KiB |
| `AgentConversationHistoryMaxBytes` | 24 KiB |
| `AgentConversationReplyMaxBytes` | 64 KiB |
| `AgentConversationRetentionDays` | 30 |
| `AgentConversationDraftMaxBytes` | 32 KiB |
| `AgentConversationTokenTTLSec`, `…MaxTTLSec` | 1 hour, at most 24 |
| `AgentConversationTokenMessages`, `…MaxMessages` | 50, at most 500 |
| `AgentConversationTokensMax`, `AgentConversationTokenOriginsMax` | 20 per conversation, 10 origins |
| `AgentConversationTokenStreams` | 3 |
| `AgentConversationBrowserPerMinute` | 10 messages per conversation |
| `AgentConversationTokenRequestsPerSecond`, `…RequestBurst` | 5, 20 (per apid) |

## Rollout

The capability `agent-conversations` (internal, under `agents`) shows the routes to an
account. The flag `agent_conversation_turns` guards creating conversations and sending messages. Turn
it on only once every agentd runs a release that saves replies: an older one ends a
turn with an empty reply and keeps no workspace. Reading, stopping and deleting work
whatever the flag says. The routes stay out of the OpenAPI spec and the SDKs, as the
rest of `/v1/agents` does. Workspaces also need `FAAS_AGENTD_RUN_WORKSPACES=1`; without
it conversations work from the transcript alone. Turning it off again costs every
conversation with a kept workspace one turn, which fails with `workspace_unavailable`
(amendment 3).

## Not decided here

- Keeping a VM between messages. Amendment 1 has the first measurements.
- Moving a conversation to another version, agent contexts, and GitHub comment
  deliveries in a conversation.
- Memory across conversations.

## Alternatives

- **A paused VM per conversation**: faster turns, but it costs RAM or disk while the
  user thinks, breaks on host changes, and needs the transcript fallback anyway.
- **Our own agent loop**, as in workflow agent sessions: would not
  run the customer's harness.
- **The last model call as the reply**: harnesses also call models for titles and
  summaries, so the last call is not always the answer.

## Amendment 1 (2026-12-25): turn latency

Measured with `TestMetalAgentConversationTurns` on a hosted runner's nested KVM, without
a model key, so these times leave out the model. A Claude Code turn took 8.0 s:

| Part | Time |
|---|---|
| Waiting for agentd's one-second claim poll | 0.5–0.9 s |
| Claude Code's optional startup requests | about 5.7 s |
| VM boot, workspace, the rest of Claude Code's start, saving | about 1.5 s |
| Until the client's stream has the reply | 0.1–0.2 s |

A fresh VM costs little: with a script that answers at once, boot, workspace, script and
saving took 0.7–0.8 s together. So the VM per turn stays, and the waits around it go:

- The `claude-code` preset sets `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`. In one VM,
  a refused prompt took 6.2–6.4 s without it and 0.6 s with it. It applies to every run
  of the preset, and also turns off Claude Code's telemetry and error reports.
- Queuing a run sends `agent_run_queued`, and saving a message or a reply sends
  `agent_conversation_changed` with the conversation's id, both in the transaction that
  writes the row. agentd claims, and apid's open streams read, at once. Both are nudges:
  the claim poll and the stream polls stay, for a lost notification and for a release
  that does not send them yet.

With both, the same test took 1.5–1.7 s for a Claude Code turn and 0.6–0.7 s for the script
(medians of three runs), about 20 ms of either outside the VM.

## Amendment 2 (2026-12-26): a stop takes effect at once

On production (rc.423) a stopped turn's VM ran for another 10 s: agentd read a requested
cancel only when it renewed the run's lease, every third of its 30 s. The user waited, and
the harness could go on calling its model.

Asking a started run to cancel now sends `agent_run_cancel_requested` with the run's id, in
the transaction that records the request. The agentd that drives the run renews its lease
at once, sees the request and stops the run, also while it still prepares the run's
checkout. The renewal stays the fallback, for a lost notification and for an apid that does
not send it yet. It applies to every agent run, not only to turns.

## Amendment 3 (2026-12-26): files kept in production

`faas_agentd_run_workspaces` is on, so a conversation's files carry over between turns.
Two rules keep a kept workspace from ending a conversation:

- **A workspace that a turn could not start from is not used again.** The transcript is
  the truth and the workspace a cache, but the next turn continued the same workspace, so
  one that cannot be restored failed every later turn. Now that turn fails, with
  `workspace` or `workspace_unavailable`, and the next one starts from the transcript
  without the files. A missing object cannot be told from a lost machine, so there it
  takes two turns lost before their VMs booted.
- **A run returns only the output files it wrote or changed.** A restored workspace holds
  the earlier turns' `output/`, which counted against each turn's file and byte limits: a
  conversation that wrote files ended up failing every turn with `output_limit`. Files the
  run left as they were stay in the workspace, and are neither returned nor counted. This
  holds for every run that continues another (ADR-20261223080000).

## Amendment 4 (2026-12-26): commands and a chat page

- `gregale agent conversation` covers every backend route. `start` and `send` wait for
  the reply. A message refused or cancelled while it waited has no reply and no event of
  its own, so a client reads it again when the state changes. The routes stay out of the
  OpenAPI spec and the SDKs.
- The unlisted starter `agent-chat-node` is a chat page on a browser token. Its server
  starts the conversation as untrusted and keeps its ID in a cookie signed for the
  visitor, so it needs no database. Its client is one file without page code.

## Amendment 5 (2026-12-27): approvals, activity and questions

A turn looked the same whether the agent worked, waited for its owner or needed an answer.

- **Activity.** The gateway already reads the model's stream for the draft (§11). It now
  also keeps the name of the tool the model asked for last, which covers a harness's own
  tools as well as the gateway's. Arguments are never kept there. The name is dropped when
  the model says something, or when the next model call starts. The model writes the name,
  so one that is not a plain tool name is shown as `tool`. The stream's `activity` event
  adds a kind; a browser token gets the kind only.
- **Approvals.** The owner's stream sends the calls that wait (ADR-20261027090016
  amendment 2) as an `approvals` event, and the state says `waiting_for: approval`. They
  are decided with the run's route. A browser token sees that the turn waits, not for
  what, and can decide nothing: the visitor is the outsider the approval guards against.
- **Questions.** `gregale_ask_user` is the gateway's own tool, listed only for a
  conversation's turn; it is in no policy and spends no tool calls. It does not wait: it
  saves the question and tells the agent to end its turn, and the user's next message is
  the answer. A tool that waited would keep a VM and a run slot for an answer that may
  come tomorrow, and would end with the run's timeout. The question is kept on the draft's
  row and moves to the reply when the turn succeeds; the transcript includes it.
  A customer of a sold agent (ADR-20261222164500) sees it with the reply. A harness
  without tools writes `question` in `result.json`, which wins. This is separate from
  `gregale_ask_human` (ADR-20261214104700), which asks the agent's owner, not the user.

## Amendment 6 (2026-12-28): files and a budget per conversation

Users could only send text, could not get the files an agent made, and nothing limited
what one conversation costs in the end.

- **Sending files.** A file is uploaded by itself, as the raw body of
  `POST …/files?name=`, and a message then names it by ID. apid records the file before it
  stores the contents under `agents/conversation-files/<account>/<id>`. A message takes a
  file once, within an hour. Until then a conversation holds at most 10 files of 20 MiB
  together, and a page uploads at most 20 a minute, so that one visitor cannot fill the
  account's storage. A conversation starts without files: they are uploaded to
  one that exists.
- **What a turn gets.** Every turn gets the files at `/input/files/<seq>/<name>`: its own
  message's, then the newest earlier ones that fit 10 MiB together, at most 40. The prompt
  names their paths. They travel in the run's start frame, with an allowance beside the
  2 MiB of other inputs, because the VM's one input drive already holds the workspace the
  turn continues. agentd checks each digest. A file of the message itself that is gone or
  changed fails the turn with `files_unavailable`; an earlier one is left out, so that it
  cannot fail every later turn.
- **Trust.** What a file says is untrusted. A turn whose message has files starts tainted
  (ADR-20261027090016), and so does every later one.
- **Files from the agent.** A reply lists its run's output files. Both kinds are read at
  `…/messages/{seq}/files/{name}`, always as an attachment.
- **Pages.** A browser token sends and reads files only when it was made with `files`. It
  gets a reply's files only when the turn succeeded.
- **Cleanup.** The rows have no foreign keys: agentd deletes the object first and the row
  after it, when the conversation is gone, when no message took the file, or when its
  upload never ended.
- **Budget.** `ai_budget_millicents` limits what the model calls of all turns cost
  together. A turn gets what is left as its own cap, if that is lower, and ends with
  `budget_exhausted` there. The budget counts as spent once a call does not fit what is
  left: a refused call costs nothing, so counting only the cost would start a VM for every
  later message, to fail the same way. A spent budget refuses new messages, and fails one that waits
  with `conversation_budget_reached`. The owner can raise it, or remove it with 0. The
  limit covers the turns' model calls, not their compute, and a call that is under way may
  pass it as it may pass a run's cap.
- **Customers of a sold agent** (ADR-20261222164500) send files through their own path;
  their conversations refuse these, and a budget too: the customer pays for each message.

The limits are `AgentConversationMessageFilesMax` and those after it in
`pkg/api/limits.go`. `agent_conversation_files` switches sending on. The start message is
now larger than gRPC's default of 4 MiB, and an older guest refuses the files, so turn it
on only when every agentd, schedd, vmmd and agent guest runs this release.

## Amendment 7 (2026-12-29): webhooks when a message ends

A backend had to hold a stream open or poll to learn of a reply. `agent_run.finished`
names no conversation, holds no reply, and is not sent for a message that got no run.

- **Two account events.** `agent_conversation.replied` when the agent answered or asked,
  and `agent_conversation.message_failed` when no answer comes. Each message a user sent
  ends in exactly one of them, also one that was stopped or refused while it waited, so a
  receiver never waits for nothing. They are queued in the transaction that ends the
  message, and signed, sent and retried like every account webhook.
- **The message as the API shows it.** The payload holds the reply with its question,
  files and error, or the user's own message when no turn ran.
- **After the deliveries.** A turn with deliveries is done when they are, as in the API, so
  its event waits for them too.
- **Once.** `source_event_id` is derived from the conversation and the message. The run's
  ID is taken by `agent_run.finished`, which the same receiver may name.
- **Approvals.** `agent_run.approval_requested` already existed; it now has the
  `conversation_id`.
- **Deleted conversations.** Deleting one sends nothing more. The delivery log keeps
  deliveries for 90 days, and a dead one leaves a copy in the failed events. The delete
  itself, which must not wait for agentd's hourly sweep while a delivery is retried,
  removes the conversation's own events from both, and takes results, file names,
  arguments and messages out of its runs' events. A request already on its way still
  arrives.
- **Expired conversations.** A message that still waits then fails with
  `conversation_expired` and is announced. The sweep removes events that were sent and
  empties the text of those that were not, so the receiver still learns how each message
  ended.
- **Customers of a sold agent** keep `platform_tenant.agent_run.finished`, which has the
  conversation's ID.

There is no switch of its own: nothing is sent until a receiver names the events, only
accounts with hosted agents may name them, and only conversations cause them.

## Amendment 8 (2026-12-31): edit and retry, faster replies, another version

A bad answer stayed in the conversation and shaped every later turn. A conversation could
not leave the version it started with. And short replies took about a second longer once
conversations kept their files (amendment 3).

- **A message can replace the last one.** `replaces` names the user's last message that
  got a turn, or one after it. It and the messages after it get `replaced_by`, with the
  replies to them. A reply to an earlier message can have a higher `seq`, and stays. The
  history, the choice of the workspace, the files of later turns, the taint and the message
  list leave replaced messages out. The rows and runs stay: the turn was paid for, and what
  it cost counts in the budget, the message limits and an offer's price.
- **Memory.** What an agent with memory first learned in the turn is deleted, unless a
  person accepted or edited it. A fact that the turn replaced comes back: the fact that
  replaced it holds a copy in `superseded`, only while its run is the conversation's last
  turn. The copy goes when the next turn starts, when a person decides on the fact, and when
  the conversation that taught it is deleted.
- **Two workspaces.** To start from the files before the last turn, a conversation keeps
  those of its newest two turns instead of one. `AgentConversationWorkspacesKept` still
  counts conversations, so the storage they use can double. Only the last message can be
  replaced, because older files are gone.
- **Clients.** The new message's `replaces` is the first message that it stands for, also
  over several edits in a row, so that a client that missed one still drops the right ones.
- **Not while it works.** A replacement is refused with `agent_conversation_busy` while a
  turn runs or a message waits. Taking back a turn that still acts would race with it.
- **Trust.** The new message is untrusted when the old one was, also when the owner sends
  it again. A turn that was taken back no longer taints the next, which knows nothing of it.
- **Everyone who sends may replace:** the owner, a page's token, and the customer of a sold
  agent. Each time is a message for the token's count and the offer's price.
- **Replies before files.** On production, turns ended 0.05 to 0.18 s after their last model
  call before workspaces were kept, and 0.26 to 1.25 s after it since: agentd stored the
  archive in the object store before it ended the run. It now ends the run first and stores
  the archive after that. The workspace is `saving` meanwhile, and the next turn waits for
  it, for at most `AgentConversationFilesSaveSec` after the turn's end. A replica that dies in
  between costs that turn the files of the last one: it starts from those before it and the
  messages. Runs outside a conversation end as before, because a follow-up needs the files
  at once.
  `agent_run_workspace_store_seconds` measures the storing.
- **Another version.** `PATCH` with `agent_version` moves the next turns; 0 is the
  version of a new conversation. A move is no run, so a gradual rollout does not count it:
  meanwhile 0 keeps the version the conversation has if it is one of the two, and is the old
  one otherwise. The first turn on a version starts a new session of the harness: a
  resumed one holds the old version's instructions, and its prompt would not have the new
  ones. It gets the workspace, and the messages as history. A conversation that a customer
  started keeps its version.

Replies before files have a switch, `FAAS_AGENTD_REPLY_BEFORE_FILES` (agentd, off): an apid
or agentd of the release before this one does not wait for a `saving` workspace, and would
start the next turn without the files. Turn it on once every apid and agentd runs this
release. The rest has no switch. Older replicas ignore the new columns: until they are
replaced, a waiting message may start from a replaced turn's files.
