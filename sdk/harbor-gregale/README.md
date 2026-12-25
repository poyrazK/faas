# harbor-gregale

Run [Harbor](https://www.harborframework.com) evals (Terminal-Bench and other Harbor datasets) on Gregale. Each trial gets its own Firecracker microVM, closed when the trial ends.

> Not published yet. Sandbox sessions are behind the internal agents capability until launch (ADR-20261027090013).

```sh
export GREGALE_API_KEY=…
harbor run -d terminal-bench@2.0 -a claude-code -m anthropic/claude-opus-5-6 \
  --env harbor_gregale:GregaleEnvironment -n 4
```

`-n` is how many trials run at once. Keep it within your plan's running sessions; more are queued.

## What a task needs

- **A prebuilt image:** `[environment].docker_image` in `task.toml`, on a public registry. Sessions from an image need the Hobby plan or higher. The image needs `bash` and `tar`; tasks that run as another user also need `su`.
- **Or a template.** A task with only a `Dockerfile` is refused, because a trial does not build. Build it once with `gregale sandbox template publish path/to/task/environment` and pass its name: `--ek template=my-template`. In a dataset, `--ek 'template=tb-{name}'` uses each task's environment name.
- **One container.** Tasks that need Docker Compose, a GPU or Windows are refused before a session starts.

## Options

Pass these with `--ek name=value`.

| Option | Default | |
|---|---|---|
| `template` | — | Start from this template, not the task's image |
| `workdir` | `/` | Working directory when neither the task nor its `Dockerfile` sets one |
| `vcpu` | the plan's | vCPUs per session, where your account may choose them |
| `lifetime_sec` | the plan's maximum | Longest a session may live |
| `ready_timeout_sec` | `900` | Longest wait for a session to start, its first image pull included |
| `allow_subdomains` | `false` | Run tasks whose allowlist names hosts; see [How it maps](#how-it-maps) |
| `labels` | — | Labels for every session, as JSON |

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

## Tests

`make test-harbor-gregale` installs the pinned Harbor (`requirements-test.txt`) into `.venv` and runs the tests. They drive the environment through the real `gregale-sandbox-e2b` client against a fake API that runs each command locally.
