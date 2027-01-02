# Run sandbox jobs on pull requests

Save a job once, and Gregale runs it in a fresh sandbox on every pull request
of a connected GitHub repository. The result is a GitHub Check on the pull
request's latest commit, so you can make it a required check. You need no
workflow file and no Gregale key in GitHub.

You need the Hobby, Pro or Scale plan, and a
[connected GitHub repository](github-connect-repository.md).

## Set it up

1. Write the job as `sandbox-job.json`. Leave out the source: each run uses
   the pull request's commit.

   ```json
   {
     "version": 1,
     "steps": [
       {"name": "install", "command": ["npm", "ci"]},
       {"name": "test", "command": ["npm", "test"]}
     ],
     "timeout_seconds": 600
   }
   ```

2. Save it under a name, and try it on a branch:

   ```sh
   gregale sandbox job definition set ci --file sandbox-job.json
   gregale sandbox job definition run ci --repo acme/api --ref main
   ```

3. Run it on pull requests into `main`:

   ```sh
   gregale sandbox job trigger set ci --repo acme/api --base main
   ```

   Repeat `--base` for more branches. Without it, the job runs on every pull
   request.

   To also test the branch itself after each merge, add `--push main`. To run
   only on pushes, add `--no-pull-requests` too, without `--base`. To run at set
   times, see [Test a branch at set times](#test-a-branch-at-set-times).

Open a pull request or push to one. The Check `Gregale / ci` appears on its
latest commit. To block merges until it passes, add `Gregale / ci` as a
required status check in the repository's branch rules.

## Start from a GitHub Actions workflow

`import` turns one job of a workflow into a job file and prints the commands that
save it and set its trigger. It changes nothing on Gregale itself:

```sh
gregale sandbox job definition import ci --file .github/workflows/ci.yml \
  --job test --repo acme/api
```

- **What carries over:** `run` steps with their variables, shell, directory and
  timeout; conditions such as `github.ref == 'refs/heads/main'`; values that steps pass
  on with `GITHUB_ENV`, `GITHUB_OUTPUT` and `GITHUB_PATH`; the versions of `setup-node`
  and `setup-python`; the matrix; caches and
  artifact directories inside the repository; and the pull requests, pushes, paths and
  schedule that start the workflow.
- **What does not:** actions other than checkout, cache, upload-artifact, setup-node and
  setup-python, steps with an unsupported expression, service containers, and the
  approvals of a GitHub environment. The command lists each one and why. Read that list before you save
  the job.
- **Secrets:** steps that use `${{ secrets.NAME }}` are left out, unless you say where the
  job finds them with `--secrets PROJECT/ENVIRONMENT`. The command then prints how to
  store each one. In the job a secret is the variable `JOB_SECRET_NAME`. See
  [Deploy with secrets](#deploy-with-secrets). `GITHUB_TOKEN` exists only on GitHub's own
  runners.
- **Another machine:** the default sandbox is Alpine Linux with Node.js 22 and
  Python 3, not Ubuntu. Install what is missing with `sudo apk add` in a step, or use a
  template.
- **Tool versions** (CLI versions after `v0.1.18-rc.426`): `setup-node` and `setup-python` become steps that install the version,
  also one from the matrix. They always take the newest release, so `3.12.4` becomes the
  newest Python 3.12. Node.js comes from the PyPI package
  [nodejs-wheel](https://pypi.org/project/nodejs-wheel/), which its community maintains, and
  has 20, and 22 and later. This needs the default sandbox and its `registries` network. To
  save the time in each run, use a template that has the version.
- **Conditions:** a step whose condition is false says `Skipped` in its log and passes.
- **No Git history:** the sandbox has the files of the commit, so `git log` and
  `git diff` do not work.
- **Run by hand:** a step that uses the branch needs `--ref refs/heads/main` in full. The
  name `main` alone could also be a tag.
- **Matrix:** `${{ matrix.node }}` becomes the variable `MATRIX_NODE`. Only the trigger
  sets it, so a step that needs it fails when you run the job by hand.
- **Time:** a job may run for 5 minutes on Free and Hobby, 30 on Pro and 60 on Scale.
  GitHub allows 6 hours, so split a longer job.
- **Files of other jobs:** a job starts with the files of the commit. `download-artifact`
  is left out.

### Import every job at once

`--all` converts the whole workflow into a new directory. It needs a CLI version after
`v0.1.18-rc.426`:

```sh
gregale sandbox job definition import ci --file .github/workflows/ci.yml \
  --all --repo acme/api --app billing
```

- **Jobs that stand alone** each become a saved job with its own trigger and Check, such
  as `Gregale / ci-lint`.
- **Jobs that need each other** become one [pipeline](#run-a-pipeline), in an order in which
  every job follows what it `needs`. The pipeline has one Check and belongs to an app that is
  live: name it with `--app`. Without `needs` you can leave `--app` out.
- **One after another:** the stages never run side by side, and the first failure ends the
  pipeline. So it can take longer than on GitHub.
- **Matrix:** in a pipeline each combination is a stage of its own, such as `ci-test-20`. A
  pipeline holds 16 stages.
- **Left out:** a job that a sandbox cannot run, one whose condition is not supported, and
  every job that needs one of these. The command says why.
- **Skipped jobs:** a job whose condition is false passes, and so do the jobs that need it,
  without running their steps. GitHub skips them too.
- **Lost steps:** if a `run` step in a pipeline cannot be converted, a step that fails takes
  its place. Replace it or remove it, so that a deploy never follows half a test. The same
  goes for `setup-node` and `setup-python` with an unsupported expression. Any other action
  that is left out, such as a linter, gives a note only, and so does a version that is not
  available.
- **Pull requests:** a pipeline tests the newest commit of the pull request, not the
  [merge result](#test-the-merge-result).
- **Secrets:** if one stage uses a secret, pull requests do not start the pipeline. To test
  them, import the jobs without secrets a second time under another name, with `--job`.

Run the printed commands in order. They save the definitions, publish the pipeline and set
what starts it.

Keep the workflow on GitHub until the new Check gives the same results.

## Variables from GitHub

Commands of a job that starts from a GitHub commit have these variables, with the
values that GitHub Actions gives them:

| Variable | Example | When |
|---|---|---|
| `GITHUB_SHA` | `8f3c…` | Always, except in some pipeline stages. For a merge result it is the test merge commit |
| `GITHUB_REPOSITORY`, `GITHUB_REPOSITORY_OWNER` | `acme/api`, `acme` | As `GITHUB_SHA` |
| `GITHUB_SERVER_URL`, `GITHUB_WORKSPACE` | `https://github.com` | As `GITHUB_SHA` |
| `GITHUB_EVENT_NAME` | `pull_request`, `push`, `schedule` or `workflow_dispatch` | As `GITHUB_SHA`, but see the pipeline stages below |
| `GITHUB_REF`, `GITHUB_REF_NAME` | `refs/heads/main`, `main` | Runs from a trigger, or by hand with a full `--ref` |
| `GITHUB_BASE_REF` | `main` | Pull requests |

In a [pipeline](#run-a-pipeline) that GitHub or a schedule starts, every stage that works
on the commit has these variables, also a later one that only gets its files. A deploy
stage can therefore check for `push` and `main`. These stages do not know the event:

- A stage whose files come from another repository, another commit or a saved snapshot.
- A stage that sets [`reuse`](#run-a-pipeline), because its result can serve runs of
  other events.
- Every stage of a pipeline that you start yourself.

Such a stage still has `GITHUB_SHA` and the repository when it checks out a commit
itself. When it only gets files from the stage before, it has none of the variables.

`GITHUB_ACTIONS` is not set, because the rest of GitHub's runner is not there. A
matrix variable or a secret of the same name replaces the value.

## Test a branch at set times

A nightly run finds what no commit shows, such as a dependency that changed. Use
it for slow suites too:

```sh
gregale sandbox job trigger set nightly --repo acme/api --no-pull-requests \
  --schedule "0 3 * * *" --schedule-branch main --timezone Europe/Istanbul
```

Each run tests the commit that is at the head of the branch when it is due, also
when that commit was tested before. The Check on that commit is
`Gregale / nightly (schedule)`.

- `--schedule` is a cron expression with five fields. Leave at least 60
  minutes between two times. Without `--timezone` they are UTC.
- A definition has one trigger, so `trigger set` replaces all of it. Repeat
  `--base` and `--push` to keep them, or save the job under a second name.
- When a run is due while the last one still runs, it waits. For the same commit
  it is skipped.
- When GitHub can't be read, or 100 runs already wait, Gregale keeps trying
  for 60 minutes, then skips to the next time.

`gregale sandbox job trigger get nightly` shows the next run, and why the last
one did not start:

| Reason | Meaning |
|---|---|
| `github_unavailable` | Gregale could not read the branch, for example because the GitHub App lost access. |
| `branch_deleted` | The branch does not exist. |
| `account_inactive` | The account is suspended, or its plan has no sandbox jobs. |
| `missed` | The run was more than 60 minutes late. |
| `SandboxJobPullRequestRunsWaitingMax` | 100 runs were already waiting. |

## Test the merge result

A pull request can pass on its own and still break the base branch, for example when
the branch renamed something the pull request uses. To test the pull request as merged
into its base branch, add `--merge-result`:

```sh
gregale sandbox job trigger set ci --repo acme/api --base main --merge-result
```

- The job checks out the merge that GitHub prepares for each open pull request. The Check
  stays on the pull request's latest commit and names the merged commit it tested.
- A pull request that conflicts with its base branch fails with "Merge conflict".
- A later push to the base branch does not run the job again. To always test the latest
  one, turn on **Require branches to be up to date before merging** in GitHub, or choose
  **Re-run** on the Check.
- Pushes and schedules have nothing to merge, and a trigger with a workflow does not take
  this option.

## Run only when certain files change

In a repository with several projects, run each job only for its own files:

```sh
gregale sandbox job trigger set web --repo acme/api --base main \
  --paths 'web/**' --paths package.json --paths-ignore '**/*.md'
```

A commit that changes none of these files starts no job, and its Check passes with
"Nothing to test". You can therefore keep the Check required.

- `--paths` names the files that matter. Without it, every file does.
  `--paths-ignore` takes files out again, and wins over `--paths`. Repeat both for up
  to 16 patterns each.
- A pattern matches a whole path from the root of the repository. `*` stands for part
  of one name and `**` for any number of directories: `*.md` matches only files in the
  root, and `**/*.md` matches them everywhere. Quote patterns in the shell.
- For a pull request, all its changes count, not only those of the last commit.
- For a push, the changes since the branch's last commit that passed the job count. A
  failed job therefore runs again on the next push, whatever that changed. The job also
  runs when no commit has passed yet, or when you saved a new revision of the job.
- The job runs when GitHub can't say what changed, for example after a force-push.
- **Re-run** on GitHub always runs the job. A schedule does too.
- The stages of a [pipeline](#run-a-pipeline) have their own `changes`, so a trigger
  with a workflow takes no paths.

## Deploy with secrets

Runs on branches that you name can use secrets, for example to deploy `main` after each
merge. Pull requests never get them, because anyone who can push a branch could then read
them. So save two jobs: one that tests pull requests, and one that deploys.

1. Store the secret in an environment of a project, but not in `production`. Create one
   for this with `gregale environment create shop ci`:

   ```sh
   printf %s "$DEPLOY_TOKEN" | gregale sandbox job secret set shop/ci/DEPLOY_TOKEN --from-stdin
   ```

2. Name it in the job file `deploy.json`. The command gets it as a variable:

   ```json
   {
     "version": 1,
     "secrets": [{"env": "DEPLOY_TOKEN", "reference": "shop/ci/DEPLOY_TOKEN"}],
     "command": ["sh", "deploy.sh"]
   }
   ```

3. Save the job, and allow secrets on its trigger:

   ```sh
   gregale sandbox job definition set deploy --file deploy.json
   gregale sandbox job trigger set deploy --repo acme/api --no-pull-requests \
     --push main --allow-secrets
   ```

- **Protect the branch.** Everyone who can push to a branch that the trigger names can read
  the secrets. The command warns when GitHub does not protect one of them.
- The secrets go only to runs of `--push` branches and of the schedule, and only while the
  commit is the newest one of its branch. An older commit's run is cancelled.
- Setting such a trigger, and reading the logs of its jobs, needs a key with
  `secrets:read`.
- A job with secrets has no cache, JUnit report or output file.
- To take the secrets back, delete the trigger, or revoke one secret:
  `gregale sandbox job secret revoke shop/ci/DEPLOY_TOKEN`.

A stage of a [pipeline](#run-a-pipeline) can have secrets too. Add `--allow-secrets` to the
trigger of the first stage. The stage with secrets checks out the repository itself: it
cannot start from another stage's files, and no stage can start from its files. Such a
pipeline runs only from its trigger, not by hand.

## Split tests, or test several versions

`--matrix` runs the job once per value of an environment variable, each in its own
sandbox. To split a slow test suite into four parts, let the saved job read the
variable:

```json
{"version": 1, "steps": [
  {"name": "install", "command": ["npm", "ci"]},
  {"name": "test", "command": ["sh", "-c", "npx vitest run --shard=$SHARD/4"]}
]}
```

```sh
gregale sandbox job trigger set ci --repo acme/api --base main --matrix SHARD=1,2,3,4
```

Or test several versions of Python with `--matrix PYTHON=3.12,3.13`:

```json
{"version": 1, "steps": [
  {"name": "install", "command": ["sudo", "apk", "add", "uv"]},
  {"name": "test", "command": ["sh", "-c", "uv run --python $PYTHON --with pytest pytest"]}
]}
```

Repeat `--matrix` with another name to run every combination.

- Each job has its own Check, such as `Gregale / ci (SHARD=1)`. To block merges, add
  each one as a required status check.
- A matrix may have 3 variables and 16 combinations. Every job counts toward your
  plan's sessions and GB-hours. Jobs without a free session wait, for up to an hour.
- One failed job does not stop the others.
- Each combination has its own dependency cache.
- Values appear in Check names, which are public on a public repository. Never put a
  secret in one.
- The matrix belongs to the trigger, so `definition run` does not set the variables.

## Run a pipeline

A trigger can run a pipeline of saved definitions instead of one job, for example a
build and then tests of the built files. The pipeline is a
[stored workflow](stored-workflow-authoring.md) whose steps are all `sandbox` stages. It
belongs to an app that has a live deployment.

1. Get the app's ID, the `id` in the output:

   ```sh
   gregale app get billing --json
   ```

2. Write one job file per stage. `workflow` names the app and where the stage's files
   come from. The first stage checks out the repository and saves a directory:

   ```json
   {
     "version": 1,
     "workflow": {"app_id": "APP_ID", "repository": "acme/api", "ref": "main"},
     "steps": [
       {"name": "install", "command": ["npm", "ci"]},
       {"name": "build", "command": ["npm", "run", "build"]}
     ],
     "artifacts": ["dist"]
   }
   ```

   The second one starts in a directory with the files of `dist`, and nothing else. So the
   build must also put the test there, with everything it needs, such as its
   dependencies. This one runs `dist/smoke.test.js`:

   ```json
   {
     "version": 1,
     "workflow": {"app_id": "APP_ID", "artifact": "dist"},
     "command": ["node", "--test", "smoke.test.js"]
   }
   ```

   Name the test file. `node --test` alone passes when it finds no tests, and then the
   Check is green although nothing was tested.

3. Write the workflow as `ci.json`:

   ```json
   {
     "name": "ci",
     "steps": [
       {"name": "build", "sandbox": {"definition": "build"}},
       {"name": "test", "depends_on": ["build"], "sandbox": {"definition": "built-tests"}}
     ]
   }
   ```

4. Save both definitions, publish the workflow, and set the trigger on the first
   definition. `VERSION` is the `version` that `apply` prints:

   ```sh
   gregale sandbox job definition set build --file build.json
   gregale sandbox job definition set built-tests --file built-tests.json
   gregale workflow stored apply --app billing --file ci.json --expected-version 0
   gregale workflow stored publish --app billing --name ci --expected-version VERSION
   gregale sandbox job trigger set build --repo acme/api --base main --workflow ci
   ```

How it runs:

- Every stage that checks out a branch of this repository tests the commit
  instead. A stage of another repository, or one that names a commit, keeps its
  own source. At least one stage must test the commit.
- The run gets one Check, `Gregale / build (pipeline ci)`, with a table of
  its stages. The names of the workflow and its stages are public if the
  repository is.
- On a pull request, a stage's `changes` filter looks at the files that the pull
  request changes. If the filters leave nothing to run, the Check passes and says
  so.
- A pull request's run is never the baseline of a later run's filters or
  regression gate.
- **Re-run** starts the whole pipeline again.
- A stage may use secrets when the trigger allows it. See
  [Deploy with secrets](#deploy-with-secrets).
- A trigger with `--workflow` takes no `--matrix`.
- A stage may set `"reuse": {"enabled": true, "ttl": "24h"}` in the workflow. When the
  same revision of the definition already passed on the same commit or files, in this
  run or another one of the app, Gregale takes that result and starts no sandbox. A
  result serves for an hour, or for `ttl`, up to 24 hours. The definition needs a
  `template` and the network mode `none`, and no cache.

## Read the result

| Check | Meaning |
|---|---|
| Queued or in progress | The job waits for a free session, or runs. |
| Success | Every step passed, and so did the definition's gates. |
| Failure | A step or a gate failed, or the job could not start. The Check says which. |
| Timed out | The job used all of its time. |
| Cancelled | A newer commit replaced it, the pull request was closed, or someone cancelled the job. |
| Action required | The commit was not tested: the pull request comes from a fork, or the definition uses secrets that its trigger does not allow. |

The Check lists each step with its result, exit code and duration, and the
test totals when the job has a JUnit report. It never holds logs or output
values, because anyone can read the Checks of a public repository. Choose
**Details** on the Check to read the logs on Gregale, signed in to the account
that owns the job. Or use the command the Check shows:

```sh
gregale sandbox job logs <job-id>
```

## Get an email when a branch breaks

A failed push or scheduled run has no pull request that shows it. Gregale emails
you once when a saved job starts to fail on a push branch or on its schedule,
and once when it passes again. The email names the commit and links to the logs.
In an organization, its owners get it.

- Failures in between send nothing. A branch sends at most one failure email
  every 6 hours.
- With a matrix, one failed combination counts, and one email lists them all.
- A scheduled run that could not start counts too, for example because its
  branch was deleted.
- Cancelled runs and commits that change none of the paths send nothing.

To turn it off for a trigger, add `--no-failure-email`:

```sh
gregale sandbox job trigger set ci --repo acme/api --push main --no-failure-email
```

## Run it again

Choose **Re-run** on the Check in GitHub to test the same commit again, for
example after a flaky test. The new run gets its own Check and uses the latest
saved definition. It works for the latest commit of an open pull request, for at
least 7 days after the last run.

## What runs, and what does not

- **The latest commit.** The job tests the commit itself, or with
  `--merge-result` the [merge into the base branch](#test-the-merge-result). A new
  push cancels the older run.
- **The saved plan.** Steps, memory, network and gates come from the saved
  definition. A pull request can change the scripts that the steps call, but
  not the steps. Saving the definition again applies to the next run.
- **Pushes one at a time.** With `--push`, a new push waits for the branch's
  running job and then tests the latest commit. Pushes that were still waiting
  are skipped. Their Check is `Gregale / ci (push)`.
- **No drafts.** A draft runs once it is ready for review.
- **No forks.** Gregale does not run a fork's code in your account. Push the
  commits to a branch of the repository to test them.
- **No secrets on pull requests.** Anyone who can push a branch could read them. Runs on
  named branches can have them: see [Deploy with secrets](#deploy-with-secrets). A
  definition with `registry_credentials` runs on no GitHub event.

Each pull request keeps its own dependency cache. Until it has one, it reads
the cache of its base branch, and it can never change that cache. To fill the
base branch's cache, add `--push main` to the trigger, so each push refreshes
it. Or run the job on the branch by name:

```sh
gregale sandbox job definition run ci --repo acme/api --ref main
```

Runs use your plan's sessions, GB-hours and spend cap like any other job. When
no session is free, a run waits for up to an hour.

## Stop

```sh
gregale sandbox job trigger delete ci
```

A definition that has a trigger cannot be deleted. Delete the trigger first:

```sh
gregale sandbox job definition delete ci
```
