# Develop in a sandbox

`gregale sandbox dev` runs your project in a sandbox while you edit it on your
computer. It starts a session, copies the directory in, keeps both sides in
step while either one changes, and shows your program's output in your
terminal. Your editor stays local; the program, its dependencies and whatever
an agent does run inside the session's VM.

## Run a project

```sh
cd my-app
gregale sandbox dev . --port 3000 -- sh -c 'npm install && npm run dev'
```

Open `http://127.0.0.1:3000`. Save a file and the change reaches the sandbox,
where the development server reloads it. Files the program writes come back to
your directory.

Press Ctrl-C to stop. The program is asked to exit, the directory is synced
once more, and the session is closed.

## Run tests or a one-off command

```sh
gregale sandbox dev . -- sh -c 'npm ci && npm test'
```

The command ends when the program does and returns its exit code, after
bringing back the files it wrote. Only the program's output goes to stdout;
messages about the sync go to stderr.

## Save the settings for your team

Put the command, the ports and the session's shape in the directory's
`gregale.yaml`, and everyone starts the project the same way:

```yaml
# gregale.yaml
dev:
  sandbox:
    command: npm install && npm run dev
    ports: [3000]
```

```sh
gregale sandbox dev
```

The block also takes `to`, `preset`, `template`, `ram_mb`, `network` and
`docker`, which mean what the options below do. An option, or a program after
`--`, wins over the file. `--sync-only` runs no program. With `--session`, the
keys that shape a new session are ignored. Deploys ignore the block.

## Work beside an agent

Without a program, `sandbox dev` only syncs and prints the session ID:

```sh
gregale sandbox dev . --preset claude-code --network web
```

Run commands in the session from another terminal with
`gregale sandbox session exec <id> -- <program>`. The agent's edits arrive in
your directory as it makes them, and yours reach the agent.

## What is not synced

`.git`, `node_modules/`, `.venv/` and everything Git ignores stay on their
side. That includes the `.gitignore` files in the folders above, up to the top
of the repository, `.git/info/exclude` and your global ignore file. To skip
files Git keeps, list them in a `.gregaleignore` file, in any folder. If you
name a folder that is itself ignored, it is synced.

A file Git tracks is synced even when an ignore file names it (you added it with
`git add -f`), unless `.gregaleignore` names it too.

So install dependencies
inside the sandbox, as the examples do. Those files are gone when the session
closes. To keep them between runs, keep the session:

```sh
gregale sandbox dev . --keep -- sh -c 'npm install && npm run dev'
gregale sandbox dev . --session <id> -- npm run dev
```

The first command prints the ID to use in the second. A session you pass with
`--session` is never closed for you. Close it with
`gregale sandbox session delete <id>`.

## Commits

`.git` itself is not synced. When the sandbox can fetch your repository from
its `origin`, it starts from your commit and follows yours after each sync.
Commits made in the sandbox stay there, unless you add `--commits`:

```sh
gregale sandbox dev . --commits --preset claude-code --network web
gregale sandbox session sync $SANDBOX_ID . --commits
```

- Commits on the branch checked out in the sandbox come to a branch here,
  `gregale/SANDBOX_ID`. Your own branch, index and remotes do not change.
- Git in the sandbox uses your `core.autocrlf` and `core.eol` settings, so files
  with Windows line endings do not show up as changed there.
- When the sandbox cannot fetch `origin`, as with a private repository, your
  last commit is sent from this computer, without the older history. Your Git
  login is not sent. If that commit holds a file your ignore files keep out of
  the sandbox, or is over 256 MB packed, only the files go and the command says
  so.

The changes are usually in your files already, as uncommitted edits. If the
branch continues yours, the command prints the `git reset` that takes the
commits over and keeps your files as they are. After that the next sync moves
the sandbox on with you. If you rebase or cherry-pick the commits instead, the
sandbox keeps its own.

`--commits` needs the top directory of the repository: in a folder inside it,
the command stops and names the directory to sync. Pass `--commits` from the first
sync on: a sandbox that already has your files without Git does not get it
later. `sandbox dev` does not close a sandbox that holds commits it could not
bring, for example on another branch.

## When both sides change a file

Changes to different files need nothing from you. When a text file under
256 KiB was edited on both sides, the edits are merged if they are on
different lines and not next to each other. Your version from before the merge
is kept, as below. Anything else changed on both sides stops the sync for you
to decide, and neither version is overwritten.
Choose a rule up front with `--on-conflict local`, `remote` or `keep-both`.

If the last sync cannot finish, because of a conflict or a lost connection,
the session is left running and the command prints how to sync and close it.

A file that cannot be synced does not stop the others: one you may not read, or
one with a line break in its name. The command names it.

A delete of many files on one side is held until you confirm it, so an emptied
directory does not empty the other one.

Files on your computer that a sync replaced or deleted are kept for 7 days:

```sh
gregale sandbox session undo .                 # list
gregale sandbox session undo . --from latest   # bring back
```

## Sync a session once

These work on any session you have, without `sandbox dev`:

```sh
# Send your edits, run the tests, bring back the files they wrote
gregale sandbox session sync $SANDBOX_ID . --timeout 10m -- npm test

# See what the sandbox would change here, then take only some of it
gregale sandbox session sync $SANDBOX_ID . --diff
gregale sandbox session sync $SANDBOX_ID . --only src
```

The first command exits with the program's exit code, and runs nothing when
the first sync stops on a conflict. `--diff` changes nothing. After `--only`,
the other changes wait for a later sync.

## Try ideas in forks

Fork a session, let each fork work, then bring the best one back:

```sh
gregale sandbox session fork $SANDBOX_ID --count 3
gregale sandbox session compare $SANDBOX_ID -- npm test
gregale sandbox session transfer $FORK_ID $SANDBOX_ID --dry-run
gregale sandbox session transfer $FORK_ID $SANDBOX_ID
```

`compare` lists what each running fork changed, names the files more than one
changed, and says how the program ended in each. It changes no files itself.

A transfer writes or deletes only files the fork changed. A small text file edited
in both sessions is merged when the edits are on different lines. Any other
file both changed stops the transfer, and nothing changes until you pick a
side with `--on-conflict from` or `--on-conflict to`. Files that merge are still
merged then, unless you add `--merge=false`.

Gregale copies the files from one sandbox to the other directly. A transfer of
more than 50,000 files or 256 MiB of changes, or one that takes too long, passes
through your computer instead and is not kept on it.

## Options

| Option | What it does |
|---|---|
| `--port N` | Forwards the same port on your computer to the sandbox. Repeat it for more ports. If the local port is taken, a free one is used and printed. |
| `--preset`, `--template` | What the session starts from. The default is `ubuntu`, with Node.js and Python, or the standard agent image where Ubuntu is not offered (as in the beta). |
| `--ram-mb N` | The session's memory, within your plan. |
| `--network MODE` | `registries` (default) reaches package registries and GitHub, `web` reaches the internet, `none` reaches nothing. |
| `--docker` | Starts Docker Engine in the session. See [Run Docker in a sandbox](sandbox-docker.md). |
| `--lifetime 2h` | Ends the session after this long. |
| `--to DIR` | Syncs with a directory below `/workspace`. |
| `--sync-only` | Runs no program, not even the one `gregale.yaml` names. |
| `--commits` | Brings commits made in the sandbox here. See [Commits](#commits). |
| `--git=false` | Sends the whole tree instead of letting the sandbox fetch your repository's commit from its origin. |

A program runs for at most your plan's longest command time; `sandbox dev`
says so when it reaches it. The session is billed like any other: while it
runs, and not while it is frozen.
