# Use a sandbox over SSH

Open a shell in a sandbox, or work in it from your own editor. The sandbox
must have the ID 1000 user `app`, as every Gregale preset does.

## Open a shell

```sh
gregale sandbox session ssh SANDBOX_ID
```

The shell starts in `/workspace`. To run one command there instead, put it after
`--`:

```sh
gregale sandbox session ssh SANDBOX_ID -- git status
```

If the sandbox has no SSH server, the first connection installs one. That needs
a sandbox with internet access (`--network web`).

## Open your editor

```sh
gregale sandbox session ssh SANDBOX_ID --editor code --folder /workspace/app
```

`--editor` takes `code` (VS Code), `cursor` or `zed`. VS Code and Cursor need
their Remote - SSH extension and a sandbox made with `--preset ubuntu`: they do
not support Alpine Linux, which the other presets use.

## Use ssh, scp, rsync and other tools

```sh
gregale sandbox session ssh --setup
```

This adds one `Include` line to `~/.ssh/config`. Every sandbox is then the SSH
host `SANDBOX_ID.gregale`:

```sh
scp notes.md SANDBOX_ID.gregale:/workspace/
rsync -a ./src/ SANDBOX_ID.gregale:/workspace/src/
ssh -L 5432:localhost:5432 SANDBOX_ID.gregale
```

Plain `ssh` starts in the home directory, not in `/workspace`. `rsync` must be
installed in the sandbox too. If it is missing, install it there first.

These hosts, and editors, use your active Gregale profile. To undo it, delete
the line.

## What it costs

A sandbox stays awake, and is billed, while an SSH connection is open. An
editor window keeps one open even when you do nothing. Close it when you stop
working. A persistent sandbox then pauses, and your next connection resumes it.

## Security

- No port of the sandbox is opened to the internet. Connections travel through
  Gregale and need your account's access.
- The CLI makes a key for sandboxes only, in `~/.config/gregale/ssh`. Your SSH
  agent is not forwarded.
- After `--setup` or `--editor`, a key that your own `~/.ssh/config` names under
  `Host *` can also be offered to the sandbox. The sandbox then sees your public
  key, never the private one. To prevent it, name that key only for the hosts
  that need it.
- While you are connected, the sandbox's environment variables are also in a
  file in its memory. It is deleted within a minute of the last connection.
  Before you make a checkpoint, disconnect and wait a minute.
- The CLI gets the sandbox's host key from Gregale, so `ssh` never asks you to
  trust an unknown one.

## Limits

One sandbox takes 32 connections at a time.
