# ADR-20261206194000 · Gregale Auth fits the Free plan

- **Status:** accepted (owner 2026-12-06: "make it fit Free"; one exempt Auth app; builder injects the runner base); amendment 3 (owner 2026-12-10): Auth needs Hobby, because Free has no managed PostgreSQL
- **Date:** 2026-12-06
- **Scope:** `pkg/state` app quota counts, apid app creation and deploy admission, `pkg/api` (`CreateAppRequest`, limits), `cmd/gregale` (`auth create`, `auth init`), builderd Dockerfile builds, `cmd/gregale/templates/auth`
- **Related:** ADR-1190 (Gregale Auth), ADR-1500 (shared runtime bases for source-built container apps), ADR-147 (full-rootfs images), ADR-20261205152258 (shared upstream bases), spec §4.2 (deploy-time quotas), §4.6 (two-drive rootfs)

## Context

A customer on Free cannot run Gregale Auth today. Measured on production on 2026-12-06:

1. **App count.** Free allows one deployed app (`Limits.DeployedApps`), and an Auth app is an ordinary app. On Free it takes the only slot, so the customer's own app can't deploy beside it. apid checks the quota when the app is created (`createAppIfUnderQuotaTx`), before the Auth app has its database binding.
2. **App layer.** The Auth app's layer is 314 MB (storage rollup, prod canary run 8), and Free's cap is 256 MB (`AppLayerMaxMB`). The template's Dockerfile builds on `node:22-bookworm-slim`, and Dockerfile images are not matched against a Gregale runner base. imaged compares a container app (`runtime: ""`) only with `base-minimal`, falls back to a full rootfs (ADR-147), and the whole Node base lands in the layer.
3. **RAM.** An Auth app scaled to 256 MB (Free's RAM) served 40/40 sign-ups and sign-ins, 8 concurrent bcrypt sign-ins and a key rotation, with no OOM. RAM needs no change.

## Decision

### 1. One Auth app per account doesn't count against the deployed-app limit

- `apps.managed_kind` is a new nullable column, `CHECK (managed_kind IN ('auth'))`, set only at creation.
- `POST /v1/apps` takes `managed_kind: "auth"` (`omitempty`). `gregale auth create` and `auth init` send it. No other client needs to.
- Every deployed-app count skips **at most one** active or evicted-cold app with `managed_kind = 'auth'` per quota owner (personal account or organization). That covers the authoritative count in `checkResolvedAppQuotaTx`, `CountDeployedApps` and the project-plan counts. A second Auth app counts like any other app.
- Abuse ceiling: an auth-kind app may deploy only while it holds a `ready` managed-Postgres binding with `access = 'auth'`. Deploy admission refuses otherwise with `auth_app_binding_required`. In the worst case a customer gets one extra app on its plan, which must hold an Auth database credential. Its running time still counts toward the plan's GB-h quota, and it is billed like any app (§4.7: plan RAM + 8 MB per running second).
- The limit stays in `pkg/api/limits.go` as `ExemptAuthAppsPerAccount = 1`, so it is never inlined.

### 2. Dockerfile builds can build on a Gregale runner base by name

- A Dockerfile can declare `ARG GREGALE_RUNNER_<RUNTIME>` (for example `GREGALE_RUNNER_NODE22`) and use it in a `FROM`.
- builderd fills the argument with the runner base reference imaged resolves for that runtime: `imaged.ResolveDeployBaseRef`, the operator's `FAAS_DEPLOY_BASE_REF_<RUNTIME>` pin.
- builderd records the runtime as the build's shared runtime, as ADR-1500 does for source builds. The deployment's `RuntimeBase` then reaches imaged, which builds the layer above that base, and schedd boots that base as drive0.
- A customer can't set a `GREGALE_RUNNER_*` argument with `--build-arg`; it is refused as reserved.
- A Dockerfile that doesn't declare the argument builds exactly as before.
- The Auth template builds `FROM ${GREGALE_RUNNER_NODE22}`. Only GoTrue, the front's code and dependencies, and guest-init stay in its layer, about 100 MB instead of 314 MB. A base release changes nothing for the template, because the argument always names the base the node will boot.

### 3. RAM stays as it is

An Auth app keeps the plan's RAM. On Free it runs at 256 MB, verified as above.

## Consequences

- A Free account can run its own app and one Auth app.
- A Free account may now run two VMs. The Auth app parks when idle like any app (zero resident RAM, invariant 4), and its running time counts toward the same 20 GB-h. What's new is disk: one more app layer (about 100 MB after §2) and its snapshot.
- **The financial model's Free row says one deployed app.** The owner updates `ex44_faas_financial_model.xlsx` to "1 app + 1 Auth app" with the added disk before the gate opens for Free accounts. Until then `FAAS_APPLICATION_AUTH_ACCOUNTS` keeps Auth dark.
- Any customer Dockerfile can opt into a runner base with §2, which also helps their layer fit their plan.
- `managed_kind` is a customer-intent column, so apid is its only writer (spec ownership rules).

## Slices

1. This ADR, plus §1: migration, sqlc counts, MemStore, apid create and deploy admission, CLI `managed_kind`, limits entry, docs (`docs/application-auth.md`, plan limits page).
2. §2 builderd: reserved build arg, shared runtime for declared `GREGALE_RUNNER_*`, metal test that a Dockerfile `FROM ${GREGALE_RUNNER_NODE22}` deploys two-drive.
3. Auth template on `GREGALE_RUNNER_NODE22`. A prod canary on a Free fixture account (enabled by platform flag for that account only) checks that the layer is ≤ 256 MB and that a second app deploys beside it.

## Amendment 1 (2026-12-10): how slice 2 reads and fills the argument

- builderd reads the Dockerfile (inline, or the file at the build's Dockerfile path under the source root, up to 64 KiB) and takes the `ARG` names declared before the first `FROM`, the only ones a `FROM` can use. Parser directives, comments, line continuations and the `escape` directive follow BuildKit's rules.
- The names are `GREGALE_RUNNER_NODE22`, `GREGALE_RUNNER_NODE24`, `GREGALE_RUNNER_PYTHON312` and `GREGALE_RUNNER_PYTHON313`, the runner bases a container app may claim (`state.SharedSourceAppRuntime`). Another `GREGALE_RUNNER_*` name, a different spelling, or two different bases fails the build as the customer's error and lists the names. Reading no Dockerfile leaves the build as it was.
- builderd adds the argument to the build options the guest acknowledges and the cache recipe hashes. A base release therefore changes the recipe and rebuilds. The guest already forwards every build argument, so builder images need no change.
- The build claims the runtime (`Runtime`, `RuntimeBaseRef`, the shared-runtime flag) only for a non-function, non-job app whose own runtime is empty or the same, and while `FAAS_SOURCE_APP_SHARED_RUNTIME` is on. Otherwise the argument is still filled and imaged treats the image as before. A claimed image whose final stage doesn't build on the base takes the existing full-rootfs fallback (ADR-147).
- Unlike Railpack source builds, a Dockerfile may name the musl `node22` runner. The customer's own steps run on it, so Railpack's glibc toolchain doesn't apply. Slice 3 checks the Auth template's steps on `node22` (BusyBox `sha256sum`), or moves it to `GREGALE_RUNNER_NODE24`.
- The reserved prefix is enforced in `api.DockerfileBuildOptions.Validate`, which Compose workload admission and builderd both call, and ignores case.

## Amendment 2 (2026-12-10): the Auth template builds on node24

- The Auth template builds `FROM ${GREGALE_RUNNER_NODE24}`, not `NODE22`. runner-node22 is Alpine (musl). runner-node24 is Debian trixie, as the template's `node:22-bookworm-slim` was, so GoTrue's static binary, the GNU `sha256sum --check --strict` step and the pure-JS `pg` dependency behave as before. The front needs Node ≥ 22.
- The runner bases ship no npm. The template therefore installs dependencies and verifies GoTrue's migrations in a `deps` stage on the pinned `node:24-trixie-slim` image runner-node24 is built from. The final stage copies GoTrue, the verified migrations, `node_modules` and the code onto the runner base.
- `ARG GREGALE_RUNNER_NODE24` defaults to that same pinned image. A builder from before slice 2, or a local `docker build`, still builds a working, self-contained image: larger, and placed with the existing full-rootfs fallback.
- Slice 3's canary is the Auth canary's `free_plan_fit` mode (`tests/auth/staging`). The Auth app goes live on a Free account, which proves its layer is within 256 MB, because imaged refuses a larger one. A second, ordinary app then deploys beside it.

## Amendment 3 (2026-12-10): Auth needs Hobby

- **Decision (owner, 2026-12-10):** Gregale Auth runs on Hobby and above. The Free plan includes no managed PostgreSQL database (`docs/plans.md`), and an Auth app needs its own database with an `access=auth` binding. A Free account therefore can't run Auth, whatever §1–§2 do. The Context measured app count, layer size and RAM, and missed this. Giving Free an Auth-only database, or a platform-shared Auth database, was considered and not chosen.
- §1 and §2 stay as built, because both help paid plans. The first Auth app doesn't take one of Hobby's 5 deployed-app slots. A Dockerfile, the Auth template included, can build on a runner base, so its layer holds only what it adds. Amendment 2's node24 template keeps the Auth layer well inside every plan's app layer limit.
- The Free-plan items are dropped: the "1 app + 1 Auth app" financial-model change, and the Free fixture canary. Running Auth costs no plan more than before; on paid plans the exempt app was already bounded by the binding rule in §1.
- The canary's `free_plan_fit` mode is removed. `TestAuthTemplateFitsFreeLayerMetal` keeps asserting the 256 MB bound, the tightest app layer limit, as a guard that the template stays on the runner base.
