# ADR-20261225133000 · One prepared copy of a public image for every account

- **Status:** proposed; built dark behind `shared_sandbox_images`
- **Date:** 2026-12-25
- **Amends:**
  - ADR-1161 (image runs): a runner job may point at a rootfs that other
    accounts' runner jobs use too.
  - ADR-20261027090013 (sandbox sessions): a session may boot, and a protected
    session may pin, such a rootfs.
  - ADR-20261117190000 (storage grants): a new object class, `shared_image`.

## Context

A sandbox or `gregale run --image` on a registry image needs that image as an
ext4 rootfs. imaged prepares it once per account, in a hidden runner job. Two
accounts that start `node:22` download the same layers and store the same
filesystem twice, and each waits for it: in one measurement the first start of
`node:22` took 110 s, 100 s of it preparation, and `ubuntu:24.04` 18 s with
14 s of preparation. Later starts in the same account took about 0.4 s.

Only the platform's own bases are shared today. A prepared public image has no
account data in it: the rootfs is a function of the image, the plan's size
limit and the guest-init. The command, environment and files of a run travel
separately, and a session boots a private copy of the drive.

## Decision

### 1. One copy per image, plan and format

imaged stores a shared copy at `jobs/shared-<id>.ext4` and describes it in
`shared_image_layers`. A copy is reused only when all of these match:

- the registry and repository,
- the image digest,
- the plan, because it sets the filesystem size and the size limit,
- `api.SharedImageFormat`, raised when imaged writes something different.

The repository is part of the identity on purpose. A registry someone else
runs can answer with any digest, so a digest alone would let it plant bytes
under a well-known image's name.

The guest-init digest is stored too. A lookup prefers a copy with the node's
own guest-init and otherwise takes the newest one, as an account's cached
image already does after a platform release. A release therefore does not make
customers wait for a rebuild.

### 2. Only images anyone can pull

A job uses the shared copy only when all of these hold:

- it is an image-run runner job (sandboxes and `gregale run --image`),
- its image is pulled **without** a registry credential,
- its account is released by the flag.

Each account's job still resolves the tag against the registry itself,
anonymously, before it gets the copy. So an account is never served an image
that it could not pull. An image pulled with a credential, a saved Job (its
command is built into the rootfs) and an account without the flag keep a copy
of their own, exactly as before.

### 3. Build once

- In one imaged, accounts that ask for the same image wait for one build.
- Across nodes both may build. The first publication wins, by a unique index
  over ready rows; the loser deletes its copy and uses the winner's.
- The row is inserted before anything is stored, so an abandoned build is
  always found by the collector.
- A copy is published after it is stored and signed. Nothing replaces it.
- Before a copy is handed out imaged checks that storage still has it. A lost
  one is forgotten and prepared again, instead of failing every account.

### 4. Deletion

`shared_image_layer_in_use` is the only rule. A copy stays while a runner job,
an unfinished run or an open sandbox session names it, for 7 days after it was
last used or prepared, and for 24 hours while it is being built. imaged's
storage GC applies the rule on every tick, with the flag on or off.

Pointing a job at a copy and claiming the copy's deletion lock the same
`layer_artifact_retention` row. Either the job wins and the copy stays, or the
deletion wins and the job prepares a new copy.

### 5. Popular images are prepared ahead

imaged keeps the images in `api.PopularSandboxImages` prepared, so not even
the first account waits for the download. The list is platform code. Each
node's imaged, one at a time and once an hour:

1. resolves each tag with one manifest HEAD, which Docker Hub does not count
   as a pull;
2. marks the current copies used;
3. downloads at most **one** image that is missing or out of date, and builds
   it for every plan it fits from that one download.

Customers' anonymous pulls share the node's Docker Hub limit, which is why a
pass downloads one image. A build that fails is left alone for 24 hours.

### 6. Access to the stored object

secretd lets any node read a shared copy, since every account may boot it.
Only the node with the open reservation may create it, and nobody may replace
it. Writes are audited as `platform` objects under the copy's own ID; reads
are only counted, like other platform reads. vmmd accepts a `jobs/shared-`
key as a session's image and still copies it before boot.

## Rollout

The flag is off until an operator writes it. An older vmmd, secretd or
registry storage backend refuses the new keys, so turn it on only when imaged,
apid, schedd, secretd and every node's vmmd run a release with this ADR.

Turning it off stops new use and the hourly preparation. Jobs that already
point at a shared copy keep working and keep the copy alive. Do not roll vmmd
or secretd back below this release while such jobs exist.

`shared_image` in imaged's operation metrics counts `hit`, `built` and `error`.

## Consequences

- A public image is stored once per plan (at most three copies, for Hobby, Pro
  and Scale) rather than once per account.
- An account's first sandbox on a prepared image skips the download and the
  build. It is still a cold boot: warm snapshots stay per account, so it is
  not the 0.4 s of a later start.
- Accounts that already have their own copy keep it until their runner job is
  re-queued or evicted.
- After a guest-init change a popular image has two copies until the older one
  is idle.
- Filling the popular list from nothing takes one image an hour per node,
  about eleven hours on one node.
- A fast first start tells an account that somebody used that public image
  recently. It does not tell who, and it never happens for a private image.

## Rejected

- **Sharing by digest alone.** See §1.
- **Sharing images pulled with a credential between accounts that both hold
  one.** The saving is small, and a mistake would expose a private image.
- **Sharing downloaded layers only.** The download would be saved but not the
  build or the storage.
- **Attaching the shared drive read-only with an overlay.** It would save the
  copy at boot too, but changes the drive layout of every image session and
  its snapshots. It can follow separately.
