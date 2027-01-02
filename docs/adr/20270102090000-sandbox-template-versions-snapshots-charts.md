# ADR-20270102090000: Sandbox template versions, whole-sandbox snapshots in the E2B clients, and chart data

- **Status:** proposed (owner picked the three items 2027-01-02)
- **Date:** 2027-01-02
- **Deciders:** owner
- **Amends:** ADR-20261027090013 (step 10: a template has one current build; step 14: a figure is a picture), ADR-20261225170000 (`Template.build` has no tags)

## Context

Three things E2B code relies on still worked differently:

1. A template was its newest finished build. A team could not keep `production` on one build while it tried the next, nor go back after a bad one. Only the newest three builds were kept.
2. `createSnapshot()` in the E2B clients saved `/workspace` alone. Code that installs packages, snapshots and starts sandboxes from the snapshot got sandboxes without the packages, and no error. Checkpoints already keep the whole sandbox.
3. A matplotlib figure came back as a PNG. E2B also returns its type, titles and values, so a page can draw it again or an agent can read it.

## Decision

### 1. Every build is a version, and tags name builds

A session or job names a template as `web`, `web:<tag>` or `web:<build id>`.

- **Tags** are rows of `sandbox_template_tags (template_id, tag, build_id)`. A tag follows Docker's grammar (`v1.0.0` is one) and is never a build id. `SandboxTemplateTagsMax` caps them per template: Free 0, Hobby 5, Pro 20, Scale 50.
- **The plain name** starts the newest finished build, as before, unless the tag `default` exists. Then it starts that build. `default` does not count toward the cap. So rolling back is one call: put `default` on the older build.
- **Commands belong to the build.** A build's start and ready commands are the ones the template had when it was built. A trigger on `sandbox_templates` records each change in `sandbox_template_commands`, so an apid of the previous release records them too. Builds from before this migration run the template's commands of the migration's day.
- **Retention.** A tagged build is a retention reference, like a deployment alias: neither its deployment nor its layer is deleted, and hiding the deployment is refused. Tagging takes the layer's retention row first, so a tag cannot name a layer that is being deleted. A build without a tag stays while it is one of the three newest.
- **Sessions of a version** use the pin app-linked sessions already have (`pinned_template_rootfs_key` and its commands). That pin keeps the image while the session is open, through a pause and into forks, whatever happens to the tag. Nothing changes in agentd, schedd or vmmd.
- **API.** `GET /v1/sandbox-templates/{name}/builds`, `PUT` and `DELETE /v1/sandbox-templates/{name}/tags/{tag}`. Writes need the scope a template publish needs. An unknown tag or build is 404 `sandbox_template_version_not_found`. One that is no longer kept is 409 `sandbox_template_build_unavailable`.
- **Publishing with a tag** is the client's work (the CLI's `publish --tag`, and `Template.build(t, 'web:v2')` in both E2B clients). It puts `default` on what the plain name starts now, builds, then sets the tags. A build that fails therefore changes nothing. Publishing without a tag removes `default` once the build is live, so the plain name starts it, as it always has. Nobody waits with `--no-wait`, so the CLI refuses it while `default` is set.

Warm snapshots keep one slot per template, shape and node. Sessions of one version restore it. Two versions in use at once on a node take turns in the slot, and each turn cold-boots. A slot per build is the fix if that shows up in start times.

Rejected:

- **`deployment_aliases` for tags.** Its names take no dots, and it routes app traffic.
- **A `current build` column on the template.** It rolls back, but cannot name a second build.

### 2. `createSnapshot()` keeps the whole sandbox

In both E2B clients `createSnapshot()` now makes a checkpoint (ADR-20261209094558 §1) named `snapshot-<24 hex>` and answers that name. `Sandbox.create(snapshotId)` starts from it, as in E2B. `listSnapshots` and `deleteSnapshot` see only these, never a checkpoint a person named.

- `createSnapshot({ workspaceOnly: true })` is the old call, and its ids still work as `snapshotId`.
- While checkpoints are off for an account, the call fails and names that option. It never saves less without saying so.
- A snapshot is a checkpoint, so it counts toward `SandboxCheckpointsMax`, is billed as sandbox storage and lives until it is deleted.
- E2B's `mode: 'filesystem'` is refused.

The packages are not published yet, so no caller depends on the old meaning.

### 3. A figure comes with its data

The code-interpreter image adds `application/vnd.gregale.chart+json` beside a matplotlib figure's PNG, and the clients parse it into `Result.chart` with E2B's names: line, scatter, bar, pie, box and whisker, and `superchart` for a figure with several axes.

- It is read from the drawn figure, so the code needs no changes.
- A figure it cannot describe has no chart and still has its picture. A failure in the reader never reaches the run.
- A chart holds at most 5,000 points. When a run's output is over budget, the chart is dropped before the picture.

## Consequences

- Each tag keeps an image stored: at most 50 per template on Scale.
- Chart data needs a new code-interpreter image; until then `Result.chart` is empty.
- The migration is expand only. A session of a version that an apid of this release admitted runs under the previous agentd too, except that a build without commands would take the template's present ones: deploy agentd with apid.

## References

- E2B template tags, snapshots and charts, from its public documentation.
