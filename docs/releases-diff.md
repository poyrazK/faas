# See what a release changes

Check a deploy before it runs, compare any two releases afterwards, and read
the story of one release from build to full traffic.

## Before you deploy

```bash
gregale deploy --dry-run        # also spelled --diff
gregale deploy --preview        # local only, no login
```

`--dry-run` compares the changes it supports against the app's remote state
and fails on schema, quota or environment breaks; add `--lenient` to report
them without failing. It does not run the build or check readiness, and the
app can change before you deploy.

`--preview` (also `--plan`) infers the change locally without logging in. It
does not read the app's current configuration or guarantee the build will
succeed.

For a safe rollout, the dry run also shows the next rollout step and the
release that would be the rollback target:

```bash
gregale deploy --rollout safe --dry-run
```

## Compare two releases

```bash
gregale release diff v42 --app my-api                 # against the release before it
gregale release diff v42 --app my-api --against v38   # against any release of the app
```

It reports:

- **Code:** both commits, a GitHub compare link when both releases came from
  the same repository, and whether the image changed.
- **Configuration:** environment variables and secrets added, removed or
  changed, by key. Values are never shown.
- **Packages:** packages added, removed or upgraded, from the two builds'
  SBOMs (at most 100 per list).
- **Runtime settings:** handler, runtime base, port, entrypoint, command,
  probes, minimum instances, sidecars, workflows and environment override
  keys.
- **Release command:** the step that runs database migrations.

A section shows as unknown when its history is gone: configuration history
keeps the last 100 revisions per scope, and image releases have no build
SBOM.

For the commits, pull requests and authors behind the code change, use
[release notes](release-notes.md).

## Follow one release

Every release has a page at `/dashboard/releases/<id>`. The terminal shows the
same history:

```bash
gregale release timeline v42 --app my-api
gregale release timeline v42 --app my-api --json   # GET /v1/deployments/{id}/timeline
```

It shows where the release is (building, rolling out, held, watched after
the rollout, released, rolled back or replaced) with one line saying why, for
example "Held at step 2 of 4, 10% of traffic: 12 of 50 requests". Below that
come the events oldest first, from creation through each canary step and its
evidence to completion or rollback, and the same comparison as
`gregale release diff`.

While a canary rolls out, the page can advance it one step or abort it and
return traffic to the stable release.

For a quick view of the rollout status, the rollback target and what changed
since the previous deployment, use `gregale release summary v42 --app my-api`.
`gregale release list --app my-api` lists the app's releases.

## Related

- [Check API changes before a release](api-change-check.md)
- [See how your releases are doing](release-report.md)
- [See what looks different in a release](visual-checks.md)
- [How the default canary decides](rollouts-automatic-canary.md)
- [Roll back to an earlier revision](rollback-to-revision.md)
- [What changed between releases](releases.md#what-changed-between-releases)
