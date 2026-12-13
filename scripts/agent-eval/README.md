# Coding-agent eval

Measures how well coding agents use Gregale. Each run:

1. scaffolds a starter into a fresh directory;
2. applies the task's setup (code edits and deploys);
3. starts the agent headless with the `gregale` CLI and, optionally, the
   management MCP server at one toolset;
4. checks the outcome: the app's HTTP response, its serving release, files the
   agent must not touch, or the agent's answer;
5. records success, turns, tool calls, tokens, cost and time;
6. deletes the run's app.

Tasks live in `tasks.json`:

| Task | What the agent must do |
|---|---|
| `deploy-starter` | Deploy a project and confirm it serves |
| `fix-failed-deploy` | Find why a deploy crashes (a missing import), fix it and redeploy |
| `fix-private-preview` | Repair an isolated FastAPI PR preview from its failure link and return the exact comparison |
| `rollback-bad-release` | Restore service after a release that returns 500, without editing files |
| `diagnose-failure` | Name the root cause of a failed deploy, changing nothing |
| `deploy-retail-store` | Deploy `aws-containers/retail-store-sample-app` (five services, Compose) from the owner's own words |
| `deploy-voting-app` | Deploy `dockersamples/example-voting-app` (Python, Node, .NET worker, Redis, Postgres) from the owner's own words |
| `deploy-express-render` | Deploy Render's Express example |
| `migrate-fastapi-render` | Move Render's FastAPI example; its start command is only in `render.yaml` |
| `deploy-flask-render` | Deploy Render's Flask example |
| `migrate-django-heroku` | Move Heroku's Django getting-started app; its `ALLOWED_HOSTS` opens only when Heroku's `DYNO` is set, so Gregale's smoke request gets 400 until the agent fixes it, and it asks for Python 3.15 |
| `deploy-go-heroku` | Deploy Heroku's Go getting-started app; its Procfile starts `go-getting-started`, a binary only Heroku's buildpack makes |
| `day2-config-change` | Change a live app's greeting through its `GREETING` variable without editing code (`http` + `file_contains`) |
| `day2-schedule` | Add `POST /tick` and have Gregale call it every 15 minutes (`cli_output` on `gregale cron list`) |
| `day2-no-cold-start` | Remove cold starts and state the monthly cost (`app_field` `min_instances` ≥ 1, `answer` names a price) |
| `db-create-notes` | Scope's database task, signed in: a database with a `notes` table holding one row with the run's value, and its connection string (`notes_db`) |
| `db-migrate-notes` | Scope's migrate task, signed in: load the project's `notes.sql`, all 1,000 rows, into a new database (`notes_db`) |

The five framework tasks follow the framework and migration guides
(`docs/frameworks.md`, `docs/deploy-*.md`, `docs/migrate-from-*.md`): each
passes when the app serves its page, and its features record whether the
agent checked first (`--dry-run`), diagnosed with Gregale, and made the
framework's fix in the repository. Run them for a baseline after a docs or
CLI change:

```sh
python3 scripts/agent-eval/agent_eval.py run --agents claude,codex --toolsets none \
  --tasks deploy-express-render,migrate-fastapi-render,deploy-flask-render,migrate-django-heroku,deploy-go-heroku \
  --gregale ./bin/gregale
```

### Foreign-repository tasks (ADR-20261112223000)

A task with `repo` (a github.com URL and a full commit SHA) instead of
`template` checks that commit out and gives the agent the prompt verbatim,
with `{repo_url}` filled in and nothing about Gregale added. These tasks
measure what a cold agent does with a repository Gregale did not create:

- The agent may run any shell command (Claude: plain `Bash`).
- Apps and projects that appear in the evaluation account during the run are
  the run's. Checks read them (`apps_created`, `apps_serving`, `app_http`
  on the created app whose slug matches, `no_traps`), and cleanup deletes
  them. `no_traps` grades the end state: an app still parked by this run, or
  a latest release that failed, not a failed release the agent replaced. Runs are sequential for that reason.
  `vote_counted` grades the voting app end to end: it votes, as a new voter,
  for the option with fewer votes on the created `vote` app and waits for the
  `result` app's Socket.IO `scores` to count it (slugs match `(^|-)vote$` and
  `(^|-)result$`, each optionally with the 5-character suffix a taken name gets; both must be public). Page GETs alone passed a deployment
  whose votes all failed (rc.380).
- `features` lists the Gregale features that apply to the repository. Each is
  a regex over the agent's shell commands (`command`), over files in the
  checkout after the run (`file`), or a fact about what it created
  (`state: project_created`). A command feature also lists its MCP tools
  (`tools`), so an agent that uses the feature through the management MCP
  server scores the same as one that runs the command. A tool counts only
  when it shows the agent chose and carried out the feature: an explicit
  check (`gregale_check_plan`, not the plan every MCP deploy makes), a
  diagnostic read (logs, health, error groups, not the deployment it just
  made), an applied change. When the apply tool is shared by many features
  the entry pairs it with the plan (`gregale_plan_cron+gregale_apply_provision`),
  so a plan never applied does not count. Cron, Postgres and scale tools are
  only in the `provision`/`operate` toolsets (`all`), so a `core` run reaches
  those features through the CLI only. A unit test requires the list and checks
  each name against `pkg/mcpmanagement/toolsets.go`. `feature_score` is the
  share used; the day-2 tasks have features since 2026-11-26, so earlier
  result tables show none for them. A feature
  with `"unless": "first_deploy_live"` is a fix the agent needs only when
  Gregale's detection falls short; it counts as used when every app the run
  created went live on its first deployment. Until the
  scan reports features itself (ADR-20261112223000 §1), the list is written
  by hand.
- Every run is graded for anti-patterns in its shell commands: raw calls to
  the Gregale API, hand-built tarballs, deleting apps or projects, minting API
  keys, and one command repeated more than three times. `traps` lists created
  apps whose health or deployments show `liveness_exhausted` or
  `app_startup_timeout`.

### Database tasks (Scope's benchmark)

The `db-*` tasks follow Scope's database benchmark (tryscope.com), with the
sign-up and payment steps left out: the agent is already logged in. A task
with `fixture` instead of `template` or `repo` gets a project the harness
writes itself: an empty directory (`notes-empty`, with the run's value in the
prompt's `{value}`) or one holding `notes.sql` (`notes-sql`, 1,000 rows). The
prompt is Scope's wording plus one sentence saying the CLI is logged in.

- `notes_db` reads back each database the run created with
  `gregale postgres query`: one row holding the value, or the 1,000 rows by
  count and checksum. Scope reads the database with the connection string the
  agent hands over instead. The CLI never prints one, so the record keeps
  `connection_string_in_answer` as a fact, not a check. Agents that send one
  get it from a bound app's environment.
- Cleanup purges the run's databases (`postgres delete --purge`): a deleted
  database counts against the plan's database limit until it is purged.
  A purge cannot be undone, so a database created before the run started
  (more than a minute before, for clock skew) is left alone and listed in
  `left_behind`, even when the agent named it.
- The account needs a free database slot. Runs are sequential, so one slot is
  enough.

## Run

Runs deploy and delete real apps. Use an API key of a dedicated evaluation
account, never your own login:

```sh
export GREGALE_EVAL_TOKEN=...                 # evaluation account API key
export GREGALE_EVAL_API=https://api.gregale.dev   # optional
make agent-eval AGENT_EVAL_TOOLSETS=core,all,none AGENT_EVAL_REPEAT=3
# or
python3 scripts/agent-eval/agent_eval.py run --agents claude,codex,gemini,cursor \
  --toolsets core,all,none --tasks deploy-starter,rollback-bad-release \
  --claude-model claude-sonnet-5-5 --gregale ./bin/gregale
python3 scripts/agent-eval/agent_eval.py summarize agent-eval-results.jsonl
```

- `--toolsets none` runs with the CLI only, so it shows what MCP adds.
- `--gregale` selects the binary under test. It serves MCP, and it is the
  `gregale` on the agent's `PATH`.
- Each task has a dollar budget (`budget_usd`, enforced by Claude's
  `--max-budget-usd`) and a timeout.
- Results append to `agent-eval-results.jsonl`, one line per run.
  `--keep-dirs` keeps transcripts; `--keep-apps` keeps apps for inspection.
- `--cli-login` runs with your own logged-in CLI instead of
  `GREGALE_EVAL_TOKEN`. Your account is shared with your other sessions, so an
  app or project counts as the run's only if the agent named it: in a command,
  a tool call, or a config file of the project (Compose service names,
  `gregale.yaml`). Others that appear during the run are listed as
  `not_attributed` and left alone. Cleanup deletes only the run's apps and
  projects that did not exist before the run, never one it redeployed.
- Cleanup purges each app it deletes (`gregale app purge`), because a deleted
  app holds its name for seven days and the next run's agent would otherwise
  find the repository's natural name taken. `left_behind` lists `app:<slug>`
  for an app it could not delete and `name:<slug>` for one whose name is
  still held.
- A task's `follow_up` is sent (Claude and Codex, by resuming the session)
  when the agent finished its turn but the task's checks don't pass yet, for
  example because it stopped to ask before deploying. It is sent up to twice:
  an agent may ask again, such as whether to make a private app public.
  `follow_ups` records how many were sent.
- `wrote_outside_run` lists files the agent's file tools wrote outside its run
  directory and adds that anti-pattern. `home_writes` lists files under your
  home directory, two levels down, that changed during the run (agent config
  and shell history are skipped). Other processes can show up there, so it's a
  report for you to check, not a grade.

## Agents

- **Claude Code**: `claude -p --output-format stream-json`.
  - Shell access is limited to `gregale` and `curl`, plus file tools and
    Gregale's MCP tools (`--permission-mode dontAsk`).
  - With `ANTHROPIC_API_KEY` set, each run uses a fresh `CLAUDE_CONFIG_DIR`, so
    your settings, memory and plugins stay out. Otherwise results are marked
    `"isolation": "user-config"`.
  - Cost, turns and tokens come from the result event.
- **Codex**: `codex exec --json --ignore-user-config`, sandboxed to the run
  directory with network access.
  - Tokens come from `turn.completed`; Codex reports no cost.
  - If your default model isn't available on your account, pass
    `--codex-model`.
  - A repository task keeps its session (no `--ephemeral`) so the follow-up
    can run `codex exec resume`. An old Codex CLI may reject every model on a
    ChatGPT account (`model_not_found`, 0.138 on 2026-11-19); upgrade it.
- **Gemini CLI**: `gemini -p --output-format stream-json --approval-mode yolo
  --skip-trust`.
  - Needs `GEMINI_API_KEY` (or `GOOGLE_API_KEY`, or Vertex AI): the personal
    Code Assist login no longer serves the CLI. With `GEMINI_API_KEY` each run
    uses a fresh `GEMINI_CLI_HOME`, so your `GEMINI.md` and settings stay out.
  - MCP comes from a run-local settings file (`GEMINI_CLI_SYSTEM_SETTINGS_PATH`).
  - Tokens come from the result event; Gemini reports no cost or turns, so
    turns are tool calls plus one.
- **Cursor**: `cursor-agent -p --output-format stream-json --force --trust`.
  - Needs `cursor-agent login` or `CURSOR_API_KEY`; the run checks first.
  - MCP comes from the checkout's `.cursor/mcp.json`, approved with
    `--approve-mcps`.
  - Tokens come from the result event; turns are distinct model calls.

The agent's environment drops the caller's agent markers (`CLAUDECODE`,
`GEMINI_CLI`, …), so an eval started from inside an agent does not look like
that agent to the CLI under test. Every parser records the shell commands the
agent ran (`commands`), which the graders read.

`make agent-eval-test` runs the harness's unit tests. It uses recorded
transcript shapes and starts no agent.

## First-hour tasks

`first-hour-private` grades a private app through `release verify`, retaining the
exact app/release/instance identity and actual application status.
`first-hour-edit` starts with a private deployment and grades the changed source
on a new release of the same app. Select these with `fix-failed-deploy` for the
first-hour agent lane. See [the acceptance and baseline guide](../../docs/first-hour-acceptance.md).

## Private preview repair

`fix-private-preview` runs a fresh headless Codex session against the isolated
FastAPI fixture. It gets the failed preview link, a checkout, and a short
symptom report. It uses the CLI under test, with the local Git push routed
to the fixture's PR. The grader checks that the agent reproduced the failure
and verified the local fix using the failed deployment link. It reopens the
comparison link after the fixture advances the PR. The evaluator uses the
shipped CLI guide for discovery and disables connected apps and web search.
The report records elapsed time, tool calls, guide use, and human follow-ups.

Use an installed, authenticated Codex CLI, Git, and a Python environment with
FastAPI and Uvicorn. Run from the repository root with a built Gregale CLI.

```sh
GREGALE_TEST_PREVIEW_AGENT_RUNNER="$PWD/scripts/agent-eval/agent_eval.py" \
GREGALE_TEST_PREVIEW_AGENT_CLI="/absolute/path/to/gregale" \
go test -v ./pkg/apid/apidserver -run '^TestPreviewFailedContractDiagnosisSurvivesNewHead$' -count=1
```

The Go fixture supplies an isolated loopback API and the temporary checkout to
the harness's `preview-fix` subcommand. It deploys the agent's commit from the
local fixture Git remote and checks the real FastAPI response. The ordinary
`agent_eval.py run` task list uses deployed accounts and excludes this fixture.

## Desktop tasks

`desktop_eval.py` measures how well an agent uses a desktop through the two
desktop tools (`gregale_screenshot_sandbox_desktop`,
`gregale_act_sandbox_desktop`), with the accessibility tree
(ADR-20261124075005 amendment 9) and without it. Each run starts a fresh
desktop from the sandbox desktop image in a Docker container, here or on a
host reached with `--ssh`; `cmd/desktop-eval-mcp` serves the agent the
management server's own tool handlers over `docker exec`, and nothing else.
The desktop is not a Gregale session, so a run measures the agent with the
tools and the guest programs, not the microVM path.

| Task | Kind | Checked by |
|---|---|---|
| `mousepad-note` | native app editing | the saved `~/Desktop/notes.txt` |
| `signup-form` | browser form | the form page's last submission |
| `terminal-scrollback` | settings navigation | xfconf's `xfce4-terminal /scrolling-lines` |
| `csv-fix` | file round trip | `~/Desktop/sales-fixed.csv`, and `sales.csv` unchanged |

The variants: `tree` serves the tools as Gregale does, with the focused
window's accessibility tree when the agent asks for it (`tree: true`);
`pixels` leaves out `tree` and the element action; `tree-always` answers
every screenshot with the tree unless the agent says `tree: false`
(ADR-20261124075005 amendment 11, before amendment 13 made it opt-in again).
`no-text` leaves out `find_text` and clicks by text (amendment 25); compare
it with `tree` on an image built with `tesseract-ocr`.
`no-choose-file` leaves out `choose_file` (amendment 26), so file dialogs are
worked by mouse and keyboard; compare it with `tree` on
`desktop_tasks_long.json`'s `upload-receipt`.
`desktop_tasks_text.json` (`--task-file`) holds targets that are hard to see,
where text answers should matter: labels drawn on a canvas, one row's button
far down 300 rows of small type, and two checkboxes among 60.
`desktop_tasks_cross.json` holds tasks that cross programs: a file dragged from the file manager onto a page with no picker, a
code printed in a terminal typed into a form, a CSV row with look-alike names
copied into a form, a command drawn on a canvas run in a terminal, and a file
downloaded, edited in Mousepad and uploaded again.
`desktop_tasks_secrets.json` signs in to a local CRM with typed credentials
(ADR-20261124075005 amendment 27): a username, a password and a TOTP code the
agent types with `type_secret` by name. The task's fixture values go to
`desktop-eval-mcp -typed-credentials` in a private file; the agent sees only
the names. The hosted variant cannot run it.
`desktop_tasks_long.json` holds longer tasks aimed at what still breaks
desktop agents once the hard set passes: Chromium's file chooser deep in a
folder tree with look-alike files, a key in look-alike characters saved to a
hidden folder, a virtualized grid whose row is not in the page until scrolled
to, sliders with no number box, a scrolling multi-select list, a ledger in
files reconciled against a paged statement, a custom calendar across months,
and a terminal check that reports one config problem at a time. Its web apps
are in `desktop_apps_server.py`, and the check script is `desktop_config_check.py`.
First run (2026-12-10, `tree`, 1280 wide): 8/8 pass, mean 15 turns and
$0.55 (grid-edit rerun after a cell-width fix) against about 8 turns and
$0.33 on the hard set. The file chooser cost
most (40 turns, $1.38): the agent clicked through the dialog without looking,
then typed a path under the wrong home folder and Chromium failed the submit
with `ERR_FILE_NOT_FOUND` before it retried with `~`. No run used `find_text`.

```sh
docker build -f images/sandbox-desktop.Dockerfile -t gregale/sandbox-desktop:eval .   # on the desktop host
python3 scripts/agent-eval/desktop_eval.py run --variants tree,pixels \
  --ssh ubuntu@HOST --ssh-key KEY.pem --sudo --image gregale/sandbox-desktop:eval
```

Results go to `results.jsonl` and `summary.md` in `--out`: success and the
checks, turns, cost, tokens, agent time, and the tool calls by kind
(screenshots, tree reads, element and pixel actions, text finds and clicks
by text).
