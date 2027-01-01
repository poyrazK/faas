# Release approvals, freezes and schedules

Decide who may ship and when: require approvals before a release reaches traffic, freeze deploys for an app or organization, and schedule a release for a time your team is around to watch.

## Release approvals

Release approvals need the Hobby plan or higher, because they notify a Slack
or email channel. Require people to approve each production release before it takes more than
its first canary stage:

```bash
# Two owners or admins, other than the deployer, approve every release.
gregale release approval require --approvals 2 --notify releases
# One person, developers included, within four hours.
gregale release approval require --approvals 1 --approvers developer --timeout 4h --notify releases

gregale release approval pending                 # releases waiting right now
gregale release reject <deployment> --reason "checkout latency is up"
gregale release approval status <deployment>
gregale release approval disable
```

A production release is one to the default scope or to the project's
`production` environment (`--environment production`); both serve the app's
production traffic, so the policy gates both. Other environments and scopes
are not gated.

### How a release waits

The release starts its canary as usual. At the stage the policy names
(`--after-stage`, default 1), it waits. `gregale deploy` shows the wait. The
canary still judges the waiting stage, so a regression aborts the release
even while it waits. Once enough people approve, the rollout continues on its
next step.

### Releases that run a migration

A release with a release command (a migration) waits earlier: after its
build, before the command runs, because a migration changes production data
the moment it runs and aborting a canary does not undo it. It is listed in
`gregale release approval pending` like any waiting release, for the same
timeout. Once approved, the command runs and the release rolls out without
waiting again. If it is rejected or times out, the deployment fails without
running the command and production keeps the current release. When it is
approved, Gregale checks again before running the command:
- **A newer release:** if you deployed a newer release of the app to the
  same environment meanwhile, this one is superseded and its command never
  runs.
- **The break-glass pause:** it waits until the pause is lifted.
- **A deploy freeze:** a freeze that started after you deployed fails it
  with `release_frozen`. A freeze you overrode when deploying does not.
- **Its schedule:** a scheduled release whose schedule ended (expired an
  hour after its time, blocked or cancelled) before it was approved fails
  without running its command. Deploy and schedule it again.

A newer release that failed or was cancelled does not replace one that
waits; only a newer release that can still ship does.

The app's first production release has no canary to wait in, so its command
runs at once.

### Approve or reject a release

A person approves on the release's approval page in the dashboard
(`/dashboard/releases/<deployment>/approval`, linked from the notification),
signed in (with MFA when the account uses it). An API key, the CLI's login token or a CI job cannot
approve: `gregale release approve` answers `403
release_approval_session_required` with the page's link. Rejecting works
from anywhere, because stopping a release needs no second person.

### Keep the policy in force

The policy stays in force until an owner or admin removes it. Changing or
removing it needs the admin scope (signed in, the CLI's login or an admin
key), so a CI key with `deploy:write` cannot switch it off; the same holds for
deleting a release gate. An app with a policy cannot leave request mode
(`409`): a service, worker or job has no canary stage to wait in, so its
releases would ship unapproved. Remove the policy first.

### How waiting ends

Waiting ends in one of three ways:
- **Enough approvals:** the rollout continues.
- **A rejection:** the rollout is aborted at once (rule
  `abort_approval_rejected`), and the previous release takes its traffic
  back.
- **The timeout passes** (default 24 hours): the rollout is aborted in the
  same way (rule `abort_approval_timeout`).

While a release waits, nothing gives it more traffic: not `canary advance`,
`rollouts recover --action promote`, `traffic set`, or
`POST /v1/deployments/{id}/promote`. Rollbacks and aborts are never held.

### Who may approve

- **Approvers:** with `--approvers admin` (the default), organization owners
  and admins; `developer` adds developers.
- **The deployer:** their own approval does not count unless you pass
  `--allow-self-approval`. An app outside an organization has one person,
  whose own approval always counts. A GitHub push names a GitHub login, not a
  Gregale account, so its author can't be recognised; without
  `--allow-self-approval` a pushed release needs one more approval than the
  policy asks.
- **Once approved:** a release that has its approvals is decided. Further
  approvals and rejections are refused; to stop it, abort its rollout.
- **Changing the policy:** only owners and admins can change or remove it.

### Notify approvers

Tell people when a release waits, is approved or rejected, or times out:

```bash
echo "https://hooks.slack.com/services/…" | gregale alert channel create --name releases --kind slack --secret-stdin
gregale release approval require --approvals 2 --notify releases
```

`--notify` takes one to five Slack or email channels and is required, so the
approvers learn a release is waiting; PagerDuty channels are refused, because a
release waiting for approval is not an incident. Each
event is sent once per release.

The Slack message for a waiting release has **Approve**, **Reject** and
**Review** buttons, and the email has the same links. They open
`/dashboard/releases/<deployment>/approval` in Gregale; if you are not signed
in, Gregale asks you to sign in first. The decision is made on that page,
under your own Gregale account, so your organization role, MFA and the
self-approval rule apply exactly as in the CLI. The buttons grant nothing by
themselves.

### Releases with no canary to wait in

Releases need a canary to wait in. While the policy is on, a production
release with `--rollout immediate` or `--traffic-percent` is refused with
`release_approval_canary_required`. A release deployed with `--no-traffic`
can't be given traffic by hand either; start it with
`gregale release schedule set <release> --at now`, which rolls it out
through a canary that waits for approval.

Production means the `default` scope and a project's `production`
environment, as for freezes. Releases that have no canary to wait in are
refused the same way:
- `gregale release retry` of a release that had no canary;
- a project apply that would release the app;
- a promotion into a `production` environment that is not protected.

Protect the environment (`gregale environment protect <project>
production`) and its promotion approval stands in for the app's policy.
That approval comes from a person signed in, not an API key or token, and on
a company app from someone whose role the policy lets approve.
A GitOps source releases into `production` only once a person approved the
revision in Gregale (approval policy `manual`); with `protected_branch` the
sync waits until you remove the app's policy or switch the source to manual
approval. That one approval stands in for the app's policy only when a person
gave it, the policy asks for one approval and, in an organization, the
approver holds a role the policy lets approve; otherwise the sync waits. An
API key's approval of the revision does not count: approve the same revision
on the environment's GitOps page in the dashboard.

While a policy or a pending scheduled release names a channel as its last
Slack or email channel, that channel can't be deleted (`409
notification_channel_in_use`): name another channel there first.

The app's **Release safety** page in the dashboard
(`/dashboard/apps/<app>/release-safety`) shows the policy and the releases
waiting for approval, next to the app's freezes, gates and scheduled
releases.

## Protected environments

> Preview: on for an organization once Gregale turns on protected
> environment approvals for it. Until then, a protected environment other
> than production refuses direct releases instead.

Protecting a project environment (`gregale environment protect <project>
<environment>`, owners and admins only) makes a developer's deploy wait for
an owner's or admin's approval. Production can be protected too.

```sh
gregale environment protect shop production
gregale environment protect shop production --expires-in 24h --notify ops-slack,release-mail
```

`--expires-in` sets how long a held change waits for a decision, from 1 hour
to 14 days (`336h`); `default` restores 72 hours. `--notify` names up to 5
Slack or email notification channels (`gregale alert channel create`) told
when a change is held, approved, rejected or expires; `--notify ""` tells
none. The requester is mailed when their change is approved, rejected or
expires.

**Who waits.** A developer's deploy, and a deploy made with an organization
API key, a CI deploy token or a GitHub push, is held. Owners and admins deploy
directly, signed in or from the CLI after `gregale login`. An organization API
key whose role is owner or admin deploys directly only when it carries the
`protected_environments:direct` scope, and only while the member who created
it is still an owner or admin. In a personal account nothing waits.

A held GitHub push names the GitHub login that pushed and its commit. A
GitHub login isn't linked to a Gregale account, so Gregale can't stop the
pusher from approving their own push if they are also an owner or admin.

A held deploy can't change the app's settings. If its `gregale.yaml` would
change any of them (labels, protection, scaling, lifecycle hooks, retry
policy, bindings, work policies, routes, triggers or event subscriptions),
the deploy is refused with `project_environment_approval_required` and names
what would change, because those settings would apply before the approval.
Deploy without the change to ask for approval, or ask an owner or admin to
deploy it. A held deploy whose settings match the app's waits for approval
as usual.

Turning protected environment approvals off approves nothing: a release held
while they were on still needs its approval before a developer can give it
traffic.

**How a held deploy waits.** The build and the release command run as usual,
and the release is staged with no traffic: users keep the release that serves
now. The deploy prints the change's id, its review page and the command that
approves it:

```
✓ Deployment 3f1c… is staged with no traffic: the production environment is protected, so it waits for an owner or admin to approve it.
  change: 9a2e… (expires 2026-12-08 16:04)
  review: https://gregale.dev/dashboard/changes/9a2e…
  approve: gregale environment change approve shop production 9a2e…
  wait for the decision: gregale environment change get shop production 9a2e… --wait
```

With `--json` the deployment carries `held_change`. Until the change is
approved, a developer can't give the release traffic by hand (`409
environment_change_held`). A newer held deploy of the same app supersedes an
older pending one. A pending change expires after the environment's expiry
(72 hours unless set). `gregale environment change get … --wait` waits until
the change is decided or expires (`--timeout` stops sooner); it exits 3 if
the change is still pending when it stops.

**Deciding.** An owner or admin approves or rejects, in the dashboard or with
the CLI after `gregale login` (organization API keys can't decide). Nobody
decides their own change, and a rejection needs a reason.

```sh
gregale environment change list shop production
gregale environment change approve shop production <change-id>
gregale environment change reject shop production <change-id> --comment "wait for the migration"
```

`approve` also starts the release through the ordinary promote, so it meets
every check a staged release meets when it starts: freezes, the platform
release pause, the app's release approvals and its bindings. If the start is
refused, the release stays approved and staged; start it later with
`gregale release traffic promote --release <id>`, or approve with
`--no-start` to start it yourself.

**Rollbacks wait too.** A developer's `gregale rollback` in a protected
environment doesn't move traffic: it records a held rollback and prints the
change and the approve command, and the current release keeps serving.
Approving it doesn't run it: after approval, run the same rollback again, or
use `gregale --wait-for-approval rollback <app>` to wait and repeat it
automatically. The approval works once, only while the release it replaces
still serves, and only within the environment's expiry from the approval, so
an old approval can't roll back again later. A rollback that fails doesn't
use up the approval. A
rollback that restores databases (`--restore-databases`), a project rollback
and its undo can't be held yet: in a protected environment they need an
owner or admin.

**Configuration, scaling and routing changes wait too.** In a protected
production environment, a developer's change to variables or secrets, the
project environment's configuration or feature flags, scaling, app settings
such as RAM, or routes answers `428 environment_change_approval_required`
with the change's id and approve command. Nothing changes yet. The change
shows the approver the request and the names it touches, never a value.
Once it is approved, repeat the same command and it applies, once. With
`--wait-for-approval` the CLI waits for the decision and repeats it for you:

```sh
gregale --wait-for-approval env set --app shop-api LOG_LEVEL=info
```

Pausing an app and maintenance mode stay open. Other protected environments
keep changing only through an approved plan or promotion.

Not held, so incident response stays fast: lowering traffic, aborting a
rollout, automatic rollbacks and pausing an app. Releasing a release set into
a protected environment needs an owner or admin for now.

## Deploy freezes

A freeze stops new production releases of one app, or of all of its owner's
apps, while it is active:

```bash
# Freeze one app for two hours, starting now.
gregale release freeze create --app my-api --for 2h --reason "incident 4711"
# No releases from Friday 16:00 to Monday 08:00 (64 hours), Istanbul time, for every personal app.
gregale release freeze create --all-apps --weekly fri --at 16:00 --for 64h --tz Europe/Istanbul --reason "no weekend releases"
# After Gregale rolls a release back on its own, freeze the app for an hour.
gregale release freeze create --app my-api --after-rollback 1h --reason "settle after automatic rollbacks"
# Freeze every app of the company organization acme for three days.
gregale release freeze create --org acme --for 72h --reason "holiday freeze"

gregale release freeze status --app my-api
gregale release freeze list [--app my-api | --org acme]
gregale release freeze lift <id> [--app my-api | --org acme]
```

A one-off freeze lasts at most 90 days. To freeze until someone lifts it, give no end.

A company organization owns the freezes of its apps, whoever created the app.
A freeze on all apps with `--org` covers every app of that organization; a
freeze with `--all-apps` covers only your personal apps. On a company app,
every member sees its freezes, and a member who deploys can freeze it with a
window and lift a window they created. Weekly and after-rollback freezes are
standing policies, so only owners and admins create them, and they can lift
any freeze. A company's freezes stay when the member who created them leaves,
and they appear in the organization's activity.

While a freeze is active, every way of releasing to production is refused
with `release_frozen`, which names the freeze, its reason and its creator:
- `gregale deploy` and the deployment API;
- GitHub push deploys;
- `gregale deploy --project`;
- promotions into `production`;
- `gregale release retry` and the dashboard's retry button. A retry can't
  carry an override; deploy again with `--override-freeze` instead.
- giving traffic to a release deployed without traffic before the freeze
  began (`traffic`, promote, or a rollback to it): it has never served, so it
  waits like a new deploy. A release deployed during the freeze, or one that
  served before, is not refused.
- a rollback to a release that never served, even after a newer release
  replaced it. A rollback can't carry an override, and a rollback to a
  rejected release is always refused.

A GitOps source managing the `production` environment keeps its sync
unconverged while a freeze covers one of its apps, and activates the new
revision once the freeze ends.

A freeze covers the `default` deployment scope and the `production`
environment.

It never blocks:
- rollbacks;
- rollouts that were already in progress;
- previews and other environments;
- env and secret changes.

To release anyway, give a reason:

```bash
gregale deploy --override-freeze "hotfix for incident 4711"
gregale environment promote shop --from staging --to production --override-freeze "hotfix"
```

The override is recorded in the audit log (`release.freeze_overridden`) with
the freezes it overrode and the deployment it created. A company
organization's freeze is overridden only by someone who may lift it: an owner
or admin, or the member who created the window, signed in or with an admin
key. Anyone else, and a key that can only deploy, gets `403
release_freeze_override_not_allowed`. Lifting a freeze needs the admin scope
too; a CI key with `deploy:write` cannot lift one. A GitHub push can't carry an override, so a frozen
push fails, and the commit shows why.

An `--after-rollback` freeze is a policy. Each time the rollout circuit
breaker, the post-release watch, the first-wake 5xx guard or an alert rule
rolls an app back, Gregale freezes that app for the given time. The freeze
names the release that was rolled back, and you can lift it like any other.
If that rollback does not restore the previous release, Gregale lifts the
freeze again: the release still serves, and its fix has to ship.

### Platform release pause

While Gregale handles a security incident, it may pause new releases for
every account. Deploys
and new schedules then fail with 503 `platform_release_paused`, which nothing
in the request overrides. A release you deployed earlier with `--no-traffic`
can't take its first traffic during the pause either. Queued builds wait, and
scheduled releases start once the pause is lifted. A release deployed before
the pause still finishes its build, but its release command (a migration)
waits for the pause to be lifted. Your running apps keep
serving, rollbacks to a release that served before still
work, and you can still change env vars and secrets, so you can rotate a
credential during the incident. Retry the deploy after the pause is lifted.

## Scheduled releases

Build a release now and start it later: at a quiet hour, at a launch time, or
when the team is around to watch:

```bash
# Build now; start the rollout at 02:00 local time and tell #releases how it went.
gregale deploy --at 02:00 --release-notify releases
# Other ways to say when: +2h, "2026-10-22 09:00" (local time), or an RFC 3339 time.
gregale deploy --at "2026-10-22 09:00" --rollout fast

gregale release schedule list
gregale release schedule get v44 --app my-api
gregale release schedule set v44 --app my-api --at +30m   # move it
gregale release schedule set v44 --app my-api --at now    # start it on the next pass
gregale release schedule cancel v44 --app my-api
```

The build, readiness check and snapshot happen right away, so a broken build
shows up while you are still there. The release then waits live without
traffic; production stays on the current release, and nothing wakes the
waiting one. At its time, Gregale starts the rollout the deploy would have
had: the same canary (`--rollout safe` or `fast`, or the app's release
policy), or all traffic at once for `--rollout immediate`.

Because the build and any release command (a migration) run as soon as you
deploy (once approved, when the app requires approvals), a freeze active
right now refuses a scheduled release just as it refuses an immediate one,
even when the scheduled time falls after the freeze. Wait for it to end, or deploy with `--override-freeze REASON`.

Just before it starts, Gregale checks again:
- **Freezes.** A freeze active at that moment stops the release, including a
  freeze created after you scheduled it. Scheduling into a freeze you know
  about needs `--override-freeze REASON`, which covers exactly the freezes
  active at the scheduled time. Overriding a company organization's freeze
  this way needs the same right as an immediate override: someone who may
  lift the freeze.
- **Approvals.** If the app requires approvals, the release must roll out
  through a canary, and it waits for approval in that canary like any other
  release. A policy added while the release waited applies to it.
- **Newer releases.** If a newer release serves traffic by then, the
  scheduled one is superseded and never starts.

If the build is still running, or another rollout is still in progress,
Gregale waits for up to an hour past the scheduled time, then gives up
(`expired`). A release that could not start stays built without traffic:
schedule it again, or promote it by hand. `--release-notify` channels (Slack
or email, up to five) hear when the release starts and when it can't.

While a release waits for its time, `gregale release traffic set` and `gregale
traffic promote` refuse it with `release_scheduled`; move or cancel the
schedule instead. `gregale release traffic promote --release v44 --at 09:00`
schedules a release you deployed with `--no-traffic`.

A scheduled release is a production release of a request app: previews,
named environments, services, workers and jobs release immediately. An app
has one pending schedule at a time; scheduling another release cancels the
earlier schedule and leaves that release waiting without traffic.
