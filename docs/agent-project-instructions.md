# Add Gregale deploy instructions to AGENTS.md

Coding agents read a project's `AGENTS.md` to learn how to work in it. The
`gregale` CLI writes a section there that tells an agent how to deploy,
check and roll back your app, and which actions need your OK first.

## New projects

`gregale init` writes an `AGENTS.md` into each new project. Edit it like any
other project file; the CLI never overwrites an existing one.

## Existing projects

Run this in the project's root, with your app's name:

```sh
gregale init --agents --name my-api
```

It adds a "Deploying to Gregale" section to `AGENTS.md`, and creates the file
if the project has none. The section covers how to deploy `my-api`, verify
it, read a failed deploy and roll back.

- Without `--name`, the CLI uses the app the checkout is linked to, or else
  the directory name.
- Running it again replaces the section in place. The rest of the file stays
  as you wrote it.
- `--dry-run` shows the changes without writing them.

## Agents that need a pointer to AGENTS.md

Codex, Cursor and Antigravity read `AGENTS.md` on their own. For the others,
the same command also:

- adds `@AGENTS.md` to an existing `CLAUDE.md`. Claude Code reads
  `AGENTS.md` by itself only when a project has no `CLAUDE.md`.
- creates `.gemini/settings.json` naming `AGENTS.md`, in a project that has a
  `.gemini` folder (where Gemini CLI keeps its project settings). It never
  rewrites an existing settings file; it tells you what to add instead.

## Where agents read the rest of the docs

The section in `AGENTS.md` covers one project. For everything else, agents can
read the Gregale docs as plain text: [`llms.txt`](https://gregale.dev/llms.txt)
lists every page, and adding `.md` to a docs URL returns that page as
Markdown. See [Documentation for agents](agents.md#documentation-for-agents).

## Related

- [Use Gregale from coding agents](agents.md)
- [Deploy with Claude Code](claude-code.md)
- [Deploy with Gemini CLI](gemini-cli.md)
- [Deploy with Antigravity](antigravity.md)
