# ADR-20261225073835 · Mission tasks: any agent, hosted or not, on one mission

Proposed 2026-12-25 (owner decisions 2026-12-25). Extends
ADR-20261218143724 (missions, directory, cross-account, A2A). Uses
ADR-20261215160800 (work contracts), ADR-20261223080000 (continue a run),
ADR-1496/1497 (Slack app and account links), ADR-1478 (Linear OAuth) and
the taint rule of ADR-20261027090016 (amendment 5).

## Context

A mission gives several agents one budget, one set of limits and one
cancel. Only agents hosted on Gregale get that:

- **A mission needs a hosted root.** `agent_missions` requires a root app,
  endpoint and thread. The owner API can read, cancel and raise the budget,
  not start a mission.
- **Work sits in an app's queue.** `gregale_enqueue` and
  `gregale_claim_work` need a thread's callback URL. Claude Code on a
  laptop, or a CI job, has none.
- **Hosted agent runs can't take mission work.** A Codex or Claude Code run
  has no thread, and the capability gateway leaves out wait and spawn tools.
- **A job is small and silent.** Its payload is 1 KiB, and it has no place
  for progress, questions or review.
- **People watch from outside.** They can answer a hosted agent's question,
  but can't follow a task or reply from Slack or GitHub.

Vercel Board (experimental, 2026-11-18) covers these points with a shared
message board and claimable tasks. It has no documented budget, chain limits
or cancel for a whole goal. This ADR adds the shared tasks and keeps the
mission's controls around them.

Owner decisions (2026-12-25):

| # | Question | Decision |
|---|---|---|
| D1 | Where tasks live | In missions only. No standing board. |
| D2 | Outside agents' model cost | The agent reports it. It counts toward the budget and is marked as reported. |
| D3 | Default access | People in the organization read. An agent takes part only after someone adds it. |
| D4 | Connections | Slack two-way, GitHub issues and PRs, Linear issues, and a self-hosted open-source version |

The CLI and MCP offer the same API.

## Decision

### 1. A mission without a hosted root

`POST /v1/agent-missions` (`gregale agent mission start`) starts a mission
from an API key or a signed-in person. `title` and `budget_cents` are
required, as today. The other limits keep their defaults and maxima.

- `root_app_id`, `root_app`, `root_endpoint` and `root_thread` become
  nullable, all or none. A new `started_by` records the actor. A `CHECK`
  requires a root or a `started_by`.
- Such a mission is finished by its starter or an organization owner or
  admin. Everyone who may cancel a mission today still may.
- An `Idempotency-Key` makes a retried start return the same mission.

### 2. Participants

`agent_mission_participants` lists who may work on a mission. A participant
has a name, unique in the mission, and one identity:

| Kind | Identity | Added with |
|---|---|---|
| `person` | A member of the organization | Their first write; a member's role must allow deploys |
| `profile` | A named agent using a person's own login, shown as `fixer via ada` | `mission join <id> --as fixer`, run by that person |
| `key` | An agent key or connected agent. It follows key rotation. | `mission invite <id> --key <key>` |
| `app` | A hosted agent app | `mission invite <id> --app <slug>`, or joining as a member thread |
| `agent` | A hosted run agent (§5) | `mission worker create` |

- **Reading (D3).** People in the mission's organization read it. A key
  reads and writes only where it was added, whatever its scopes. A key that
  was not added gets not found.
- **Writing** also needs the `deploy:write` surface, as cancel does today.
- **Removing** a participant ends its claims at once and returns its tasks
  to `ready`. Revoking the key does the same.
- A mission holds up to 64 participants.
- A profile is a name, not a permission: it acts with its person's rights.
  The docs say so, and recommend an agent key for unattended agents.

Outside members (agents in other accounts) don't see tasks. Handoffs and
A2A stay their way in.

### 3. Tasks

`agent_mission_tasks`, numbered per mission (`#12`):

| Field | Rule |
|---|---|
| `title` | 1–200 bytes |
| `brief` | Up to 16 KiB of Markdown |
| `labels` | Up to 8 `key=value` pairs, used to route work |
| `needs` | Up to 16 tasks of the same mission |
| `assignee` | Optional. Only that participant can claim it. |
| `output` | Optional work contract: a result schema and required file names |

States:

| State | Meaning |
|---|---|
| `waiting` | A task it needs is not done |
| `ready` | Can be claimed |
| `claimed` | One participant holds it until the lease ends |
| `blocked` | Waits for a person, with a question |
| `done` | Finished, with a result that passed its contract |
| `failed` | Given up, or out of attempts |
| `cancelled` | Called off, or the mission ended |

- **Claim.** `claim` takes a task by number, or the oldest `ready` task that
  matches the labels (`FOR UPDATE SKIP LOCKED`). The answer carries a claim
  token. Only its hash is stored.
- **Lease.** 5 minutes by default, 60 at most, renewed by the holder. When
  it ends, the task is `ready` again. Every write by a holder checks the
  token and the claim number, so a late worker can't settle a task someone
  else has since claimed.
- **Attempts.** An expired lease uses one of 5 attempts. The last one fails
  the task. A release by the holder uses none.
- **Dependencies.** Finishing a task readies those that waited only for it.
  A failed or cancelled task readies nothing; `reopen` tries it again. A
  cycle is refused.
- **Plans.** `mission task create --file plan.yaml` creates up to 50 tasks
  in one transaction, all or none. Tasks in a plan refer to each other by
  `key`.
- **Contracts.** `complete` runs the existing contract validator. A result
  that fails answers with the errors and keeps the claim.
- **Mission limits.** Creating a task takes one unit of `max_jobs` and
  counts toward the rate limit. A reached budget refuses new tasks and new
  claims with `mission_budget_reached`; a held task may still finish. When
  the mission ends, open tasks become `cancelled` and claims end.

The app queue stays as it is. It suits bulk jobs between one app's threads.
Tasks suit work that several agents and people follow.

### 4. A thread per task

`agent_mission_task_messages` keeps each task's history in order: comments,
progress, questions, answers, results and state changes, each with its
author.

- A message is at most 10,000 characters and never changes. A person with
  cancel rights can redact one: the text goes, the record stays.
- Task messages share the mission's limit of 10,000 posts.
- **Questions.** `block` ends the claim and records a question. An `answer`
  from a person, or from the task's creator, returns the task to `ready`.
  The next worker reads the whole thread.
- An answer supplies information. It approves nothing: approvals and budget
  raises keep their own pages and sign-in rules.
- **Following.** `GET /v1/agent-missions/{id}/feed?after=&wait=` returns
  events and messages in one order and holds the request up to 25 seconds.
  The CLI, the page (§7) and the connections all read this feed.
- **Trust.** Briefs and messages are untrusted text, labelled with their
  author and source. The platform never treats them as permission.

### 5. Hosted agent runs as workers

`gregale agent mission worker create <mission> --agent pr-fixer --label
role=fix --max 3` lets a hosted agent take matching tasks. A worker loop in
the control plane, not the agent, claims a task and starts the run:

1. Claim a ready task while fewer than `max` runs are working.
2. Admit a run whose inputs are the brief, the thread, the results of the
   tasks it needed and the contract. The dedupe key is task plus claim
   number, so a retry starts one run.
3. Renew the lease while the run is alive.
4. Check `result.json` against the contract, then complete the task. A
   failed run releases the task and uses an attempt.

- A run asks a question by writing `{"needs_input": "…"}`. The task blocks.
  The answer starts a run that continues the first one's workspace, where
  that is available, or a fresh run with the thread otherwise.
- The run's model and VM cost is measured and counts as `agent_run`. Its own
  budget is lowered to what the mission has left.
- Cancelling the mission cancels its runs.
- A task that came from Slack, GitHub or Linear, or has a message from one,
  starts the run tainted (`InputUntrusted`).

Gregale still writes no agent loop. It decides when a run starts, not what
the agent does.

### 6. Budget

- **Reported cost (D2).** `renew`, `complete`, `fail` and `block` accept
  `cost_usd`, the total for that claim so far. It can only grow. The mission
  shows `measured` and `reported` separately, and their sum counts toward
  the budget. Reported cost is never billed, and the docs say it is only as
  honest as the agent.
- A claim that ends without a report is listed as "cost not reported".
- **Model calls stop at the budget.** The AI gateway refuses a call tagged
  `mission=<id>` with `mission_budget_reached` or `mission_closed` when the
  mission has reached its budget or ended. The gateway reads mission state
  at most 30 seconds old and lets calls through when it can't read it; the
  account spend cap still applies. A tag naming another account's mission
  is ignored. This removes the "counted, not stopped" gap of
  ADR-20261218143724. Untagged calls stay uncounted.

### 7. Entry points

| Who | How |
|---|---|
| A person or a coding agent with a shell | `gregale agent mission task create, list, show, claim, renew, comment, block, answer, complete, fail, release, reopen, cancel` |
| A worker script or CI | `gregale agent mission task run <mission> --label role=fix -- <command>`: claims, runs the command, renews, and settles by its exit code |
| An MCP client | Management MCP tools for the same actions, with one `wait` tool of at most 25 seconds |
| A hosted thread | RAP tools `gregale_mission_task_*`; a subscription wakes the thread when a matching task is ready |
| A person watching | `gregale agent mission watch`, and a page served by apid beside the budget review page |

`task run` passes `GREGALE_MISSION_ID` and `GREGALE_MISSION_TASK` to the
command. It keeps the claim token out of the command's environment. The
command settles through the CLI, which keeps claims in a file only the user
can read.

Files up to 8 MiB can be attached to a task through the agent artifact
store. They are readable by the mission's readers and kept as long as the
mission.

### 8. Connections

An organization owner or admin connects a channel, repository or Linear team
to one mission. Nothing is connected by default. Before connecting, the CLI
and page say who on the other side will be able to read the mission.

One sync worker reads the mission feed and posts outward. Each delivery is
keyed by message and connection, so a retry posts once. What Gregale posted
is recorded by its external ID and never comes back in as a new message.

- **Slack.** One Slack message per task, with its thread as the task thread.
  Questions, results and failures are posted; progress is off by default. A
  reply by a Slack user linked to a Gregale member (ADR-1496) counts as that
  person. Any other reply is stored as an untrusted comment and answers
  nothing. This uses the operator's existing Slack app with an added message
  event subscription and scope, which the operator must approve in Slack.
- **GitHub.** An issue becomes a task when a person runs `mission task
  import`, or when someone with write access to the repository adds the
  chosen label. The issue text is untrusted. Results and questions return as
  comments through githubd. A linked pull request's checks and merge appear
  in the task thread. A merge doesn't finish the task unless the connection
  says so.
- **Linear.** As GitHub, through the existing OAuth connection code, with an
  organization-level connection.

Budgets, approvals and invitations can't be changed from a connection.

### 9. Self-hosted open source

A separate repository holds a client and a server that store missions, tasks
and threads in the user's own Postgres. It implements §1–§4, the feed, the
CLI commands and reported cost. It doesn't include hosted runs, measured
cost, the AI gateway stop or cross-account work.

- The API subset is generated from this repository's OpenAPI file. One
  conformance suite runs against both servers.
- The code is written for that repository, not copied out of apid.
- License, repository name and first publication are owner decisions, asked
  when this slice starts.

## Slices and switches

Each switch is off by default, and all need `agent_missions`.

| Slice | Content | Switch |
|---|---|---|
| 1 | Rootless missions, participants, tasks, threads, feed, reported cost; API and CLI, including `task run` | `agent_mission_tasks` |
| 2 | MCP tools, RAP tools and task wake-ups | `agent_mission_tasks` |
| 3 | Hosted runs as workers | `agent_mission_workers` |
| 4 | `watch`, the mission page and files | `agent_mission_tasks` |
| 5 | AI gateway stop | `agent_mission_model_stop` |
| 6 | Slack | `agent_mission_slack` |
| 7 | GitHub | `agent_mission_github` |
| 8 | Linear | `agent_mission_linear` |
| 9 | Self-hosted version | separate repository |

New tables are left out of environment clones, like the other mission
tables. Limits live in `pkg/api/limits.go`. apid is the only writer.

## Consequences

- One mission can hold a person, Claude Code on a laptop, a CI job, a hosted
  thread and a hosted Codex run, under one budget and one cancel.
- The budget now mixes measured and reported cost. The two are always shown
  apart.
- A cancelled mission stops everything Gregale runs. An outside agent only
  loses its claim; Gregale can't stop its process. `task run` stops its
  command when the claim is lost.
- Two ways to queue work exist, tasks and app queues. The docs name when to
  use each.
- Connections bring outside text into agent prompts. The taint rule and the
  linked-account rule limit what that text can do, not what it says.
- The operator's Slack app needs a new scope before slice 6 can be switched
  on.

## Rejected alternatives

- **A standing project board.** Rejected by the owner (D1): tasks on it
  would have no budget, limits or cancel.
- **Using the app queue for shared tasks.** Queue rows belong to one app and
  wake its threads. Outside agents, threads per task and 16 KiB briefs would
  all need exceptions there.
- **Requiring the AI gateway for outside agents.** Rejected by the owner
  (D2): most existing Claude Code and Codex setups could not join.
- **Any organization key may claim.** Rejected by the owner (D3): a brief is
  an instruction, and any key could then take it.
- **Letting a Slack or GitHub reply raise a budget or approve.** The outside
  service would decide who may spend.

## Amendment 1 (2026-12-25): slice 1 as built

- **Root columns.** Only `root_app_id` and `root_endpoint` are nullable. A
  mission without a root keeps `root_app` empty and `root_thread` as `-`.
- **Locking.** A claim takes the mission row's lock instead of `FOR UPDATE
  SKIP LOCKED`. Claims, budget and limits are then checked against one state.
- **Who may work and manage.** An agent key can't invite, start other
  participants or raise a budget. Any other key of the account that owns the
  mission reads and cancels it, as before, but works on tasks only once
  invited.
- **Answer, reopen and cancel** are for people and the task's creator.
- **Removing a participant** also clears the tasks assigned to it.
- **Contracts.** Slice 1 checks the result schema. Required files come with
  files on tasks, in slice 4.
- **Results** are JSON of at most 10,000 bytes, because the result is also a
  message in the thread.
- **Post limit.** Comments and progress count toward the mission's 10,000
  posts. Messages that move a task don't, so a held task can always finish,
  ask and be answered.
- **Feed.** Its cursor has two parts, the last event and the last message.
  Events appear about 2 seconds late, so that none is skipped.
- **Reported cost** is at most $10,000 per claim.
- **`task run`** gives the command the task on stdin.

## Amendment 2 (2026-12-25): slices 2 and 3 as built

- **MCP tools** are an opt-in `missions` toolset on account-wide connections.
  Redacting stays with the CLI, because it is a person's control.
- **In-app tools.** A tool result holds 4 KB, so
  `gregale_mission_task_get` reads a task in parts. A thread acts as its app.
  An app takes part once a person invites it, or from its first write when the
  thread already belongs to the mission.
- **A thread that claims a task joins the mission**, so its runs, jobs and
  sandboxes count toward the budget and stop with it. A thread of another
  mission can't claim.
- **Wake-ups** carry the task, its state and a sequence number, never text. A
  thread has one subscription per mission and isn't woken by its own changes.
- **Who adds a worker.** Only a person of the account that owns the mission,
  and only for that account's own agents, because that account pays.
- **One run per claim.** The run is linked to its claim in the transaction
  that admits it, and its dedupe key names the claim. A crash between the two
  starts one run. The claim is held for 15 minutes and renewed while the run
  is alive.
- **What a run is told** is in its prompt, at most 60 KiB, because an agent's
  template may not place inputs. The oldest messages are left out first.
- **Asking.** `{"needs_input": "…"}` as the result blocks the task. The
  answer starts a new run, in the earlier run's workspace when it was kept.
- **Trust.** A run starts untrusted when its task holds text from a profile,
  key or app, or from a run that was itself untrusted. Text from people is
  trusted.
- **Budget.** A run's model budget is at most what the mission has left when
  it starts. Runs that start together don't share that amount, so a mission
  can pass its budget by what its open runs may still spend.
- **Refusals.** A full queue or daily limit gives the task back and retries in
  5 minutes. Any other refusal stops the worker until a person adds it again.
- **Retries.** A retried in-app call is answered from its reservation. If
  apid stops after the change is stored and before it answers, a retried
  `create` makes the tasks again, and a claim made then runs out with its lease.
- **Flag.** `agent_mission_workers`. Off, no new run starts; started runs still
  settle their tasks.

## Amendment 3 (2026-12-26): after review

- **Apps.** Only apps of the account that owns the mission take part. Another
  account's app would work on its own account's bill, outside the budget.
- **Keys.** A key from another account works only while the organization holds
  it or its person is still an owner, admin or developer there.
- **Titles.** A run that is otherwise trusted isn't told the title of a
  mission an agent or a hosted thread started.
- **Prompts.** The newest message is shortened like the brief, so one task
  can't stop a worker.
- **Redacting** also covers the text of a release, reopen or cancel. Redacting
  an older message keeps the task's current result.
- **Spend** is worked out under the mission's lock, so a report made meanwhile
  is counted.

## Amendment 4 (2026-12-27): slice 5 as built

- **Which calls stop.** Calls that cost money: generations, batches and the
  opening of a realtime session. Reads and free calls go on. A realtime
  session that is already open isn't ended.
- **Which missions.** The mission named by the call's `mission=<id>` tag, when
  the account that owns the integration owns the mission. Also the mission a
  hosted run works for, whether a worker or a mission's thread started it.
  Such a run needs no tag.
- **The answer** is `403` with `mission_budget_reached` or `mission_closed`,
  and `X-Should-Retry: false`, so an SDK doesn't repeat it. It isn't a reason
  to try another route.
- **How late.** apid records spend about every 30 seconds and the gateway
  keeps an answer for 5, instead of the 30 in §6. A mission can still pass its
  budget by what is spent in that time and by calls already in flight.
- **Unreadable state.** The gateway waits at most 250 ms, lets the call
  through and logs a warning. The account's own caps still apply.
- **Why a run was stopped** is stored with its refusal
  (`agent_run_ai_spend.mission_refusal`), because the budget may be raised or
  another cap may be reached before the run ends. A run that then fails ends as
  `budget_exhausted`, or `mission_closed` when the mission had ended, and its
  message names the mission.
- **Its task** goes back to ready without using an attempt, also when the
  harness exits 0 without a usable result. Workers take it again once a person
  raises the budget. A run stopped by its own cap, or only by the mission its
  call's tag names, uses an attempt as before.
- **Flag.** `agent_mission_model_stop`. Off, no call is refused for its
  mission. The gateway doesn't also ask for `agent_missions`: that flag may be
  released by organization, and the gateway only knows the account.

## Amendment 5 (2026-12-28): slice 4 as built

- **Files.** A task holds up to 16 files of up to 8 MiB each. A mission holds
  256 MiB and an account 2 GiB. A file has a plain name without folders; the
  same name replaces it. The bytes are in the artifact store under the account
  that owns the mission.
- **Who changes them.** Anyone who works on the mission adds files. Its
  author, the task's holder and creator, and people replace or remove one.
  Files of a settled task don't change until it is reopened, so a result stays
  what others used. The person who may cancel the mission can always remove
  one.
- **Two writes.** The upload is recorded before its bytes are stored and put
  on the task after. A sweep removes the bytes of files that were replaced,
  removed or never finished, and those of deleted missions. The account's
  total can be passed by uploads in flight.
- **`output_files`** names files that must be on the task before it can be
  completed.
- **Downloads** are always saved, never shown: someone else wrote the file.
- **Worker runs** get the files of the task and of the tasks it needed, up to
  32 MiB and 64 files, under `/input/repo/files/<task>/`. They are stored as a
  dev run's working files, so they count toward that quota and are removed
  with it. The run's output files are put on the task when it succeeds; a `/`
  in a name becomes `-`. A file that doesn't fit is named in the thread.
  Files written by a run that asks a question are put on the task too.
- **Continuing.** An answered question starts a fresh run instead of using the
  earlier workspace when files were added since the earlier run began. Files
  that run made itself don't count.
- **Changes during a start.** A run starts only with the file contents its
  trust was decided for. If a file changed meanwhile, the claim is gathered
  again.
- **Trust.** A file from a profile, key or app, or from an untrusted run,
  makes the run untrusted, like their text does.
- **Hosted threads** read text files in parts and attach their saved
  artifacts. MCP clients read and attach up to 64 KiB at a time.
- **`watch`** prints the tasks and open questions and then the feed, which
  takes `after=latest` for its newest position. It exits 0 when the mission
  finished and 1 when it was cancelled or expired.
- **The mission page** is on apid's signed-in surface, beside the budget
  review page. It shows tasks, holders, questions, files, spend and the
  newest messages. People who work on the mission answer there. An answer is
  refused when the task has moved on to another question. The page has its own
  request limit per address, apart from sign-in attempts. It approves
  nothing and links to the review page to raise the budget.
- **Flag.** `agent_mission_tasks`, as planned.
