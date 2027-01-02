# ADR-20261231150500: Agents bring their toolchain, and setup is built once

Date: 2026-12-31
Status: Accepted (owner decisions D1–D4 below, 2026-12-31). Slices 1 and 2 are built and off; see "Built so far".
Amends:

- [ADR-20261223120000](20261223120000-agents-as-code.md) §6: an image of the
  agent's own may be combined with a preset;
- [ADR-20261224110000](20261224110000-restart-lost-agent-runs.md),
  [ADR-20261223080000](20261223080000-continue-agent-runs.md) and
  [ADR-20261224211500](20261224211500-rewind-agent-runs.md): a restarted,
  continued or rewound run keeps the setup image of the first one (§5).

Builds on: [ADR-20261027090019](20261027090019-agent-contexts.md) (dependency
images and their builder job), ADR-003 (builds run in builder microVMs),
ADR-005 (cold boot always works), ADR-101 (secret scan).

## Context

An agent run has no network. That is what lets it work on untrusted input, and
it stays. It also means that a coding agent often cannot run the project's
tests: they need packages, and the run cannot install any
(`docs/agents-as-code.md` says so). An agent that cannot run the tests cannot
check its own work. Best-of-N with `test:`, test cases, and drafted fixes all
depend on that.

What exists does not close the gap:

| Today | What is missing |
|---|---|
| Agent contexts build a dependency image per lockfile | A run takes a context **or** a checkout (`agentd.pinContext`), and pull request and schedule triggers use a checkout. A context follows a branch head, not the commit under review. It cannot be named in `gregale.yaml` |
| The dependency build keeps what a command created in the repository | Go, Maven, Cargo and pip put packages in the home directory, which is thrown away |
| The dependency build runs at `/work` | A run with a checkout works in `/input/repo`. A Python virtual environment holds absolute paths and breaks when moved |
| Presets run in one Alpine image with Node, Python and C tools | No Go, Java, Rust, Ruby or .NET, and programs that need glibc do not start |
| `harness.build` boots the agent's own image | It cannot be combined with a preset, so rewind, continuing a session and the result repair are lost |

## Owner decisions

- **D1.** Setup has network access while it is built. A run still has none.
- **D2.** Both ways to choose tools: the agent's own Dockerfile with a preset
  first, then a few named toolchains on the same mechanism.
- **D3.** When there is no setup for a lockfile yet, the run waits for it. Its
  timeout starts only when setup is ready. When setup fails, the run fails and
  shows the log.
- **D4.** Public packages only in the first version. No secret enters a setup
  build.

## Decision

### 1. What a developer writes

```yaml
agents:
  - name: fix-ci
    harness: { preset: claude-code, build: ./agents/env }   # or toolchain: go
    setup:
      run: npm ci
      lockfiles: [package-lock.json]
    prompt: agents/fix-ci.md
```

- `setup: npm ci` is the short form. It takes the known lockfiles that exist at
  the root of the checkout (`package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`,
  `bun.lock`, `uv.lock`, `poetry.lock`, `requirements.txt`, `go.sum`,
  `Cargo.lock`, `Gemfile.lock`). When there is none, setup fails with
  `setup_lockfile_missing`, which names the long form.
- `harness` takes `preset` with at most one of `build` and `toolchain`. `build`
  without a preset works as it does now and needs `run`.
- `setup` needs a preset, for now without `build` ("Built so far"). It needs a
  run with a checkout: a run without one skips it.
- Both are part of the version, so changing one makes a new version. The new
  fields are left out of a stored version when empty; otherwise every unchanged
  agent would get a new version at its next deploy.

### 2. A preset in any image

An image of the agent's own is a full root filesystem and replaces the shared
base as the root. **The base stays attached as drive0**, and it holds the
presets. So nothing is added to the customer's image:

1. When agentd names the run's preset (`preset_base` in the run request),
   guest-init mounts drive0 again, read-only, at `/run/gregale/base`.
   The boot of other images does not change.
2. The presets are musl programs, and the image may use glibc. guest-init puts
   the musl loader at its fixed path, `/lib/ld-musl-x86_64.so.1`, when the image
   has none, and gives it the base's library folders through
   `/etc/ld-musl-x86_64.path`. glibc uses another loader and never reads either.
   An image with a musl loader keeps it, and its own library folders stay first.
   When its loader cannot load the run's preset that way (old or glibc libraries), the
   three libraries they need go before the image's. When that does not help
   either, the run fails with `agent_image_unsupported`.
3. A folder with only the three harness commands goes first on `PATH`, so a
   `claude` of the image's own does not replace the preset's. Nothing else of the
   base comes before the image's `node` or `python3`. `rg`, which Claude Code is
   told to take from the system, is lent in a last folder.
4. The commands are small scripts. They unset the image's `LD_PRELOAD`, and for
   OpenCode also `LD_LIBRARY_PATH`, which would load glibc libraries into a musl
   program. Codex gets `allow_login_shell = false` in `/etc/codex/config.toml`,
   unless the image has that file: in a login shell,
   Debian's `/etc/profile` drops the image's `PATH`, and with it the Go image's
   `go`.

A preset update then reaches every agent when the base is updated, without
rebuilding customer images.

- **What it needs of the image:** x86-64 Linux and `/bin/sh`, and `bash` or `zsh`
  for Claude Code. When `git` is
  missing the agent has none; Gregale does not lend it the base's.
  guest-init checks it when a run starts, and the run fails with
  `agent_image_unsupported` and the reason. A check after the build, which would
  fail the release instead, is not built yet.
- **Rollout.** Versions with both `preset` and `build` are admitted behind the
  platform flag `agent_environments`. It needs agentd, schedd, vmmd and the agent guest of this
  release: an older guest refuses `preset_base`, and an older schedd or vmmd drops
  it.
- **The judge of a fan-out** only compares files and runs in the shared base.
- **What works:** all that a preset has today. Validation, agentd and the fan-out
  test for `Harness.Preset`, not for "no image".
- **Proven in containers on 2026-12-31** (x86-64 test box, harness versions of the
  present catalog, a fake model that asks for one shell command):

  | | Debian 12 | Ubuntu 24.04 | Go 1.26 (Debian) | Alpine 3.20 |
  |---|---|---|---|---|
  | All three harnesses start (`--version`) | yes | yes | yes | yes |
  | Claude Code calls the model and runs a command of the image | yes | yes | yes, the image's `go` | no: needs `bash` or `zsh` |
  | OpenCode does the same | yes | not tried | not tried | yes |

  So the plan holds and no glibc bundle is needed. Two rules follow:
  - Codex is started by its own binary in `@openai/codex-linux-x64`. Its
    `codex` command is a Node script, and the image need not have Node.
  - The check refuses `claude-code` in an image without `bash` or `zsh`, and
    says so.
- **Proven in real VMs on 2026-12-31, again after the review fixes** (`TestMetalAgentRunPresetInItsOwnImage`): all
  three harnesses, Codex with its `workspace-write` sandbox included, call the
  fake model and run a command in a Debian 12 image. The base and the image are
  unchanged afterwards, and leakcheck is clean. No real model was used.

### 3. Named toolchains

`toolchain: go` is a Gregale-built image with the same contract as an image of
the agent's own. First set: `go`, `java`, `rust`. They are Debian based, are
built and scanned with the runtime bases, and are pinned by digest in a version,
so an update reaches an agent only with its next version. The Dockerfiles are
published as the examples for `build`, so moving from one to the other is a copy.
The set grows only on demand, because each one must be patched for as long as an
agent uses it.

### 4. The setup build

- **Key.** SHA-256 over: account, repository, base image digest (preset base,
  toolchain or own image), the command, the lockfiles' paths and Git object IDs,
  the paths of §4 "kept", and the trust scope. githubd returns the object IDs for
  a commit (`GetAgentSourceBlobs`), so no host reads the source to find a setup.
  The uploaded files of `agent dev` are in no repository, so agentd hashes their
  lockfiles from the stored input image.
- **Build.** The job of agent contexts, in a builder microVM and with its limits
  (15 minutes, `AgentContextImageMaxMB` 1/4/10 GiB, builds never outrank wakes),
  with three changes: the source is at `/input/repo`, `HOME` is the harness's, and
  the base may be the agent's own image. An own image is built from the same
  Dockerfile folder with setup as a further stage.
- **Kept.** What the command created in the repository and in `HOME`. Files of the
  repository that it changed are not kept, as today, and the timeline names up to
  20 of them: a silent loss would be hard to find.
- **Not kept:** changes outside these two, such as `apt-get install`. System
  packages belong in the Dockerfile. The docs and the message of a failed setup
  say so.
- The secret scan of ADR-101 runs on the result.

### 5. A run with setup

- **Waiting.** A run whose setup is not ready stays `queued` and holds no slot,
  machine or budget. It must not hold up the account's queue: the claim passes
  over it, and the runs behind it start. The run view gets
  `setup: {state: preparing | ready | failed, log_tail}`, and the timeline gets
  `setup_started` and `setup_finished`. The CLI shows `preparing`. No new run
  state is added, because older daemons and clients know only the present ones.
- **One build.** Runs that need the same key wait for the same build.
- **Failure.** Every waiting run fails with `setup_failed`, the exit code and the
  last 4 KiB of the log. The failure is kept for 10 minutes, so that a burst of
  events does not repeat it; a fault of Gregale is retried and is not kept.
  Rollouts and failure groups count `setup_failed` as a fault of the version only
  when its command or image changed.
- **Mounting.** The image is one read-only drive with `repo/` and `home/`.
  guest-init mounts an overlay at `/input/repo` and one at the harness's home,
  with the image below and the run's own disk above. **Then** it unpacks the
  checkout on top, so the commit's files always win.
- **Ownership.** guest-init now walks the whole checkout to change its owner. On
  the overlay that would copy every package file up to the run's disk. It must
  change only what it unpacked; the image already has the right owner.
- **Changes the run returns.** The collection of changed files, the kept workspace
  (64 to 128 MiB) and the checkpoints read the upper layer only. Otherwise
  `node_modules` would count as a change of the agent or fill the workspace. A
  package file that the agent edits is in the upper layer and is kept.
- **Same setup later.** A restarted, continued or rewound run mounts the image of
  the run it comes from. Setup images are kept while a run, a kept workspace or a
  checkpoint can still use them. If one is gone, the run fails with
  `setup_unavailable`; it does not mount another one under an old overlay.
- **Cold boot.** Such a run cold boots, like one with a context. Warm starts are
  slice 5.

### 6. Who may fill the cache

Setup runs code from the repository: `npm ci` runs install scripts, and these can
read any file of the checkout, not only the lockfile. Without a rule, a pull
request could keep the lockfile, change an install script, and leave a changed
package in the cache for the runs of the main branch.

- **Trusted** is a commit that githubd confirms to be on the repository's default
  branch. Its setup is shared by the repository's runs.
- Every other commit may **use** a trusted setup with the same key. When there is
  none, it builds one in a scope of its own: repository and pull request, or
  repository and commit without one. No trusted run ever reads that scope.
- `agent dev` uploads get a scope of their own too.
- Nothing is shared between accounts.
- A run that mounts an untrusted setup counts as one that has read outside
  content, as pull request runs already do.
- The build has registry access and no secret (D4), so a bad script can reach
  only the source it was given. That source can be private: a pull request that
  is allowed to start a run can send it out. Forks do not start runs unless the
  agent has `forks: true`, and the docs of that setting must say this.

### 7. Limits and cost

| Limit (`pkg/api/limits.go`) | Hobby | Pro | Scale |
|---|---|---|---|
| Setup images kept per account | 5 | 25 | 100 |
| Size of one image | 1 GiB | 4 GiB | 10 GiB |
| Setup builds at once per account | 1 | 2 | 4 |
| Longest build | 15 min | 15 min | 15 min |

The image unused the longest goes first. Images count towards the plan's object
storage and builds towards its build limits, as for contexts. Waiting for setup
is not billed as run time. Free has no hosted agents, so no setup.

## Slices

Each is off behind the platform flag `agent_environments` and an agentd switch.

0. **Proof:** done in containers (§2). The part that needs a VM is the first test
   of slice 1.
1. **Preset with `build`:** manifest, validation, guest-init, image check.
2. **`setup`:** key, cache scopes, builder changes, waiting runs, the overlay and
   what follows from it (§4–§6), `agent dev`, docs.
3. **Named toolchains** `go`, `java`, `rust`, with the examples.
4. **Build on push:** a push that changes a lockfile builds the setup before a run
   asks for it.
5. **Warm starts** with setup drives, after a metal test of the restore.

Slices 1 and 2 do not depend on each other. Release order for both: guest and
vmmd, schedd, builderd, agentd, then apid, because the older ones refuse unknown
fields of a request.

**Done means:** on real VMs, a run on a pull request passes `npm test`,
`pytest`, `go test`, `mvn test` and `cargo test` of a sample project; the second
run starts without a build; a pull request that changes an install script does not
change what a main branch run mounts; and a run returns no package files as
changes. Leakcheck is clean.

## Built so far

Slice 1 merged on 2027-01-01 (#9746). Slice 2 was built the same day. Both are
off. What slice 2 settled or left out:

- **`setup` with `build` is refused** at validation. An own image needs setup as
  a further stage of its Dockerfile, and a key with that image's digest.
- **The command runs as uid 1000**, the user of the run, with that user's home.
  So the files have the right owner and a run reads them as its own. The command
  cannot install system packages, which would not be kept anyway.
- **Package manager caches are not kept:** npm's is in `/tmp` and pip keeps none.
  They would double the image.
- **The command's own failure** is told from a fault of Gregale by a last line
  with its exit code. Running out of time or memory counts as the command's. A
  builder that is lost or preempted is tried again, three times at most, and then
  the runs end with `setup_interrupted`, which is not kept.
- **Own tables** (`agent_setups` and the runs that use one) and not those of
  contexts: a setup belongs to a key and its waiting runs, a context to a branch.
- **Switches:** `FAAS_BUILDER_AGENT_SETUPS` on builderd and
  `FAAS_AGENTD_RUN_SETUPS` on agentd, besides `agent_environments`. Turn
  builderd's on first: otherwise runs wait for a builder that does not come. With
  agentd's off, a run with a setup fails with `setup_unavailable`.
- **A commit outside the default branch only uses a trusted setup that is built.**
  It takes it in the transaction that starts the run. It never asks for a build
  under the trusted key, also not when that setup goes in between.
- **Each build is a row of its own** with its own image name. So a failed run
  keeps its state and log when the next run tries again, and deleting an old
  image cannot delete a new one. A setup is taken out of use before its image is
  deleted. The sweep also deletes the setups of deleted accounts.
- **Rollouts compare setups:** the codes of a failed setup count, for both
  versions, only when their `setup` differs.
- **The secret scan leaves out the package caches in the home folder**, such as
  Go's module cache: published packages hold test keys.
- **The repository's `.dockerignore` does not apply.** The recipe brings its own.
- **Proven in a VM** (`TestMetalAgentRunSetup`): the packages are there, the
  commit's files win, the agent's user owns the files, and the kept workspace
  holds only what the agent changed. The build recipe ran with BuildKit on the
  test box. The sample projects of "Done means" have not run yet.

## Rejected

- **Network in runs, limited to registries.** Simplest, and slow: each run would
  install again. A registry that takes uploads is also a way out for data.
- **Reusing contexts as they are.** They follow branches. Runs on pull requests
  need the commit under review with the packages of its lockfile.
- **Adding the preset to the customer's image at build time.** About 200 MB in
  every image, and a rebuild of all of them for each preset update.
- **A new `preparing` run state.** Queries, SDKs and older daemons match the
  present states.
- **Starting without packages.** Refused by D3.

## Open

1. Private registries (after slice 2): a token only in trusted scopes, given to
   the package manager through a proxy so that install scripts cannot read it.
2. Services for tests, such as Postgres or Redis next to the run.
3. More than one setup for a monorepo.
