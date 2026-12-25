# langchain-gregale

Gregale sandbox sessions as a [LangChain Deep Agents](https://docs.langchain.com/oss/python/deepagents/overview) sandbox backend. Your agent's model calls stay in your process. Its shell commands and file edits run in a Firecracker microVM on Gregale.

> In beta. [Install it and get a key](https://gregale.dev/docs/sandbox-beta#pick-a-client).

```python
from deepagents import create_deep_agent
from gregale_sandbox_e2b import Sandbox
from langchain_gregale import GregaleSandbox

sandbox = Sandbox.create("ubuntu")  # GREGALE_API_KEY
try:
    agent = create_deep_agent(backend=GregaleSandbox(sandbox=sandbox))
    agent.invoke({"messages": [{"role": "user", "content": "Write and run a test for /workspace/app.py"}]})
finally:
    sandbox.kill()
```

`GregaleSandbox` wraps a session from [`gregale-sandbox-e2b`](https://github.com/poyrazK/faas/tree/main/sdk/sandbox-e2b-python), so every create option there applies: `network="web"`, `kind="persistent"`, `ports=[3000]`, `credentials=[…]`, a checkpoint. The backend does not own the session. Kill it when the agent is done, or let its idle timeout end it.

## Mapping

| Deep Agents | Gregale |
|---|---|
| `execute(command, timeout=…)` | `POST /v1/sandboxes/{id}/exec` running `bash -l -c command`. Output is stdout, then any stderr in a `<stderr>` tag. A timed-out command answers exit code 124 and the output so far. Output cut at the plan's cap (`SandboxExecOutputMaxBytes`) sets `truncated` |
| `upload_files` | `PUT …/files` inside `/workspace`, parents created. Elsewhere, a command, up to 256 KiB a file |
| `download_files` | `GET …/files` inside `/workspace`. Elsewhere, a command, up to 256 KiB a file |
| `ls`, `read`, `write`, `edit`, `glob`, `grep` | Deep Agents' `BaseSandbox` builds these from the three above. `read` and `edit` run a small Python script, and every Gregale preset has `python3` |
| `id` | the session id |

`GregaleSandbox(sandbox=…).sandbox` is the wrapped session, for what Deep Agents has no tool for: ports and their preview URLs, the browser, pause and checkpoints.

## Timeouts

A command's default timeout is 300 seconds (`DEFAULT_TIMEOUT_S`), the cap on the Hobby plan. Pass `timeout=` to `GregaleSandbox` for a longer default on Pro (1,800 s) or Scale (3,600 s). Gregale refuses a timeout above the plan's cap rather than shortening it. `execute(…, timeout=0)` asks some backends for no limit; here it means the default, since every Gregale command has one.

## Tests

`make test-langchain-gregale` installs the pinned Deep Agents (`requirements-test.txt`) into `.venv` and runs the tests. They drive the backend through the real `gregale-sandbox-e2b` client against a fake API, and drive Deep Agents' own file tools through it against a local shell.
