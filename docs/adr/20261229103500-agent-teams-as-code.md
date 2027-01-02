# ADR-20261229103500 · Agent teams in gregale.yaml

- **Status:** accepted; slices 1 to 4 built, off behind `agent_teams` (owner decisions D1–D4 below, 2026-12-29)
- **Related:** [ADR-20261225073835](20261225073835-mission-tasks-for-any-agent.md)
  (mission tasks), [ADR-20261223120000](20261223120000-agents-as-code.md)
  (agents as code), [ADR-20261224190100](20261224190100-agent-run-results.md)
  (run results), [ADR-20261107180000](20261107180000-one-config-file.md)
  (one config file)

## Context

A mission can already hold several agents: tasks with dependencies, hosted
agents as workers, questions, files, one budget and one cancel. Putting one
together is manual. Someone starts the mission, adds each worker, creates the
tasks and finishes the mission, every time.

- Nothing in the repository says which agents form a team or what each does.
- A worker runs its agent's released version at the time of the claim. A
  release in the middle of a mission changes the team while it works.
- A schedule, pull request or webhook starts one agent, never a mission.
- A reviewer can say no, but nothing sends the work back.
- An agent run can't add tasks, so it can't split work.

## Owner decisions

- **D1.** The file lists the starting tasks. A planner task can add more, up
  to a limit in the file.
- **D2.** Members can be agents of the same file, other agents of the account,
  and agents hosted elsewhere.
- **D3.** A team starts by command, API, schedule, pull request or webhook.
- **D4.** Rejected work goes back with the checker's comments, for a limited
  number of rounds. After the last one a person is asked.

## Decision

A team is a template for a mission. Starting it creates an ordinary mission
with its workers and tasks in one transaction. The mission's limits, budget,
page, feed, files and cancel apply unchanged.

### 1. The `teams` section

```yaml
teams:
  - name: fix-and-review
    budget_usd: "5"
    deadline: 6h
    members:
      - { agent: planner }
      - { agent: fixer, max: 3 }
      - { agent: security-reviewer, shared: true }  # released by another app
      - { outside: tester }                         # an invited agent
    tasks:
      - key: split
        agent: planner
        brief: agents/briefs/split.md
        plan: { agents: [fixer], max_tasks: 8 }
      - key: combine
        agent: fixer
        brief: agents/briefs/combine.md
        needs: [split.tasks]
      - key: review
        agent: security-reviewer
        brief: agents/briefs/review.md
        reviews: combine
        approve: { pointer: /verdict, equals: approved }
        rounds: 3
      - key: try-it
        agent: tester
        brief: agents/briefs/try.md
        needs: [review]
    result: combine
    triggers:
      - github: pull_request
        repository: acme/shop
        actions: [opened, synchronize]
```

- `brief` is a file in the source root, under the rules of an agent's
  `prompt`. Briefs are not templates. What the team was started with reaches
  each run as a separate `inputs` value in its task, so outside text never
  becomes part of a brief.
- A task can also set `result_schema` and `output_files`, as today.
- `budget_usd` is required, parsed as an exact decimal.
- A single last task is the team's result. With several, `result` names one.
- Unknown keys, unknown members, cycles and unused members are refused.
  `gregale agent validate` runs these checks offline.

### 2. Members (D2)

| Member | Version it runs |
|---|---|
| An agent of the same file | The one the team's deployment pins |
| `shared: true` | The account's released version when the team starts |
| `outside: <role>` | Not Gregale's to choose |

- **Versions are fixed when the mission starts** and stored on its workers, so
  a release or rollback never changes a team that is working. The runs count as
  `version_fixed`, outside a gradual rollout.
- `shared` is written out because another app can then change this team
  without a release here. Without it, a name missing from the file is an error.
- **An outside role is filled by a person, never by a deploy.**
  `gregale agent team invite <team> --role tester --key <key>` stands for all
  later missions of the team until it is removed or the key is revoked. A pushed
  file therefore can't give a key access to anything.
- A start with an unfilled role is refused and names the command.

### 3. Release and rollback

- Each distinct definition is an immutable `agent_team_versions` row. The
  deployment pins name to version in a new column, `deployments.teams`, with the
  guard and carry-forward rules of `deployments.agents`. It is a separate
  column because every reader of `agents` treats its values as agent versions.
- The live team is derived from the serving release, as for agents.
- A preview has the team but never its triggers. A person can start it there.
- A name belongs to one app per account. Removing the team from the file stops
  new starts; open missions go on.

### 4. Starting a team (D3)

`gregale agent team run <name> [--input JSON|@FILE] [--budget USD]`, and
`POST /v1/apps/{slug}/agent-teams/{name}/missions`. An `Idempotency-Key` makes a
retry return the same mission. `--budget` can only lower the file's amount.

- The mission belongs to the app's account, with the app's organization as
  readers. Starting needs what starting an agent run needs.
- Adding workers by hand stays limited to people. Here the release is the
  consent, as it is for a single agent's triggers.
- **Triggers** have the fields of agent triggers and become generated
  workflows named `gregale.team.<team>.<kind>`. Their one step starts the
  mission and ends. It doesn't wait: a team may wait days for a person, and a
  step waits 24 hours at most.
- `overlap` therefore looks at the team's open missions, not workflow runs:

| `overlap` | Does | Default for |
|---|---|---|
| `skip` | Starts nothing while a mission of this trigger is open | schedule |
| `replace` | Cancels the open mission of the same pull request first | pull request |
| `allow` | Starts another, up to the limit of open missions | webhook |

- Missions started by a pull request or webhook are untrusted input, so every
  run in them starts tainted.
- A pull request mission gives each hosted run the checkout and pull request
  files of that commit. Today a run has either a checkout or source files
  (`agent_runs_source_check`), and task files use the second. Task files
  therefore move to their own input, unpacked at `/input/files`. Hosts and
  guests that don't know it get no such run.

### 5. Planner tasks (D1)

- A task with `plan` returns `tasks` in its result: `title`, `brief`, `agent`
  and optionally `key` and `needs` among themselves. The result is checked,
  and the tasks are created, in the transaction that completes the planner. An
  invalid plan uses an attempt and tells the next one why.
- `agent` must be in `plan.agents`. `max_tasks` is required, 20 at most. An added task can't
  plan again.
- `needs: [split.tasks]` waits for every task `split` added. It is stored as
  the planner's number, not as a list, so the 16-task cap on `needs` doesn't
  apply. A plan with no tasks lets it start at once.
- Briefs from a planner are agent text. They taint a run when the planner's
  own run was tainted, as other agent text does today.

### 6. Rework (D4)

- `reviews: combine` makes a task the check of another. It needs that task,
  and passes when its result meets `approve`, with the checks of agent test
  cases (`equals`, `contains`, `exists`).
- **Rejected:** in one transaction the reviewed task opens again with the
  checker's result as a comment, and the check waits for it. An agent with
  `keep_workspace` goes on in its earlier files.
- **After the last round** the check is blocked with a question. A person can
  answer with advice, which gives one more round, or accept the work with
  `gregale agent mission task accept`. Only a person can accept.
- Rounds are counted apart from attempts, which are for failures. Default 3,
  10 at most. The mission's budget still applies to all of them.
- A task that needs a reviewed task without needing its check is refused at
  validation: it would use work that may still be sent back.
- One task has one check.

### 7. End

- The mission finishes itself when every task is done. Its result is the
  result task's.
- `deliver` on the team sends that result with an agent's delivery types. It is
  queued when the mission finishes, so nothing is delivered before review.
  The result task must then belong to a hosted agent.
- Members' own `deliver` settings don't apply to a team's runs. Otherwise each
  round would post, and a delivery without a target would refuse the run.
- **A person is told** through the channels of the budget notice when the
  team asks a question, when a failed task leaves nothing that can go on, and
  when an outside task has been ready for an hour. The mission stays open for
  an answer or `reopen` until its deadline.

## Slices and switches

`teams` is refused as unknown unless the account has the new flag
`agent_teams`. It also needs `agents-as-code`, `agent_mission_tasks` and
`agent_mission_workers`.

| Slice | Content |
|---|---|
| 1 | The section and `validate`, storage, pins, fixed versions, `team run` and the API, same-file and shared members, automatic finish, notices |
| 2 | Planner tasks and rework |
| 3 | Triggers, overlap, checkout together with task files |
| 4 | Outside roles with standing invitations, team `deliver` |
| 5 | A starter, a journey and the customer guide |

Limits live in `pkg/api/limits.go`: teams per manifest, members, tasks, added
tasks, rounds, triggers and open missions per team. apid is the only writer of
the new tables; schedd starts a triggered mission through the agents store, as
it admits agent runs today. New tables are left out of environment clones.

### As built in slices 1 and 2

- `outside` is still an unknown key, so a file that uses it is refused instead
  of half understood.
- A team with several last tasks needs `result`. When the one last task is a
  check, the team's result is the work it checks.
- A task that plans can't be reviewed, because its tasks start before a check
  could send it back. A check can't plan and can't be checked.
- A planner that already added tasks can't be reopened: they would stay
  next to the second plan's.
- Only a person answers, accepts or cancels a check. An agent that acts under
  a profile of a person's login can't. Otherwise a team could end with work
  that nobody approved.
- A check without a result is a failed attempt, not a rejection.
- Opening checked work again restarts its check in any state but cancelled, and
  ends a running one, which read the old work. While a check waits for a
  decision, only a person can open the work again.
- Whoever may manage the mission can start the team's members in it again,
  also when another account owns the app. The release agreed to their bills.
- When a member is removed, a person is told about its ready tasks. The other
  members don't take them, and adding the agent again does.
- A mission that an API key starts is untrusted input, as a pull request's is.
  A signed-in person's start is trusted.
- An `Idempotency-Key` belongs to one team of one app. With other inputs, title
  or a higher budget it is refused. Starting the same team again without it
  always makes a new mission.
- A person is told once per cause: a question (including a check that used up
  its rounds), a ready task whose agent can't start, and a failed or cancelled
  task that leaves nothing that can go on. The message names the task but
  leaves out what an agent wrote.
- Starting needs the organization role that may deploy the app. Reading the
  app's teams needs the role that may read it.

### As built in slice 3

- **No new guest input.** §4 expected one. A run's start frame can already
  carry files for `/input/files`, which conversations use. A pull request
  run's task files travel that way next to the checkout: 40 files and 10 MiB
  at most. Files that don't fit are named in the prompt as left out, as before.
  apid still stores them as an input image, and agentd unpacks it.
- `agent_runs_source_v2_check` allows a checkout and source files on one run.
- **Comments start no team.** `github` can only be `pull_request`.
- **Overlap for a pull request** looks at every open mission of that pull
  request that a trigger of the team started; for a schedule or webhook, at
  those of the same trigger. `replace` works only for pull requests. Workflow
  runs can start out of order, so an event older than one that already started
  the team for its pull request starts nothing. GitHub's `updated_at` orders
  them, which `pull_request` events now carry, because an event can arrive late
  or be replayed.
- A team has at most 20 open missions through triggers, counting those people
  started. Then the workflow run fails and says so. A start by hand has no such
  limit.
- A workflow run starts one mission at most, however often its step is tried.
- **Large events:** a trigger's inputs can have 256 KiB, as an agent's can.
  Above the 16 KiB of a start by hand they are not in the prompt: runs get them
  as `team-inputs.json`, next to their tasks' files.
- A comment request (`@gregale <agent>`) never goes on from a mission task's
  run. It did other work, and leaves no changes to deliver.
- One endpoint starts one trigger, across the agents and teams of a file. Each
  trigger counts as a workflow of the app. A schedule's `inputs` have the
  16 KiB limit of a start by hand.
- Previews release their teams without triggers.
- While `agent_teams`, or a flag missions with hosted agents need, is off for
  the account, a trigger's workflow run ends
  without a mission and says why.
- The mission's actor is the app's account. What the trigger read stays
  untrusted, which `agent_mission_teams.untrusted` records.
- A missed schedule of a team doesn't raise the alert that an agent's does.

### As built: `deliver`

- **The deliveries belong to the run that did the result task.** The mission's
  finish inserts them in the same transaction, as choosing a winner does for a
  fan-out, and the existing workers send them. There is no new table. That run
  has already ended, so its state doesn't change.
- That run is told what will be sent, and its repository changes are kept for
  the pull request. They are also a file of the task, so a check can read them.
- A comment belongs to the team and pull request, not to the agent that wrote
  it. A later mission updates it, also when another member does the result task.
- Comments, reviews, checks and pull requests need a `github: pull_request`
  trigger in the file, and are skipped when the team starts another way.
  Previews leave them out. They look up bucket names in the production app, as
  agents do.
- A mission lists every delivery. `skipped` is worked out when it is read:
  `no_pull_request`, `no_agent_run` (a person or an invited agent did the result
  task), `result_redacted` or `finished_early`.
- Redacting the result before the team finishes stops every delivery, because
  the run still has the original.
- A run that goes on in a kept workspace lists only the files it changed. A
  bucket therefore also gets the unchanged files of the runs it went on from.
- **Limits:** taking a file off the result task doesn't take it out of the
  deliveries, which read the run's files. A failed delivery is shown but raises no notice, which would need
  a migration. A task's result has 10,000 bytes at most, so a review has too.
  Work that is sent back starts from a new checkout unless the agent keeps its
  workspace.
- agentd and apid must be released together. An older agentd doesn't keep the
  repository changes, so the pull request fails with `changes_unavailable`.

### As built: outside roles

- **Who fills a role:** an API key (`gregale agent team invite`) or a person's
  own login (`gregale agent team join`), which acts under the role's name as a
  profile. Only a person can change it. Inviting again replaces the earlier
  one. Open missions keep who they started with; `gregale agent mission revoke`
  takes an agent out of one.
- One key has one role of a team, because a mission knows a key once. When that
  key also starts the team, it takes part only under its role.
- **Checked at every start:** the key must be live, and belong to the app's
  account, its organization, or a member who may work there. Otherwise the
  start is refused (`agent_team_role_open`), by hand or by a trigger.
- A role can only be filled once a release has it. A preview is an app of its
  own, so its roles are filled apart: a pull request can't send briefs to the
  agents of production.
- An outside agent can do any task, also plan or check. What it writes is
  untrusted, so hosted runs that read it start tainted.
- `deliver` is refused at validation when an outside role does the result task,
  because deliveries read a hosted run's files.
- `gregale agent team serve <team> -- <command>` runs a command for each task,
  in every open mission of the team, until it is stopped. Listed missions now
  name their team, which is how it finds them.
- The notice after an hour is sent once per time a task becomes ready.
- schedd starts triggered teams, and meterd words the notice, so both are
  released with apid. An older schedd refuses to start a team with an outside
  role.

## Consequences

- A team is reviewed, released and rolled back like code.
- A shared member can still change between two missions of the same release.
- A mission can pass its budget by what its open runs may still spend, as
  today. More workers at once make that larger.
- Rework and planning make cost depend on the agents. The budget is the only
  hard stop, which is why it is required.
- Slices 1 to 3 change only the control plane. Slice 3 found that the run's
  start frame already carries files, so guests and hosts stay as they are.

## Rejected alternatives

- **Teams as stored workflows.** Workflows have steps and joins, but no
  claims by outside agents, threads, questions, files or shared budget.
- **A lead that writes every task.** Rejected by the owner (D1): cost and steps
  would be hard to predict or test.
- **Granting an outside key in the file.** Anyone who can push would then
  choose who joins.
- **Keeping the triggering workflow open until the team ends.** Its 24-hour
  limit would end a team that waits for a person.
