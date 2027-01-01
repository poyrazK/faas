# See what a release brought

`gregale release notes` lists the commits, pull requests and authors of a
release, and what else changed since the release before it.

```bash
gregale release notes v42 --app my-api
gregale release notes v42 --app my-api --against v38   # start from another release
gregale release notes v42 --app my-api --markdown      # for a changelog or a GitHub release
```

The same notes are at `GET /v1/deployments/{id}/release-notes`.

## What the notes contain

- **Pull requests and commits**, newest first, up to 250. A pull request is
  recognized by GitHub's own squash and merge messages: `Add gift cards (#12)`
  and `Merge pull request #12 from …`.
- **Authors**, by GitHub login or commit author name. Email addresses are
  never shown.
- **No longer included:** commits the earlier release had and this one does
  not, as after a rollback.
- **Changes:** the summary line of
  [`gregale release diff`](releases-diff.md): code, configuration keys,
  packages, runtime settings and the release command.

Commits need both releases to come from the GitHub repository connected to the
app's project. Otherwise the notes say why the commits are missing and show the
other changes.

## Add an AI summary

```bash
gregale release notes v42 --app my-api --summary
```

A model writes two to four sentences for the people who use your app. This
happens only when you ask, and needs permission to deploy.

- **Cost:** it uses a model Gregale supplies and is paid from your
  [AI allowance](ai-gateway.md), then your credit. The cheapest suitable model
  is chosen; name another with `--model`.
- **Your own provider key:** pass `--integration <id> --model <name>`. Your
  provider bills the call.
- **What the model reads:** commit subjects, pull request titles and the
  one-line list of changes. It gets no code, variable names, secrets or author
  names.
- **Limits:** 5, 20, 100 or 500 summaries a day on Free, Hobby, Pro or Scale.
  A summary that could not be started within an hour fails and does not count.

The summary is kept with the release. `--regenerate`, or naming another
`--model` or `--integration`, writes a new one; the notes show the earlier one
until the new one is ready. It is written by AI, so read it before you publish
it.

## Send the notes when a release goes out

```bash
gregale alert channel list                                              # Slack and email channels you have
gregale release notes-delivery --app my-api --notify team-slack,ops-email
gregale release notes-delivery --app my-api                             # where they go, and the last one sent
gregale release notes-delivery --app my-api --off
```

From then on, every production release is announced once, when it has taken
over production: at the end of its canary, when it goes live without one, or
when a manual traffic split reaches 100%.
The message lists up to 12 pull requests and commits, the changes, and a link
to the release. A rollback announces nothing, and a preview never does.

- **If GitHub cannot be read,** Gregale tries again for about 15 minutes, then
  sends the notes without commits and says so.
- **If the notes cannot be written** for another reason, Gregale tries for about
  half a day and then marks them `skipped`.
- **AI summary:** the message includes one if you asked for it while the
  release was still rolling out. Sending notes never starts one, so it costs
  nothing.
- **Who can change it:** organization owners and admins, with a signed-in
  session or an admin key. PagerDuty channels do not get release notes.

### To your own system

Add a webhook that names `release.notes.ready`:

```bash
gregale webhook create --app my-api --target-url https://example.com/releases --event release.notes.ready
gregale release notes-delivery --app my-api --webhooks
```

An [account release webhook](account-release-webhooks.md) can name it too, and
gets the notes of every app that has delivery on. The event is sent only to
webhooks that name it. Its payload has `commits` (up to 100), `pull_requests`,
`authors`, `changes`, `compare_url` and `markdown`, the text of
`gregale release notes --markdown`.

### To GitHub Releases

Let the workflow that deploys your app create the release, with its own
GitHub token. Gregale needs no permission to write to your repository.

```yaml
on:
  push:
    tags: ["v*"]

jobs:
  release:
    runs-on: ubuntu-latest
    permissions:
      contents: write   # create the GitHub release
      id-token: write   # sign in to Gregale
    steps:
      - uses: gregale-dev/deploy-gregale@v1
        id: deploy
        with:
          app: my-api
          wait: "true"
      - uses: gregale-dev/setup-gregale@v1
      - name: Create the GitHub release
        env:
          GH_TOKEN: ${{ github.token }}
          GREGALE_TOKEN: ${{ secrets.GREGALE_TOKEN }}
          DEPLOYMENT: ${{ steps.deploy.outputs.deployment-id }}
        run: |
          gregale release notes "$DEPLOYMENT" --markdown > notes.md
          gh release create "$GITHUB_REF_NAME" --repo "$GITHUB_REPOSITORY" --verify-tag --notes-file notes.md
```

`GREGALE_TOKEN` is an API key that can read deployments.

Agents on the [MCP server](mcp.md) read release notes with
`gregale_get_release_notes` from the `release` toolset.

## Related

- [See what a release changes](releases-diff.md)
- [Releases](releases.md)
