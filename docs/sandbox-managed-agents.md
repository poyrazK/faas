# Run Claude Managed Agents' tools in a sandbox

With [self-hosted environments](https://platform.claude.com/docs/en/managed-agents/self-hosted-sandboxes),
Anthropic runs the agent and your own machine runs its tool calls. That machine
can be a Gregale sandbox. The worker in it only makes outbound calls, so the
sandbox opens no port.

## Before you start

- A Claude Managed Agents agent, and an environment of type **Self-hosted**.
- The environment's ID and its environment key, from the Claude Console.

## Start a worker

1. Store the environment key in a secret group:

   ```sh
   gregale secret-group create claude-worker
   printf 'ANTHROPIC_ENVIRONMENT_KEY=%s\n' "$KEY" | gregale secret-group set claude-worker --from-stdin
   ```

2. Create a sandbox that uses it:

   ```sh
   gregale sandbox session create --kind persistent --preset claude-code --network web \
     --credential ANTHROPIC_ENVIRONMENT_KEY=claude-worker/ANTHROPIC_ENVIRONMENT_KEY@api.anthropic.com
   ```

   The sandbox holds a placeholder. Gregale puts the real key into requests to
   `api.anthropic.com` only, so commands the agent runs cannot read it.

3. Install Anthropic's CLI and start the worker:

   ```sh
   gregale sandbox session exec SANDBOX_ID -- sh -c 'curl -fsSL https://platform.claude.com/install/ant.sh | sh'
   gregale sandbox session ssh SANDBOX_ID -- ANTHROPIC_ENVIRONMENT_ID=env_... /home/app/.local/bin/ant beta:worker poll --workdir /workspace
   ```

The full path is needed because the installer's directory is not on the
sandbox's `PATH`.

Create a session that targets the environment, as in Anthropic's guide. Its
commands and files are in the sandbox.

## Keep it running

The worker runs while your terminal stays connected. A sandbox with nobody
connected pauses, and a paused worker takes no work.

One worker's sessions share the sandbox. For users who must not see each
other's files, use one environment and one sandbox for each.

Keep your Claude API key out of the sandbox. The worker does not need it.
