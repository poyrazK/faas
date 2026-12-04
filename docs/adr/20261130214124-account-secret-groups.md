# ADR-20261130214124: Secret groups shared across projects and apps

- Status: Accepted (owner decisions 2026-12-01, including the §9 limits and
  permissions)
- Date: 2026-12-01
- Amends: ADR-1139 (project environment secrets: precedence gains two layers),
  ADR-20261128195037 (one variable model: version history covers group values)
- Related: ADR-020 (customer secrets), ADR-053 (explicit `env_secrets`),
  ADR-061 (organizations), ADR-089 (rotation), ADR-1136 (project environment
  configuration), ADR-20261019120021 (envelope reseal and key retirement),
  ADR-20261110210000 (customer secrets open only on the control plane)

## Context

A sealed value reaches an app today in one of two ways: the app's own secret
(`gregale env set`), or a project environment secret (`gregale environment
secrets set`, ADR-1139) that every service of one project environment inherits.
`env ref KEY=secret:NAME` renames one of the latter for one app.

Nothing is shared wider than one project environment. A team with a Stripe key,
a Sentry DSN or an SMTP password used by eight apps across three projects sets
it eight times and rotates it eight times. Missing one leaves a revoked
credential in an app nobody remembers; that is the usual way a rotation goes
wrong. Apps outside any project cannot share anything.

## Decision

### 1. A group belongs to an account or an organization

A secret group is a named set of sealed key/value pairs owned by a personal
account or an organization: the same owner as the apps and projects it can be
linked into. The name is unique per owner and follows the slug rule
(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`). A group can be linked only into the
owner's own projects and apps: a personal group reaches only projects and apps
with no organization or a personal one, and an organization's group only
resources that organization owns, so an app of a legacy organization that
still sits in a member's namespace is not a personal group's target. Moving a
project or app to another owner will be refused while it is linked to a group
of the old owner, with the refusal listing the links to remove; main has no
such move yet, so the rule lands with the move itself.

The owner is a resource namespace, the `account_id` apps and projects carry
and runtime envelopes are bound to (ADR-20261023173624): the personal account,
or an organization that owns its resources. An organization still on the
legacy model (`resource_ownership_enabled` off, resources in each member's
namespace) cannot hold groups (`409 secret_group_ownership_required`), since
no single namespace would match the apps it links into. Personal groups live
at `/v1/secret-groups`, organization groups at
`/v1/orgs/{organization}/secret-groups`, as organization projects do.

### 2. One value set per group

A group holds one value per key. There are no per-environment variants: live
and test credentials are two groups (`stripe-live`, `stripe-test`), each linked
where it belongs, so a production key cannot reach staging through a scope
rule. Keys follow ADR-20261128195037's key rule (including the
`mixed_case_secret_keys_enabled` gate for lower-case sealed keys) and may not
be platform identity keys. Values are write-only, as everywhere else: no API,
log or audit event returns plaintext or ciphertext; listings show the key, its
version, `kid`, value fingerprint and timestamps.

### 3. Links: a project environment, or one app and scope

A link attaches a group to one target:

- a **project environment** (`--project P --env E`): every service of that
  environment inherits the group's keys, as with ADR-1139 project secrets,
  including services added later; `default` deployments read `production`;
- an **app and scope** (`--app A --env S`): that app's deployments in scope
  `S` inherit them. This is how apps outside a project use a group. The scope
  matches exactly (`default` is its own scope here), and a PR preview, which
  never inherits its project environment, still reads its own app links.

An environment link needs the environment to exist and leaves with it on every
deletion path, so a later environment of the same slug starts unlinked; app
links leave with the app when it is deleted, so an app restored within its
grace period starts unlinked too. Linking a target already linked returns the existing
link.

Two groups linked to the same target may not provide the same key: the second
link, or a key added later to either group, is refused with `409
secret_group_key_conflict` naming both groups. A group may be linked to many
targets; a target may have many groups.

The ADR-1139 exclusions apply unchanged: deployments with an explicit secret
selection (`env_secrets`, ADR-053), GitOps-managed scheduled Jobs and sidecars
inherit nothing from groups.

### 4. Precedence

Anything closer to the app wins. From lowest to highest:

manifest environment → project configuration → **groups linked to the project
environment** → project environment secrets → **groups linked to the app and
scope** → the app's own variables → the app's own secrets and references →
platform identity.

As in ADR-1139, a shadowed inherited value is dropped before delivery rather
than sent and overridden, so an app's own plain variable still wins over a
sealed group value.

### 5. Delivery and freshness

`ReadRuntimeAppValuesForDeployment` reads linked group values in the same
statement as project secrets and the app's own values, so the runtime value
snapshot carries them and every boot path delivers them. schedd sends each as a
sealed entry with `SourceKey` set to its key; vmmd and the guest are
unchanged, as for project secrets.

Triggers stamp a runtime-configuration change, and mark snapshots stale, for
every app the change reaches: on a group value insert, delete or value change
(not a master-key reseal), and on a link or unlink. The runtime configuration
fence includes inherited group keys, versions and fingerprints, so a warm,
paused or frozen instance with changed group values boots again instead of
resuming with old ones.

### 6. Rotation reaches apps at their next boot; `--restart` rolls them

`gregale secret-group rotate NAME KEY=…` writes a new version. Each linked
service receives it at its next boot, as with every other secret. With
`--restart`, apid also restarts every app the group reaches (deduplicated, in
the existing restart path, which honours protected environments and agent
approvals). The receipt lists every app the group reaches and, for each,
whether its running instances still hold an older version of a changed key.
`gregale secret-group get NAME` shows the same per-app view at any time.

### 7. History and undo

Group values keep version history under ADR-20261128195037's policy (the last
10 previous versions per key, at most 30 days), so `secret-group rotate --undo
KEY` restores the previous value everywhere at once. Unsetting a key with
`--purge-history`, or deleting the group, destroys its history.

### 8. Master keys, deletion and audit

Group values join the ADR-20261019120021 reseal and retirement machinery as
kind `group` in `release_secret_rekey_documents`, with the same compare-and-swap
reseal and key-usage counting. Deleting an account or organization cascades to
its groups. Deleting a group is refused while it has links (`409
secret_group_linked`, listing them) unless `--unlink` is given. Every create,
value write, rotation, link, unlink and delete is an audit event naming the
group, keys and targets, never values. `gregale env exec` does not open group
values, as it does not open project environment secrets.

### 9. API, CLI, permissions and limits

- API: `/v1/secret-groups` (create, list), `/v1/secret-groups/{name}` (get
  with its keys, delete), `/{name}/values/{key}` (PUT set, DELETE unset),
  `/{name}/values/{key}/rotate` (POST), `/{name}/links` (GET list, POST link
  with `project`+`environment` or `app`+`scope`), `/{name}/links/{id}` (DELETE
  unlink).
  Organization groups use the same paths under
  `/v1/orgs/{organization}/secret-groups` (§1); reads need
  `org.read_project`.
- CLI: `gregale secret-group create|list|get|delete`, `secret-group set|rotate|
  unset NAME …` (`--from-stdin`, `--file` as `env set`), `secret-group link|
  unlink NAME (--project P --env E | --app A --env S)`. The compound noun
  joins the CLI tree's compound-word list (ADR-20261026145832).
- Permissions: API keys need `secrets:write`. In an organization a
  new action `org.manage_secret_groups` (owners and admins) gates creating,
  deleting, writing values and linking. Only owners and admins hold it, and
  they already change every project's and app's secrets, so a developer cannot
  pull a group into an app they cannot configure. Should the action ever reach
  a narrower role, linking must also check the target's permission
  (`org.manage_project_secrets` for a project environment, the app's
  secret-write permission for an app).
- Limits (new rows in `pkg/api/limits.go`): groups per owner
  `SecretGroupCountMax` Free 2 · Hobby 10 · Pro 50 · Scale 200; keys per group
  `SecretGroupKeyCountMax` = the plan's `ProjectSecretCountMax`; links per group
  `SecretGroupLinkCountMax` 100 on every plan. A value's size limit is the
  plan's per-secret limit. Limit errors carry the limit, the observed value and
  the docs URL.

## Consequences

- One rotation reaches every app that uses a credential, and the receipt shows
  which apps still run the old value; nothing is forgotten in an app outside a
  project.
- Two more precedence layers. `gregale env list --app A --env S` shows each
  inherited key's source (`group:NAME`, `project`, `app`) so the winner is
  visible.
- The runtime value read and its fence grow by one join; apps with no links
  read exactly as before.
- A compromised group credential is still sealed to the fleet key and opened
  only on the control plane (ADR-20261110210000); the change is who can
  *write* widely, which is why group writes are owner/admin only.

## Slices

1. Storage, triggers, reseal/retirement and delivery; API create/list/get/
   delete and values; limits. No links yet, so nothing is delivered.
2. Links (project environment and app/scope), key-conflict checks, precedence,
   fence; `env list` shows sources; owner-move refusal.
3. CLI `secret-group …`; rotation receipt and `--restart`; docs.
4. History and `rotate --undo`; audit review; journey in `tests/journeys`.

## Amendment 1 (2026-12-03): environment clones keep their group links

Owner decision. Cloning a project environment (a stage, with or without a
checkpoint) links the new environment to every secret group linked to its
source, so its services boot with the same group keys as the source's. The
links are captured with the source's shared secrets (by group ID, in the same
captured record and hash) and written when the stage is materialized, in
group ID order and under the account's group lock. A group deleted between
capture and materialization is skipped, and so is one that would give the
stage a key an already linked group gives (possible only if the source's
links or values changed after capture; linking by hand refuses it). The
publication proof accepts a stage holding a subset of the captured links and
refuses any link that was not captured. A clone without a
checkpoint copies the links directly. Like project environment secrets, links
support capture, materialize and qualify; promoting a stage does not move links
back to its source. A clone's links are not refused by the group's link limit,
which bounds links made by hand (environments are bounded by the plan). App
links (one app and scope) are not copied: they name an app's deployment scope,
not an environment.
