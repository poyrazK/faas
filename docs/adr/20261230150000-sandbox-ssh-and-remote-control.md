# ADR-20261230150000 · SSH, editors and Remote Control for sandbox sessions

- **Status:** proposed (owner asked for it 2026-12-30)
- **Date:** 2026-12-30
- **Builds on:** ADR-20261027090013 item 17 (TCP tunnel), ADR-20261122132055
  (persistent sessions), ADR-20261227143703 amendment 1 (`keep_awake`)

## Context

A persistent sandbox can be a developer's own cloud machine, but people reach
it only through our terminal. Other hosts offer SSH, editors over SSH, and
Claude Code's Remote Control, which shows a machine in the Claude app.

## Decision

### SSH

`gregale sandbox session ssh ID` opens a shell or runs a command, `--editor`
opens VS Code, Cursor or Zed, and `--setup` makes every sandbox the SSH host
`<id>.gregale` for any other tool.

1. **A real sshd in the guest**, started by the CLI with an ordinary `exec`. It
   runs as `app` and listens on 127.0.0.1:22022. Editors need port forwarding,
   SFTP and many channels, which `exec` does not carry. No guest, vmmd, gateway
   or API change is needed.
2. **No public port.** The CLI is ssh's `ProxyCommand` and carries each
   connection over the TCP tunnel, which the session token authorizes. Losing
   access to the account ends access to the machine.
3. **No trust on first use.** The CLI reads the host key over the API and writes
   it before the server's first byte reaches ssh, with
   `StrictHostKeyChecking yes`. A sandbox that lost its home directory makes a
   new key, and the next connection records it. The answer comes from the
   sandbox, so it is parsed and checked before it is written.
4. **A key of its own**, in `~/.config/gregale/ssh`. The CLI does not read
   the user's keys, and the agent is not forwarded. After `--setup`, ssh itself
   still offers a key that the user's own configuration names for every host.
   Host blocks add keys up, so ours cannot prevent it.
5. **`~/.ssh/config` changes only on `--setup` or `--editor`**, by one `Include`
   line at the top. Plain `ssh` uses `ssh -F`.
6. **The session's variables** are written to the file sshd reads, because they
   hold its proxy settings and the placeholders of brokered credentials. They may
   also be secrets, so the file is in memory and goes within a minute of the
   last connection. The host key is in memory too, so that no published tool
   carries it.
7. **Every connection runs the start script.** It is safe to repeat, and a
   session resumed from its files alone has no sshd.
8. **Images.** `agent-base` and `sandbox-ubuntu` get `openssh-server`. Other
   images install it on the first connection, as root through the API. The same
   step remounts `/dev/pts` with the group `tty`: sshd gives terminals to that
   group, and without root it drops the connection when it cannot.

An open connection is a call in flight, so the session stays awake and is
billed while it lasts, an idle editor window included. sshd leaves the process
group of the command that started it, so the per-command limit does not end it.

VS Code and Cursor do not support Alpine over SSH, so `--editor` refuses them
for `claude-code` sandboxes and names the `ubuntu` preset.

### Remote Control

`gregale sandbox session remote-control start ID --spend-limit USD` runs
`claude remote-control` in a persistent `claude-code` session.

1. **`keep_awake` without a quiet time.** A paused machine drops out of the
   Claude app. Waiting time is therefore billed, and the limit is required.
2. **Variables cleared for this command only.** The preset sets
   `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`, with which Remote Control is
   unavailable. It also refuses API keys and other API addresses.
3. **Found by name.** The command's `$0` marks it in the session's command list,
   so any computer can reattach to it or stop it.
4. **Restarted.** The server exits after about 10 minutes without a network. It
   starts again unless it ran for less than a minute.

### No shared Claude login

One Claude sign-in for all sandboxes was asked for and is **not** built. Claude
Code's legal page (read 2026-12-30) says developers "may not collect, store, or
intermediate Claude.ai credentials or session tokens", and ADR-20261027090010 §7
already forbids it. The user signs in inside each sandbox, through Claude Code.
A normal pause keeps the login. An API key can be shared, as a brokered
credential, but does not work with Remote Control.

### Claude Managed Agents

A guide, `docs/sandbox-managed-agents.md`, and no code: Anthropic's worker only
makes outbound calls. The environment key goes in as a brokered credential, so
the agent's own commands cannot read it.

## Consequences

- SSH works on today's platform with a new CLI. Remote Control waits for
  `FAAS_SANDBOX_KEEP_AWAKE`. Until then its required `--spend-limit` is hidden
  and refused with the `sandbox-handoff` capability.
- `--editor code` and `--editor cursor` wait for `faas_sandbox_ubuntu`, which is
  off in production, because they need the `ubuntu` preset.
- At most `SandboxTCPConnsPerSession` (32) SSH connections per session.
- **Checked on production (rc.425, 2026-12-31)** with a `claude-code` session
  whose image has no sshd: first login in 4 s including the install, exit
  codes, `scp`, port forwarding, parallel logins, refusal of an unknown host key
  and of another client key, and a silent connection held for 13 minutes, past
  the 10-minute idle timeout.
- **Rejected:** an SSH server inside the CLI that maps channels to `exec` (no
  port forwarding, and editors depend on details of a real shell); a public SSH
  gateway (a new listener open to the internet, for the phone case alone).
