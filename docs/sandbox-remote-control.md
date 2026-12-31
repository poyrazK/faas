# Use Claude Code in a sandbox from the Claude app

Claude Code's Remote Control shows a sandbox in the Claude app, on the web, the
desktop and your phone. The session runs in the sandbox, so you can close your
laptop.

This command is not open to customers yet.

## Before you start

- A paid Gregale plan: Free has no persistent sandboxes.
- A Claude plan that includes Remote Control. An API key does not work. On Team
  and Enterprise, an owner must turn Remote Control on first.

## Turn it on

```sh
gregale sandbox session create --kind persistent --preset claude-code --network web --name my-machine
gregale sandbox session remote-control start SANDBOX_ID --spend-limit 5
```

1. Sign in to Claude when Claude Code asks. Gregale does not see or store your
   login.
2. Answer Claude Code's questions: whether to trust the directory, and whether
   to turn on Remote Control.
3. When it shows a link, press Ctrl+] to leave it running.

The sandbox is now in the session list at claude.ai/code and in the Claude app.

To see its terminal again, run the same command.

## What it costs

**The sandbox stays awake, and is billed, until you stop it**, also while nobody
uses it: a paused sandbox would drop out of the Claude app. `--spend-limit` is
the most it may cost, in dollars, before Remote Control stops. Your plan also
stops it after 1 day on Hobby, 3 days on Pro and 7 days on Scale.

```sh
gregale sandbox session remote-control stop SANDBOX_ID
```

## If something goes wrong

- **The sandbox left the Claude app.** It reached its limit or was paused. Run
  the command again with a new `--spend-limit`.
- **You have to sign in again.** Pausing keeps the login, but only `/workspace`
  is backed up. If the sandbox's machine fails, sign in again. Each sandbox has
  its own login.
