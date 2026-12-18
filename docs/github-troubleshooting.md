# Troubleshoot GitHub deploys

When a push does not deploy, or GitHub cannot be connected, start with
`gregale github status`. It shows the binding, its health and the recent
GitHub events that reached the app, with the reason an event deployed nothing.

```bash
gregale github status my-api
```

## A push did not deploy

Common reasons `github status` reports:

- **Production deploys come from your GitHub Actions workflow.** With
  `gregale github setup`, the GitHub App hands production deploys to the
  workflow; check the workflow run instead. See
  [Deploy from GitHub Actions or after CI passes](github-deploy-after-ci.md).
- **Nothing deploys that branch.** Only the app's production branch deploys.
  Without `--branch`, it is the repository's default branch at the time you
  bound the app.
- **`[skip deploy]` is in the commit message.**
- **The commit only changed ignored paths**, or, in a project, files outside
  the app's directory.
- **The CI gate has not passed.** With `--wait-for CI`, a push deploys only
  once the named workflow's run for that commit succeeds, and a commit that is
  no longer the branch head is skipped.

To follow one push and see what happened to it, run `gregale release follow`
from the checkout; see [Follow a GitHub push to its release](github-follow-push.md).

## You changed the repositories the installation can see

After adding or removing repositories for the Gregale GitHub App on GitHub,
recheck access:

```bash
gregale github sync my-api
```

## Connection errors

| Error | Meaning |
|---|---|
| `github_org_admin_required` | Only an admin of the organization can connect its installation. |
| `github_installation_owner_required` | A personal installation can be connected only by its owner. |
| `github_permission_pending` | An organization owner has not accepted a permission the Gregale GitHub App asks for. |
| `github_account_conflict` | The installation is connected to another Gregale account. |
| `github_installation_required` | Several installations are connected; pass `--installation-id`. |
| `github_repo_not_accessible` | The installation cannot see the repository; add it to the installation on GitHub. |

Connection failures in Settings → Integrations explain the reason and next
step. **Install on GitHub** starts a fresh installation request when you need
to choose another account.

## GitHub Actions deploys fail to sign in

Actions deploys are tied to the repository's GitHub owner and repository IDs,
recorded when it was bound. Rebind the repository through the GitHub
installation if the connection predates that check and the workflow uses
GitHub's immutable subject format, or if the repository moved to a different
owner. A rename keeps the same identity.

## Every push deploys twice

A starter workflow from `gregale deploy --github` deploys pushes while the
GitHub App deploys them too. Replace it with `gregale github setup`, which
writes a workflow and hands production deploys to it.

## Previews are missing or failing

See [PR preview status on GitHub](pr-preview-github-status.md#why-a-preview-could-not-be-set-up)
and [Choose which pull requests get previews](pr-preview-settings.md).

## Related

- [Connect a GitHub repository and deploy on push](github-connect-repository.md)
- [Follow a GitHub push to its release](github-follow-push.md)
- [Deploys](deploys.md#deploy-from-github)
