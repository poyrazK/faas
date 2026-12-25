# Give an agent a Gregale sandbox

An agent that writes and runs code needs a computer that isn't yours. In these
examples the model gets three tools, `run_command`, `read_file` and
`write_file`, and all three act on a Gregale sandbox. The agent loop and the
model calls stay in your process.

| File | Framework |
| --- | --- |
| [`python/claude_agent.py`](python/claude_agent.py) | Claude Agent SDK |
| [`python/pydantic_agent.py`](python/pydantic_agent.py) | Pydantic AI |
| [`python/crewai_agent.py`](python/crewai_agent.py) | CrewAI |
| [`python/adk_agent.py`](python/adk_agent.py) | Google Agent Development Kit |
| [`node/vercel-ai.mjs`](node/vercel-ai.mjs) | Vercel AI SDK |

The Python files share [`python/sandbox_tools.py`](python/sandbox_tools.py).
The guide is [Use a sandbox from your agent framework](../../docs/sandbox-agent-frameworks.md).

## Run one

Install Gregale's client first, as the guide's
[Before you start](../../docs/sandbox-agent-frameworks.md#before-you-start)
shows. Then, for example:

```sh
cd python
pip install -r requirements-claude_agent.txt
python claude_agent.py "Write a script that finds the 200th prime, and run it"
```

```sh
cd node
npm install
node vercel-ai.mjs "Write a script that finds the 200th prime, and run it"
```

The examples read `GREGALE_API_KEY` and `ANTHROPIC_API_KEY`.

## Test

`make test-sandbox-agents-example` runs every file through its real framework.
A local server plays the model and a temporary directory plays the sandbox, so
it needs no key and makes no billed call. With `GREGALE_API_KEY` set, the tests
use real sandbox sessions instead.
