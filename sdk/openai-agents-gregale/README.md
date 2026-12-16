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
| `persist_workspace` | `tar` of `/workspace` built in the guest and downloaded through the file API |
| `hydrate_workspace` | the archive is checked for members that escape, uploaded through the file API and unpacked in the guest |
| `resolve_exposed_port` | `POST …/ports` for a port in `exposed_ports` (exposed at create). A private port's endpoint carries its preview token in `query`; it is never written to the session state |
| `shutdown` (`aclose`) | `DELETE /v1/sandboxes/{id}`, or `POST …/pause` with `pause_on_exit` (needs `kind="persistent"`) |
| `serialize_session_state` | the session's id, its API origin and the options. Never the token: `resume` re-mints it with the client's API key, and refuses state from another API origin |
| `client.resume(state)` | `Sandbox.connect`, which resumes a paused session. If the session has ended, a new one starts and `start()` restores the state's snapshot into it |

`session._inner.sandbox` is the `gregale_sandbox_e2b` `AsyncSandbox` for what the SDK has no call for: the browser, checkpoints, forks, public TCP ports.

## Options

`template` (a preset such as `codex` or `desktop`, or an account template), `network` (`none`, `registries`, `web`), `kind` (`persistent` keeps memory and `/workspace` across pauses), `ram_mb`, `idle_timeout_s`, `lifetime_s`, `metadata` (labels), `envs`, `exposed_ports`, `port_visibility`, `exec_timeout_s`, `pause_on_exit`. `GregaleSandboxClient(api_key=, api_base=)` defaults to `GREGALE_API_KEY` and `GREGALE_API_BASE`, then `https://api.gregale.dev`.

## Not supported yet

Mount entries, manifest users and groups, a manifest `root` other than `/workspace`, and PTY sessions. Each fails at `create` or at the call.

## Tests

`make test-openai-agents-gregale` runs the client through the real `gregale_sandbox_e2b` against a fake API whose commands run in a local temporary workspace, on the pinned `openai-agents` release (`requirements-test.txt`).
