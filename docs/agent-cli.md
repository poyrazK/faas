# Run the Gregale CLI from a coding agent

A coding agent can drive the `gregale` CLI the same way you do. Two global
options make it safe to script: `--non-interactive` and `--json`. Put them
before the command.

```sh
gregale --non-interactive --json whoami
gregale --non-interactive --json capabilities
gregale --non-interactive --json deploy --name my-api
gregale --non-interactive --json logs my-api --since 15m --level error
gregale --non-interactive --json rollback my-api --to v41
```

## What non-interactive mode changes

- The CLI never prompts and never opens a browser.
- Results go to stdout as JSON.
- Errors go to stderr as one Problem object with a stable `code`, a
  `category`, the `exit_code` and, when there is one, a `hint`.
- Known credentials are redacted from both.

The agent needs its own credential in `GREGALE_TOKEN`; see
[Give a coding agent its own API key](agent-api-key.md).

## Exit codes and what to do next

| Exit code | Category | What the agent should do |
|---|---|---|
| `0` | — | Continue |
| `1` | `invalid_request` | Fix the arguments or the project, or use another way when the feature is off on this installation; don't retry unchanged |
| `2` | `authentication` | Stop and ask for a valid `GREGALE_TOKEN` |
| `3` | `temporary_failure` | Run the `resume_command` if the output has one; otherwise inspect state, then retry |
| `4` | `not_found` | Check the app or deployment name |
| `5` | `conflict` | Read the current state before retrying |
| `6` | `permission_denied` | The key lacks a scope or the plan lacks the feature |
| `130` | `cancelled` | The command was interrupted or declined |

After a temporary failure, the server may already have accepted a deploy.
Check before building again; see
[Check that an agent's deploy works](agent-verify-deploy.md).

## Deletes and replacements need explicit approval

Commands that delete or replace something need an explicit flag, such as
`--yes` for deleting an app. Preview them with `--dry-run` first. Without the
flag the command exits `1`: `--non-interactive` never approves on the agent's
behalf.

An agent key can also be set to ask a person before deletes, production
changes and other risky requests. See
[Choose which agent requests need your approval](agent-approval-settings.md).

## Which agent ran the CLI

When Claude Code, Codex, Cursor or Gemini CLI runs the CLI, the CLI adds the
agent's name to its User-Agent, for example
`gregale/0.1.0 (linux/amd64; agent=claude-code)`. Gregale records that name
with the apps and deploys the agent makes, so it can see which agents its
customers use.

The CLI sends nothing else about the agent, and the name never changes what a
command is allowed to do. Set `DO_NOT_TRACK=1` to leave it out.

## Related

- [CLI configuration](cli-config.md): the full contract, including pagination
  and profiles
- [Check that an agent's deploy works](agent-verify-deploy.md)
- [Use Gregale from coding agents](agents.md)
