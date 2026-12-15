# Environment variables and secrets in PR previews

A pull-request preview runs the pull request's code, so it never gets
production's environment values. It starts with a clean environment, and you
choose what it receives: plain values from the pull request's Compose file and
test values you set in the production app's `pr-preview` scope.

## Variables every preview has

Every PR preview runs with these, refreshed on every push, so app code can
tell a preview from production:

| Variable | Value |
|---|---|
| `GREGALE_PREVIEW` | `1` |
| `GREGALE_PR_NUMBER` | The pull request number |
| `GREGALE_GIT_BRANCH` | The pull request's branch |
| `GREGALE_GIT_COMMIT` | The commit the preview runs |

## What a preview does not get

The root and existing production dependencies start with a clean app
environment: Gregale does not copy production environment values into PR
previews. It injects the PR's declared internal service bindings after
source scan. A new PR push clears environment values left on older preview
rows. `gregale preview create` follows the same rule: the preview gets the
production app's service binding URLs and none of its environment values.

The credential a password or API-key gate verifies does not reach a preview
either: the gateway removes the `Authorization` header before the request
reaches it. Production apps still receive it.

## Values from the pull request's Compose file

When the Compose file opts in with `x-gregale-env-import: true`, each preview
imports the plain values its service declares at the PR head, with the same
rules as a project deploy. Secret-looking values are skipped. An address of
another project service becomes its Gregale address, which reaches the same
PR's sibling. Every push imports them again from the new head.

A preview service that reads a Compose datastore's address, such as
`DATABASE_URL: postgres://app:secret@db:5432/app`, needs a value for previews:
without one the preview is not built, and its `gregale-preview` check names
the variable and the `gregale env set --app … --env pr-preview` command that
gives previews a test datastore.

## Test values and secrets for every preview

Values and secrets you set on the production app in the `pr-preview` scope are
given to each of its previews when the preview is built or reopened:

```sh
gregale env set --app shop-api --env pr-preview STRIPE_KEY=sk_test_…
```

They override the PR's Compose values. Anyone who can open a pull request
runs code with these values, so they can read them: keep test credentials
here, never production ones. For external datastores, put test credentials
here too.

- Changing a value reaches each preview at its next build.
- Removing one from `pr-preview` also removes it from each open preview that
  still holds the copy it was given. A value you changed on a preview itself
  stays.
- `pr-preview` cannot be the name of a project environment.

A project on [branch previews](environment-branches.md#pull-request-previews)
uses the same scope: each pull request's branch gets these values and secrets
over production's plain values, and none of production's secrets.

## When a preview is blocked by missing configuration

For a single-app GitHub preview, Gregale reads `.gregale/required-secrets.json`
from the exact PR head before queuing the build. A required key that the
`pr-preview` scope does not supply blocks the build.

The `gregale-preview` check and `gregale preview wait` report the affected keys
and the repair action. The environment API and MCP's `gregale_get_preview`
include the same information under `diagnosis.configuration_preflight`.
Reports contain key names and readiness only, never values.

After adding the missing values to the production app's `pr-preview` scope,
request a retry using the full SHA shown in the check. This requires deploy
access to the parent app.

```bash
gregale preview retry pr-42-checkout --head "$PR_HEAD_SHA"
gregale preview wait pr-42-checkout --commit "$PR_HEAD_SHA"
gregale preview verify pr-42-checkout --head "$PR_HEAD_SHA" --path /health
```

The retry queues a fresh configuration check while Gregale retains the original
GitHub delivery. Repeated requests for the same head converge on one accepted
build. If the pull request advances, check the new head instead. In MCP, call
`gregale_retry_preview_configuration` with the production parent `app`, the
root `preview` slug, and the full `head` SHA.

## Related

- [Reach other services from a PR preview](pr-preview-service-calls.md)
- [Environment variables](env.md)
- [PR preview environments](preview-environments.md#environment-values-and-secrets)
