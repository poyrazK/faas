# Connect a GitHub repository and deploy on push

Connect GitHub once, bind an app to a repository, and every push to the app's
production branch deploys it. Gregale reports each deployment as a `gregale`
check on the pushed commit, and pull requests into the branch get
[preview environments](pr-preview-create.md).

## 1. Connect GitHub

In the dashboard, open **Account → Connect GitHub**, or run:

```bash
gregale github connect
```

GitHub asks you to authorize Gregale and, if the Gregale GitHub App is not
installed on your account or organization yet, to install it and choose its
repositories. It does not matter whether you signed in to Gregale with GitHub,
Google or a password.

## 2. Bind an app to a repository

In the dashboard, **New app** creates an app bound to a repository; an
existing app's page has **Bind a repository**. From the CLI:

```bash
gregale github repos my-api                       # repositories the installation can see
gregale github link my-api --repo acme/my-api      # production branch: the repository's default
gregale github link my-api --repo acme/my-api --branch release
gregale github status my-api
```

Without `--branch`, the production branch is the repository's default branch
on GitHub at the time you bind.

## 3. Push

A push to the production branch builds and deploys the app. Put
`[skip deploy]` in the commit message to skip one push.

- Several apps can be bound to one repository; each push deploys every one
  bound to the pushed branch, and, for a project, the project's apps whose
  source changed.
- An app bound on its own deploys beside a project bound to the same
  repository.

To watch a push until its release is live, see
[Follow a GitHub push to its release](github-follow-push.md).

## Release tags

A tag push deploys the apps bound to the branch whose head the tag points at;
a tag on an older commit deploys nothing. A project's tags deploy its
production branch. Annotated tags (`git tag -a`) and lightweight tags both
deploy the commit they point at.

## Several installations

If your GitHub user can connect more than one installation (your personal
account and an organization, say), Connect GitHub asks which one. Connect
another later the same way. With several connected, name one with
`--installation-id`; `gregale github status` lists them.

## Who can connect

A personal installation can be connected by its owner; an organization's
installation by an admin of the organization. Each installation belongs to one
Gregale account.

If GitHub shows only other people's personal installations, Connect GitHub
continues with installing Gregale on your own account. Connection failures in
Settings → Integrations explain the reason and next step. **Install on GitHub**
starts a fresh installation request when you need to choose another account;
the return to Gregale remains verified.

## Renames and transfers

Renaming or transferring the repository, or renaming the user or
organization, keeps the binding. A transfer to a different owner needs a
rebind before a GitHub Actions OIDC deploy; see
[Deploy from GitHub Actions or after CI passes](github-deploy-after-ci.md#how-actions-deploys-sign-in).

## Disconnect a repository

```bash
gregale github disconnect my-api --yes
```

Removing the binding stops push deploys for the app and tears down its PR
previews. Uninstalling the GitHub App, or removing the repository from it,
tears down the previews of every app bound to that repository.

## Related

- [Deploy from GitHub Actions or after CI passes](github-deploy-after-ci.md)
- [Troubleshoot GitHub deploys](github-troubleshooting.md)
- [Deploys](deploys.md#deploy-from-github)
