# ADR-1500: Source-built apps run on the shared runtime base

Date: 2026-10-17
Status: Accepted (owner chose option A for H10-140; rollout gated by a node flag)
Related: spec §4.6 (two-drive rootfs), ADR-595 (application standards; its source-rootfs intent SQL derives the layer kind from `app.runtime` and needs a migration for slice 2), H10-139, H10-140

Historical filename: merged migration comments retain `20261017-shared-runtime-source-apps.md`; this decision is now ADR-1500.

## Context

Spec §4.6 puts the shared read-only runtime on drive0 and only the per-app
layer on drive1; flattening "duplicates ~150 MB of base per app and breaks the
130 MB/sandbox disk economics". Functions follow it: imaged copies `/app` out of
the build export onto the runner base for their runtime (`runner-node24` and
friends), so Node lives once per node on drive0.

Source-built container apps do not. An app with an empty runtime resolves to
the minimal busybox base, Railpack installs its own toolchain with mise, and
imaged applies every layer of the BuildKit OCI export to drive1. On
production-us (rc.272) a two-file Node worker with no dependencies produced a
404 MiB app layer. Its SBOM shows busybox, `/mise/installs/node/22.23.3`, and
guest-init (`/sbin/init`, 26 MB after H10-139). Every Node app from a working
tree observed since 10-15 is about 420 MB. Consequences:

- The padded layer (at least 442 MB) exceeds the Free plan's 256 MB
  `AppLayerMaxMB`, so a Free-plan Node app from source is refused.
- The layer is about three times the 130 MB fleet snapshot target.
- Deploys take about 8 minutes. The build downloads Node, and imaged ships
  about 400 MB to the peer and scans it.

## Decision

A source build of a container app runs on the shared runner base for its
language when the build is **shared-runtime eligible**. Otherwise it keeps
today's full-layer path unchanged.

1. **Runtime selection (builderd).** For a Railpack build (no Dockerfile) of a
   container app with an empty `app.Runtime` and a Node framework, choose
   `node24`, or `node22` when `.nvmrc` or `engines.node` names major 22. Pass
   it as the build manifest runtime and its pinned base as `RuntimeBaseRef`.
   *Amended 2026-10-17 (acceptance):* the choice reads the declaration as
   written (`sharedruntime.NodeRuntimeForSpec`), because the parsed source
   version drops a bare major: `"engines": {"node": "22"}` used to pick
   `node24`. `22`, `22.x`, `^22`, `~22` and `lts/jod` pick `node22`. No
   declaration, `24`, `lts/krypton`, `lts/*` and a lower bound the 24 base
   satisfies (`>=20`) pick `node24`. Any other declaration (`20`, `^20`, `26`,
   a compound range, `latest`) keeps today's full-layer path: the builder
   pins Railpack's Node to the base's major, so the shared path must never
   replace a declared major.
   This is the same handoff functions use: Railpack builds FROM that base and
   pins its Node package to the base's major. The runtime is recorded on the
   deployment's build plan (`build_plan.runtime`), so the choice is frozen per
   deployment and is part of the build cache key.
2. **Eligibility (builder VM).** After `railpack prepare`, the guest checks
   the plan. A build is eligible only if:
   - deploy inputs are the base image, the language toolchain step and the
     `/app` tree;
   - `aptPackages` is empty and there are no extra deploy paths;
   - the start command is a direct command or `npm run <script>` without
     `pre`/`post` hooks.

   The verdict and the resolved start command go into `build-done.json`. An
   ineligible build reports why and stays on the full-layer path.
   Railpack's Node plan adds a `libatomic1` apt step by default, so the
   platform overlay clears `aptPackages` on runner bases too (they ship
   libatomic), as it already does for the minimal and Alpine bases. A
   customer's explicit list still disqualifies the build.
3. **Start command.** Runner bases ship no npm. An eligible
   `npm run <script>` is resolved at build time to
   `sh -c '<script body>'` with `/app/node_modules/.bin` on `PATH`, which is
   what npm executes. `PATH` drops `/mise` entries and uses the base's Node.
4. **Layer (imaged).** For an eligible deployment, drive1 holds the export's
   `/app` tree plus `/etc/faas/app.json`, the same shape as a function layer
   without the runner binary. The signed export claim names the runtime, and
   the `source-app-layer` record carries it, so ADR-595's base-producer
   validation uses the runner base (the owner chose this narrow variant over a
   new rootfs kind). drive0 is not taken from the record: schedd picks it
   (`artifactBaseKey`: a runtime release, else the app's runtime base). The
   deployment therefore records the runner base in `deployments.runtime_base`,
   stamped in the same transaction as the record, and schedd's wake, prime and
   app-task boots use it. Job-mode boots and environment qualification still
   assume the minimal base, so they stay ineligible until they read it.
5. **Rollout.** Nodes enable the path with
   `FAAS_SOURCE_APP_SHARED_RUNTIME=1`; the default is off until a
   native-metal acceptance run (cold boot, snapshot restore, rollback across
   the two layer kinds) passes. Existing deployments keep their layers and
   bases. A redeploy moves an app over, and a rollback restores the older
   deployment with its own base.

Python follows the same model (`runner-python312/313`, `.venv` under `/app`
with `PYTHONPATH`, as functions use) in a later slice.

## Slices

1. `pkg/sharedruntime` classifier; guest-init records the verdict in
   `build-done.json` and builderd logs it. No behavior change; it measures
   eligibility on real builds.
2. `source-app-layer` records may carry a shared runner base named by the
   signed claim (Go validation; migration of the CHECK, the publication lock
   and the runtime-producer SQL).
3. a. `deployments.runtime_base`, stamped with the record; schedd boots it;
      environment clones carry it.
   b. builderd runtime selection and claim, guest-init `aptPackages` cleared,
      imaged `/app` layer assembly, behind `FAAS_SOURCE_APP_SHARED_RUNTIME`,
      default off; job mode excluded.
4. Native-metal acceptance, then default on. Python.

## Amendment 1 (2026-10-28): default on

Slice 4's acceptance is `TestSharedRuntimeRollbackMetal`: rollback between
an app's own base and the shared runner base, each from a cold boot and a
snapshot restore, plus an ineligible build on the runner base. With it
passing, `FAAS_SOURCE_APP_SHARED_RUNTIME` is on by default and `0` turns it
off (ADR-20261029103512). The first run showed that runner-node22 is Alpine
(musl). A build's glibc toolchain fallback and native addons cannot run
there, so Node 22 apps keep their own base and only the Debian runner-node24
is shared. `TestSharedRuntimeRollbackAcrossLayerKindsMetal` (#5747) rolls a
Dockerfile build and a shared source build back and forth. Its Node fixture
now declares Node 24; that variant has not yet run on metal. Python remains a
later slice.

## Amendment 2 (2026-10-29): Python

Python container apps share the runner bases too, under the same flag and
default. Without it a Python app from source carries Railpack's mise Python
in drive1 like Node did, which is over the Free plan's 256 MB layer cap once
its dependencies are added.

1. **Runtime selection (builderd).** A Railpack Python build of a container
   app with an empty runtime, no Dockerfile and no job mode picks
   `python313`, or `python312` when every version declaration names 3.12.
   The declarations are read as written: `.python-version` and `runtime.txt`
   (first line), Pipfile's `python_version`, a python entry in
   `.tool-versions`, `mise.toml` or `.mise.toml`, and `packages.python` in
   `railpack.json` (`markers.PythonVersionSpecsAtRoot`). No declaration
   picks `python313`, the Python Railpack 0.38 installs on its own, so the
   build's toolchain does not change. Any other declaration (3.11, 3.14, a
   range, an unreadable TOML value, two that disagree) keeps today's
   full-layer path: the builder pins Railpack's Python to the base's minor,
   and a declared version must never be replaced. The same rule now also
   reads `packages.node` in `railpack.json` for Node, which the builder's
   pin would otherwise overwrite.
2. **Eligibility (builder VM).** `sharedruntime.ClassifyPython` applies the
   Node checks to the plan (deploy inputs are the base, the mise toolchain
   and `/app`; no system packages), with no npm script to resolve. A start
   command that runs through a Python package manager (`uv run`,
   `poetry run`, `pipenv`, ...) is ineligible: those tools live in the
   toolchain the layer drops (amendment 3 drops a `run` where that is safe). As for Node, the platform clears Railpack's
   default apt step, which the app's own minimal base also did; Wolfi's
   runner-python313 has no apt.
3. **Layer (imaged).** Railpack creates `/app/.venv` with mise's Python, so
   its interpreter links (`python`, `python3`, `python3.N`) and the `home`
   and `executable` keys of `pyvenv.cfg` point into `/mise`. imaged moves
   them to the base's interpreter of the same minor
   (`/usr/local/bin/python3.12` on Debian runner-python312,
   `/usr/bin/python3.13` on Wolfi runner-python313), so the virtualenv and
   every console script in it run on the base unchanged. A link into the
   toolchain that is not an interpreter keeps the full layer. The app runs
   with `PATH=/app/.venv/bin:...` and `VIRTUAL_ENV=/app/.venv`. Compiled
   wheels target the CPython ABI of the minor, which both interpreters
   share.
4. **Records.** `python312` and `python313` join the runner bases a
   `source-app-layer` record, a signed export claim and
   `deployments.runtime_base` may name. Migration 20261029134512301 widens
   `source_build_rootfs_check1` and `deployments_runtime_base_check` online
   and replaces the two functions that list the bases. A previous-release
   schedd refuses to boot a `python3xx` runtime base rather than guessing
   one, and the deploy order (control plane before node units) keeps it
   from seeing one.
5. **Hint.** An app layer over the plan cap from a Python app whose declared
   version has no shared runtime says to declare 3.12 or 3.13, as Node 22
   apps are told to declare Node 24 (ADR-20261029103512 amendment 1).

Acceptance is `TestSharedRuntimePythonMetal`: a Python 3.11 own-base
deployment, `python313` and `python312` shared deployments started through
the virtualenv's gunicorn script, and rollback between the own base and
`python313`, each from a cold boot and a snapshot restore. It passed on the
n2 metal host on 2026-10-30 (5/5 subtests, leakcheck clean) with app layers
of 298 MB for the Python 3.11 own-base deployment against 50.8 MB
(`python313`) and 51.2 MB (`python312`) on the shared bases;
`TestSharedRuntimeRollbackMetal` passed again in the same run.

## Amendment 3 (2026-10-30): package managers' `run`

Amendment 2 kept the full layer for any start command that runs through a
Python package manager. Railpack's own start commands never do (`python
app.py`, `gunicorn ...`), but a Procfile, `railpack.json` or gregale start
command often reads `uv run uvicorn main:app` or `poetry run gunicorn app:app`.
Railpack 0.38 installs every Python project into `/app/.venv` (pip, uv,
Poetry with `POETRY_VIRTUALENVS_IN_PROJECT`, Pipenv with
`PIPENV_VENV_IN_PROJECT`, PDM), so with `/app/.venv/bin` first on PATH the
`run` is mostly redundant. Mostly: each tool can do more than start the
command.

1. **Rewrite.** `sharedruntime.ResolvePythonStart` splits the start command
   into simple commands (`;`, `&&`, `||`, `|`, `&`, newlines; quotes kept as
   written) and drops `uv run`, `poetry run`, `pdm run` or `pipenv run` in
   front of a command, after assignments and `exec`. `uv run -m mod` becomes
   `python -m mod` and `uv run app.py` becomes `python app.py`. Only flags
   that change nothing once the build has synced the environment are
   accepted (`--frozen`, `--locked`, `--no-sync`, `--no-dev`, `--quiet`,
   ...). Any other flag (`--with`, `--python`, `--directory`, `--env-file`),
   any other subcommand or package manager (`uvx`, `hatch`, `pip install`),
   and shell syntax it does not follow around a package manager (subshells,
   command substitution, here-documents) keep the full layer, as before.
2. **Check against the layer (imaged).** While filtering the app layer,
   imaged records the names in `/app/.venv/bin`, whether `/app/.env` exists,
   and which `.py` files carry a PEP 723 `# /// script` block. A `run` is
   dropped only when that shows the tool would do nothing else:
   - the command is the virtualenv's Python, one of its scripts, or a path.
     Otherwise it may be a Poetry, PDM or Pipfile script the tool resolves
     itself; Railpack installs Poetry projects with `--no-root`, so their
     `[tool.poetry.scripts]` are not in the virtualenv
     (`run_target_unresolved`);
   - for `pipenv run`, there is no `/app/.env`, which Pipenv loads
     (`pipenv_dotenv`);
   - for `uv run script.py`, the script has no inline metadata, which gives
     it an environment of its own (`inline_script_metadata`).
   The builder VM's verdict, which only feeds the build log, sees the plan
   and not the layer, so it does not check the target.
3. **virtualenv's `pyvenv.cfg`.** Pipenv and PDM create the environment
   with virtualenv, whose `pyvenv.cfg` also names the creator's
   `base-prefix` and `base-exec-prefix`. CPython reads only `home`, but
   those keys now move to the base's prefix too, as `executable` and
   `base-executable` already did.

Dropping `uv run` also skips its runtime sync. On the full layer, `uv run`
without `--no-dev` syncs the dev group at every boot. On the shared base the
app runs in the environment the build synced (`--no-dev`), which is what
`uv run --no-sync` would do.

Acceptance is `TestSharedRuntimePythonMetal/shared-python313-uv-run`. A uv
project locked with uv 0.13.1 (Railpack 0.38's) and started by the Procfile
line `web: uv run gunicorn ...` must land on `python313` with an /app-only
layer and serve after a snapshot restore. The full test passed 6/6 on the n2
metal host on 2026-10-30, with leakcheck clean. The `uv run` app layer was
40.3 MB, against 298 MB for the Python 3.11 own-base deployment.

## Amendment 4 (2026-11-17): Railpack's fixed Python start

Railpack 0.38's Python provider (`GetStartCommand`) builds a Flask or FastAPI
start command without knowing where the application is defined:

- When a manifest mentions gunicorn (Flask) or uvicorn (FastAPI) and any of
  `main.py`, `app.py`, `start.py`, `bot.py`, `hello.py` or `server.py`
  exists, it starts `gunicorn --bind 0.0.0.0:${PORT:-8000} main:app` or
  `uvicorn main:app --host 0.0.0.0 --port ${PORT:-8000}`, whichever module
  defines the application.
- When none mentions the server but such a file exists, it runs
  `python <file>`, which only defines the application and exits unless the
  file starts a server itself. FastAPI's own recommended install,
  `fastapi[standard]` (or `fastapi[all]`), brings uvicorn without naming it.
- With none of those files it detects no start, and the image keeps its
  base's CMD (`python3`, Hunt 12 H12-29).

imaged keeps the image's command and uses the profile's inferred start only
when the image has none, while `gregale deploy --dry-run` shows the profile's
start. The coding-agent eval (2026-11-17, CLI v0.1.18-rc.347) hit both:
`deploy-flask-render` (render-examples/flask-hello-world, `app.py`, Flask and
Gunicorn) ran `main:app` and crash-looped on `ModuleNotFoundError: No module
named 'main'` until `liveness_exhausted`; render-examples/fastapi (`main.py`,
`fastapi[all]`) ran `python main.py`, which exited at once (#7531). Both
previews showed a working command, and the agents recovered only by writing
`hosting.start`.

1. **Pin (profile).** `frameworkprofile` marks its start `start_pinned` when
   it located a Flask or FastAPI application object, the server its command
   runs is installed (gunicorn or uvicorn named in a manifest, or a FastAPI
   `standard`/`all` extra), and Railpack's command cannot serve the
   application: there is no main file; or Railpack's fixed `main:app` applies
   and the root has no `main.py` or `main/__init__.py` (a main module may
   re-export the application, so its presence keeps Railpack's command); or
   Railpack runs `python <file>` and the file neither has a `__main__` block
   nor calls `.run(`. A guessed entrypoint, a Procfile `web:` process,
   `railpack.json`'s `deploy.startCommand` and `hosting.start` are never
   pinned. The profile now also reports `deploy.startCommand`, which Railpack
   runs ahead of the Procfile, as its start. Django is unaffected: Railpack
   starts the WSGI module named by `WSGI_APPLICATION`.
2. **Apply (imaged).** A pinned start replaces the image's command as
   `hosting.start` does. An app-level start command still replaces both.
   On the shared runner base the pinned command is resolved like any other
   (amendment 3).
3. **Compatibility.** The mark is an `omitempty` key of the deployment's
   frozen `inferred_profile`, written by apid at enqueue. An imaged that
   predates it ignores the key and keeps the image's command, as before; a
   profile written before it lacks the mark. Rollback restores each
   deployment's own profile.

The dry-run, the deploy receipt and the guest now name the same command for
such an app. Where Railpack's command may work and is kept (a `main.py`
that serves itself, a `main.py` beside a `main:app` start, a Flask app with no
gunicorn installed), the preview can still show the profile's server command
instead of Railpack's.

## Amendment 5 (2026-12-02): a Debian runner base for Node 22 source apps

Status: Proposed.

Amendment 1 kept Node 22 apps on their own base because runner-node22 is
Alpine (musl), and Railpack's mise Node and every native addon it builds are
glibc. So an app that declares Node 22 (`"engines": {"node": "^22"}`,
`.nvmrc` `22`) gets neither the shared runtime nor the dependency trace
(ADR-20261130205742). Many real apps pin 20 or 22. epic-stack as published
(`^22.18.0`) ships a 1,153 MB app layer that only Scale holds; the same app
declared for Node 24 ships 313 MB on the shared base with the trace
(Hobby, metal, 2026-12-02).

Decision: add a second Node 22 runner base, `runner-node22-debian`, used only
by source-built container apps. Node 22 functions stay on Alpine
runner-node22, so no deployed function, its layer or its snapshot changes
(switching runner-node22 itself to Debian was rejected for that reason:
function layers may carry musl native addons).

1. **Image.** `images/runner-node22-debian.Dockerfile` is runner-node24's
   Dockerfile on `node:22-trixie-slim` (digest-pinned in
   `images/Dockerfile.lock`): the same tracing and profiling packages,
   `libatomic1`, npm/npx/corepack removed, uid 1000 `app`, BusyBox debug
   tools. It is a child of base-debian-parent (ADR-053), so a node stages
   only its delta, about the size of runner-node24's. It carries no function
   runner shim. CI builds, scans, smokes and publishes it with the other
   runtime images; a release records its digest as
   `FAAS_DEPLOY_BASE_REF_NODE22_DEBIAN`, rendered by the manifest and the
   node roles like the other refs.
2. **Runtime id.** `node22-debian`: imaged stages it as
   `base/runner-node22-debian-<arch>.ext4` (a new `DefaultRuntimeBaseRefs`
   row with `ParentRef: BaseRefDebianParent`), schedd boots it like any
   shared runner base, and it is never an app's `runtime`.
3. **Selection (builderd).** A Node declaration that picks `node22`
   (`NodeRuntimeForSpec`) now picks `node22-debian` for a source app. The
   builder pins Railpack's Node to 22 as today, so the app's declared major
   is unchanged. `sharedruntime.MuslRunner` stays true for `node22`, which
   is still never chosen for a source app.
4. **Records.** `node22-debian` joins the runner bases a `source-app-layer`
   record, a signed export claim and `deployments.runtime_base` may name. A
   migration widens `source_build_rootfs_check1` and
   `deployments_runtime_base_check` online and replaces the functions that
   list the bases, as amendment 2's did.
5. **Version skew.** builderd picks `node22-debian` only when the node's
   imaged knows it: on a named node only when
   `FAAS_DEPLOY_BASE_REF_NODE22_DEBIAN` is set (a release sets it in the same
   step that ships the imaged and schedd that know the id); on an unnamed dev
   or test node from the `:latest` default. Until then Node 22 apps keep
   their own base as today. A previous-release schedd refuses an unknown
   runtime base, and the deploy order (data, control plane, then node
   units) keeps it from seeing one.
6. **Hint.** The app-layer-too-large hint that tells Node 22 apps to declare
   Node 24 goes away once the base is used; a Node 22 app over the cap gets
   the same hint as a Node 24 app.

Cost: one more staged base per compute node (the Node 22 delta over the
Debian parent, about 150 MB on disk), staged once.

Acceptance: `TestSharedRuntimeRollbackMetal` gains a Node 22 source app on
`node22-debian` (cold boot and snapshot restore, rollback to its own-base
deployment), and `TestNodeTraceRealAppsMetal` measures epic-stack as
published; the expectation is about the 313 MB it measured on Node 24.

## Consequences

- An eligible Node app layer is its source plus `node_modules`, a few MB for
  a typical small app, instead of about 420 MB. That fits every plan's cap
  and the 130 MB target. Replication, scan and snapshot drive copies shrink
  to match.
- Builds still install Node with mise inside the builder VM, because Railpack
  needs a toolchain for `npm ci`. Only the runtime artifact drops it.
  Reusing the base's Node in the build is a later optimization.
- Native addons are built against the Railpack Node of the same major as the
  base, so ABI compatibility holds within the major.
- Runtime upgrades (ADR runtime-upgrade machinery) remain function-only. A
  shared-runtime app moves to a new base by redeploying.
- Apps that install system packages, write outside `/app` at build time, or
  use npm lifecycle hooks keep the full-layer path and pay today's size.

## Alternatives

- **Raise the Free layer cap.** This contradicts the financial model and
  leaves the duplication.
- **Document Free as functions-only.** This hides the cost instead of
  removing it.
- **Flatten the base into drive1 and dedupe on disk.** Reflink dedupe
  (ADR-633) cannot dedupe across different files, and §4.6 forbids
  flattening.
