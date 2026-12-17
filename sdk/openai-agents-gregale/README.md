# openai-agents-gregale

Gregale sandbox sessions as an [OpenAI Agents SDK](https://github.com/openai/openai-agents-python) sandbox client for Python, the twin of [`@gregale/agents-sandbox`](../agents-sandbox). Your agent's model calls stay in your process. Its shell and file tools run in a Firecracker microVM on Gregale.

> Not published yet. Sandbox sessions are behind the internal agents capability until launch (ADR-20261027090013).

```python
from agents import Runner
from agents.run import RunConfig
from agents.sandbox import Manifest, SandboxAgent, SandboxRunConfig
from agents.sandbox.entries import File
from openai_agents_gregale import GregaleSandboxClient, GregaleSandboxClientOptions

agent = SandboxAgent(name="coder", instructions="Work in /workspace.")
run_config = RunConfig(sandbox=SandboxRunConfig(
    client=GregaleSandboxClient(),  # GREGALE_API_KEY
    options=GregaleSandboxClientOptions(network="registries"),
    manifest=Manifest(entries={"task.md": File(content=b"Fix the failing test.")}),
))
result = await Runner.run(agent, "Do the task in task.md.", run_config=run_config)
```

## Mapping

| Agents SDK | Gregale |
|---|---|
| `client.create(manifest=, options=)` | `POST /v1/sandboxes`, waited until the session runs. `session.start()` then writes the manifest's entries through the calls below |
| `exec` | `POST …/exec` running `bash -l -c`. A non-zero exit is a result. A command past its limit raises `ExecTimeoutError`; output cut at the plan's cap is noted in stderr. `user="root"` runs as root; any other user is refused, since Gregale runs commands as its unprivileged user or root. `timeout` is seconds; unset, `exec_timeout_s`, then Gregale's 60 s |
| `read`, `write` | `GET`/`PUT …/files` inside `/workspace`; other paths go through a command, up to 256 KiB. A missing file raises `WorkspaceReadNotFoundError`; an ended session does not |
| `persist_workspace` | `tar` of `/workspace` built in the guest as root (so files a `user="root"` command made are included) and downloaded through the file API. A file that changed while it was read (tar exit 1) does not fail the snapshot |
| `hydrate_workspace` | the archive is checked for members that escape, uploaded through the file API and unpacked in the guest as root; what it unpacked then belongs to the workspace's owner, the user commands run as |
| `resolve_exposed_port` | `POST …/ports` for a port in `exposed_ports` (exposed at create). A private port is exposed again on each call, so its endpoint carries a fresh preview token in `query` (tokens expire after an hour); it is never written to the session state. The query form is for a browser: the gateway swaps it for a cookie with a 303 redirect, so an HTTP client that keeps no cookies gets 404 there. From code, send the token as `Authorization: Bearer` |
| `shutdown` (`aclose`) | `DELETE /v1/sandboxes/{id}`, or `POST …/pause` with `pause_on_exit` (needs `kind="persistent"`) |
| `serialize_session_state` | the session's id, its API origin and the options. Never the token or the client's `envs`: `resume` re-mints it with the client's API key, and refuses state from another API origin |
| `client.resume(state)` | `Sandbox.connect`, which resumes a paused session. If the session has ended, a new one starts and `start()` restores the state's snapshot into it |

`session._inner.sandbox` is the `gregale_sandbox_e2b` `AsyncSandbox` for what the SDK has no call for: the browser, checkpoints, forks, public TCP ports.

## Options

`template` (a preset such as `codex` or `desktop`, or an account template), `network` (`none`, `registries`, `web`), `kind` (`persistent` keeps memory and `/workspace` across pauses), `ram_mb`, `idle_timeout_s`, `lifetime_s`, `metadata` (labels), `exposed_ports`, `port_visibility`, `exec_timeout_s`, `pause_on_exit`. `GregaleSandboxClient(api_key=, api_base=, envs=)`: the key defaults to `GREGALE_API_KEY` and the base to `GREGALE_API_BASE`, then `https://api.gregale.dev`. `envs` is every command's environment, under the manifest's. Like the key it is never written to the session state, so give it again to the client that resumes.

## Not supported yet

Mount entries, manifest users and groups, a manifest `root` other than `/workspace`, and PTY sessions. Each fails at `create` or at the call.

## Tests

`make test-openai-agents-gregale` runs the client through the real `gregale_sandbox_e2b` against a fake API whose commands run in a local temporary workspace, on the pinned `openai-agents` release (`requirements-test.txt`).
