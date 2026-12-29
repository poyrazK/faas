# Hand a Claude Code task to a sandbox

`gregale sandbox handoff` sends a Claude Code task from your computer to a
sandbox: the project's files, its Git history and the conversation. Claude goes
on there with everything it already knows.

This command is not open to customers yet.

## Send a task

Leave Claude Code, then run this in the same directory. The sandbox gets a
copy, so what you add to the conversation here afterwards does not reach it.

```sh
gregale sandbox handoff
```

1. The command shows the directory's newest conversation and asks before it
   sends anything.
2. It starts a sandbox and sends the files and the conversation.
3. Claude Code opens in your terminal. Sign in when it asks; your login on this
   computer is not sent.

To send another conversation, name it with `--conversation ID`. To send the
task without opening it, add `--no-open`.

## Go on later

Press Ctrl+] to leave the terminal. To come back:

```sh
gregale sandbox handoff attach SANDBOX_ID
```

**Keep the terminal connected while Claude works.** The sandbox stops when
nobody is connected, and goes on when you attach again. On Free, which has no
persistent sandboxes, it ends after 10 minutes without a connection and after
30 minutes in any case, and the task in it is lost.

Your plan also limits how long one terminal runs: 5 minutes on Free and Hobby,
30 on Pro and 60 on Scale. Signing in counts. At the limit Claude Code stops,
even in the middle of a turn, and `attach` starts it again with the same
conversation.

If the sandbox's machine fails, the sandbox starts again from the last backup
of `/workspace`, at most 10 minutes old. The conversation and your Claude login
in it are gone. `attach` then offers to send the conversation from this
computer again, as it was when you handed it off or last brought it back.

## Bring it back

Leave Claude Code on this computer first, then run:

```sh
gregale sandbox handoff pull SANDBOX_ID
```

- **Files** changed in the sandbox come back into the directory you handed off.
  If a file changed on both sides, no file is changed here and the command
  prints how to settle it. The conversation still comes back.
- **Commits** made in the sandbox go to a new branch, `gregale/SANDBOX_ID`. Your
  own branch, index and remotes do not change.
- **The conversation** takes the place of your copy, which is kept for 7 days.
  If you went on with it here in the meantime, nothing is merged: the
  sandbox's conversation is saved beside yours under a new ID.

The command prints how to go on, with the right conversation ID:

```sh
claude --resume CONVERSATION_ID --permission-mode default
```

Keep `--permission-mode default`. Web pages and packages in the sandbox can
have influenced the conversation, and with it Claude asks before it runs a
tool here.

You can pull while Claude still works there, and again later for the turns
made since. A conversation you started in the sandbox itself, with `/clear`
for example, stays there.

## What a conversation holds

The file holds more than the chat: command output, the contents of files Claude
read, and your own `CLAUDE.md` and memory. Any of these can contain secrets.
Send it only if you would put all of it in the sandbox. Closing the sandbox
deletes it there; a checkpoint you took of the sandbox keeps a copy.

`.git` and files that `.gitignore` or `.gregaleignore` match are not sent as
files. See [Develop in a sandbox](sandbox-dev.md#what-is-not-synced).

## Limits

- Claude Code only.
- A conversation can be up to 256 MB.
- Saved tool results and subagent conversations stay on your computer, so
  Claude may run a tool again.
