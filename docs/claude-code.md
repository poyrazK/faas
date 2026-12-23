# Deploy with Claude Code

Choose the [Gregale plugin](#install-the-gregale-plugin) to work with
a browser sign-in, or [use the Gregale CLI](#install-the-cli-and-sign-in)
for shell commands and automation. You can use the plugin without
installing the CLI.

## Install the Gregale plugin

[Open Gregale in the Claude directory](https://claude.ai/plugins/id/aabb57ff-2d04-464a-8bb4-dc628bb4d365%40anthropic-plugin-directory?via=directory)
and select **Add**. Alternatively, run this once inside Claude Code
2.1.275 or later.

```text
/plugin install gregale --marketplace gregale-dev/gregale-claude-code-plugin
```

Choose one installation method. If you used the older CLI-based plugin,
open the Installed tab in `/plugin` and disable that copy first. Run
`/reload-plugins` or restart Claude Code if the skills do not appear.

Open `/mcp`, select Gregale and sign in through your browser. Start with
**Inspect only** for an app you can access. Replace `my-api` with its name.

```text
/gregale:diagnose Which release is serving my-api? Check its health without changing anything.
```

Check the serving release and its health. A staged release at 0% traffic
is separate from the release serving users. If no app is visible, confirm
the connected account and which apps you allowed.

Starting with a local project? Try a review without uploading anything.

```text
/gregale:deploy Review this project's start command and port locally. Do not upload files or deploy.
```

When you want to deploy, choose **Deploy and manage apps** and review the
target and files before approving an upload. The first deployment can
serve immediately. The [FastAPI walkthrough](https://gregale.dev/integrations/claude-code)
shows how to verify a staged update before moving traffic.

The remaining steps use the CLI. See [Use Gregale from coding agents](agents.md)
for scoped keys and approval settings.

## Install the CLI and sign in

```sh
curl -fsSL https://get.gregale.dev | sh
gregale login
```

`gregale login` opens your browser once, and Claude Code uses that login for
every `gregale` command it runs. Where nobody can open a browser, such as a
container or CI, put a scoped key in Claude Code's environment as
`GREGALE_TOKEN` instead; see
[Give the agent its own key](agents.md#give-the-agent-its-own-key).

Moving a static frontend first? [Try a Cloudflare Workers site on a Gregale URL](https://gregale.dev/docs/migrate-cloudflare-workers-static-site) before changing DNS.

## Tell Claude Code how the project deploys

Projects made with `gregale init` include an `AGENTS.md` with Gregale's
deploy, check and rollback steps.

For an existing project, run this in its root:

```sh
gregale init --agents --name my-api
```

It adds a Gregale section to `AGENTS.md`; see
[Project instructions for agents](agents.md#project-instructions-for-agents).
It also adds `@AGENTS.md` to an existing `CLAUDE.md`.

Claude Code reads `CLAUDE.md`; recent versions also read `AGENTS.md` when a
project has no `CLAUDE.md`. If the project has a `CLAUDE.md`,
`gregale init --agents` adds this line at the top of it; on a project without
one, add it yourself to be sure on any version:

```text
@AGENTS.md
```

## Deploy

Ask in your own words, for example:

> Deploy this project to Gregale as my-api. Check what Gregale detects first,
> and verify the app answers after.

Claude Code then runs commands like these, asking you before each one unless
you have allowed it:

```sh
gregale deploy --dry-run
gregale --non-interactive --json deploy --name my-api
gregale --non-interactive --json release verify <deployment-id> --app my-api --path /
```

`--dry-run` shows the framework, start command and port Gregale detects, and
warns about problems such as a server bound to `localhost`. When a deploy
fails, the error names the cause, and Claude Code can read more with:

```sh
gregale --non-interactive --json app health my-api --errors
gregale logs my-api --since 15m
```

A new app can be private: its URL answers `401` until you open it. If the app
should be public, such as a site people open in a browser, ask Claude Code to
add `access: public` to its `gregale.yaml`; every deploy, including through the
MCP server, keeps it public ([declare access](auth.md#declare-access-in-gregaleyaml)).

## Roll back

> The last deploy of my-api broke the checkout page. Roll it back.

```sh
gregale --non-interactive --json rollback my-api
```

The command returns when the previous release serves again. See
[Safe releases](releases.md).

## What Gregale learns

The CLI tells Gregale that it runs under Claude Code, so Gregale can see
which agents its customers use. It sends nothing else about the session. Set
`DO_NOT_TRACK=1` to leave it out.
