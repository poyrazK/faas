# verifiers on Gregale

Run [verifiers](https://github.com/PrimeIntellect-ai/verifiers) RL environments with each rollout in its own Gregale sandbox: a Firecracker microVM started from the task's image. It is a custom runtime, so your environment does not change.

```bash
pip install verifiers-gregale
export GREGALE_API_KEY=...
```

```toml
# rollout.toml
[env.agent.runtime]
type = "custom"
import_path = "verifiers_gregale.GregaleBackend"
```

```bash
vf-validate my-taskset --runtime.type custom --runtime.import-path verifiers_gregale.GregaleBackend   # no model
vf-run my-taskset -m MODEL @ rollout.toml
```

It is tested on verifiers 0.5.2 and needs Python 3.11 or later. The `harbor` taskset, which reads Harbor tasks, needs `verifiers[harbor]` and Python 3.12.

## How the agent reaches the model

verifiers keeps the model's address and key on your machine and gives the sandbox a URL to call back on. For that it opens a Prime Intellect tunnel, which needs a Prime account. To use your own public URL instead, such as a reverse proxy's:

```toml
[env.interception]
type = "server"

[env.interception.tunnel]
type = "custom"
url = "https://rollouts.example.com"
port = 8765        # the local port behind that URL
```

`vf-validate` needs neither.

## Options

Set these next to `import_path`.

| Option | Default | |
|---|---|---|
| `image` | `python:3.11-slim` | The image to start; a task's own image replaces it |
| `template` | — | Start from this Gregale template, not from any image |
| `workdir` | the task's, or `/app` | Where commands run |
| `memory` | the task's, or the plan's | Memory in GB, a hard limit |
| `vcpu` | the plan's | vCPUs, where your account may choose them |
| `lifetime` | the plan's maximum | Longest a session may live, in seconds |
| `ready_timeout` | `900` | Longest wait for a session to start, its first image pull included |
| `allow`, `block` | everything, nothing | The agent's network; combined with the task's own policy |
| `allow_subdomains` | `false` | See below |
| `labels` | — | Labels for every session |

## The agent's network

Setup runs with an open network, so the harness can be installed. The policy applies right before the agent starts, and Gregale confirms it on the running session; if it does not, the rollout stops. Grading follows the task's policy, or is open when the task sets none.

| verifiers rule | On Gregale |
|---|---|
| `allow = []` | Only the framework's own URLs |
| An address, a range, a port | The same |
| `allow = ["example.com"]` or `["*.example.com"]` | Refused unless `allow_subdomains = true`: Gregale opens the host together with every name below it |
| `block = ["example.com"]` | The same: both block the names below it too |
| `block = ["*.example.com"]`, a blocked port, other patterns | Refused: Gregale cannot express them |

A refusal comes before a sandbox starts. An allowed host without a port is open on 80 and 443. A blocked connection gets no answer, so a program waits for its own timeout. Do not set `allow_subdomains` for a host whose subdomains anyone can register, such as `github.io`.

## Limits

- **No GPUs, no Docker Compose.** A task that needs Compose is refused. A GPU or CPU request is ignored with a warning.
- **No checkpoints of a rollout.** One whose sandbox is lost starts again.
- **The image's environment.** Commands do not get the image's own `ENV`, and they run as root unless the task names a user. Set what a task needs in the task.
- **A command runs for at most your plan's limit**, an hour on the largest plan. Longer ones fail the rollout. Background servers have no such limit.
- **Output** beyond what the plan keeps per command is dropped, with a warning. Files have no such limit.

## Tests

```bash
make test-verifiers-gregale                              # against a fake API; runs its commands on your machine
make sandbox-adapters-smoke ADAPTERS=verifiers-gregale   # a real session; needs GREGALE_API_KEY
```
