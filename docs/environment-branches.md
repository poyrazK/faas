# Environment branches

An environment branch is a short-lived copy of a project environment. Making
one takes a moment: Gregale copies the environment's configuration and
reuses each workload's existing build, so nothing is rebuilt and nothing
starts until a workload is called. Use a branch to try a change, run a
migration or a destructive test, or show a reviewer a working copy, then
delete it or let it expire.

Environment branches are in beta. Every plan includes them; the Free plan has
one branch at a time, which lives at most 24 hours and carries no database or
bucket data. See [Plans and limits](#plans-and-limits). For a lasting environment such as
staging, see [project environments](project-environments.md).

## Create a branch

```sh
gregale environment branch shop pr-42 --from production --ttl 24h
```

```
pr-42
  branched from: production at 2026-11-12T09:00:00Z
  expires: 2026-11-13T09:00:00Z
  egress: live
  data: ready
  web: deployment 3f0c… from 9a1d… (starts once the branch is ready)
    https://…
```

- `--from` names the parent environment (default `production`). A branch of
  a branch is allowed, two levels deep.
- `--ttl` is how long the branch lives: from 1 hour to 30 days, 7 days by
  default. On the Free plan the maximum and the default are 24 hours.
  Gregale deletes it at its expiry.
- Each workload's line shows the URL it answers on in the branch. Gregale
  starts one instance of each request or service workload from the parent's
  build once the branch's data is ready, so the first request finds it
  running. That instance is billed like any other and stops when it has been
  idle for the plan's idle timeout. The URL is derived from the
  project and the branch's name, so it stays the same when the branch is
  reset or deleted and made again under the same name.

List an environment's branches with
`gregale environment branch shop --list --from production`, and delete one
early with `gregale environment delete shop pr-42 --yes`. An environment
that has branches cannot be deleted until they are gone
(`409 environment_has_branches`).

## Status, extend and reset

```sh
gregale environment branch shop pr-42 --status        # expiry, data, copies, workloads
gregale environment branch shop pr-42 --extend 72h    # expire 72 hours from now
gregale environment branch shop pr-42 --reset         # make it again from its parent
```

- `--status` shows the branch's parent, branch point, expiry, data, the
  database copies and buckets it owns (each bucket with `as_of` or
  `live_parent`), and each workload with its URL. A workload that
  has not been activated in the branch yet shows `starting`.
- `--extend` moves the expiry to the given time from now, earlier or later.
  A branch lives at most 30 days after its creation (24 hours on the Free
  plan), and a branch with
  managed PostgreSQL copies at most 7, so its copies stay in the plan's
  PostgreSQL branch allowance. The copies' expiry moves with the branch.
  While the branch's data is still being copied
  (`409 environment_branch_data_pending`), wait until it is ready. Past the
  longest lifetime the extend is refused with
  `409 environment_branch_lifetime_exceeded`, which names the limit.
- `--reset` deletes the branch and makes it again from its parent, with the
  same slug, egress, private-network mode and lifetime. Its workloads come
  from the parent's current builds and its data is copied again as of 2 s before the reset.
  Everything done in the branch (deploys, configuration changes, data
  written) is discarded. **Its workloads keep their URLs**, so links in
  pull requests and test configuration still work. The API also returns
  each workload's `environment_url`, the address of this incarnation of the
  branch, which a reset changes. A branch with branches of its own cannot
  be reset.

## What a branch copies

| Layer | In the branch |
| --- | --- |
| Configuration | The parent's environment variables, secrets and workload settings at the moment of branching. Later changes to the parent do not reach the branch. A pull request's branch gets no secrets from production ([pull request previews](#pull-request-previews)). |
| Workloads | One deployment per live parent workload, from the parent's build. |
| Managed PostgreSQL | A copy of each database the parent binds, as of 2 s before the branch was made (the newest moment the provider can restore), with new credentials. Writes stay in the copy; the parent is never touched. |
| Object storage | An overlay bucket per bucket the parent binds. Reads of objects the branch has not written fall through to the parent; writes and deletes stay in the branch. |
| Private networks | Off by default. `--private-networks join` puts the branch's workloads on the parent's private networks with addresses of their own. |

The parent's database credentials never reach a branch: each copy is bound
with its own. A branch never uses the parent's static egress IP addresses.

### Data first

A branch whose parent binds managed PostgreSQL or object storage shows
`data: pending` until its copies exist, usually within a minute. Its
workloads start serving once they do. If a copy cannot be made, the branch
shows `data: failed` and the reason.

### Object storage

A branch reads every key it has not written or deleted itself from the
parent bucket. How it reads the parent depends on the parent bucket's
versioning when the branch is made:

- **Versioning on** (`as_of`): the branch sees each object as it was at the
  branch point (2 s before the branch was made), like its database copies.
  An object written after the branch point is missing in the branch, and one
  deleted before it stays deleted.
  If the version the branch reads is later removed by a lifecycle rule, the
  object reads as missing; the branch never shows a newer one instead.
- **Versioning off** (`live_parent`): the branch sees the parent's current
  objects, so a parent write made after branching shows through until the
  branch writes or deletes that key.

`--status` shows which applies to each bucket. The object-storage commands
list the branch's bucket the same way, marking each object read from the
parent (`from_parent`). Turn versioning on for the
parent bucket before branching to get point-in-time reads.

A server-side copy (CopyObject or UploadPartCopy) inside the branch bucket
whose source exists only in the parent copies from the parent, as the
branch would read it. This works with the credential the branch's binding
was given; a credential you make yourself on the branch bucket copies only
the branch's own objects.

### Crons and event subscriptions

A branch copies its parent's crons and event subscriptions paused, so the
branch runs no schedule and receives no event until you turn them on:

```sh
gregale env resume-automation pr-42 --project shop
```

This turns on the ones the parent ran, for the branch alone. Copied crons
count against your plan's cron limit.

## Outbound traffic

`--egress` sets what a branch's workloads may reach:

- `live` (default): the internet, like any environment.
- `contained`: only the branch's own services and its own data.
- `simulated`: contained, and the branch can seed rehearsals.

Only a `live` branch can join private networks.

## Pull request previews

A project connected to GitHub can preview each pull request as a branch of
production instead of as preview apps. Where environment branches are
enabled, new projects start this way. A project made before branch previews
became the default keeps preview apps until you switch it:

```sh
gregale github setup --preview-mode branch   # branch previews
gregale github setup --preview-mode app      # back to preview apps
```

A branch preview runs the pull request's code with production's plain
environment variables and workload settings, but **none of production's
secrets**. Its secrets, and any variable you want to differ, come from each
app's `pr-preview` scope, the same test credentials preview apps get
([preview environments](preview-environments.md#environment-values-and-secrets)):

```sh
gregale env set --app <app> --env pr-preview STRIPE_KEY=sk_test_...
gregale env set --app <app> --env pr-preview API_BASE=https://sandbox.example.com
```

A `pr-preview` value replaces production's value of the same name. Shared
project secrets and secret groups do not reach the branch. Databases and
buckets are the branch's own copies with their own credentials, so you do
not set those. A secret your app needs and `pr-preview` does not have is
missing in the branch, so the app may fail to start until you set it.

- Opening a pull request makes branch `pr-<number>` of production. Each push
  builds the pull request's head into it. The branch keeps its data across
  pushes; `gregale environment branch <project> pr-<number> --reset` copies
  production again, and the preview URL stays the same.
- The branch runs with production's plain configuration and the apps'
  `pr-preview` values and secrets. Each push applies `pr-preview` again, so a
  value you set or change there reaches the pull request's next build; a
  value you remove stays in the branch until it is reset. The pull request's
  `gregale.yaml` changes its code, not the app settings.
- Until the pull request's first build is live, the branch serves
  production's build with that configuration.
- Each push moves the branch's expiry to the preview TTL from now, up to the
  branch's longest lifetime. Closing the pull request deletes the branch
  24 hours later.
- A push rebuilds only the workloads whose files changed; the others keep
  serving their last build. A change to a shared file rebuilds them all.
- Turning previews off, disconnecting the repository or uninstalling the
  GitHub App deletes the project's pull request branches within a minute.
  Branches you made yourself are not touched.
- Previews count against the branch limit below. Past it, or when Gregale
  cannot make the branch, the pull request gets an app preview and its check
  run says why.
- Pull requests from forks are never previewed.
- If the project has an environment named `pr-preview`, its values may be
  production configuration, so pull requests get no `pr-preview` values or
  secrets at all.
- Branches you make yourself with `gregale environment branch` are not pull
  request previews: they copy production's secrets.

Branch previews are in beta on the Hobby, Pro and Scale plans. On the Free
plan a pull request never takes your one branch: a project on branch
previews gets preview apps, with nothing about branches on the pull
request.

## Plans and limits

| Plan | Branches at once | Longest lifetime | Database and bucket data |
| --- | ---: | --- | --- |
| Free | 1 | 24 hours | No |
| Hobby | 2 | 30 days | Yes |
| Pro | 5 | 30 days | Yes |
| Scale | 20 | 30 days | Yes |

- On the Free plan an environment that binds a managed database or a bucket
  cannot be branched or reset (`409 environment_branch_managed_data_unsupported`). A
  refused reset leaves the branch as it was.
- On the Free plan a branch leaves the parent's crons out. On other plans it
  copies them paused, and they count against the plan's cron limit.
- A branch cannot be protected, because it is always deleted at its expiry.
- The Free plan adds environments only as branches: creating a permanent one
  with `gregale environment create` is refused (`402 plan_feature_gated`).

- A database copy needs point-in-time restore on the parent's database. A
  branch that lives 7 days or less puts its copies in the plan's
  [PostgreSQL branch allowance](postgres.md#branches) (Hobby 2, Pro 5,
  Scale 20 at once), not its database limit. A longer branch's copies count
  toward the database limit.
- Workloads bill like any instance while they run. A branch's database
  copies and overlay bytes are metered like your other databases and
  buckets; data the branch only reads from its parent is not billed twice.

## Company projects

Members of a company branch its projects by role:

- Viewers list branches and see their status.
- Developers, Admins and Owners create, extend, reset and delete branches.
- Branching (or resetting a branch of) a protected environment other than
  production also needs an Admin or Owner, because the branch receives that
  environment's secrets.
- Deleting an environment that is not a branch still needs an Admin or
  Owner.

Add `--org <company>` to address a company's project.

## Errors

| Code | Meaning |
| --- | --- |
| `environment_branch_unavailable` | Branches are not on for this platform yet. |
| `plan_limit_apps` | The plan's branch limit is reached; the problem carries the limit and the count. Delete a branch or wait for one to expire. |
| `environment_branch_depth_exceeded` | A branch of a branch may go two levels deep. |
| `environment_branch_contained_objects_unsupported` | A contained branch of an environment with object storage needs the object relay, which is off; create the branch with live egress. |
| `environment_has_branches` | Delete the environment's branches first. |
| `environment_branch_lifetime_exceeded` | An extend would keep the branch past 30 days after its creation, or 7 with database copies. Reset it to start a new lifetime. |
| `environment_branch_data_pending` | The branch is still copying its parent's data; extend it once its data is ready. |
| `org_role_forbidden` | Your role in the company may not make this branch. |
