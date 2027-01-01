# ADR-20270101160500: Coding agents know the sandbox they work in

- **Status:** proposed
- **Date:** 2027-01-01
- **Related:** ADR-20261231093237 (MCP servers in a sandbox, whose relay
  connection and identity §5 uses), ADR-20261027090013 (sandbox sessions)

## Context

We ran five sandbox tasks once each with Claude Code and Codex against
production (CLI v0.1.18-rc.425). Claude Code finished all five and Codex four.
Codex served a page from a sandbox and could not share it: the CLI had no
command that exposes a port, and the MCP tool that does was not listed. Both
agents spent many calls on `--help`, and no sandbox tool was listed in either
one's first MCP listing.

Those agents drove a sandbox from outside. An agent that runs inside one knows
less: nothing in the guest says how long the session lives, which hosts it can
reach, or how to keep a process running.

## Decision

### 1. Evaluations

`scripts/agent-eval` gets five sandbox tasks: fix failing tests, serve and
share a page, recover from an out-of-memory kill, explain a blocked host, and
compare two programs from the same state. `gregale sandbox session expose`
closes the gap the baseline found.

### 2. `gregale sandbox info`

The guest's `gregale` reads the live session from vmmd over the existing
sandbox CLI channel: kind, resources, network rules, hosts refused so far,
open ports, MCP server names, time left and allowed actions; `--json` prints
the same as data. vmmd answers only for the session placed on its node as that
instance. Refused host names were chosen by the session, so they are printed
as untrusted text.

### 3. Briefing

A session from a coding agent preset (claude-code, codex, opencode) gets a text
of about 20 lines in each agent's system-level instruction file:
`/etc/claude-code/CLAUDE.md`, `/etc/codex/config.toml`
(`developer_instructions`) and `/etc/opencode/opencode.json`. It is written
before the first command and carries a mark. guest-init never changes a file
without that mark, and never touches the home or workspace. `briefing: false`
on create leaves it out.

### 4. Hints on failed commands

A failed command's result has a `hint` when the cause is known, such as a
memory kill or a time limit, with the next step. It is text only; the exit
code and output do not change.

### 5. Self-service

Services and `sandbox info` always work inside the session. Three actions
change what the account pays for or exposes, so each needs the creator's
permission in `self_service` on create: `checkpoint`, `extend` and `ports`.

- The guest posts to the outbound relay. vmmd signs the connection with the
  session's identity, outboundd forwards that assertion to apid, and apid
  verifies it. The assertion never enters the guest and the request cannot
  name a session.
- apid checks the permission at each call. It ends with the session, its
  instance, or the API key that gave it. A run's own token cannot give it.
- Plan limits apply as they do from outside. `extend` stops at the plan's
  longest lifetime.
- A port opened from inside is private. The session gets the address and never
  a preview token, and it cannot change a port that is already open.

### 6. MCP tools

A connection that names the `sandbox` toolset always lists ten tools that
cover a whole task. The rest stay behind tool search; nothing is removed.

## Consequences

- Two switches, both off: `FAAS_SANDBOX_AGENT_BRIEFING` (apid) and
  `FAAS_SANDBOX_SELF_SERVICE` (apid and outboundd). Self-service also needs
  `vmmd_sandbox_mcp` on every compute node, which opens the relay port.
- Code in a session with `self_service` can use these actions, including code
  the agent downloads. That is why nothing is allowed by default.
- Briefings and `sandbox info` need a guest image and vmmd from a release that
  has them. Older guests ignore the option.
- The baseline is one run per task and measures agents outside the sandbox, so
  it does not show what the briefing changes.
