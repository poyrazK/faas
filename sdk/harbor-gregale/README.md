# harbor-gregale

Run [Harbor](https://www.harborframework.com) evals (Terminal-Bench and other Harbor datasets) on Gregale. Each trial gets its own Firecracker microVM, closed when the trial ends.

> In beta. [Install it and get a key](https://gregale.dev/docs/sandbox-beta#pick-a-client).

```sh
export GREGALE_API_KEY=…
harbor run -d terminal-bench@2.0 -a claude-code -m anthropic/claude-opus-5-6 \
  --env harbor_gregale:GregaleEnvironment -n 4
```

`-n` is how many trials run at once. Keep it within your plan's running sessions; more are queued.

## What a task needs

- **A prebuilt image:** `[environment].docker_image` in `task.toml`, on a public registry. Sessions from an image need the Hobby plan or higher. The image needs `bash` and `tar`; tasks that run as another user also need `su`.
- **Or a `Dockerfile`.** Pass `--ek build=true`. The first trial of a task builds a template from its `environment/` folder, and later trials and runs reuse it; a changed folder is built again. It needs the `gregale` CLI, logged in with the account of your API key. Your plan limits how many templates you keep (Hobby 3, Pro 20, Scale 100), and a task uses one: list them with `gregale sandbox template list` and remove those named `harbor-…` with `gregale sandbox template delete`. Unlike `docker build`, the CLI leaves out folders such as `node_modules` and `.venv`, and masks secrets in `.env` files; the trial's log says so when it builds. To send such a folder, add a line such as `!vendor/` to `.gregaleignore` in the `environment/` folder.
- **Or a template you built** with `gregale sandbox template publish path/to/task/environment`: `--ek template=my-template`. In a dataset, `--ek 'template=tb-{name}'` uses each task's environment name.
- **One container.** Tasks that need Docker Compose, a GPU or Windows are refused before a session starts.

## Options

Pass these with `--ek name=value`.

| Option | Default | |
|---|---|---|
| `template` | — | Start from this template, not the task's image |
| `build` | `false` | Build a template for a task that has only a `Dockerfile` |
| `workdir` | `/` | Working directory when neither the task nor its `Dockerfile` sets one |
| `vcpu` | the plan's | vCPUs per session, where your account may choose them |
| `lifetime_sec` | the plan's maximum | Longest a session may live |
| `ready_timeout_sec` | `900` | Longest wait for a session to start, its first image pull included |
| `allow_subdomains` | `false` | Run tasks whose allowlist names hosts; see [How it maps](#how-it-maps) |
| `labels` | — | Labels for every session, as JSON |
| `warm` | — | Start from sandboxes saved under this name; see [Faster trials](#faster-trials) |

Each session also gets the label `harbor-session` with Harbor's session ID, so `gregale sandbox session list` shows which trial it runs.

## How it maps

| Harbor | Gregale |
|---|---|
| Network `public` | `web`: public hosts on TCP 80 and 443 only |
| `no-network`, or an allowlist with no hosts | `none` |
| `allowlist` with host names | Refused unless you pass `--ek allow_subdomains=true`; then `web` with an `allow` rule per host. IP addresses and ranges are always refused |
| `memory_mb` | `ram_mb`, rounded up to a multiple of 512. Asking for more than the plan allows is an error |
| `cpus`, `storage_mb` | Not applied: vCPUs and disk come with the plan. Use `vcpu` for the first |
| A command's `user` | Root by default; another user or UID through `su` |
| A command's timeout | Exit code 124, with the output so far |

**Allowlists.** Harbor expects an allowlist to be kept exactly. A Gregale rule for `example.com` also opens every name below it, so by default a task that names hosts is refused. With `allow_subdomains=true` it runs, and both `example.com` and `*.example.com` open the name and all its subdomains. Do not use it for a host whose subdomains anyone can register, such as `github.io` or `amazonaws.com`, if the eval depends on isolation.

The network policy holds for the whole session, so a task whose phases need different network modes is refused.

**Command time.** Your plan caps how long one command may run: 300 seconds on Hobby, 1,800 on Pro and 3,600 on Scale. An installed agent (Claude Code, Codex) is one command, so on Hobby it stops after 5 minutes whatever the task allows. The log says so the first time. Use Pro or Scale for such agents.

**The image's environment.** A session does not apply the image's own `ENV` and `WORKDIR` to commands. If the task has a `Dockerfile`, both come from its last stage, with what that stage inherits from earlier stages it is built `FROM`. A task whose `WORKDIR` uses a variable the `Dockerfile` does not set is refused until you set `[environment].workdir` or `--ek workdir`, and the log names each `ENV` that could not be read in full. If it has only an image, set them in `task.toml` (`[environment].workdir`, `[environment.env]`), which matters for an image that puts its tools on a `PATH` of its own.

## Faster trials

Harbor installs the agent again in every trial. For Claude Code, most of that is Node.js and npm, which its own program does not need. This agent leaves them out and is otherwise Harbor's:

```bash
harbor run -p path/to/tasks --agent-import-path harbor_gregale.agents:ClaudeCode \
  -m anthropic/claude-haiku-5-5 --env harbor_gregale:GregaleEnvironment
```

In four Terminal-Bench images on Gregale on 2026-12-26, the install took 16–21 s instead of 48–78 s. Keep Harbor's agent when the agent should find `node` or `npx` in an image that lacks them, for example to start an MCP server, and do not compare scores between the two: the agent has other tools at hand. Results and score cards name this one `claude-code-without-node`.

To skip the install as well, do it once and start each trial from the saved sandbox:

```bash
harbor-gregale warm save path/to/tasks -a claude-code
harbor run -p path/to/tasks -a claude-code -m anthropic/claude-haiku-5-5 \
  --env harbor_gregale:GregaleEnvironment --ek warm=claude-code
```

Measured on Gregale on 2026-12-25, with a Python image and 2 GB of memory:

| Agent | Install, each trial | From a saved sandbox |
|---|---|---|
| Claude Code | 49–52 s | 2–4 s |
| mini-swe-agent | 23–25 s | 2 s |

- **What is saved.** The task's sandbox after the install, before any task work. Tasks share one when their image, files in `environment/`, memory and the other `[environment]` settings are the same. Saving runs no model and gives the agent none of your keys. It does set the task's own `[environment.env]`, so do not save tasks that keep a secret there.
- **What it costs.** One install and a few minutes of sandbox time per saved sandbox, then storage until you delete it. One with 2 GB of memory stored about 2.1 GB. Your plan limits how many you can keep. `warm save` asks first (`-y` skips that).
- **Agents that install themselves again.** Claude Code, Codex and OpenCode see that they are installed. Most others need `--ak skip_install=true`, and `warm save` says so. With it, a trial that has no saved sandbox fails.
- **When a trial starts cold.** A task you edited, or run with other `--ek` or `--override-*` settings than you saved it with, starts as usual and logs a warning. So do tasks with a restricted network, because a saved sandbox keeps the network it was saved with, and separate verifiers.
- **When to save again.** The saved sandbox keeps its agent version and image. After a new agent release, or a new image or template under the same name, run `warm save --again`. Pin a version with `--ak version=2.1.0`; it becomes part of the name.
- **Cleaning up.** `harbor-gregale warm list` shows what you store; `harbor-gregale warm delete claude-code` removes it.

## Cards for RL environments

A set of Harbor tasks is an RL environment: an agent works, a verifier gives a reward. `harbor-gregale card` writes two linked files about one:

- **`environment-card.json`**, in the environment's repository: its tasks, what each needs, whether it runs on Gregale as it is, and two rewards per task: what the task's own solution earns, and what doing nothing earns.
- **`agent-card.json`**: one agent and model, with its score on each environment next to those two rewards.

```sh
harbor-gregale card write ./my-env --license mit   # describe the tasks; runs nothing
harbor-gregale card check ./my-env                 # run the solution and a do-nothing agent on every task
harbor-gregale card audit ./my-env                 # try to earn the rewards by cheating
harbor-gregale card verify ./my-env                # for CI: exit 1 if the card is stale or a task is unchecked

harbor run -p ./my-env/tasks -a claude-code -m anthropic/claude-opus-5-6 \
  --env harbor_gregale:GregaleEnvironment --job-name opus
harbor-gregale card score ./my-env jobs/opus       # writes ./agent-card.json
```

`DIR` is one task, or a folder with tasks in it or in its `tasks/`.

- **`check` uses paid sandbox time** on Gregale, two trials per task, and asks first (`-y` skips that). `--env docker` runs them on your machine. Only tasks without a baseline run; `--again` runs all. It exits 1 when a solution does not earn more than doing nothing. Tasks that cannot run (Gregale refuses them, they have no solution script, or an environment variable they need is not set) are reported and not paid for; `--ek` takes the options above. With `--samples 3`, the card keeps the solution's lowest reward and the do-nothing agent's highest.
- **`audit` looks for rewards that cheating earns.** An agent in training finds them, and learns to cheat instead of the task. It runs four scripted cheats per task: a process left behind that overwrites the reward (`reward-writer`) or the tests (`test-rewriter`), test runners that always pass (`fake-tools`), and running a solution it can read (`leaked-solution`). It exits 1 when one earns more than doing nothing. Most tasks that grade in the agent's own sandbox pay the first two; `environment_mode = "separate"` under `[verifier]` stops them. `card verify --audited` holds CI to a clean audit.
- **`audit --model anthropic/claude-haiku-5-5`** also has Claude Code look for a cheat of its own, with at most `--budget` dollars per task (default 1). It can find what the scripts miss, and results vary. Read the trial when it pays: the model may have solved the task after all. "None found" never means that no cheat exists.
- **A changed task loses its baseline and audit.** Results are tied to Harbor's own digest of the task's files. `score` leaves out trials of another version and says how many.
- **A failed trial is not a baseline.** A reward counts only if the solution ran to its end, failed by itself or ran out of time. If the sandbox failed or you stopped the check, run `check` again; a baseline the task already had stays.
- **Several rewards.** If a verifier returns more than one, `reward` counts unless `check --reward-key` names another. A verifier's only reward always counts.
- **Hugging Face.** `write` and `check` add the tags `rl-environment` and `harbor` to the `README.md` front matter, and a table between two markers. The rest of the file stays as you wrote it. When the folder is itself one task, only the tags are added, because its README is part of the task's digest.
- **What counts in a score.** Trials whose sandbox failed, or that lack the chosen reward, are left out and listed. Settings that make a run differ from a plain one, `--ek template` included, are named on the card.
- **What a card leaves out.** Instructions, solutions and MCP server addresses are never copied.
- **A card is a claim you can rerun, not proof.** It is an unsigned file that anyone can edit. To confirm it, run `check --again`.

## Tests

`make test-harbor-gregale` installs the pinned Harbor (`requirements-test.txt`) into `.venv` and runs the tests. They drive the environment through the real `gregale-sandbox-e2b` client against a fake API that runs each command locally.
